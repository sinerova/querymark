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

// Querymark's own color names, for the custom widgets. Fyne's standard
// names cover everything else.
const (
	colorSurface        fyne.ThemeColorName = "qm-surface"        // chart and workspace surface
	colorRail           fyne.ThemeColorName = "qm-rail"           // navigation rail, strips and inspector
	colorPanel          fyne.ThemeColorName = "qm-panel"          // insets and control tracks
	colorThumb          fyne.ThemeColorName = "qm-thumb"          // the selected segment of a control
	colorHover          fyne.ThemeColorName = "qm-hover"          // a row under the pointer
	colorBorder         fyne.ThemeColorName = "qm-border"         // 1px hairlines
	colorTextSecondary  fyne.ThemeColorName = "qm-text-secondary" // labels and subtitles
	colorTextMuted      fyne.ThemeColorName = "qm-text-muted"     // axis ticks and units
	colorGrid           fyne.ThemeColorName = "qm-grid"           // gridlines
	colorAxis           fyne.ThemeColorName = "qm-axis"           // the chart baseline
	colorHighlight      fyne.ThemeColorName = "qm-highlight"      // the user's own resolver's row
	colorSeriesCached   fyne.ThemeColorName = "qm-series-cached"
	colorSeriesUncached fyne.ThemeColorName = "qm-series-uncached"
	colorSeriesDotCom   fyne.ThemeColorName = "qm-series-dotcom"
)

// seriesColor is the chart color of a lookup kind. It never changes with
// the view or the ranking: cached lookups are always teal.
func seriesColor(k bench.Kind) fyne.ThemeColorName {
	switch k {
	case bench.Uncached:
		return colorSeriesUncached
	case bench.DotCom:
		return colorSeriesDotCom
	}
	return colorSeriesCached
}

// The palettes. Teal, amber and indigo stay distinguishable under every
// common color-vision deficiency, and every value they encode is also
// printed as text.
var palettes = map[fyne.ThemeVariant]map[fyne.ThemeColorName]color.Color{
	theme.VariantLight: {
		theme.ColorNameBackground:          hex("#F4F5F7"),
		theme.ColorNameForeground:          hex("#111827"),
		theme.ColorNamePrimary:             hex("#0F766E"),
		theme.ColorNameForegroundOnPrimary: hex("#FFFFFF"),
		theme.ColorNameHyperlink:           hex("#0F766E"),
		theme.ColorNameButton:              hex("#E9EDF3"),
		theme.ColorNameDisabledButton:      hex("#EEF1F6"),
		theme.ColorNameDisabled:            hex("#A3AFBF"),
		theme.ColorNameInputBackground:     hex("#FFFFFF"),
		theme.ColorNameInputBorder:         hex("#DDE3EC"),
		theme.ColorNameSeparator:           hex("#DDE3EC"),
		theme.ColorNameHeaderBackground:    hex("#FAFBFD"),
		theme.ColorNameOverlayBackground:   hex("#FFFFFF"),
		theme.ColorNameMenuBackground:      hex("#FFFFFF"),
		theme.ColorNamePlaceHolder:         hex("#7C8B9F"),
		theme.ColorNameHover:               hex("#11182710"),
		theme.ColorNamePressed:             hex("#1118271F"),
		theme.ColorNameScrollBar:           hex("#11182740"),
		theme.ColorNameScrollBarBackground: hex("#1118270A"),
		theme.ColorNameShadow:              hex("#11182724"),
		theme.ColorNameSelection:           hex("#0F766E24"),
		theme.ColorNameFocus:               hex("#0F766E66"),
		theme.ColorNameSuccess:             hex("#15803D"),
		theme.ColorNameWarning:             hex("#B45309"),
		theme.ColorNameError:               hex("#DC2626"),
		theme.ColorNameForegroundOnSuccess: hex("#FFFFFF"),
		theme.ColorNameForegroundOnWarning: hex("#FFFFFF"),
		theme.ColorNameForegroundOnError:   hex("#FFFFFF"),

		colorSurface:        hex("#FFFFFF"),
		colorRail:           hex("#FAFBFD"),
		colorPanel:          hex("#EEF1F6"),
		colorThumb:          hex("#FFFFFF"),
		colorHover:          hex("#EEF3F8"),
		colorBorder:         hex("#DDE3EC"),
		colorTextSecondary:  hex("#526075"),
		colorTextMuted:      hex("#7C8B9F"),
		colorGrid:           hex("#E6EBF2"),
		colorAxis:           hex("#BFC9D8"),
		colorHighlight:      hex("#0F766E0C"),
		colorSeriesCached:   hex("#0D9488"),
		colorSeriesUncached: hex("#D97706"),
		colorSeriesDotCom:   hex("#4F46E5"),
	},
	theme.VariantDark: {
		theme.ColorNameBackground:          hex("#0C0F14"),
		theme.ColorNameForeground:          hex("#EEF2F7"),
		theme.ColorNamePrimary:             hex("#14B8A6"),
		theme.ColorNameForegroundOnPrimary: hex("#081412"),
		theme.ColorNameHyperlink:           hex("#2DD4BF"),
		theme.ColorNameButton:              hex("#1D2634"),
		theme.ColorNameDisabledButton:      hex("#171E28"),
		theme.ColorNameDisabled:            hex("#4A5568"),
		theme.ColorNameInputBackground:     hex("#131820"),
		theme.ColorNameInputBorder:         hex("#253041"),
		theme.ColorNameSeparator:           hex("#253041"),
		theme.ColorNameHeaderBackground:    hex("#171E28"),
		theme.ColorNameOverlayBackground:   hex("#171E28"),
		theme.ColorNameMenuBackground:      hex("#1D2634"),
		theme.ColorNamePlaceHolder:         hex("#5D6B82"),
		theme.ColorNameHover:               hex("#EEF2F712"),
		theme.ColorNamePressed:             hex("#EEF2F722"),
		theme.ColorNameScrollBar:           hex("#EEF2F740"),
		theme.ColorNameScrollBarBackground: hex("#EEF2F70A"),
		theme.ColorNameShadow:              hex("#00000066"),
		theme.ColorNameSelection:           hex("#14B8A630"),
		theme.ColorNameFocus:               hex("#14B8A666"),
		theme.ColorNameSuccess:             hex("#22C55E"),
		theme.ColorNameWarning:             hex("#F59E0B"),
		theme.ColorNameError:               hex("#F43F5E"),
		theme.ColorNameForegroundOnSuccess: hex("#05140A"),
		theme.ColorNameForegroundOnWarning: hex("#1A1004"),
		theme.ColorNameForegroundOnError:   hex("#1A0508"),

		colorSurface:        hex("#131820"),
		colorRail:           hex("#171E28"),
		colorPanel:          hex("#1D2634"),
		colorThumb:          hex("#2A3647"),
		colorHover:          hex("#1F2938"),
		colorBorder:         hex("#253041"),
		colorTextSecondary:  hex("#8B97AB"),
		colorTextMuted:      hex("#5D6B82"),
		colorGrid:           hex("#1E2735"),
		colorAxis:           hex("#3B485E"),
		colorHighlight:      hex("#14B8A610"),
		colorSeriesCached:   hex("#2DD4BF"),
		colorSeriesUncached: hex("#F59E0B"),
		colorSeriesDotCom:   hex("#818CF8"),
	},
}

// appTheme is Fyne's default theme with Querymark's palette and tighter
// metrics, optionally pinned to light or dark regardless of the OS.
type appTheme struct{ mode ThemeMode }

func newTheme(mode ThemeMode) *appTheme { return &appTheme{mode: mode} }

// variant resolves the variant to draw in: the pinned one, or the OS's.
func (t *appTheme) variant(v fyne.ThemeVariant) fyne.ThemeVariant {
	switch {
	case t.mode == ModeDark, t.mode == ModeSystem && v == theme.VariantDark:
		return theme.VariantDark
	}
	return theme.VariantLight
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
	case theme.SizeNameText:
		return 13
	case theme.SizeNameCaptionText:
		return 11
	case theme.SizeNameSubHeadingText:
		return 15
	case theme.SizeNameHeadingText:
		return 20
	case theme.SizeNameInnerPadding:
		return 6
	case theme.SizeNameInputRadius, theme.SizeNameButtonRadius:
		return 5
	case theme.SizeNameSelectionRadius:
		return 4
	case theme.SizeNameSeparatorThickness, theme.SizeNameInputBorder:
		return 1
	}
	return theme.DefaultTheme().Size(n)
}

// variant is the theme variant the app is drawn in. Custom widgets pass it
// to Theme().Color; the theme itself resolves a pinned mode.
func variant() fyne.ThemeVariant {
	if a := fyne.CurrentApp(); a != nil {
		return a.Settings().ThemeVariant()
	}
	return theme.VariantLight
}

// themeColor looks up a color name in th for the current variant.
func themeColor(th fyne.Theme, n fyne.ThemeColorName) color.Color {
	return th.Color(n, variant())
}

// withAlpha returns c at opacity a.
func withAlpha(c color.Color, a uint8) color.NRGBA {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	n.A = a
	return n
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
