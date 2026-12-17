package gui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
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
func selectChoice(cs []choice, current int, unit string) (*uiSelect, func() int) {
	if !slices.ContainsFunc(cs, func(c choice) bool { return c.value == current }) {
		cs = append(cs, choice{fmt.Sprintf("%d%s (custom)", current, unit), current})
	}
	sel := newSelect(choiceLabels(cs), nil)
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

// appearances are the Appearance choices, in the order shown.
var appearances = []ThemeMode{ModeSystem, ModeLight, ModeDark}

// showSettings opens the settings dialog, and returns it. Choosing an
// appearance previews it at once; closing the dialog any way but Save,
// with Cancel, Escape or otherwise, puts the saved one back.
func (u *ui) showSettings() dialog.Dialog {
	s := u.settings
	saved := slices.Index(appearances, s.themeMode())
	appearance := newSegmented([]string{"System", "Light", "Dark"}, func(i int) {
		u.app.Settings().SetTheme(newTheme(appearances[i]))
	})
	appearance.selected = saved // without previewing it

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
	dnssec := newCheck("Test whether resolvers validate DNSSEC", nil)
	dnssec.Checked = s.dnssec()
	system := newCheck("Include this computer's own resolvers", nil)
	system.Checked = s.includeSystem()

	form := widget.NewForm(
		&widget.FormItem{Text: "Appearance", Widget: hbox(0, appearance)},
		&widget.FormItem{Text: "Rounds", Widget: rounds.frame, HintText: "Timed lookups of each kind per resolver. More rounds give tighter confidence intervals."},
		&widget.FormItem{Text: "Query interval", Widget: interval.frame, HintText: "Pause between queries across resolvers (~20/s max per resolver to avoid congestion)."},
		&widget.FormItem{Text: "Timeout", Widget: timeout.frame, HintText: "How long to wait for each reply before counting it as lost."},
		&widget.FormItem{Text: "Checks", Widget: dnssec},
		&widget.FormItem{Widget: system},
	)
	dir, _ := history.Dir()
	about := newSecondaryText(fmt.Sprintf("Querymark %s · GNU AGPL-3.0\nSaved runs: %s", u.version, dir), theme.SizeNameCaptionText)
	about.Wrapping = fyne.TextWrapBreak
	content := container.NewVBox(form, newHairline(false), about)

	d := dialog.NewCustomWithoutButtons("Settings", content, u.win)
	// Escape closes the dialog as Cancel does. With nothing focused, the
	// window's key handler gets the key; with a control focused, the control
	// passes it on to that handler. So Settings holds the handler while it
	// is open, passing on what it does not use, and gives it back on closing.
	c := u.win.Canvas()
	prevKey := c.OnTypedKey()
	var overlay fyne.CanvasObject // the dialog's, once shown
	c.SetOnTypedKey(func(e *fyne.KeyEvent) {
		// A drop-down's open list, on top, takes its own Escape.
		if e.Name == fyne.KeyEscape && overlay != nil && c.Overlays().Top() == overlay {
			d.Hide()
		} else if prevKey != nil {
			prevKey(e)
		}
	})
	committed, closed := false, false // Save was chosen; the dialog closed
	d.SetOnClosed(func() {
		if closed {
			return // hidden again
		}
		closed = true
		c.SetOnTypedKey(prevKey)
		if !committed && appearance.selected != saved {
			u.applyTheme() // drop the preview
		}
	})
	cancel := newButton("Cancel", nil, btnSecondary, d.Hide)
	save := newButton("Save", nil, btnPrimary, func() {
		committed = true
		s.p.SetString(prefTheme, string(appearances[appearance.selected]))
		s.p.SetInt(prefRounds, getRounds())
		s.p.SetInt(prefInterval, getInterval())
		s.p.SetInt(prefTimeout, getTimeout())
		s.p.SetBool(prefDNSSEC, dnssec.Checked)
		s.p.SetBool(prefSystem, system.Checked)
		u.applyTheme()
		u.resolvers.refresh()
		d.Hide()
	})
	d.SetButtons([]fyne.CanvasObject{cancel, save})
	d.Resize(fyne.NewSize(620, d.MinSize().Height))
	d.Show()
	overlay = c.Overlays().Top()
	return d
}
