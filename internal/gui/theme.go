package gui

import (
	"fmt"
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"

	"github.com/sinerova/querymark/internal/bench"
)

// ThemeMode chooses the light or dark appearance, or follows the OS.
type ThemeMode string

// Theme modes.
const (
	ModeSystem ThemeMode = "system"
	ModeLight  ThemeMode = "light"
	ModeDark   ThemeMode = "dark"
)

// Querymark's own color names, for the chart and custom widgets. Fyne's
// standard names cover everything else.
const (
	colorSurface        fyne.ThemeColorName = "qm-surface"        // chart and card surface
	colorPanel          fyne.ThemeColorName = "qm-panel"          // tiles and toolbars, one step off the surface
	colorBorder         fyne.ThemeColorName = "qm-border"         // hairline around cards
	colorTextSecondary  fyne.ThemeColorName = "qm-text-secondary" // axis ticks, legends, subtitles
	colorGrid           fyne.ThemeColorName = "qm-grid"           // gridlines
	colorAxis           fyne.ThemeColorName = "qm-axis"           // the chart baseline
	colorHighlight      fyne.ThemeColorName = "qm-highlight"      // the user's own resolver's row
	colorSeriesCached   fyne.ThemeColorName = "qm-series-cached"
	colorSeriesUncached fyne.ThemeColorName = "qm-series-uncached"
	colorSeriesDotCom   fyne.ThemeColorName = "qm-series-dotcom"
)

// seriesColor is the chart color of a lookup kind. It never changes with
// the view or the ranking: cached lookups are always slot 1.
func seriesColor(k bench.Kind) fyne.ThemeColorName {
	switch k {
	case bench.Uncached:
		return colorSeriesUncached
	case bench.DotCom:
		return colorSeriesDotCom
	}
	return colorSeriesCached
}

// The palettes. The series colors are categorical slots 1-3 of a
// validated palette, stepped separately for each surface: adjacent pairs
// stay distinguishable under every common color-vision deficiency. In
// light mode the orange and aqua bars sit below 3:1 contrast with the
// surface, so every value is also reachable as text (the Table tab and
// the chart's tooltip).
var palettes = map[fyne.ThemeVariant]map[fyne.ThemeColorName]color.Color{
	theme.VariantLight: {
		theme.ColorNameBackground:          hex("#ffffff"),
		theme.ColorNameForeground:          hex("#191919"),
		theme.ColorNamePrimary:             hex("#257de0"),
		theme.ColorNameForegroundOnPrimary: hex("#ffffff"),
		theme.ColorNameHyperlink:           hex("#1b64be"),
		theme.ColorNameButton:              hex("#f0f0f0"),
		theme.ColorNameDisabledButton:      hex("#f0f0f0"),
		theme.ColorNameInputBackground:     hex("#f4f4f4"),
		theme.ColorNameInputBorder:         hex("#e0e0e0"),
		theme.ColorNameSeparator:           hex("#e7e7e7"),
		theme.ColorNameHeaderBackground:    hex("#f9f9f9"),
		theme.ColorNameOverlayBackground:   hex("#ffffff"),
		theme.ColorNameMenuBackground:      hex("#ffffff"),
		theme.ColorNamePlaceHolder:         hex("#8a8a8a"),
		theme.ColorNameSelection:           hex("#257de033"),
		theme.ColorNameFocus:               hex("#257de04d"),
		theme.ColorNameSuccess:             hex("#0aac23"),
		theme.ColorNameWarning:             hex("#fbb315"),
		theme.ColorNameError:               hex("#dc3c3d"),
		theme.ColorNameForegroundOnSuccess: hex("#ffffff"),
		theme.ColorNameForegroundOnWarning: hex("#0b0b0b"),
		theme.ColorNameForegroundOnError:   hex("#ffffff"),

		colorSurface:        hex("#ffffff"),
		colorPanel:          hex("#f7f7f7"),
		colorBorder:         hex("#0b0b0b1a"),
		colorTextSecondary:  hex("#666666"),
		colorGrid:           hex("#e7e7e7"),
		colorAxis:           hex("#c2c2c2"),
		colorHighlight:      hex("#257de014"),
		colorSeriesCached:   hex("#257de0"),
		colorSeriesUncached: hex("#f47230"),
		colorSeriesDotCom:   hex("#00b894"),
	},
	theme.VariantDark: {
		theme.ColorNameBackground:          hex("#191919"),
		theme.ColorNameForeground:          hex("#efefef"),
		theme.ColorNamePrimary:             hex("#338ced"),
		theme.ColorNameForegroundOnPrimary: hex("#ffffff"),
		theme.ColorNameHyperlink:           hex("#6aabf1"),
		theme.ColorNameButton:              hex("#2b2b2b"),
		theme.ColorNameDisabledButton:      hex("#2b2b2b"),
		theme.ColorNameInputBackground:     hex("#232323"),
		theme.ColorNameInputBorder:         hex("#3a3a3a"),
		theme.ColorNameSeparator:           hex("#303030"),
		theme.ColorNameHeaderBackground:    hex("#202020"),
		theme.ColorNameOverlayBackground:   hex("#222222"),
		theme.ColorNameMenuBackground:      hex("#262626"),
		theme.ColorNamePlaceHolder:         hex("#7d7d7d"),
		theme.ColorNameSelection:           hex("#338ced40"),
		theme.ColorNameFocus:               hex("#338ced59"),
		theme.ColorNameSuccess:             hex("#0aac23"),
		theme.ColorNameWarning:             hex("#fbb315"),
		theme.ColorNameError:               hex("#dc3c3d"),
		theme.ColorNameForegroundOnSuccess: hex("#ffffff"),
		theme.ColorNameForegroundOnWarning: hex("#0b0b0b"),
		theme.ColorNameForegroundOnError:   hex("#ffffff"),

		colorSurface:        hex("#191919"),
		colorPanel:          hex("#212121"),
		colorBorder:         hex("#ffffff1a"),
		colorTextSecondary:  hex("#9c9c9c"),
		colorGrid:           hex("#303030"),
		colorAxis:           hex("#474747"),
		colorHighlight:      hex("#338ced1f"),
		colorSeriesCached:   hex("#338ced"),
		colorSeriesUncached: hex("#e76624"),
		colorSeriesDotCom:   hex("#00a888"),
	},
}

// appTheme is Fyne's default theme with Querymark's palette, optionally
// pinned to light or dark regardless of the OS setting.
type appTheme struct{ mode ThemeMode }

func newTheme(mode ThemeMode) *appTheme { return &appTheme{mode: mode} }

func (t *appTheme) variant(v fyne.ThemeVariant) fyne.ThemeVariant {
	switch t.mode {
	case ModeLight:
		return theme.VariantLight
	case ModeDark:
		return theme.VariantDark
	}
	return v
}

func (t *appTheme) Color(n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	v = t.variant(v)
	if c, ok := palettes[v][n]; ok {
		return c
	}
	return theme.DefaultTheme().Color(n, v)
}

func (t *appTheme) Font(s fyne.TextStyle) fyne.Resource     { return theme.DefaultTheme().Font(s) }
func (t *appTheme) Icon(n fyne.ThemeIconName) fyne.Resource { return theme.DefaultTheme().Icon(n) }

func (t *appTheme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameInputRadius, theme.SizeNameButtonRadius:
		return 6
	case theme.SizeNameSelectionRadius:
		return 4
	}
	return theme.DefaultTheme().Size(n)
}

// hex parses #rrggbb or #rrggbbaa.
func hex(s string) color.NRGBA {
	var c color.NRGBA
	c.A = 0xff
	var err error
	switch len(s) {
	case 7:
		_, err = fmt.Sscanf(s, "#%02x%02x%02x", &c.R, &c.G, &c.B)
	case 9:
		_, err = fmt.Sscanf(s, "#%02x%02x%02x%02x", &c.R, &c.G, &c.B, &c.A)
	default:
		err = fmt.Errorf("bad length")
	}
	if err != nil {
		panic(fmt.Sprintf("gui: bad color %q: %v", s, err))
	}
	return c
}
