// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

// Package store reads and writes .ml.txt monitor lists: one "ip,names" row
// per host, names blank if none, or one row per DNS resolver if the host's
// names came from several.
package store

import (
	"bufio"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"mincmon/internal/targets"
)

// Ext is the monitor-list file extension.
const Ext = ".ml.txt"

// Load reads a monitor list. Rows are "ip,domain" or "ip,domain,resolver":
// the domain field is split on the FIRST comma only, because merged labels
// like "a.com, b.com" live entirely in the domain field. An optional third
// field records which DNS resolver produced the entry; it is detected by
// checking whether the segment after the last comma parses as an IP
// address (a domain label can never be an IP, so this is unambiguous).
// Rows with an invalid IP are skipped. Rows with the same IP are one host,
// each contributing its names with its own resolver.
func Load(path string) ([]targets.Target, error) {
	items, _, err := LoadWithStats(path)
	return items, err
}

// LoadWithStats also reports how many non-blank rows were skipped due to
// an invalid IP, so callers can warn instead of silently dropping hosts.
func LoadWithStats(path string) (items []targets.Target, skipped int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	// Allow long lines (merged labels can be wide).
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		ipS, rest, _ := strings.Cut(line, ",")
		ip, err := netip.ParseAddr(strings.TrimSpace(ipS))
		if err != nil {
			skipped++
			continue
		}
		// Optional third field: an IP after the last comma is the
		// resolver that produced this entry (domains can't be IPs, so
		// merged labels like "a.com, b.com" never trigger this).
		if r, ok := parseTrailingResolver(rest); ok {
			names := rest[:strings.LastIndex(rest, ",")]
			items = append(items, targets.Target{Addr: ip, Labels: targets.ParseLabels(names, r)})
			continue
		}
		items = append(items, targets.Target{Addr: ip, Labels: targets.ParseLabels(rest, netip.Addr{})})
	}
	return targets.Dedupe(items), skipped, sc.Err()
}

// parseTrailingResolver reports the IP after the last comma of s, if any.
func parseTrailingResolver(s string) (netip.Addr, bool) {
	idx := strings.LastIndex(s, ",")
	if idx < 0 {
		return netip.Addr{}, false
	}
	r, err := netip.ParseAddr(strings.TrimSpace(s[idx+1:]))
	if err != nil {
		return netip.Addr{}, false
	}
	return r.WithZone(""), true
}

// Save writes a monitor list atomically (temp file + rename) and returns
// the number of hosts written. An empty list writes an empty file. Names
// from a DNS server given by the user get an optional third field
// (ip,names,resolver); names from the system resolver stay two-field. A host
// with names from several resolvers gets a row for each: versions before
// 1.4.0 read those too, as they merge rows with the same IP.
//
// Saving over an existing file keeps its permissions and, when the two lists
// share a host, its "#" comment lines.
func Save(path string, items []targets.Target) (int, error) {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	before, trailing := keepComments(path, items)
	var b strings.Builder
	for _, t := range items {
		for _, c := range before[t.Addr] {
			b.WriteString(c + "\n")
		}
		groups := t.Labels.ByResolver()
		if len(groups) == 0 {
			groups = []targets.Labels{nil} // no names: "ip,"
		}
		for _, g := range groups {
			b.WriteString(t.Addr.String() + "," + g.String())
			if len(g) > 0 && g[0].Resolver.IsValid() {
				b.WriteString("," + g[0].Resolver.String())
			}
			b.WriteByte('\n')
		}
	}
	for _, c := range trailing {
		b.WriteString(c + "\n")
	}
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, ".mltmp-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	// Best effort cleanup on failure; success renames away.
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return 0, fmt.Errorf("rename temp save file: %w", err)
	}
	return len(items), nil
}

// keepComments reads the comment lines of the list at path and decides where
// they go when items replace it: each stays above the host it preceded, or,
// if that host is gone, above the next one that is still listed. Comments
// with no such host are trailing. A list sharing no host with items is a
// different list, so nothing is kept.
func keepComments(path string, items []targets.Target) (before map[netip.Addr][]string, trailing []string) {
	old, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	listed := map[netip.Addr]bool{}
	for _, t := range items {
		listed[t.Addr] = true
	}
	before = map[netip.Addr][]string{}
	placed := map[netip.Addr]bool{}
	var pending []string
	for _, line := range strings.Split(string(old), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			pending = append(pending, line)
			continue
		}
		ipS, _, _ := strings.Cut(line, ",")
		ip, err := netip.ParseAddr(strings.TrimSpace(ipS))
		if err != nil || !listed[ip] || placed[ip] {
			continue
		}
		placed[ip] = true
		before[ip] = pending
		pending = nil
	}
	if len(placed) == 0 {
		return nil, nil
	}
	return before, pending
}

// List returns the .ml.txt files in the current directory, sorted.
// Unreadable directories yield an empty list.
func List() []string {
	ents, err := os.ReadDir(".")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), Ext) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
