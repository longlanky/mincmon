// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

package targets

import (
	"net/netip"
	"strings"
)

// Label is one name of a host and the DNS server that produced it.
type Label struct {
	Name     string
	Resolver netip.Addr // zero = system resolver
}

// Labels are the names of one host in the order they were added, each once.
// They are immutable: Merge returns a new list, so a host's labels can be
// shared between goroutines.
type Labels []Label

// ParseLabels splits comma-separated names that came from one resolver.
func ParseLabels(names string, resolver netip.Addr) Labels {
	var ls Labels
	for _, n := range strings.Split(names, ",") {
		if n = strings.TrimSpace(n); n != "" {
			ls = ls.Merge(Labels{{Name: n, Resolver: resolver}})
		}
	}
	return ls
}

// String joins the names as "a.com, b.com".
func (ls Labels) String() string {
	if len(ls) == 1 {
		return ls[0].Name
	}
	names := make([]string, len(ls))
	for i, l := range ls {
		names[i] = l.Name
	}
	return strings.Join(names, ", ")
}

// Has reports whether name is one of the labels. Like DNS, it ignores case
// and a trailing dot.
func (ls Labels) Has(name string) bool {
	fold := func(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), ".") }
	for _, l := range ls {
		if strings.EqualFold(fold(l.Name), fold(name)) {
			return true
		}
	}
	return false
}

// Merge returns ls followed by the names in add that it lacks. A name keeps
// the resolver it was first seen with.
func (ls Labels) Merge(add Labels) Labels {
	out := ls[:len(ls):len(ls)] // full: append copies
	for _, l := range add {
		if !out.Has(l.Name) {
			out = append(out, l)
		}
	}
	return out
}

// ByResolver groups the labels by resolver, in order of first appearance.
func (ls Labels) ByResolver() []Labels {
	var groups []Labels
	at := map[netip.Addr]int{}
	for _, l := range ls {
		i, ok := at[l.Resolver]
		if !ok {
			i = len(groups)
			at[l.Resolver] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], l)
	}
	return groups
}
