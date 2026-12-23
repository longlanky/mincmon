// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"mincmon/internal/monitor"
	"mincmon/internal/resolve"
	"mincmon/internal/targets"
)

// script answers prompts in order and records everything shown.
type script struct {
	answers []string
	shown   []string
}

func (s *script) Prompt(text string) (string, error) {
	s.shown = append(s.shown, text)
	if len(s.answers) == 0 {
		return "", ErrCancelled
	}
	a := s.answers[0]
	s.answers = s.answers[1:]
	return a, nil
}

func (s *script) Notify(text string) { s.shown = append(s.shown, text) }

func TestResolveEntriesRefinement(t *testing.T) {
	s := &script{answers: []string{
		"0-5000", // too many -> error, re-prompt
		"1,5-6",  // ok
		"",       // /22 blank -> confirm
		"n",      // declined -> re-prompt
		"",       // blank again
		"y",      // accept first 1024
		"",       // include network+broadcast? no
	}}
	entries := targets.ParseEntries("10.0.0.0/24, 10.1.0.0/22, 10.9.9.9")
	got, err := ResolveEntries(entries, s, DNSOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3+1022+1 {
		t.Errorf("got %d targets", len(got))
	}
	if got[0].Addr.String() != "10.0.0.1" || got[2].Addr.String() != "10.0.0.6" || got[len(got)-1].Addr.String() != "10.9.9.9" {
		t.Errorf("unexpected targets %v ... %v", got[:3], got[len(got)-1])
	}
	if !strings.Contains(strings.Join(s.shown, "\n"), "more than 1024") {
		t.Errorf("expected cap error to be shown: %q", s.shown)
	}
}

func TestResolveEntriesCancel(t *testing.T) {
	_, err := ResolveEntries(targets.ParseEntries("10.0.0.0/24"), &script{}, DNSOptions{}, nil)
	if err != ErrCancelled {
		t.Errorf("err = %v", err)
	}
}

func TestResolveIncludeBaseSession(t *testing.T) {
	sess := &Session{}
	s := &script{answers: []string{"", "a"}} // refine blank, include: always
	got, err := ResolveEntries(targets.ParseEntries("10.0.0.0/24"), s, DNSOptions{}, sess)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 256 || got[0].Addr.String() != "10.0.0.0" || got[255].Addr.String() != "10.0.0.255" ||
		got[0].Origin != "10.0.0.0/24" || !sess.IncludeBaseAlways {
		t.Fatalf("includeBase got %d hosts first=%v", len(got), got[:1])
	}
	// "always" sticks: next subnet asks only for refinement.
	s2 := &script{answers: []string{""}}
	got, err = ResolveEntries(targets.ParseEntries("10.1.0.0/24"), s2, DNSOptions{}, sess)
	if err != nil || len(got) != 256 || got[0].Addr.String() != "10.1.0.0" {
		t.Fatalf("session includeBase: %d %v", len(got), err)
	}
	// Without include, network+broadcast are skipped as before.
	s3 := &script{answers: []string{"", ""}}
	got, err = ResolveEntries(targets.ParseEntries("10.2.0.0/24"), s3, DNSOptions{}, &Session{})
	if err != nil || len(got) != 254 || got[0].Addr.String() != "10.2.0.1" {
		t.Fatalf("default expansion: %d %v", len(got), err)
	}
}

func TestResolveRangeAndBadRange(t *testing.T) {
	s := &script{}
	got, err := ResolveEntries(targets.ParseEntries("192.168.1.10-12, 192.168.1.50-10"), s, DNSOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Origin != "192.168.1.10-192.168.1.12" {
		t.Fatalf("range resolve = %+v", got)
	}
	if !strings.Contains(strings.Join(s.shown, "\n"), "Invalid range") {
		t.Errorf("bad range not reported: %q", s.shown)
	}
}

func TestAddCapAndConfirmReport(t *testing.T) {
	m := monitor.New(noop{}, time.Hour, time.Second)
	defer m.Stop()
	var ts []targets.Target
	for i := 0; i < targets.HostCap-1; i++ {
		ts = append(ts, targets.Target{Addr: netip.AddrFrom4([4]byte{10, byte(i >> 8), byte(i), 1})})
	}
	m.Add(ts)
	s := &script{answers: []string{"10.9.0.1,10.9.0.2"}}
	if msg := Add(m, s, DNSOptions{}, nil); !strings.Contains(msg, "would exceed") || m.Count() != targets.HostCap-1 {
		t.Errorf("cap msg = %q count=%d", msg, m.Count())
	}
	s2 := &script{answers: []string{"bogus", "2"}}
	if msg := ChangeConfirm(m, s2); !strings.Contains(msg, "2 consecutive") || m.Confirm() != 2 {
		t.Errorf("confirm msg = %q n=%d", msg, m.Confirm())
	}
	rep := FormatReport(m, time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC))
	if !strings.Contains(rep, "confirm 2") || !strings.Contains(rep, "(no state changes") {
		t.Errorf("report:\n%s", rep)
	}
}

type noop struct{}

func (noop) Probe(ctx context.Context, _ netip.Addr, _ time.Duration) (time.Duration, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}
func (noop) Name() string { return "noop" }
func (noop) Close() error { return nil }

func TestRemoveMatching(t *testing.T) {
	m := monitor.New(noop{}, time.Hour, time.Second)
	defer m.Stop()
	p := netip.MustParseAddr
	m.Add([]targets.Target{
		{Addr: p("10.0.0.1")}, {Addr: p("10.0.0.2"), Labels: targets.ParseLabels("a.com, b.com", netip.Addr{})},
		{Addr: p("10.0.1.1")}, {Addr: p("2001:db8::1"), Labels: targets.ParseLabels("b.com", netip.Addr{})},
	})
	if msg := RemoveMatching(m, "10.0.0.0/24"); msg != "Removed 2 host(s)." {
		t.Errorf("subnet remove: %s", msg)
	}
	if msg := RemoveMatching(m, "B.com"); msg != "Removed 1 host(s)." {
		t.Errorf("domain remove: %s", msg)
	}
	if msg := RemoveMatching(m, "c.com, 10.9.9.9"); msg != "Nothing matched." {
		t.Errorf("no-match remove: %s", msg)
	}
	if ts := m.Targets(); len(ts) != 1 || ts[0].Addr != p("10.0.1.1") {
		t.Errorf("left: %v", ts)
	}
}

func TestResolvePTR(t *testing.T) {
	orig := ptrLookup
	defer func() { ptrLookup = orig }()

	m := monitor.New(noop{}, time.Hour, time.Second)
	defer m.Stop()
	p := netip.MustParseAddr
	ipOnly := p("192.0.2.10")
	withHost := p("192.0.2.20")
	res := p("9.9.9.9")
	m.Add([]targets.Target{
		{Addr: ipOnly},
		{Addr: withHost, Labels: targets.ParseLabels("orig.example.com", res)},
	})

	// No selection / unmonitored.
	if msg := ResolvePTR(m, &script{}, DNSOptions{}, netip.Addr{}); msg != "No host selected." {
		t.Errorf("empty sel = %q", msg)
	}
	if msg := ResolvePTR(m, &script{}, DNSOptions{}, p("192.0.2.99")); !strings.Contains(msg, "no longer monitored") {
		t.Errorf("unmonitored = %q", msg)
	}

	// Cancel at resolver prompt.
	if msg := ResolvePTR(m, &script{}, DNSOptions{}, ipOnly); msg != "PTR lookup cancelled." {
		t.Errorf("cancel = %q", msg)
	}

	// No PTR record found.
	ptrLookup = func(netip.Addr, []netip.Addr) []resolve.Hostname { return nil }
	if msg := ResolvePTR(m, &script{answers: []string{""}}, DNSOptions{}, ipOnly); !strings.Contains(msg, "No PTR record") {
		t.Errorf("no ptr = %q", msg)
	}

	// Set hostname on IP-only host without confirmation, passing custom resolver.
	var gotResolvers []netip.Addr
	ptrLookup = func(_ netip.Addr, resolvers []netip.Addr) []resolve.Hostname {
		gotResolvers = resolvers
		return []resolve.Hostname{{Name: "ptr1.example.com", Resolver: resolvers[0]}}
	}
	msg := ResolvePTR(m, &script{answers: []string{"1.1.1.1"}}, DNSOptions{}, ipOnly)
	if !strings.Contains(msg, "Set hostname") || len(gotResolvers) != 1 || gotResolvers[0] != p("1.1.1.1") {
		t.Fatalf("set blank domain: msg=%q resolvers=%v", msg, gotResolvers)
	}
	// The name records the server that gave it, not the system resolver.
	if tgt, _ := m.Target(ipOnly); len(tgt.Labels) != 1 || tgt.Labels[0] != (targets.Label{Name: "ptr1.example.com", Resolver: p("1.1.1.1")}) {
		t.Fatalf("ipOnly labels = %+v", tgt.Labels)
	}

	// Same hostname (case-insensitive) does not prompt to replace.
	ptrLookup = func(netip.Addr, []netip.Addr) []resolve.Hostname {
		return []resolve.Hostname{{Name: "ORIG.EXAMPLE.COM"}}
	}
	sSame := &script{answers: []string{""}}
	if msg := ResolvePTR(m, sSame, DNSOptions{}, withHost); !strings.Contains(msg, "already") || len(sSame.shown) != 1 {
		t.Errorf("same hostname: msg=%q prompts=%d", msg, len(sSame.shown))
	}

	// Different hostname declined -> unchanged.
	ptrLookup = func(netip.Addr, []netip.Addr) []resolve.Hostname {
		return []resolve.Hostname{{Name: "new.example.com"}}
	}
	sNo := &script{answers: []string{"", "n"}}
	if msg := ResolvePTR(m, sNo, DNSOptions{}, withHost); !strings.Contains(msg, "left unchanged") {
		t.Errorf("declined: msg=%q", msg)
	}
	if tgt, _ := m.Target(withHost); tgt.Labels.String() != "orig.example.com" {
		t.Errorf("declined modified labels: %q", tgt.Labels)
	}

	// Different hostname confirmed with "y" -> replaced, resolver included.
	sYes := &script{answers: []string{"", "y"}}
	if msg := ResolvePTR(m, sYes, DNSOptions{}, withHost); !strings.Contains(msg, "Updated hostname") {
		t.Errorf("confirmed: msg=%q", msg)
	}
	if tgt, _ := m.Target(withHost); len(tgt.Labels) != 1 || tgt.Labels[0] != (targets.Label{Name: "new.example.com"}) {
		t.Errorf("after confirm: %+v", tgt)
	}

	// ResolversSet skips resolver prompt.
	sFlag := &script{answers: []string{"y"}}
	ptrLookup = func(_ netip.Addr, resolvers []netip.Addr) []resolve.Hostname {
		gotResolvers = resolvers
		return []resolve.Hostname{{Name: "flag.example.com"}}
	}
	opt := DNSOptions{ResolversSet: true, Resolvers: []netip.Addr{p("8.8.8.8")}}
	if msg := ResolvePTR(m, sFlag, opt, withHost); !strings.Contains(msg, "Updated hostname") || len(sFlag.shown) != 1 || gotResolvers[0] != p("8.8.8.8") {
		t.Errorf("flag resolver: msg=%q shown=%v resolvers=%v", msg, sFlag.shown, gotResolvers)
	}
}

func TestParseRecords(t *testing.T) {
	for in, want := range map[string][2]bool{
		"": {true, true}, " both ": {true, true}, "a": {true, false}, "AAAA": {false, true},
		"a, aaaa": {true, true}, "AAAA A": {true, true},
	} {
		if a, aaaa, err := ParseRecords(in); err != nil || a != want[0] || aaaa != want[1] {
			t.Errorf("ParseRecords(%q) = %v %v %v, want %v", in, a, aaaa, err, want)
		}
	}
	for _, in := range []string{"ipv4", "AAA", "a, x"} {
		if _, _, err := ParseRecords(in); err == nil {
			t.Errorf("ParseRecords(%q) accepted", in)
		}
	}
	// At the prompt a typo must resolve both, not nothing.
	s := &script{answers: []string{"ipv4"}}
	if a, aaaa, err := askRecords(s); !a || !aaaa || err != nil || !strings.Contains(s.shown[1], "resolving both") {
		t.Errorf("askRecords typo = %v %v %v, shown %q", a, aaaa, err, s.shown)
	}
}

func TestResolvers(t *testing.T) {
	for in, want := range map[string]string{
		"system": "[]", " System ": "[]", "1.1.1.1, 2606:4700::1,": "[1.1.1.1 2606:4700::1]",
		"1.1.1.1:53": "[1.1.1.1]", "[2606:4700::1]:53": "[2606:4700::1]",
	} {
		if got, err := ParseResolvers(in); err != nil || fmt.Sprint(got) != want {
			t.Errorf("ParseResolvers(%q) = %v, %v, want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"1.1.1", "1.1.1.1:5353", "1.1.1.1, 8.8.8", "system, 1.1.1.1", ","} {
		if got, err := ParseResolvers(in); err == nil {
			t.Errorf("ParseResolvers(%q) = %v, want an error", in, got)
		}
	}
	// A typo asks again instead of using the system resolver.
	s := &script{answers: []string{"10.0.0", "10.0.0.53"}}
	got, blank, err := askResolvers(s, "resolver? ")
	if err != nil || blank || fmt.Sprint(got) != "[10.0.0.53]" || len(s.shown) != 3 {
		t.Errorf("askResolvers = %v %v %v, shown %q", got, blank, err, s.shown)
	}
	if got, blank, err := askResolvers(&script{answers: []string{" "}}, ""); got != nil || !blank || err != nil {
		t.Errorf("blank answer = %v %v %v", got, blank, err)
	}
}

func TestRemoveZones(t *testing.T) {
	eth0, eth1 := netip.MustParseAddr("fe80::1%eth0"), netip.MustParseAddr("fe80::1%eth1")
	fresh := func() *monitor.Monitor {
		m := monitor.New(noop{}, time.Hour, time.Second)
		t.Cleanup(m.Stop)
		m.Add([]targets.Target{{Addr: eth0}, {Addr: eth1, Labels: targets.Labels{{Name: "gw"}}}})
		return m
	}
	left := func(m *monitor.Monitor) string {
		var out []string
		for _, t := range m.Targets() {
			out = append(out, t.Addr.String())
		}
		return strings.Join(out, " ")
	}
	m := fresh()
	if RemoveMatching(m, "fe80::1%eth0"); left(m) != "fe80::1%eth1" {
		t.Errorf("typed zone: left %q", left(m))
	}
	m = fresh()
	if RemoveMatching(m, "fe80::1"); left(m) != "" {
		t.Errorf("no zone: left %q", left(m))
	}
	m = fresh()
	if msg := RemoveHost(m, eth1); left(m) != "fe80::1%eth0" || msg != "Removed fe80::1%eth1 (gw)." {
		t.Errorf("RemoveHost: left %q, msg %q", left(m), msg)
	}
	if msg := RemoveHost(m, eth1); !strings.Contains(msg, "no longer monitored") {
		t.Errorf("RemoveHost twice: %q", msg)
	}
	m = fresh() // blank answer removes just the selected host
	if Remove(m, &script{answers: []string{""}}, eth0); left(m) != "fe80::1%eth1" {
		t.Errorf("blank remove: left %q", left(m))
	}
}

// Re-resolving asks each name's own servers, also when names from different
// servers share a host.
func TestReresolve(t *testing.T) {
	orig := domainLookup
	defer func() { domainLookup = orig }()
	p := netip.MustParseAddr
	r1, r2 := p("10.0.0.53"), p("10.0.1.53")
	shared, fresh := p("192.0.2.1"), p("192.0.2.9")
	var asked map[string]string
	domainLookup = func(d string, resolvers []netip.Addr, _, _ bool) []resolve.Result {
		asked[d] = fmt.Sprint(resolvers)
		out := []resolve.Result{{Addr: shared, Resolver: resolvers[0]}}
		if d == "both.com" {
			out = append(out, resolve.Result{Addr: fresh, Resolver: r2})
		}
		return out
	}
	run := func(answers ...string) (*monitor.Monitor, string) {
		asked = map[string]string{}
		m := monitor.New(noop{}, time.Hour, time.Second)
		t.Cleanup(m.Stop)
		m.Add([]targets.Target{
			{Addr: shared, Labels: targets.Labels{{Name: "public.com"}, {Name: "host.corp", Resolver: r1}, {Name: "both.com"}}},
			{Addr: p("192.0.2.2"), Labels: targets.Labels{{Name: "both.com", Resolver: r2}}},
		})
		return m, Reresolve(m, &script{answers: answers}, DNSOptions{RecordsSet: true, WantA: true})
	}

	m, msg := run("", "") // all names, original resolvers
	system := fmt.Sprint([]netip.Addr{{}})
	want := map[string]string{"public.com": system, "host.corp": "[10.0.0.53]", "both.com": fmt.Sprint([]netip.Addr{{}, r2})}
	if fmt.Sprint(asked) != fmt.Sprint(want) {
		t.Errorf("asked %v, want %v", asked, want)
	}
	if !strings.Contains(msg, "3/3 domain(s), 1 new") {
		t.Errorf("message %q", msg)
	}
	if tg, _ := m.Target(fresh); len(tg.Labels) != 1 || tg.Labels[0] != (targets.Label{Name: "both.com", Resolver: r2}) {
		t.Errorf("new host labels = %+v", tg.Labels)
	}

	// An override is for this run only: existing names keep their server.
	m, _ = run("host.corp", "10.0.1.53")
	if len(asked) != 1 || asked["host.corp"] != "[10.0.1.53]" {
		t.Errorf("override asked %v", asked)
	}
	if tg, _ := m.Target(shared); tg.Labels[1].Resolver != r1 || len(tg.Labels) != 3 {
		t.Errorf("override changed the labels to %+v", tg.Labels)
	}
}
