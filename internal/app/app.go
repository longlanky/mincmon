// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

// Package app holds the interactive flows (add, remove, save, load) shared
// by the startup prompts and the TUI. Each flow talks to the user only
// through a Prompter.
package app

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"mincmon/internal/monitor"
	"mincmon/internal/resolve"
	"mincmon/internal/store"
	"mincmon/internal/targets"
)

// ErrCancelled is returned by a Prompter when the user aborts (Esc/EOF).
var ErrCancelled = errors.New("cancelled")

// Prompter asks the user for a line of input or shows a note.
type Prompter interface {
	Prompt(text string) (string, error)
	Notify(text string)
}

// Session carries interactive choices that persist across flows for one
// run of the program (startup prompts and every TUI 'a' add share it).
type Session struct {
	// IncludeBaseAlways records an "always this session" answer to the
	// include-network/broadcast prompt.
	IncludeBaseAlways bool
}

// DNSOptions pre-answers the resolver / record-type prompts (from CLI
// flags). Unset fields are asked interactively.
type DNSOptions struct {
	Resolvers    []netip.Addr
	ResolversSet bool
	WantA        bool
	WantAAAA     bool
	RecordsSet   bool
}

// ResolveEntries expands networks (asking for refinements of non-single
// subnets) and resolves domains (asking for resolvers and record types).
// sess carries session-wide prompt answers (it may be nil, meaning a
// throwaway session). The result is not yet de-duplicated.
func ResolveEntries(entries []targets.Entry, p Prompter, opt DNSOptions, sess *Session) ([]targets.Target, error) {
	if sess == nil {
		sess = &Session{}
	}
	var out []targets.Target
	var domains []string
	warn := func(s string) { p.Notify(s) }

	for _, e := range entries {
		if e.BadRange != "" {
			p.Notify(fmt.Sprintf("! Invalid range %q: %s; skipped.", e.Name, e.BadRange))
			continue
		}
		if e.Kind == targets.Domain {
			if targets.LooksLikeNetwork(e.Name) {
				p.Notify(fmt.Sprintf("! %q looks like a subnet but didn't parse; treating as a domain.", e.Name))
			}
			domains = append(domains, e.Name)
			continue
		}
		if e.Single {
			out = append(out, targets.Target{Addr: e.Addr})
			continue
		}
		if e.Range {
			for _, a := range targets.Expand(e, nil, false, false, targets.HostCap, warn) {
				out = append(out, targets.Target{Addr: a, Origin: e.RangeLabel()})
			}
			continue
		}
		v6 := e.Prefix.Addr().Is6()
		format := "decimal offsets/ranges, e.g. 1,10-20"
		if v6 {
			format = "hex offsets/ranges, e.g. 1,a-f,0:10"
		}
		var offsets []targets.Offset
		var refined bool
		for {
			raw, err := p.Prompt(fmt.Sprintf("Refine %s (%s; blank = first %d hosts): ",
				e.Prefix, format, targets.HostCap))
			if err != nil {
				return nil, err
			}
			offsets, refined, err = targets.ParseRefine(raw, v6, targets.HostCap)
			if err != nil {
				p.Notify("! " + err.Error())
				continue
			}
			if !refined && e.Prefix.Addr().BitLen()-e.Prefix.Bits() > 8 { // > 256 addresses
				ans, err := p.Prompt(fmt.Sprintf("Monitor the first %d hosts of %s? (y/N): ",
					targets.HostCount(e.Prefix, targets.HostCap), e.Prefix))
				if err != nil {
					return nil, err
				}
				if !strings.EqualFold(strings.TrimSpace(ans), "y") {
					continue
				}
			}
			break
		}
		includeBase := false
		if !refined && e.SkipsBase() {
			ib, err := askIncludeBase(e, p, sess)
			if err != nil {
				return nil, err
			}
			includeBase = ib
		}
		for _, a := range targets.Expand(e, offsets, refined, includeBase, targets.HostCap, warn) {
			out = append(out, targets.Target{Addr: a, Origin: e.Prefix.String()})
		}
	}

	if len(domains) == 0 {
		return out, nil
	}
	resolvers := opt.Resolvers
	if !opt.ResolversSet {
		var err error
		resolvers, _, err = askResolvers(p, "Domains detected: DNS resolver IP(s), comma separated, "+
			"or blank for the system resolver: ")
		if err != nil {
			return nil, err
		}
	}
	wantA, wantAAAA := opt.WantA, opt.WantAAAA
	if !opt.RecordsSet {
		var err error
		wantA, wantAAAA, err = askRecords(p)
		if err != nil {
			return nil, err
		}
	}
	for _, d := range domains {
		ts := lookup(d, resolvers, wantA, wantAAAA)
		if len(ts) == 0 {
			p.Notify(fmt.Sprintf("! No records resolved for %s.", d))
		}
		out = append(out, ts...)
	}
	return out, nil
}

// askIncludeBase asks whether an unrefined subnet expansion should keep
// its network+broadcast addresses (IPv4) or subnet-router anycast address
// (IPv6). "always" is remembered on the session. Refined expansions never
// ask: offsets the user listed literally are always honoured.
func askIncludeBase(e targets.Entry, p Prompter, sess *Session) (bool, error) {
	if sess.IncludeBaseAlways {
		return true, nil
	}
	base := e.Prefix.Masked().Addr()
	var q string
	if base.Is4() {
		b := base.As4()
		hostBits := 32 - e.Prefix.Bits()
		var last uint32 = 0xffffffff
		if hostBits < 32 {
			last = uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
			last |= (uint32(1) << uint(hostBits)) - 1
		}
		bcast := netip.AddrFrom4([4]byte{byte(last >> 24), byte(last >> 16), byte(last >> 8), byte(last)})
		q = fmt.Sprintf("Include network+broadcast (%s and %s) of %s? (y = this subnet, a = always this session, Enter/n = no): ",
			base, bcast, e.Prefix)
	} else {
		q = fmt.Sprintf("Include the subnet-router anycast address %s of %s? (y = this subnet, a = always this session, Enter/n = no): ",
			base, e.Prefix)
	}
	for {
		ans, err := p.Prompt(q)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(ans)) {
		case "y", "yes":
			return true, nil
		case "a", "always":
			sess.IncludeBaseAlways = true
			return true, nil
		case "", "n", "no":
			return false, nil
		default:
			p.Notify("! Answer y (this subnet), a (always this session), or Enter/n (no).")
		}
	}
}

// addCapped adds ts to the monitor unless the new unique hosts would push
// the session past targets.HostCap, in which case nothing is added.
// It returns the added addresses and, when capped, an explanation instead.
func addCapped(m *monitor.Monitor, ts []targets.Target) (added []netip.Addr, cappedMsg string) {
	existing := map[netip.Addr]bool{}
	for _, t := range m.Targets() {
		existing[t.Addr] = true
	}
	fresh := 0
	for _, t := range targets.Dedupe(ts) {
		if !existing[t.Addr] {
			fresh++
		}
	}
	if len(existing)+fresh > targets.HostCap {
		return nil, fmt.Sprintf("Adding %d new host(s) would exceed the %d-host limit (%d currently monitored); nothing added.",
			fresh, targets.HostCap, len(existing))
	}
	return m.Add(ts), ""
}

// ChangeConfirm asks for and applies a new state-change confirmation
// threshold (consecutive opposing probes before a flip counts).
func ChangeConfirm(m *monitor.Monitor, p Prompter) string {
	for {
		raw, err := p.Prompt(fmt.Sprintf(
			"Confirm a state change after how many consecutive probes? (current %d, 1-10, 1 = instant): ", m.Confirm()))
		if err != nil {
			return "Confirm change cancelled."
		}
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n < 1 || n > 10 {
			p.Notify("! Enter a number from 1 to 10.")
			continue
		}
		applied := m.SetConfirm(n)
		return fmt.Sprintf("State changes now need %d consecutive probe(s); in-progress counters were reset.", applied)
	}
}

// FormatReport renders the plain-text delta report: a header (generation
// time, probing parameters, current counts) then every retained delta
// event, oldest first.
func FormatReport(m *monitor.Monitor, now time.Time) string {
	events, dropped, _ := m.Events()
	snap := m.Snapshot()
	up, down, pending, flapping := 0, 0, 0, 0
	for _, s := range snap {
		switch s.State {
		case monitor.Up:
			up++
		case monitor.Down:
			down++
		default:
			pending++
		}
		if s.Flap != monitor.FlapNone {
			flapping++
		}
	}
	var b strings.Builder
	b.WriteString("mincmon delta report\n")
	fmt.Fprintf(&b, "generated: %s\n", now.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "probe: %s   interval %s   timeout %s   confirm %d\n",
		m.ProberName(), m.Interval, m.Timeout, m.Confirm())
	fmt.Fprintf(&b, "hosts: %d total   %d up   %d down   %d pending   %d flapping\n",
		len(snap), up, down, pending, flapping)
	fmt.Fprintf(&b, "delta events: %d", len(events))
	if dropped > 0 {
		fmt.Fprintf(&b, " (%d earlier event(s) dropped, log keeps last %d)", dropped, monitor.EventCap)
	}
	b.WriteString("\n\n")
	if len(events) == 0 {
		b.WriteString("(no state changes since monitoring started)\n")
	}
	// Events() is newest-first; the report reads oldest-first.
	for i := len(events) - 1; i >= 0; i-- {
		b.WriteString(events[i].Line())
		b.WriteByte('\n')
	}
	return b.String()
}

// SaveReport asks for a filename and writes the delta report as plain
// text ('S' in the TUI; 's' still saves .ml.txt monitor lists).
func SaveReport(m *monitor.Monitor, p Prompter) string {
	name, err := p.Prompt("Enter report filename (extension '.txt' auto-appended if missing): ")
	name = strings.TrimSpace(name)
	if err != nil || name == "" {
		return "Report save cancelled."
	}
	path := name
	if filepath.Ext(path) == "" {
		path += ".txt"
	}
	if _, err := os.Stat(path); err == nil {
		ans, err := p.Prompt(fmt.Sprintf("%s exists. Overwrite? (y/N): ", path))
		if err != nil || !strings.EqualFold(strings.TrimSpace(ans), "y") {
			return "Report save cancelled."
		}
	}
	events, _, _ := m.Events()
	if err := os.WriteFile(path, []byte(FormatReport(m, time.Now())), 0o644); err != nil {
		return fmt.Sprintf("Report save failed: %v", err)
	}
	return fmt.Sprintf("Saved %d delta event(s) to %s", len(events), path)
}

// ParseRecords maps "A", "AAAA", "both"/blank, or a list like "A, AAAA" to
// record types, in any case.
func ParseRecords(s string) (wantA, wantAAAA bool, err error) {
	words := strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(words) == 0 {
		return true, true, nil
	}
	for _, w := range words {
		switch w {
		case "A":
			wantA = true
		case "AAAA":
			wantAAAA = true
		case "BOTH":
			wantA, wantAAAA = true, true
		default:
			return false, false, fmt.Errorf("invalid record types %q: want A, AAAA or both", s)
		}
	}
	return wantA, wantAAAA, nil
}

// askRecords asks which record types to resolve. A typo falls back to both,
// with a note, so it never blocks the user or resolves nothing.
func askRecords(p Prompter) (wantA, wantAAAA bool, err error) {
	raw, err := p.Prompt("Resolve A records, AAAA records, or leave blank for both: ")
	if err != nil {
		return false, false, err
	}
	wantA, wantAAAA, err = ParseRecords(raw)
	if err != nil {
		p.Notify("! " + err.Error() + "; resolving both.")
		return true, true, nil
	}
	return wantA, wantAAAA, nil
}

// ParseResolvers parses a comma-separated list of DNS server IPs. "system"
// on its own means the system resolver and returns an empty list. Anything
// else invalid is an error, never a silent fallback: using another server
// than the one asked for gives wrong answers on split-horizon DNS and can
// leak internal names.
func ParseResolvers(raw string) ([]netip.Addr, error) {
	if strings.EqualFold(strings.TrimSpace(raw), "system") {
		return nil, nil
	}
	var out []netip.Addr
	for _, r := range strings.Split(raw, ",") {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		a, err := netip.ParseAddr(r)
		if err != nil {
			ap, perr := netip.ParseAddrPort(r)
			if perr != nil {
				return nil, fmt.Errorf("invalid resolver %q: want an IP address, or \"system\" on its own", r)
			}
			if ap.Port() != 53 {
				return nil, fmt.Errorf("resolver %q: custom DNS ports are not supported, only 53", r)
			}
			a = ap.Addr()
		}
		out = append(out, a.WithZone(""))
	}
	if len(out) == 0 {
		return nil, errors.New("no resolver IP given")
	}
	return out, nil
}

// askResolvers asks for DNS servers until the answer is blank, "system" or a
// valid list. blank reports an empty answer, whose meaning is the caller's;
// an empty list otherwise means the system resolver.
func askResolvers(p Prompter, question string) (resolvers []netip.Addr, blank bool, err error) {
	for {
		raw, err := p.Prompt(question)
		if err != nil {
			return nil, false, err
		}
		if strings.TrimSpace(raw) == "" {
			return nil, true, nil
		}
		resolvers, err := ParseResolvers(raw)
		if err != nil {
			p.Notify("! " + err.Error())
			continue
		}
		return resolvers, false, nil
	}
}

// Add asks for targets and starts monitoring them.
func Add(m *monitor.Monitor, p Prompter, opt DNSOptions, sess *Session) string {
	raw, err := p.Prompt("Add IP(s)/range(s)/domain(s) (comma separated): ")
	if err != nil || strings.TrimSpace(raw) == "" {
		return "Add cancelled."
	}
	entries := targets.ParseEntries(raw)
	if len(entries) == 0 {
		return "No valid entries."
	}
	ts, err := ResolveEntries(entries, p, opt, sess)
	if err != nil {
		return "Add cancelled."
	}
	added, capped := addCapped(m, targets.Dedupe(ts))
	if capped != "" {
		return capped
	}
	if len(added) == 0 {
		if len(ts) == 0 {
			return "Nothing matched (refinement was empty or out of range)."
		}
		return "Nothing new added."
	}
	return fmt.Sprintf("Added %d host(s).", len(added))
}

// Remove asks which hosts to drop. Blank input removes selected (if valid).
func Remove(m *monitor.Monitor, p Prompter, selected netip.Addr) string {
	q := "Remove IP(s)/range(s)/domain(s) (comma separated): "
	if selected.IsValid() {
		q = fmt.Sprintf("Remove IP(s)/range(s)/domain(s) (comma separated; blank = %s): ", selected)
	}
	raw, err := p.Prompt(q)
	if err != nil {
		return "Remove cancelled."
	}
	if strings.TrimSpace(raw) == "" {
		if !selected.IsValid() {
			return "Remove cancelled."
		}
		return RemoveHost(m, selected)
	}
	return RemoveMatching(m, raw)
}

// RemoveHost removes exactly addr, zone included: the host under the cursor.
func RemoveHost(m *monitor.Monitor, addr netip.Addr) string {
	t, _ := m.Target(addr)
	if len(m.Remove([]netip.Addr{addr})) == 0 {
		return fmt.Sprintf("Host %s is no longer monitored.", addr)
	}
	if len(t.Labels) > 0 {
		return fmt.Sprintf("Removed %s (%s).", addr, t.Labels)
	}
	return fmt.Sprintf("Removed %s.", addr)
}

// normAddr unmaps 4-in-6 and drops the zone, for matching hosts against
// input that names no zone.
func normAddr(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

// sameHost reports whether typed names the monitored address a. A zone in
// typed must match, so fe80::1%eth0 is not fe80::1%eth1; without one, the
// address matches in every zone.
func sameHost(typed, a netip.Addr) bool {
	if typed.Zone() != "" {
		return typed == a
	}
	return normAddr(typed) == normAddr(a)
}

// RemoveMatching removes hosts inside any listed network, or labelled with
// any listed domain.
func RemoveMatching(m *monitor.Monitor, raw string) string {
	var drop []netip.Addr
	current := m.Targets()
	for _, e := range targets.ParseEntries(raw) {
		for _, t := range current {
			switch {
			case e.Kind == targets.Domain:
				if t.Labels.Has(e.Name) {
					drop = append(drop, t.Addr)
				}
			case e.Single:
				if sameHost(e.Addr, t.Addr) {
					drop = append(drop, t.Addr)
				}
			case e.Range:
				if a := normAddr(t.Addr); a.Compare(e.RangeStart) >= 0 && a.Compare(e.RangeEnd) <= 0 {
					drop = append(drop, t.Addr)
				}
			case e.Prefix.Contains(normAddr(t.Addr)):
				drop = append(drop, t.Addr)
			}
		}
	}
	removed := m.Remove(drop)
	if len(removed) == 0 {
		return "Nothing matched."
	}
	return fmt.Sprintf("Removed %d host(s).", len(removed))
}

// Save asks for a filename and writes the monitor list.
func Save(m *monitor.Monitor, p Prompter) string {
	name, err := p.Prompt(fmt.Sprintf("Enter filename (extension '%s' auto-appended if missing): ", store.Ext))
	name = strings.TrimSpace(name)
	if err != nil || name == "" {
		return "Save cancelled."
	}
	path := name
	if !strings.HasSuffix(name, store.Ext) {
		path = name + store.Ext
	}
	if _, err := os.Stat(path); err == nil {
		ans, err := p.Prompt(fmt.Sprintf("%s exists. Overwrite? (y/N): ", path))
		if err != nil || !strings.EqualFold(strings.TrimSpace(ans), "y") {
			return "Save cancelled."
		}
	}
	n, err := store.Save(path, m.Targets())
	if err != nil {
		return fmt.Sprintf("Save failed: %v", err)
	}
	return fmt.Sprintf("Saved %d host(s) to %s", n, path)
}

// PromptLoad picks a .ml.txt file (numbered list, name, or path) and loads it.
func PromptLoad(p Prompter) ([]targets.Target, string) {
	files := store.List()
	byNum := map[string]string{}
	var b strings.Builder
	if len(files) > 0 {
		b.WriteString("Available monitor lists:\n")
		for i, f := range files {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, f)
			byNum[strconv.Itoa(i+1)] = f
		}
	} else {
		fmt.Fprintf(&b, "(No %s files in current directory.)\n", store.Ext)
	}
	b.WriteString("Select a number, or enter a file name/path: ")
	sel, err := p.Prompt(b.String())
	sel = strings.TrimSpace(sel)
	if err != nil || sel == "" {
		return nil, "Load cancelled."
	}
	path := sel
	// A literal file takes precedence over a number, so files named
	// "1" or "123.ml.txt" still load. Only fall back to the numbered
	// list when no such file exists.
	if _, statErr := os.Stat(sel); statErr != nil {
		if f, ok := byNum[sel]; ok {
			path = f
		} else if n, convErr := strconv.Atoi(sel); convErr == nil && n >= 1 && n <= len(files) {
			path = files[n-1]
		}
	}
	if fi, err := os.Stat(path); err != nil || fi.IsDir() {
		return nil, fmt.Sprintf("File not found: %s", path)
	}
	items, skipped, err := store.LoadWithStats(path)
	if err != nil {
		return nil, fmt.Sprintf("Load failed: %v", err)
	}
	msg := fmt.Sprintf("Loaded %d host(s) from %s", len(items), filepath.Base(path))
	if skipped > 0 {
		msg += fmt.Sprintf(" (%d bad row(s) skipped)", skipped)
	}
	if len(items) == 0 {
		if skipped == 0 {
			msg = fmt.Sprintf("No hosts in %s", filepath.Base(path))
		}
		return nil, msg
	}
	return targets.Dedupe(items), msg
}

// Load asks for a monitor list and adds its hosts.
func Load(m *monitor.Monitor, p Prompter) string {
	items, msg := PromptLoad(p)
	if len(items) == 0 {
		return msg
	}
	added, capped := addCapped(m, targets.Dedupe(items))
	if capped != "" {
		return capped
	}
	if len(added) == 0 {
		return fmt.Sprintf("%s (0 new - already monitored).", msg)
	}
	return fmt.Sprintf("%s (%d new).", msg, len(added))
}

// Reresolve re-resolves selected domain labels currently monitored and
// adds any new addresses (existing hosts keep their state and history).
// The user picks which domains (blank = all) and the resolver: blank uses
// each domain's original resolver (recorded provenance), "system" forces
// the system resolver, or an explicit IP list overrides for this run.
func Reresolve(m *monitor.Monitor, p Prompter, opt DNSOptions) string {
	// name -> every resolver that produced it (the zero address = system).
	provenance := map[string]map[netip.Addr]bool{}
	for _, t := range m.Targets() {
		for _, l := range t.Labels {
			if provenance[l.Name] == nil {
				provenance[l.Name] = map[netip.Addr]bool{}
			}
			provenance[l.Name][l.Resolver] = true
		}
	}
	if len(provenance) == 0 {
		return "No domain-labelled hosts to re-resolve."
	}

	// Which domains?
	names := make([]string, 0, len(provenance))
	for l := range provenance {
		names = append(names, l)
	}
	sort.Strings(names)
	selected := names
	if !opt.ResolversSet { // domain picker only makes sense interactively
		raw, err := p.Prompt(fmt.Sprintf(
			"Re-resolve which domain(s)? (comma separated; blank = all %d): ", len(names)))
		if err != nil {
			return "Re-resolve cancelled."
		}
		if raw = strings.TrimSpace(raw); raw != "" {
			selected = nil
			for _, s := range strings.Split(raw, ",") {
				s = strings.TrimSpace(s)
				match := ""
				for _, n := range names {
					if strings.EqualFold(n, s) {
						match = n
						break
					}
				}
				if match == "" {
					p.Notify(fmt.Sprintf("! %q is not a monitored domain label; skipped.", s))
					continue
				}
				selected = append(selected, match)
			}
			if len(selected) == 0 {
				return "No monitored domains matched."
			}
		}
	}

	// Which resolver?
	var override []netip.Addr
	useOverride := false
	switch {
	case opt.ResolversSet:
		override, useOverride = opt.Resolvers, true
	default:
		rs, blank, err := askResolvers(p, "Resolver: blank = each domain's original, \"system\", or IP(s) comma separated: ")
		if err != nil {
			return "Re-resolve cancelled."
		}
		override, useOverride = rs, !blank // blank: per-domain provenance
	}

	wantA, wantAAAA := opt.WantA, opt.WantAAAA
	if !opt.RecordsSet {
		var err error
		wantA, wantAAAA, err = askRecords(p)
		if err != nil {
			return "Re-resolve cancelled."
		}
	}

	var ts []targets.Target
	changed := 0
	for _, d := range selected {
		resolvers := override
		if !useOverride {
			// Query every resolver that ever produced this label, so
			// DNS changes from any of them are seen.
			set := provenance[d]
			resolvers = make([]netip.Addr, 0, len(set))
			for r := range set {
				resolvers = append(resolvers, r)
			}
			sort.Slice(resolvers, func(i, j int) bool { return resolvers[i].Less(resolvers[j]) })
		}
		found := lookup(d, resolvers, wantA, wantAAAA)
		if len(found) == 0 {
			p.Notify(fmt.Sprintf("! No records resolved for %s.", d))
			continue
		}
		changed++
		ts = append(ts, found...)
	}
	added, capped := addCapped(m, targets.Dedupe(ts))
	if capped != "" {
		return capped
	}
	return fmt.Sprintf("Re-resolved %d/%d domain(s), %d new host(s).",
		changed, len(selected), len(added))
}

// Seams for tests.
var (
	domainLookup = resolve.DomainDetailed
	ptrLookup    = resolve.PTR
)

// lookup resolves domain to targets labelled with it and with the resolver
// that returned each address.
func lookup(domain string, resolvers []netip.Addr, wantA, wantAAAA bool) []targets.Target {
	var ts []targets.Target
	for _, r := range domainLookup(domain, resolvers, wantA, wantAAAA) {
		ts = append(ts, targets.Target{Addr: r.Addr, Labels: targets.Labels{{Name: domain, Resolver: r.Resolver}}})
	}
	return ts
}

// ResolvePTR looks up reverse DNS (PTR) hostnames for selected and labels it
// with them. If the host already has different names, the user is asked to
// confirm replacing them.
func ResolvePTR(m *monitor.Monitor, p Prompter, opt DNSOptions, selected netip.Addr) string {
	if !selected.IsValid() {
		return "No host selected."
	}
	if _, ok := m.Target(selected); !ok {
		return fmt.Sprintf("Host %s is no longer monitored.", selected)
	}

	resolvers := opt.Resolvers
	if !opt.ResolversSet {
		var err error
		resolvers, _, err = askResolvers(p, fmt.Sprintf(
			"PTR lookup for %s — DNS resolver IP(s), comma separated, or blank for system: ", selected))
		if err != nil {
			return "PTR lookup cancelled."
		}
	}

	names := ptrLookup(selected, resolvers)
	if len(names) == 0 {
		return fmt.Sprintf("No PTR record found for %s.", selected)
	}
	var found targets.Labels
	for _, n := range names {
		found = found.Merge(targets.Labels{{Name: n.Name, Resolver: n.Resolver}})
	}

	cur, ok := m.Target(selected)
	if !ok {
		return fmt.Sprintf("Host %s is no longer monitored.", selected)
	}
	if len(cur.Labels) == 0 {
		if !m.SetLabels(selected, found) {
			return fmt.Sprintf("Host %s is no longer monitored.", selected)
		}
		return fmt.Sprintf("Set hostname for %s to %s", selected, found)
	}
	if len(cur.Labels) == len(found) && len(cur.Labels.Merge(found)) == len(found) {
		return fmt.Sprintf("Hostname for %s is already %s.", selected, cur.Labels)
	}
	ans, err := p.Prompt(fmt.Sprintf("%s currently has hostname %q; replace with %q? (y/N): ",
		selected, cur.Labels.String(), found.String()))
	if err != nil {
		return fmt.Sprintf("Hostname for %s left unchanged (%s).", selected, cur.Labels)
	}
	switch strings.ToLower(strings.TrimSpace(ans)) {
	case "y", "yes":
		if !m.SetLabels(selected, found) {
			return fmt.Sprintf("Host %s is no longer monitored.", selected)
		}
		return fmt.Sprintf("Updated hostname for %s: %s -> %s", selected, cur.Labels, found)
	default:
		return fmt.Sprintf("Hostname for %s left unchanged (%s).", selected, cur.Labels)
	}
}
