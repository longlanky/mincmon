// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"context"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"mincmon/internal/app"
	"mincmon/internal/monitor"
	"mincmon/internal/probe"
	"mincmon/internal/targets"
)

type fake struct{}

func (fake) Probe(context.Context, netip.Addr, time.Duration) (time.Duration, error) {
	return time.Millisecond, nil
}
func (fake) Name() string { return "fake" }
func (fake) Close() error { return nil }

func status(addr, origin string, st monitor.State) monitor.Status {
	return monitor.Status{Addr: netip.MustParseAddr(addr), Origin: origin, State: st}
}

func TestBuildDeltas(t *testing.T) {
	m := Model{expanded: map[string]bool{"10.0.0.0/24": true}}
	m.all = []monitor.Status{
		status("10.0.0.2", "10.0.0.0/24", monitor.Down),
		status("10.0.0.1", "10.0.0.0/24", monitor.Up),
		status("192.0.2.1", "", monitor.Up),
	}
	m.events = []monitor.Event{{Seq: 1, Addr: netip.MustParseAddr("10.0.0.2"),
		Kind: monitor.EventChange, From: monitor.Up, To: monitor.Down, Time: time.Now()}}
	m.buildDeltas()
	// Event, cluster header, expanded hosts sorted by IP, flat host.
	if len(m.drows) != 5 {
		t.Fatalf("drows = %+v", m.drows)
	}
	if m.drows[0].kind != rowEvent || m.drows[1].kind != rowCluster ||
		m.drows[2].status.Addr.String() != "10.0.0.1" || m.drows[3].status.Addr.String() != "10.0.0.2" ||
		m.drows[4].kind != rowFlat {
		t.Fatalf("drows order = %+v", m.drows)
	}
	if c := m.drows[1]; c.up != 1 || c.down != 1 || c.pend != 0 {
		t.Fatalf("cluster counts = %+v", c)
	}
	// Cursor on the event selects its host for delete/detail.
	m.view = viewDeltas
	m.cursor = 0
	m.clamp()
	if m.selAddr.String() != "10.0.0.2" {
		t.Fatalf("event selAddr = %v", m.selAddr)
	}
	// Cursor on the cluster header selects nothing.
	m.cursor = 1
	m.clamp()
	if m.selAddr.IsValid() {
		t.Fatalf("cluster selAddr = %v", m.selAddr)
	}
}

func TestEnterDeltaAndTabCycle(t *testing.T) {
	mon := monitor.New(fake{}, time.Hour, time.Second)
	defer mon.Stop()
	addr := netip.MustParseAddr("10.0.0.1")
	mon.Add([]targets.Target{{Addr: addr}})
	m := Model{mon: mon, expanded: map[string]bool{}, width: 100, height: 30,
		view: viewDeltas, drows: []deltaRow{{kind: rowEvent, ev: monitor.Event{Addr: addr}}}}
	m.enterDelta()
	if m.view != viewAll || m.selAddr != addr || len(m.rows) != 1 {
		t.Fatalf("enter jump: view=%v sel=%v rows=%v", m.view, m.selAddr, m.rows)
	}
	// Default view is All; Tab cycles all -> up -> down -> deltas -> all.
	var def Model
	if def.view != viewAll {
		t.Fatalf("default view = %v, want viewAll", def.view)
	}
	wantCycle := []viewMode{viewUp, viewDown, viewDeltas, viewAll}
	var cur tea.Model = m
	for _, want := range wantCycle {
		cur, _ = cur.(Model).updateNormal(tea.KeyMsg{Type: tea.KeyTab})
		if got := cur.(Model).view; got != want {
			t.Fatalf("tab view = %v, want %v", got, want)
		}
	}
	// Shift+Tab from All wraps back to Deltas.
	cur, _ = cur.(Model).updateNormal(tea.KeyMsg{Type: tea.KeyShiftTab})
	if got := cur.(Model).view; got != viewDeltas {
		t.Fatalf("shift+tab view = %v, want viewDeltas", got)
	}
}

func TestPTRKey(t *testing.T) {
	mon := monitor.New(fake{}, time.Hour, time.Second)
	defer mon.Stop()

	// No selected host -> immediate message without starting busy flow.
	empty := Model{mon: mon, expanded: map[string]bool{}, width: 100, height: 30}
	out, cmd := empty.updateNormal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	got := out.(Model)
	if got.busy || cmd != nil || got.message != "No host selected." {
		t.Fatalf("empty ptr key: busy=%v cmd=%v msg=%q", got.busy, cmd, got.message)
	}

	// Selected host -> starts busy flow.
	addr := netip.MustParseAddr("10.0.0.1")
	mon.Add([]targets.Target{{Addr: addr}})
	m := Model{mon: mon, prompter: &prompter{}, expanded: map[string]bool{}, width: 100, height: 30}
	m.refresh()
	out, cmd = m.updateNormal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	got = out.(Model)
	if !got.busy || cmd == nil {
		t.Fatalf("selected ptr key: busy=%v cmd=%v", got.busy, cmd)
	}
}

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func press(m Model, msgs ...tea.Msg) Model {
	var x tea.Model = m
	for _, msg := range msgs {
		x, _ = x.Update(msg)
	}
	return x.(Model)
}

func newModel(t *testing.T, p probe.Prober, interval time.Duration, addrs ...string) Model {
	mon := monitor.New(p, interval, time.Second)
	mon.SetConfirm(1)
	t.Cleanup(mon.Stop)
	var ts []targets.Target
	for _, a := range addrs {
		ts = append(ts, targets.Target{Addr: netip.MustParseAddr(a)})
	}
	mon.Add(ts)
	return Model{mon: mon, prompter: &prompter{send: func(tea.Msg) {}}, expanded: map[string]bool{},
		input: textinput.New(), filterInput: textinput.New(), width: 100, height: 24}
}

// failing answers until fail is set, then 10.0.0.1 times out.
type failing struct {
	fake
	fail atomic.Bool
}

func (f *failing) Probe(_ context.Context, a netip.Addr, _ time.Duration) (time.Duration, error) {
	if f.fail.Load() && a.As4()[3] == 1 {
		return 0, probe.ErrTimeout
	}
	return time.Millisecond, nil
}

// waitUp ticks the model until exactly up hosts are up.
func waitUp(t *testing.T, m Model, up int) Model {
	t.Helper()
	for range 200 {
		n := 0
		for _, s := range m.mon.Snapshot() {
			if s.State == monitor.Up {
				n++
			}
		}
		if n == up {
			return press(m, tickMsg(time.Now()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never reached %d hosts up", up)
	return m
}

// A host that leaves the view must not hand its selection, and so the next
// delete, to the row that takes its place.
func TestSelectionNotInherited(t *testing.T) {
	f := &failing{}
	m := newModel(t, f, 10*time.Millisecond, "10.0.0.1", "10.0.0.2", "10.0.0.3")
	m.view = viewUp
	m = waitUp(t, m, 3)
	if m.selAddr.String() != "10.0.0.1" {
		t.Fatalf("initial selection %v", m.selAddr)
	}
	f.fail.Store(true)
	m = waitUp(t, m, 2)
	m = press(m, runes("d"))
	if m.mon.Count() != 3 || m.message != "No host selected." {
		t.Fatalf("d after the host left the view: %d hosts, message %q", m.mon.Count(), m.message)
	}
	if v := ansi.Strip(m.View()); strings.Contains(v, "▶") || !strings.Contains(v, "nothing selected") {
		t.Errorf("view still shows a selection:\n%s", v)
	}
	// Down selects the row now at the cursor; d deletes it and moves on.
	m = press(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.selAddr.String() != "10.0.0.2" {
		t.Fatalf("after down: %v", m.selAddr)
	}
	m = press(m, runes("d"))
	if _, ok := m.mon.Target(netip.MustParseAddr("10.0.0.2")); ok || m.mon.Count() != 2 || m.selAddr.String() != "10.0.0.3" {
		t.Errorf("after d: %d hosts, selected %v", m.mon.Count(), m.selAddr)
	}
}

func TestDeltasSelection(t *testing.T) {
	ev := func(seq uint64, addr string) monitor.Event {
		return monitor.Event{Seq: seq, Addr: netip.MustParseAddr(addr), From: monitor.Up, To: monitor.Down}
	}
	arrive := func(m *Model, e monitor.Event) {
		m.events = append([]monitor.Event{e}, m.events...)
		m.buildDeltas()
		m.track()
	}
	m := Model{view: viewDeltas, width: 100, height: 24,
		events: []monitor.Event{ev(2, "10.0.0.2"), ev(1, "10.0.0.1")}}
	m.buildDeltas()
	m.track()
	m.move(1)
	arrive(&m, ev(3, "10.0.0.3"))
	if m.selAddr.String() != "10.0.0.1" || m.cursor != 2 {
		t.Errorf("selection did not follow its event: %v at %d", m.selAddr, m.cursor)
	}
	// On the top line the feed stays live and the selection is dropped.
	m.move(-2)
	if m.selAddr.String() != "10.0.0.3" {
		t.Fatalf("top line selects %v", m.selAddr)
	}
	arrive(&m, ev(4, "10.0.0.4"))
	if m.selAddr.IsValid() || m.cursor != 0 || m.offset != 0 {
		t.Errorf("top line: selected %v, cursor %d, offset %d", m.selAddr, m.cursor, m.offset)
	}
	m.move(1)
	if m.selAddr.String() != "10.0.0.4" {
		t.Errorf("down from the live feed selects %v", m.selAddr)
	}
}

func TestDeltasFilter(t *testing.T) {
	m := Model{view: viewDeltas, width: 100, height: 24, expanded: map[string]bool{}}
	m.all = []monitor.Status{
		status("10.0.0.5", "10.0.0.0/24", monitor.Down),
		status("10.0.0.6", "10.0.0.0/24", monitor.Up),
		status("192.0.2.1", "192.0.2.0/24", monitor.Up),
	}
	for f, want := range map[string]string{
		"":          "10.0.0.0/24 192.0.2.0/24",
		"10.0.0.5":  "10.0.0.0/24 10.0.0.5", // inside a collapsed cluster
		"down":      "10.0.0.0/24 10.0.0.5", // by state, like the table views
		"192.0.2.0": "192.0.2.0/24",         // the subnet itself: stays collapsed
	} {
		m.filter = f
		m.buildDeltas()
		var got []string
		for _, r := range m.drows {
			if r.kind == rowCluster {
				got = append(got, r.origin)
			} else {
				got = append(got, r.status.Addr.String())
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("filter %q shows %v, want %s", f, got, want)
		}
	}
}

func TestEnterDeltaJump(t *testing.T) {
	m := newModel(t, fake{}, time.Hour, "10.0.0.1", "10.0.0.2")
	jump := func(m Model, addr string) Model {
		m.view = viewDeltas
		m.drows = []deltaRow{{kind: rowEvent, ev: monitor.Event{Seq: 1, Addr: netip.MustParseAddr(addr)}}}
		m.enterDelta()
		return m
	}
	if got := jump(m, "10.0.0.99"); got.view != viewDeltas || !strings.Contains(got.message, "no longer monitored") {
		t.Errorf("jump to a removed host: view %v, message %q", got.view, got.message)
	}
	m.filter = "10.0.0.1"
	if got := jump(m, "10.0.0.2"); got.view != viewAll || got.selAddr.String() != "10.0.0.2" || got.filter != "" {
		t.Errorf("jump to a filtered host: view %v, selected %v, filter %q", got.view, got.selAddr, got.filter)
	}
}

func TestNarrowTerminal(t *testing.T) {
	m := newModel(t, fake{}, time.Hour, "192.0.2.10")
	m.mon.Pause()
	m = press(m, tea.WindowSizeMsg{Width: 80, Height: 24}, tickMsg(time.Now()))
	m.latestSeq = 123
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	for _, want := range []string{"view: all", "PAUSED", "123 new"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("title %q lacks %q", lines[0], want)
		}
	}
	for _, want := range []string{"a add", "s save", "l load", "? help", "q quit"} {
		if last := lines[len(lines)-1]; !strings.Contains(last, want) {
			t.Errorf("hints %q lack %q", last, want)
		}
	}
}

func TestStatusColumn(t *testing.T) {
	addr := netip.MustParseAddr("192.0.2.10")
	confirming := monitor.Status{Addr: addr, State: monitor.Down, CandState: monitor.Up, CandCount: 9}
	flapping, rapid := confirming, confirming
	flapping.Flap, rapid.Flap = monitor.FlapSlow, monitor.FlapRapid
	m := newModel(t, fake{}, time.Hour)
	m.mon.SetConfirm(10)
	for width, want := range map[int][]string{
		80:  {"◌ PENDING", "○ DOWN ?9/10", "○ DOWN FLAP", "○ DOWN RAPID"},
		140: {"◌ PENDING", "○ DOWN ?9/10", "○ DOWN FLAPPING ?9/10", "○ DOWN RAPID ?9/10"},
	} {
		m.width = width
		m.all = []monitor.Status{{Addr: addr}}
		quiet := m.layout()
		for i, s := range []monitor.Status{{Addr: addr}, confirming, flapping, rapid} {
			m.all = []monitor.Status{s}
			if c := m.layout(); c != quiet {
				t.Errorf("width %d: %q moves the columns: %+v, was %+v", width, want[i], c, quiet)
			}
			row := ansi.Strip(m.hostRow(s, false, quiet))
			if got := strings.TrimSpace(ansi.Cut(row, 0, 2+quiet.status)); got != want[i] {
				t.Errorf("width %d: status %q, want %q", width, got, want[i])
			}
		}
	}
}

func TestHelpToggles(t *testing.T) {
	m := newModel(t, fake{}, time.Hour)
	if m = press(m, runes("?")); !m.help {
		t.Fatal("? did not open help")
	}
	if m = press(m, runes("?")); m.help {
		t.Error("? did not close help")
	}
}

// Text typed right after a shortcut belongs to the prompt it opens.
func TestTypeAhead(t *testing.T) {
	m := newModel(t, fake{}, time.Hour)
	// The flow's command would block on its prompt, so play its part here.
	m = press(m, runes("aquad9.net"))
	if !m.busy || m.ahead != "quad9.net" {
		t.Fatalf("busy %v, type-ahead %q", m.busy, m.ahead)
	}
	if _, cmd := m.Update(runes("q")); cmd != nil {
		t.Error("q quits while a flow is about to prompt")
	}
	reply := make(chan promptResp, 1)
	m = press(m, promptReq{text: "Add: ", reply: reply}, tea.KeyMsg{Type: tea.KeyEnter})
	if r := <-reply; r.text != "quad9.net" || r.err != nil {
		t.Errorf("prompt got %q, %v", r.text, r.err)
	}
	// Leftovers don't leak into the next flow.
	m = press(m, runes("x"), actionDone("done"))
	_ = startFlow(&m, func(app.Prompter) string { return "" })
	if m.ahead != "" {
		t.Errorf("type-ahead %q survived its flow", m.ahead)
	}
}

func TestDetailNamesResolvers(t *testing.T) {
	r := netip.MustParseAddr("10.0.0.53")
	s := monitor.Status{Addr: netip.MustParseAddr("192.0.2.1"), State: monitor.Up,
		Labels: targets.Labels{{Name: "a.com"}, {Name: "b.corp", Resolver: r}, {Name: "c.com"}}}
	m := newModel(t, fake{}, time.Hour)
	want := "192.0.2.1 a.com, c.com via system DNS, b.corp via 10.0.0.53 UP for"
	if d := ansi.Strip(m.detailFor(s)); !strings.HasPrefix(d, want) {
		t.Errorf("detail = %q, want prefix %q", d, want)
	}
}
