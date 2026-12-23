// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

package targets

import (
	"net/netip"
	"testing"
)

func TestLabels(t *testing.T) {
	system, r1 := netip.Addr{}, netip.MustParseAddr("10.0.0.53")
	ls := ParseLabels(" a.com,b.com, ,A.com. ", system)
	if ls.String() != "a.com, b.com" {
		t.Errorf("ParseLabels = %q", ls)
	}
	if !ls.Has("B.COM") || !ls.Has("a.com.") || ls.Has("com") || Labels(nil).Has("a.com") {
		t.Errorf("Has is wrong for %q", ls)
	}

	// Names already present keep their resolver; new ones bring their own.
	got := ls.Merge(Labels{{"b.com", r1}, {"c.corp", r1}}).Merge(Labels{{"d.com", system}})
	if got.String() != "a.com, b.com, c.corp, d.com" || got[1].Resolver != system || got[2].Resolver != r1 {
		t.Errorf("Merge = %+v", got)
	}
	groups := got.ByResolver()
	if len(groups) != 2 || groups[0].String() != "a.com, b.com, d.com" || groups[1].String() != "c.corp" {
		t.Errorf("ByResolver = %v", groups)
	}

	// Merging must not write into a list that is shared.
	base := make(Labels, 1, 4)
	base[0] = Label{Name: "x"}
	one, two := base.Merge(Labels{{Name: "one"}}), base.Merge(Labels{{Name: "two"}})
	if one.String() != "x, one" || two.String() != "x, two" || len(base) != 1 {
		t.Errorf("Merge shares memory: %q, %q", one, two)
	}
}
