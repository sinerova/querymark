<div align="center">

# Querymark

**Find out whether another DNS resolver is really faster than the one you use now.**

An open-source DNS resolver benchmark for Windows, Linux and macOS, with a desktop app and a command-line tool. Inspired by GRC's DNS Benchmark.

[![Release](https://img.shields.io/github/v/release/sinerova/querymark?label=release)](https://github.com/sinerova/querymark/releases/latest)
[![CI](https://github.com/sinerova/querymark/actions/workflows/ci.yml/badge.svg)](https://github.com/sinerova/querymark/actions/workflows/ci.yml)
![Platforms: Windows, Linux, macOS](https://img.shields.io/badge/platforms-Windows%20%7C%20Linux%20%7C%20macOS-555)
![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)

[Quick start](#quick-start) · [The desktop app](#the-desktop-app) · [What it measures](#what-it-measures) · [Command line](#command-line-usage) · [How it works](#how-the-benchmark-works) · [Development](#development) · [License](#license)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshot-dark.png">
  <img src="docs/screenshot-light.png" alt="The Querymark Chart tab: verdict banner and headline metrics for your DNS, fastest resolver, saving and measured count, above a ranked dumbbell chart of cached, uncached and .com lookup times beside the live Resolver Inspector with RTT spline curves, full statistics and security checks" width="760">
</picture>

</div>

---

Querymark answers one question: **is there a DNS resolver that is meaningfully faster, more reliable or better behaved than the one you use now?** It times your system's resolvers against public ones over plain DNS, DNS over TLS, HTTPS and QUIC, and only calls a resolver faster when the difference holds with 95% confidence. It covers the features of GRC's DNS Benchmark and adds a few, all under the GNU AGPL-3.0 license.

It comes as a desktop app (`querymark`, built with [Fyne](https://fyne.io)) and a command-line tool (`querymark-cli`). Both share one measurement engine.

## Features

- **Five protocols:** plain DNS over IPv4 and IPv6, DNS over TLS, DNS over HTTPS and DNS over QUIC.
- **Three kinds of lookup**, as GRC's benchmark does: cached, uncached and `.com`.
- **Honest statistics:** min, mean, median, p95, p99, max, standard deviation, a 95% confidence interval and reliability for every resolver, with Welch's t-test deciding what counts as faster, and getting stricter the more resolvers a run has.
- **Behaviour checks:** NXDOMAIN redirection, DNS rebinding protection, DNSSEC validation and resolver health.
- **Your own resolvers:** add any address or URL, or load a list file (GRC `.INI` files work unchanged).
- **History:** every run is saved, and any two can be compared.
- **Private:** no telemetry. Saved runs stay on your machine.

## Quick start

Download the app or the command-line tool for your system from the [latest release](https://github.com/sinerova/querymark/releases/latest):

| | Windows | Linux | macOS |
|---|---|---|---|
| Desktop app | `querymark-windows-amd64.zip` | `querymark-linux-amd64.tar.gz` | `querymark-darwin-arm64.zip` |
| Command-line tool | `querymark-cli-windows-{amd64,arm64}.zip` | `querymark-cli-linux-{amd64,arm64}.tar.gz` | `querymark-cli-darwin-{amd64,arm64}.tar.gz` |

`checksums.txt` in the release lists the SHA-256 of each file. The macOS builds need macOS 13 or later. Then open the app and press **Run benchmark**, or run:

```sh
querymark-cli run
```

With Go 1.27 or later, you can also install the command-line tool directly:

```sh
go install github.com/sinerova/querymark/cmd/querymark-cli@latest
```

## The desktop app

- **Chart:** the verdict and headline numbers (your DNS, the fastest resolver, the saving and how many could be measured) over a ranked chart that fills in live as the benchmark runs. Each row marks a resolver's mean cached, uncached and `.com` lookups on one scale, with a dashed line at your DNS. Switch to a single kind to see its spread: min to p95, with the mean and the median. A few very slow resolvers would squeeze every other row, so by default the scale fits most of them and draws the slow ones broken; **Full scale** shows everything whole.
- **Table:** the same resolvers with their main statistics and checks, sortable by any column.
- **Inspector**, beside both: click a resolver, or use the arrow keys, to see how it compares with your DNS, its round-trip times in the order they were taken, every statistic, its handshakes, and the redirection, rebinding and DNSSEC checks.
- **Findings:** what the run means, in plain English, and every resolver that is faster than yours.
- **Resolvers:** choose protocols and resolvers, add your own by address or URL, or import a list (GRC `.INI` files work).
- **History:** every finished run is saved. Load an old one, or compare any two to see which resolvers got faster or slower.
- Light and dark themes, following the OS or chosen in Settings. Export a report as CSV, JSON or text, or the chart as a PNG.

Start a benchmark with **Run benchmark** or Ctrl+R (Cmd+R on macOS), or from the command line with `querymark -run`.

## What it measures

For every resolver, Querymark times three kinds of lookup, as GRC's benchmark does:

| Lookup | Query | What it shows |
|---|---|---|
| **Cached** | a popular domain the resolver has in cache | raw speed of the resolver and your path to it |
| **Uncached** | a random name under a popular domain | how fast it reaches a domain's authoritative servers |
| **DotCom** | a random `.com` name | how fast it reaches the `.com` servers |

| Protocol | Standard |
|---|---|
| Plain DNS over **IPv4** and **IPv6** | |
| **DNS over TLS** | RFC 7858 |
| **DNS over HTTPS** | RFC 8484 |
| **DNS over QUIC** | RFC 9250 |

Encrypted connections are reused across queries, like a browser or OS does. Handshake time is measured but kept separate from lookup time.

Each lookup kind reports min, mean, median, p95, p99, max and standard deviation, a 95% confidence interval for the mean, and reliability: the share of queries answered in time.

Every resolver is also checked for:

- **NXDOMAIN redirection:** answering lookups of names that don't exist with an ad or search page address. Three kinds of name are checked: nonexistent top-level domains, `.com` names and `www.` names.
- **DNS rebinding protection:** refusing to return private or loopback addresses (127/8, 10/8, 172.16/12, 192.168/16, ::1, fd00::/8) for public names.
- **DNSSEC validation** (with `-dnssec`): rejecting a name with a deliberately broken signature, and setting the AD bit for a properly signed one.
- **Health:** whether it answers at all, refuses queries, doesn't offer recursion, or sends invalid replies.

Querymark finds the resolvers your system is configured to use and compares every other resolver against them. It runs Welch's t-test and only calls a resolver faster when the difference holds with 95% confidence, not merely because its average is lower.

The more resolvers a run has, the likelier it is that some beat yours by luck, so the test gets stricter to make up for it (the Benjamini–Hochberg procedure). On average, no more than 1 in 20 of the resolvers called faster is a fluke.

## Command-line usage

```sh
querymark-cli run                       # your resolvers + the built-in list
querymark-cli run -dnssec               # also test DNSSEC validation
querymark-cli run -protocols doh,dot    # only encrypted DNS
querymark-cli run -no-builtin -add 9.9.9.9 -add tls://dns.quad9.net -add quic://dns.adguard-dns.com
querymark-cli run -list my-resolvers.ini -format csv -out results.csv
querymark-cli list -protocols doq       # what would be tested
querymark-cli sysdns                    # the resolvers this system uses
querymark-cli history                   # saved runs
querymark-cli compare                   # the last two runs side by side
querymark-cli compare latest~3 latest   # or any two, by ID or file
```

Example output (abridged):

```
  #  Resolver                     Proto      Cached ms    Uncached ms      DotCom ms  Reliab.  Flags
  1  192.168.1.1                  IPv4        3.4 ±0.3     68.7 ±43.4      25.6 ±4.7   100.0%  S.BD.
  2  Cloudflare  1.1.1.1          IPv4       24.9 ±0.9      30.0 ±6.4      27.7 ±0.9   100.0%  ...D.

Conclusions:
  [ok] Your system's resolver 192.168.1.1 (ranked 1 of 2, 3.4 ms cached) is as fast as any
       resolver tested: none is faster with 95% confidence. There is no speed reason to change.
```

| Flag | Meaning |
|---|---|
| `S` | a system resolver |
| `R` | redirects nonexistent names |
| `B` | blocks DNS rebinding |
| `D` | validates DNSSEC |
| `!` | sidelined because it stopped answering |

### Main `run` flags

| Flag | Default | Meaning |
|---|---|---|
| `-protocols` | all | `udp4,udp6,dot,doh,doq` |
| `-add spec` | | add a resolver (repeatable) |
| `-list file` | | add resolvers from a file (repeatable) |
| `-no-builtin`, `-no-system` | | skip the built-in list or the system's resolvers |
| `-rounds` | 50 | times each resolver is timed per lookup kind |
| `-interval` | 2ms | pause between queries; larger is gentler on the network |
| `-timeout` | 1.5s | per-query timeout |
| `-dnssec` | off | test DNSSEC validation |
| `-domains file` | built in | popular domains for the cached and uncached tests |
| `-format` | table | `table`, `csv` or `json` |
| `-out file` | stdout | write the report to a file |
| `-no-save` | | do not save the run to history |

### Resolver specs and list files

```
1.1.1.1                          plain DNS over IPv4 (port 53)
2606:4700:4700::1111             plain DNS over IPv6
[2606:4700:4700::1111]:5353      another port
tls://dns.quad9.net              DNS over TLS (port 853)
tls://dns.quad9.net@9.9.9.9      ...pinned to an address, certificate checked against the name
https://dns.google/dns-query     DNS over HTTPS
https://[2620:fe::10]/dns-query  DNS over HTTPS by address
quic://dns.adguard-dns.com       DNS over QUIC
```

A list file has one spec per line, optionally followed by a display name. Blank lines, lines starting with `#` or `;`, and `[section]` headers are ignored, so GRC DNS Benchmark `.INI` files load unchanged.

### Exit codes

Codes 0 to 8 match GRC's DNS Benchmark, so existing scripts keep working.

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | a list or domain file does not exist |
| 2 | a list file holds no resolvers |
| 4 | no resolvers to test |
| 5 | no resolver gave a usable answer (no Internet connection?) |
| 6 | connectivity was lost during the run |
| 7 | the output file could not be created |
| 8 | the output could not be written |
| 10 | invalid command line |
| 130 | interrupted (Ctrl-C); a partial report is still printed |

## How the benchmark works

1. **Characterize.** Resolvers given by name are looked up once and pinned to that address, so the lookup itself is never timed. Then each resolver is connected to and run through the health, redirection, rebinding and DNSSEC checks.
2. **Warm up.** Each popular domain used by the cached test is looked up once, so the cached test really hits the cache.
3. **Measure.** The run is a series of rounds. Each round sends every resolver one cached, one uncached and one dotcom query: one kind to every resolver, then the next, in a fresh random order.
   - Queries are paced across all resolvers, 2 ms apart by default, and no resolver gets more than about 20 a second, so the benchmark doesn't congest your own link or trip rate limits and skew its results.
   - Queries go out on schedule without waiting for earlier replies, so a slow resolver never holds up the others.
   - Interleaving means a passing network hiccup hits every resolver alike.
   - Resolvers that stop answering for several seconds are sidelined. They rank last, however fast they were until then.
   - If nothing answers for 20 seconds, the run stops and reports lost connectivity.

Uncached lookups use random labels, which no resolver can have cached. Querymark sends **no telemetry**, and saved runs stay on your machine in `querymark/runs` under your user configuration directory.

## Build from source

Querymark needs [Go](https://go.dev/dl/) 1.27 or later.

**The command-line tool** is pure Go, with no cgo, so it builds and cross-compiles anywhere:

```sh
go build ./cmd/querymark-cli
GOOS=linux GOARCH=arm64 go build ./cmd/querymark-cli    # cross-compiling
```

**The desktop app** uses Fyne, which needs cgo and a C compiler, so build it on the OS it is for:

| OS | Prerequisites |
|---|---|
| Windows | a GCC toolchain, e.g. `winget install BrechtSanders.WinLibs.POSIX.UCRT` |
| macOS | Xcode command-line tools: `xcode-select --install` |
| Debian, Ubuntu | `sudo apt install gcc libgl1-mesa-dev xorg-dev libxkbcommon-dev libwayland-dev` |
| Fedora | `sudo dnf install gcc libXcursor-devel libXrandr-devel mesa-libGL-devel libXi-devel libXinerama-devel libXxf86vm-devel libxkbcommon-devel wayland-devel` |

```sh
go build -tags no_emoji ./cmd/querymark                                # then run ./querymark
go generate ./cmd/querymark                                            # on Windows: embed the .exe icon and metadata
go build -tags no_emoji -ldflags -H=windowsgui ./cmd/querymark         # on Windows, without a console window
```

To make an installable package with its icon (a Windows .exe, a macOS .app, a Linux tarball), use [`fyne package`](https://docs.fyne.io/started/packaging/) in `cmd/querymark`.

## Development

```sh
go test ./...                                  # unit tests, offline (fake resolvers on loopback)
go test -race ./...                            # needs CGO and a C compiler
go test -tags integration ./data/...           # checks the built-in resolvers against the real Internet
QUERYMARK_SCREENSHOTS=shots go test -run TestScreenshots ./internal/gui/   # renders every tab, light and dark
```

On Linux, `tools/dev/run` runs any of these in a container that has Go and the headers, with Podman or Docker: `tools/dev/run go test ./...`. All your checkouts share its build cache, and commands started side by side take turns.

The app's tests run headless with Fyne's test driver, including a full benchmark of fake resolvers driven through the window.

### Project layout

```
cmd/querymark        the desktop app
cmd/querymark-cli    the command-line tool
internal/gui         the app's windows, chart and theme (Fyne)
internal/bench       benchmark engine: characterize, warm up, measure; event stream
internal/transport   UDP (+TCP fallback), DoT, DoH, DoQ clients with precise timing
internal/clock       a clock precise enough for round trips under a millisecond
internal/dnswire     DNS message codec (wraps golang.org/x/net/dns/dnsmessage)
internal/resolver    resolver specs, list files, built-in list
internal/sysdns      system resolver detection (Windows, Linux, macOS)
internal/stats       summaries, confidence intervals, Welch's t-test
internal/analysis    ranking, conclusions, run comparison
internal/report      table, CSV and JSON output
internal/history     saved runs
internal/dnstest     fake resolvers for tests
data                 built-in resolver and domain lists
```

The engine has no UI dependencies. The app and the CLI are both thin layers over `bench.Start`, which streams events and offers live snapshots, so the UI toolkit could be replaced without touching the measurements.

## Roadmap

- **Custom list builder:** screen thousands of public resolvers to find the best ones for your location.
- **Release packaging:** signed installers for Windows and macOS, and Linux packages.

## License

Querymark is free software under the [GNU Affero General Public License v3.0](LICENSE) (bundled Geist fonts under [SIL OFL 1.1](internal/gui/fonts/Geist-OFL.txt)).

It is an independent project, inspired by Steve Gibson's [DNS Benchmark](https://www.grc.com/dns/benchmark.htm) from GRC, and is not affiliated with GRC.
