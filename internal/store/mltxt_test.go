// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"mincmon/internal/targets"
)

func TestRoundTrip(t *testing.T) {
	in := "10.0.0.1,a.com\n\n  2001:db8::1 , a.com, b.com \nnot-an-ip,x.com\n10.0.0.2,\n" +
		"10.0.0.3,corp.example.com,10.0.0.53\n" +
		"10.0.0.4,a.com, b.com,10.0.0.53\n" // resolver after merged labels
	dir := t.TempDir()
	src := filepath.Join(dir, "in"+Ext)
	if err := os.WriteFile(src, []byte(in), 0o644); err != nil {
		t.Fatal(err)
	}
	items, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 5 ||
		items[1].Labels.String() != "a.com, b.com" || len(items[2].Labels) != 0 ||
		items[3].Labels.String() != "corp.example.com" || items[4].Labels.String() != "a.com, b.com" {
		t.Fatalf("Load = %+v", items)
	}
	res := netip.MustParseAddr("10.0.0.53")
	if items[3].Labels[0].Resolver != res || items[4].Labels[0].Resolver != res || items[4].Labels[1].Resolver != res {
		t.Fatalf("resolver provenance = %+v / %+v", items[3], items[4])
	}
	if items[0].Labels[0].Resolver.IsValid() || items[1].Labels[1].Resolver.IsValid() {
		t.Fatalf("system-resolved rows must keep zero resolver: %+v %+v", items[0], items[1])
	}
	dst := filepath.Join(dir, "out"+Ext)
	if _, err := Save(dst, items); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	want := "10.0.0.1,a.com\n2001:db8::1,a.com, b.com\n10.0.0.2,\n" +
		"10.0.0.3,corp.example.com,10.0.0.53\n10.0.0.4,a.com, b.com,10.0.0.53\n"
	if string(got) != want {
		t.Errorf("Save wrote %q, want %q", got, want)
	}
}

// The real saved list in the repo root must load and save back unchanged.
func TestInfraList(t *testing.T) {
	path := filepath.Join("..", "..", "infra.ml.txt")
	orig, err := os.ReadFile(path)
	if err != nil {
		t.Skip("infra.ml.txt not present")
	}
	items, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "x"+Ext)
	if _, err := Save(dst, items); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != string(orig) {
		t.Errorf("round trip of infra.ml.txt changed contents:\n%s\n---\n%s", orig, got)
	}
}

func TestSaveOverExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x"+Ext)
	old := "# office\n10.0.0.1,a.com\n# printers\n10.0.0.2,\n10.0.0.3,\n# end\n"
	save := func(want string, addrs ...string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		var items []targets.Target
		for _, a := range addrs {
			items = append(items, targets.Target{Addr: netip.MustParseAddr(a)})
		}
		if _, err := Save(path, items); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("saving %v wrote %q, want %q", addrs, got, want)
		}
	}
	save("# office\n10.0.0.1,\n# printers\n10.0.0.2,\n10.0.0.3,\n# end\n", "10.0.0.1", "10.0.0.2", "10.0.0.3")
	// Comments of removed hosts move to the next one still listed.
	save("# office\n# printers\n10.0.0.3,\n10.0.0.9,\n# end\n", "10.0.0.3", "10.0.0.9")
	// An unrelated list replaces the file completely.
	save("192.0.2.1,\n", "192.0.2.1")

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("mode after save = %v, %v, want 0600", fi.Mode().Perm(), err)
		}
	}
}

// Names of one host that came from different resolvers get a row each, and
// load back as one host.
func TestSeveralResolvers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x"+Ext)
	r1, r2 := netip.MustParseAddr("10.0.0.53"), netip.MustParseAddr("10.0.1.53")
	labels := targets.Labels{{Name: "a.com"}, {Name: "b.corp", Resolver: r1}, {Name: "c.com"}, {Name: "d.corp", Resolver: r2}}
	items := []targets.Target{{Addr: netip.MustParseAddr("10.0.0.1"), Labels: labels}, {Addr: netip.MustParseAddr("10.0.0.2")}}
	n, err := Save(path, items)
	if err != nil || n != 2 {
		t.Fatalf("Save = %d, %v, want 2 hosts", n, err)
	}
	want := "10.0.0.1,a.com, c.com\n10.0.0.1,b.corp,10.0.0.53\n10.0.0.1,d.corp,10.0.1.53\n10.0.0.2,\n"
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Fatalf("Save wrote %q, want %q", got, want)
	}
	back, err := Load(path)
	if err != nil || len(back) != 2 || len(back[0].Labels) != 4 {
		t.Fatalf("Load = %+v, %v", back, err)
	}
	for _, l := range back[0].Labels {
		if !targets.Labels(labels).Has(l.Name) {
			t.Errorf("unexpected label %+v", l)
		}
		for _, w := range labels {
			if w.Name == l.Name && w.Resolver != l.Resolver {
				t.Errorf("%s came back with resolver %v, want %v", l.Name, l.Resolver, w.Resolver)
			}
		}
	}
	if _, err := Save(path, back); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Errorf("second save wrote %q, want %q", got, want)
	}
}
