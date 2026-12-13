package gui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/resolver"
)

// Preference keys.
const (
	prefVersion   = "settings_version"
	prefTheme     = "theme"
	prefRounds    = "rounds"
	prefInterval  = "interval_ms"
	prefTimeout   = "timeout_ms"
	prefDNSSEC    = "dnssec"
	prefSystem    = "include_system"
	prefProtocols = "protocols"
	prefCustom    = "custom_resolvers"
	prefDisabled  = "disabled_resolvers"
)

// settings reads and writes the app's preferences.
type settings struct{ p fyne.Preferences }

// migrate upgrades preferences saved by earlier versions, once.
//
// Version 1 lowered the default query interval from 20 ms to 2 ms. The
// settings dialog saves every value, so a stored 20 ms was most likely the
// old default rather than a choice: it moves to the new default. Choosing
// 20 ms from now on sticks.
func (s settings) migrate() {
	if s.p.Int(prefVersion) >= 1 {
		return
	}
	if s.p.IntWithFallback(prefInterval, 0) == 20 {
		s.p.SetInt(prefInterval, int(bench.DefaultInterval/time.Millisecond))
	}
	s.p.SetInt(prefVersion, 1)
}

func (s settings) themeMode() ThemeMode {
	switch m := ThemeMode(s.p.StringWithFallback(prefTheme, string(ModeSystem))); m {
	case ModeLight, ModeDark:
		return m
	}
	return ModeSystem
}

func (s settings) rounds() int {
	return s.p.IntWithFallback(prefRounds, bench.DefaultRounds)
}

func (s settings) interval() time.Duration {
	return time.Duration(s.p.IntWithFallback(prefInterval, int(bench.DefaultInterval/time.Millisecond))) * time.Millisecond
}

func (s settings) timeout() time.Duration {
	return time.Duration(s.p.IntWithFallback(prefTimeout, int(bench.DefaultTimeout/time.Millisecond))) * time.Millisecond
}

// dnssec defaults to on in the app: the test adds seconds, not minutes,
// and its answer is worth having.
func (s settings) dnssec() bool        { return s.p.BoolWithFallback(prefDNSSEC, true) }
func (s settings) includeSystem() bool { return s.p.BoolWithFallback(prefSystem, true) }

func (s settings) protocols() map[resolver.Protocol]bool {
	out := make(map[resolver.Protocol]bool)
	def := "udp4,udp6,dot,doh,doq"
	for _, p := range strings.Split(s.p.StringWithFallback(prefProtocols, def), ",") {
		if proto, err := resolver.ParseProtocol(p); err == nil {
			out[proto] = true
		}
	}
	return out
}

func (s settings) setProtocols(m map[resolver.Protocol]bool) {
	var list []string
	for _, p := range resolver.AllProtocols {
		if m[p] {
			list = append(list, string(p))
		}
	}
	s.p.SetString(prefProtocols, strings.Join(list, ","))
}

func protocolName(p resolver.Protocol) string {
	switch p {
	case resolver.DoT:
		return "DNS over TLS"
	case resolver.DoH:
		return "DNS over HTTPS"
	case resolver.DoQ:
		return "DNS over QUIC"
	}
	return p.Label()
}

// choice is an option of a settings drop-down.
type choice struct {
	label string
	value int
}

func choiceLabels(cs []choice) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.label
	}
	return out
}

// selectChoice makes a drop-down of choices with current selected, adding
// current as a custom option if it is not one of them.
func selectChoice(cs []choice, current int, unit string) (*widget.Select, func() int) {
	if !slices.ContainsFunc(cs, func(c choice) bool { return c.value == current }) {
		cs = append(cs, choice{fmt.Sprintf("%d%s (custom)", current, unit), current})
	}
	sel := widget.NewSelect(choiceLabels(cs), nil)
	for _, c := range cs {
		if c.value == current {
			sel.SetSelected(c.label)
		}
	}
	return sel, func() int {
		for _, c := range cs {
			if c.label == sel.Selected {
				return c.value
			}
		}
		return current
	}
}

// showSettings opens the settings dialog.
func (u *ui) showSettings() {
	s := u.settings
	themes := []string{"Follow the system", "Light", "Dark"}
	modes := []ThemeMode{ModeSystem, ModeLight, ModeDark}
	themeSel := widget.NewRadioGroup(themes, nil)
	themeSel.Horizontal = true
	themeSel.Required = true
	themeSel.SetSelected(themes[slices.Index(modes, s.themeMode())])

	rounds, getRounds := selectChoice([]choice{
		{"10 (quick look)", 10}, {"25", 25}, {"50 (default)", 50}, {"100", 100}, {"250 (thorough)", 250},
	}, s.rounds(), "")
	interval, getInterval := selectChoice([]choice{
		{"1 ms", 1}, {"2 ms (default)", 2}, {"5 ms", 5}, {"10 ms", 10}, {"20 ms", 20},
		{"100 ms (gentle on slow links)", 100},
	}, int(s.interval()/time.Millisecond), " ms")
	timeout, getTimeout := selectChoice([]choice{
		{"1 s", 1000}, {"1.5 s (default)", 1500}, {"2 s", 2000}, {"3 s", 3000}, {"5 s", 5000},
	}, int(s.timeout()/time.Millisecond), " ms")
	dnssec := widget.NewCheck("Test whether resolvers validate DNSSEC", nil)
	dnssec.SetChecked(s.dnssec())
	system := widget.NewCheck("Include this computer's own resolvers", nil)
	system.SetChecked(s.includeSystem())

	dir, _ := history.Dir()
	items := []*widget.FormItem{
		{Text: "Appearance", Widget: themeSel},
		{Text: "Rounds", Widget: rounds, HintText: "Timed lookups of each kind per resolver. More rounds give tighter confidence intervals."},
		{Text: "Query interval", Widget: interval, HintText: "Pause between queries, across all resolvers; each resolver gets about 20 a second at most. Pacing keeps the test from congesting your own connection."},
		{Text: "Timeout", Widget: timeout, HintText: "How long to wait for each reply before counting it as lost."},
		{Text: "Checks", Widget: dnssec},
		{Text: "", Widget: system},
		{Text: "About", Widget: caption(fmt.Sprintf("Querymark %s · MIT License\nSaved runs: %s", u.version, dir))},
	}
	d := dialog.NewForm("Settings", "Save", "Cancel", items, func(ok bool) {
		if !ok {
			return
		}
		if idx := slices.Index(themes, themeSel.Selected); idx >= 0 {
			s.p.SetString(prefTheme, string(modes[idx]))
		}
		s.p.SetInt(prefRounds, getRounds())
		s.p.SetInt(prefInterval, getInterval())
		s.p.SetInt(prefTimeout, getTimeout())
		s.p.SetBool(prefDNSSEC, dnssec.Checked)
		s.p.SetBool(prefSystem, system.Checked)
		u.applyTheme()
		u.resolvers.refresh()
	}, u.win)
	d.Resize(fyne.NewSize(640, 520))
	d.Show()
}
