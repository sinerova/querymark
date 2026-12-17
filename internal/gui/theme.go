package gui

import (
	_ "embed"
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
	colorSurface        fyne.ThemeColorName = "qm-surface"         // the data surface: chart, table, lists
	colorRail           fyne.ThemeColorName = "qm-rail"            // chrome: header, strips, inspector, footers
	colorPanel          fyne.ThemeColorName = "qm-panel"           // raised fills: secondary buttons, neutral badges
	colorInput          fyne.ThemeColorName = "qm-input"           // the recessed well of an input
	colorTrack          fyne.ThemeColorName = "qm-track"           // the recessed track of a segmented control
	colorThumb          fyne.ThemeColorName = "qm-thumb"           // the chosen segment of a control
	colorHover          fyne.ThemeColorName = "qm-hover"           // a row or control under the pointer
	colorBorder         fyne.ThemeColorName = "qm-border"          // hairlines, and the quiet edges of controls
	colorBorderStrong   fyne.ThemeColorName = "qm-border-strong"   // the edge of an unchecked check box
	colorTextSecondary  fyne.ThemeColorName = "qm-text-secondary"  // labels and subtitles
	colorTextMuted      fyne.ThemeColorName = "qm-text-muted"      // axis ticks, units, metadata
	colorGrid           fyne.ThemeColorName = "qm-grid"            // gridlines and the rules between chart rows
	colorAxis           fyne.ThemeColorName = "qm-axis"            // a chart's baseline
	colorHighlight      fyne.ThemeColorName = "qm-highlight"       // the user's own resolver's row
	colorCTABg          fyne.ThemeColorName = "qm-cta-bg"          // the fill of the one main action, in ink
	colorCTAFg          fyne.ThemeColorName = "qm-cta-fg"          // its label, in the surface color
	colorCTAHover       fyne.ThemeColorName = "qm-cta-hover"       // the main action under the pointer
	colorPrimaryHover   fyne.ThemeColorName = "qm-primary-hover"   // an accent fill under the pointer
	colorDangerHover    fyne.ThemeColorName = "qm-danger-hover"    // a danger button under the pointer
	colorGoodInk        fyne.ThemeColorName = "qm-good-ink"        // good news as text
	colorWarnInk        fyne.ThemeColorName = "qm-warn-ink"        // a warning as text
	colorBadInk         fyne.ThemeColorName = "qm-bad-ink"         // a problem as text
	colorSeriesCached   fyne.ThemeColorName = "qm-series-cached"   // mint-teal: cached lookups (primary accent)
	colorSeriesUncached fyne.ThemeColorName = "qm-series-uncached" // violet: uncached lookups
	colorSeriesDotCom   fyne.ThemeColorName = "qm-series-dotcom"   // amber-gold: .com lookups
)

// sizeNameHeadline is the size of one-line headlines between the body
// text and subheadings: the wordmark and the verdict.
const sizeNameHeadline fyne.ThemeSizeName = "qm-headline"

// seriesColor is the chart color of a lookup kind. It never changes with
// the view or the ranking: cached lookups are always mint-teal, uncached
// lookups violet, and .com lookups amber-gold.
func seriesColor(k bench.Kind) fyne.ThemeColorName {
	switch k {
	case bench.Uncached:
		return colorSeriesUncached
	case bench.DotCom:
		return colorSeriesDotCom
	}
	return colorSeriesCached
}

// The palettes: deep cool-carbon obsidian in dark and crisp cool neutral in
// light, structured by whisper-thin hairlines, with Ondra-inspired telemetry
// mint-teal for focus, active states and cached lookups, and three distinct
// series hues (mint-teal, violet, amber-gold) for cached, uncached and .com.
// The main action is drawn in high-contrast ink rather than the accent, and
// each chart series also carries its own shape and printed text value.
var palettes = map[fyne.ThemeVariant]map[fyne.ThemeColorName]color.Color{
	theme.VariantLight: {
		theme.ColorNameBackground:          hex("#FFFFFF"),
		theme.ColorNameForeground:          hex("#111318"),
		theme.ColorNamePrimary:             hex("#0D9488"),
		theme.ColorNameForegroundOnPrimary: hex("#FFFFFF"),
		theme.ColorNameHyperlink:           hex("#0F766E"),
		theme.ColorNameButton:              hex("#ECEEF2"),
		theme.ColorNameDisabledButton:      hex("#F2F4F7"),
		theme.ColorNameDisabled:            hex("#ABB0BC"),
		theme.ColorNameInputBackground:     hex("#F1F3F6"),
		theme.ColorNameInputBorder:         hex("#D5DAE2"),
		theme.ColorNameSeparator:           hex("#E5E8EE"),
		theme.ColorNameHeaderBackground:    hex("#F6F7F9"),
		theme.ColorNameOverlayBackground:   hex("#FFFFFF"),
		theme.ColorNameMenuBackground:      hex("#FFFFFF"),
		theme.ColorNamePlaceHolder:         hex("#8D93A1"),
		theme.ColorNameHover:               hex("#1113180A"),
		theme.ColorNamePressed:             hex("#11131814"),
		theme.ColorNameScrollBar:           hex("#11131838"),
		theme.ColorNameScrollBarBackground: hex("#11131808"),
		theme.ColorNameShadow:              hex("#11131824"),
		theme.ColorNameSelection:           hex("#0D948810"),
		theme.ColorNameFocus:               hex("#0D948866"),
		theme.ColorNameSuccess:             hex("#15803D"),
		theme.ColorNameWarning:             hex("#B45309"),
		theme.ColorNameError:               hex("#DC2626"),
		theme.ColorNameForegroundOnSuccess: hex("#FFFFFF"),
		theme.ColorNameForegroundOnWarning: hex("#FFFFFF"),
		theme.ColorNameForegroundOnError:   hex("#FFFFFF"),

		colorSurface:        hex("#FFFFFF"),
		colorRail:           hex("#F6F7F9"),
		colorPanel:          hex("#ECEEF2"),
		colorInput:          hex("#F1F3F6"),
		colorTrack:          hex("#ECEFF3"),
		colorThumb:          hex("#FFFFFF"),
		colorHover:          hex("#F1F3F6"),
		colorBorder:         hex("#E5E8EE"),
		colorBorderStrong:   hex("#D5DAE2"),
		colorTextSecondary:  hex("#585E6B"),
		colorTextMuted:      hex("#8A909E"),
		colorGrid:           hex("#EFF1F5"),
		colorAxis:           hex("#CFD4DE"),
		colorHighlight:      hex("#11131807"),
		colorCTABg:          hex("#111318"),
		colorCTAFg:          hex("#FFFFFF"),
		colorCTAHover:       hex("#252933"),
		colorPrimaryHover:   hex("#0F766E"),
		colorDangerHover:    hex("#B91C1C"),
		colorGoodInk:        hex("#15803D"),
		colorWarnInk:        hex("#B45309"),
		colorBadInk:         hex("#DC2626"),
		colorSeriesCached:   hex("#0D9488"),
		colorSeriesUncached: hex("#7C3AED"),
		colorSeriesDotCom:   hex("#D97706"),
	},
	theme.VariantDark: {
		theme.ColorNameBackground:          hex("#0B0C0E"),
		theme.ColorNameForeground:          hex("#EFF1F5"),
		theme.ColorNamePrimary:             hex("#2DD4BF"),
		theme.ColorNameForegroundOnPrimary: hex("#071A17"),
		theme.ColorNameHyperlink:           hex("#5EEAD4"),
		theme.ColorNameButton:              hex("#16181D"),
		theme.ColorNameDisabledButton:      hex("#13151A"),
		theme.ColorNameDisabled:            hex("#464B57"),
		theme.ColorNameInputBackground:     hex("#121418"),
		theme.ColorNameInputBorder:         hex("#272B35"),
		theme.ColorNameSeparator:           hex("#1C1F26"),
		theme.ColorNameHeaderBackground:    hex("#101114"),
		theme.ColorNameOverlayBackground:   hex("#101114"),
		theme.ColorNameMenuBackground:      hex("#13151A"),
		theme.ColorNamePlaceHolder:         hex("#545966"),
		theme.ColorNameHover:               hex("#FFFFFF0C"),
		theme.ColorNamePressed:             hex("#FFFFFF17"),
		theme.ColorNameScrollBar:           hex("#FFFFFF30"),
		theme.ColorNameScrollBarBackground: hex("#FFFFFF08"),
		theme.ColorNameShadow:              hex("#000000A6"),
		theme.ColorNameSelection:           hex("#2DD4BF12"),
		theme.ColorNameFocus:               hex("#2DD4BF80"),
		theme.ColorNameSuccess:             hex("#34D399"),
		theme.ColorNameWarning:             hex("#EAB348"),
		theme.ColorNameError:               hex("#F06458"),
		theme.ColorNameForegroundOnSuccess: hex("#052E16"),
		theme.ColorNameForegroundOnWarning: hex("#1C1400"),
		theme.ColorNameForegroundOnError:   hex("#FFFFFF"),

		colorSurface:        hex("#0B0C0E"),
		colorRail:           hex("#101114"),
		colorPanel:          hex("#16181D"),
		colorInput:          hex("#121418"),
		colorTrack:          hex("#14161B"),
		colorThumb:          hex("#21242C"),
		colorHover:          hex("#181B21"),
		colorBorder:         hex("#1C1F26"),
		colorBorderStrong:   hex("#272B35"),
		colorTextSecondary:  hex("#8D92A0"),
		colorTextMuted:      hex("#5A606E"),
		colorGrid:           hex("#15181E"),
		colorAxis:           hex("#252933"),
		colorHighlight:      hex("#FFFFFF08"),
		colorCTABg:          hex("#EDF0F5"),
		colorCTAFg:          hex("#0B0C0E"),
		colorCTAHover:       hex("#DCE1E8"),
		colorPrimaryHover:   hex("#4AE2CE"),
		colorDangerHover:    hex("#DC4C40"),
		colorGoodInk:        hex("#4ADE80"),
		colorWarnInk:        hex("#FACC15"),
		colorBadInk:         hex("#F87171"),
		colorSeriesCached:   hex("#2DD4BF"),
		colorSeriesUncached: hex("#A78BFA"),
		colorSeriesDotCom:   hex("#F5A623"),
	},
}

// The embedded fonts: Geist for text and the large summary figures, Geist
// Mono for tabular figures and addresses. Bold is drawn in the SemiBold of
// each, which reads as bold without crowding at small sizes, and keeps bold
// figures and bold text at one weight. See fonts/README.md.
var (
	//go:embed fonts/Geist-Regular.ttf
	geistRegular []byte
	//go:embed fonts/Geist-SemiBold.ttf
	geistSemiBold []byte
	//go:embed fonts/Geist-Italic.ttf
	geistItalic []byte
	//go:embed fonts/Geist-SemiBoldItalic.ttf
	geistSemiBoldItalic []byte
	//go:embed fonts/GeistMono-Regular.ttf
	monoRegular []byte
	//go:embed fonts/GeistMono-SemiBold.ttf
	monoSemiBold []byte

	fontText           = fyne.NewStaticResource("Geist-Regular.ttf", geistRegular)
	fontTextBold       = fyne.NewStaticResource("Geist-SemiBold.ttf", geistSemiBold)
	fontTextItalic     = fyne.NewStaticResource("Geist-Italic.ttf", geistItalic)
	fontTextBoldItalic = fyne.NewStaticResource("Geist-SemiBoldItalic.ttf", geistSemiBoldItalic)
	fontMono           = fyne.NewStaticResource("GeistMono-Regular.ttf", monoRegular)
	fontMonoBold       = fyne.NewStaticResource("GeistMono-SemiBold.ttf", monoSemiBold)
)

// Control metrics shared by every interactive control, so buttons,
// inputs, check boxes and segmented controls line up in any toolbar.
const (
	controlH      = 28
	controlRadius = 6
)

// appTheme is Fyne's default theme with Querymark's palette, fonts and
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

// Font picks the embedded face for a style. Symbols, and any glyph the
// embedded faces lack, come from Fyne's own fonts.
func (t *appTheme) Font(s fyne.TextStyle) fyne.Resource {
	switch {
	case s.Symbol:
		return theme.DefaultTheme().Font(s)
	case s.Monospace && s.Bold:
		return fontMonoBold
	case s.Monospace:
		return fontMono
	case s.Bold && s.Italic:
		return fontTextBoldItalic
	case s.Bold:
		return fontTextBold
	case s.Italic:
		return fontTextItalic
	}
	return fontText
}

func (t *appTheme) Icon(n fyne.ThemeIconName) fyne.Resource { return theme.DefaultTheme().Icon(n) }

// Size sets a four-step type scale, 20/15/13/11, with 14 for one-line
// headlines, and the shared control metrics.
func (t *appTheme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameHeadingText:
		return 20 // KPI figures
	case theme.SizeNameSubHeadingText:
		return 15 // titles
	case sizeNameHeadline:
		return 14 // the wordmark and the verdict
	case theme.SizeNameText:
		return 13 // body, rows, tabs, buttons, inputs
	case theme.SizeNameCaptionText:
		return 11 // ticks, units, metadata
	case theme.SizeNameInnerPadding:
		return 6
	case theme.SizeNameInlineIcon:
		return 16
	case theme.SizeNameInputRadius, theme.SizeNameButtonRadius:
		return controlRadius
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

// mix blends c toward d by f, from 0 (all c) to 1 (all d), keeping c's
// opacity.
func mix(c, d color.Color, f float64) color.NRGBA {
	a := color.NRGBAModel.Convert(c).(color.NRGBA)
	b := color.NRGBAModel.Convert(d).(color.NRGBA)
	ch := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*f + 0.5) }
	return color.NRGBA{R: ch(a.R, b.R), G: ch(a.G, b.G), B: ch(a.B, b.B), A: a.A}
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

// isDark reports whether th draws light on dark.
func isDark(th fyne.Theme) bool {
	r, g, b, _ := themeColor(th, colorSurface).RGBA()
	return r+g+b < 3*0x8000
}
