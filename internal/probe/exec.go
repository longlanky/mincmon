// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

package probe

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const execName = "ping binary"

// execProber shells out to the system ping, one process per probe. It is
// the last-resort fallback when no ICMP socket can be opened.
//
// A shared semaphore caps concurrent ping processes so a 1000-host list
// can't fork-bomb the machine when every host is probed every interval.
var execSem = make(chan struct{}, 32)

// execProber shells out to the system ping, one process per probe.
type execProber struct {
	v6   bool
	bin  string
	args func(addr netip.Addr, timeout time.Duration) []string
}

func newExec(v6 bool) (Prober, error) {
	p := &execProber{v6: v6, bin: "ping"}
	switch runtime.GOOS {
	case "windows":
		p.args = func(a netip.Addr, t time.Duration) []string {
			args := []string{"-n", "1", "-w", strconv.Itoa(int(t.Milliseconds()))}
			if v6 {
				args = append(args, "-6")
			}
			return append(args, a.String())
		}
	case "darwin", "freebsd", "openbsd", "netbsd", "dragonfly":
		if v6 {
			if _, err := exec.LookPath("ping6"); err == nil {
				p.bin = "ping6" // BSD ping6 has no reply-timeout flag
				p.args = func(a netip.Addr, _ time.Duration) []string {
					return []string{"-c", "1", a.String()}
				}
				break
			}
		}
		// BSD/macOS ping -W is in milliseconds
		p.args = func(a netip.Addr, t time.Duration) []string {
			return []string{"-c", "1", "-W", strconv.Itoa(int(t.Milliseconds())), a.String()}
		}
	default:
		if v6 {
			if _, err := exec.LookPath("ping6"); err == nil {
				p.bin = "ping6"
			}
		}
		p.args = func(a netip.Addr, t time.Duration) []string {
			// Linux ping -W is in whole seconds
			return []string{"-c", "1", "-W", strconv.Itoa(max(1, int(t.Seconds()))), a.String()}
		}
	}
	if _, err := exec.LookPath(p.bin); err != nil {
		return nil, fmt.Errorf("%q executable not found", p.bin)
	}
	return p, nil
}

func (p *execProber) Name() string { return execName }
func (p *execProber) Close() error { return nil }

// stripForExec normalises 4-in-6 to plain IPv4 but keeps the IPv6 zone
// (fe80::1%eth0) which ping needs to pick an interface.
func stripForExec(a netip.Addr) netip.Addr {
	if a.Is4In6() {
		return a.Unmap()
	}
	if a.Is4() {
		return a.WithZone("")
	}
	return a
}

// Unix: "time=22.5 ms"; Windows: "time=22ms" / "time<1ms". Localized output
// won't match, in which case wall-clock time is used.
var latencyRE = regexp.MustCompile(`(?i)time\s*[=<]\s*([0-9]+(?:\.[0-9]+)?)\s*ms`)

// exitError tells "no reply" from "ping could not run". Exit codes differ
// between ping implementations, but all of them report an unanswered probe on
// stdout only, so anything on stderr (no permission, network unreachable,
// bad option) is a real error.
func exitError(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	var lines []string
	for _, l := range strings.Split(string(ee.Stderr), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return ErrTimeout
	}
	return errors.New(strings.Join(lines, "; "))
}

func (p *execProber) Probe(ctx context.Context, addr netip.Addr, timeout time.Duration) (time.Duration, error) {
	select {
	case execSem <- struct{}{}:
		defer func() { <-execSem }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.bin, p.args(stripForExec(addr), timeout)...)
	start := time.Now()
	out, err := cmd.Output()
	elapsed := time.Since(start)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ErrTimeout
		}
		return 0, exitError(err)
	}
	m := latencyRE.FindSubmatch(out)
	if m == nil {
		if runtime.GOOS == "windows" && !strings.Contains(strings.ToUpper(string(out)), "TTL=") {
			// Windows ping exits 0 on "Destination host unreachable"
			return 0, ErrTimeout
		}
		return elapsed, nil
	}
	ms, err := strconv.ParseFloat(string(m[1]), 64)
	if err != nil || ms < 0 || ms >= 100000 {
		return elapsed, nil
	}
	return time.Duration(ms * float64(time.Millisecond)), nil
}
