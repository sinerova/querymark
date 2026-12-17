# Fonts

The desktop app embeds these static TrueType fonts (see `../theme.go`).
Both families are licensed under the SIL Open Font License 1.1; the
license text sits beside the fonts.

| File | Family, weight | Source |
| --- | --- | --- |
| `Geist-Regular.ttf` | Geist 1.900, Regular | [vercel/geist-font v1.9.2](https://github.com/vercel/geist-font/releases/tag/v1.9.2), `geist-font-v1.9.2.zip`, `geist-font/Geist/ttf/` |
| `Geist-SemiBold.ttf` | Geist 1.900, SemiBold (drawn for bold text) | same |
| `Geist-Italic.ttf` | Geist 1.900, Italic | same |
| `Geist-SemiBoldItalic.ttf` | Geist 1.900, SemiBold Italic | same |
| `GeistMono-Regular.ttf` | Geist Mono 1.900, Regular | same release, `geist-font/GeistMono/ttf/` |
| `GeistMono-SemiBold.ttf` | Geist Mono 1.900, SemiBold (drawn for bold figures) | same |

The release archive `geist-font-v1.9.2.zip` has the SHA-256
`15f066d58dcb99fb10014a49913009fdaf41e464cfb8851a44b44e593c95d3d8`; the
files are copied from it unchanged.

Geist draws text, and the large summary figures. Geist Mono draws the
tabular figures, times and addresses: it is fixed-pitch (its `post` table
says so, and its letters, figures and punctuation all advance 600 units),
and it has no ligatures, so
addresses such as `https://…` and `2606:4700::1111` always draw as typed.
Both families share their vertical metrics (ascender 1005, descender
−295, cap height 710 per 1000 units), so their line boxes center the
capitals: a label centered in a control sits optically centered, and a
figure in Geist Mono sits on the baseline of Geist text of its size.

- `Geist-OFL.txt`: the license of both families (Copyright 2026 The Geist
  Project Authors), from the release's `geist-font/OFL.txt`.
