---
name: run-querymark
description: Build, run, test and drive Querymark on Windows. Use when asked to start or run the desktop app or the command-line tool, to take a screenshot of the app, to click through it or check a change in its real window, to compare it before and after a change, to run a benchmark, or to run the tests.
---

Querymark is a DNS benchmark in Go: a desktop app made with Fyne (`cmd/querymark`) and a command-line tool (`cmd/querymark-cli`). Drive both with `.claude/skills/run-querymark/driver`, a program that builds the app, opens its real window, clicks and types in it, lists the texts in it and saves pictures of it.

The window opens on a desktop of its own, with a pointer, keyboard focus and clipboard of its own, and the app gets its own settings and saved runs. The user sees nothing of it and can go on working. Don't start the app in any other way: that takes over their screen and uses their saved runs.

Run everything from the root of the repository, in PowerShell or Bash. The driver is for Windows only.

## Prerequisites

Go 1.27 or later and, for the app, GCC, because Fyne needs cgo. The winget packages `GoLang.Go` and `BrechtSanders.WinLibs.POSIX.UCRT` work.

```sh
go version
gcc --version
```

## Run (agent path)

```sh
go run ./.claude/skills/run-querymark/driver cli run -quiet -rounds 5 -protocols udp4
go run ./.claude/skills/run-querymark/driver start texts "shot chart"
go run ./.claude/skills/run-querymark/driver "click Table" "click 300 324" "key down 3" "shot table"
go run ./.claude/skills/run-querymark/driver stop
```

The first line makes a saved run, in 6 s, because the app opens on an empty page without one. The app then stays open, unseen, until `stop`: always finish with that. After changing code, `stop start` builds and opens it again.

**The first `start` compiles Fyne, which took over 3 minutes: give that call a timeout of 10 minutes.** Later ones take a few seconds.

Each argument is a command, so quote those with arguments of their own, and only those: `stop start`, but `"click Table"`. The first one that fails ends the call, with exit code 1.

| command | what it does |
|---|---|
| `start` | build the app and open it |
| `stop` | close the window, and print the app's exit code and what it logged |
| `texts` | list the texts in the window, by line: height, then `[across] text` |
| `shot [-full] [name]` | save a picture in which a pixel is a position to click; `-full` is sharper, for details |
| `click <place>`, `move <place>` | click or hover; a place is a position (`170 24`) or a text in the window (`Table`) |
| `wheel <x> <y> <n>` | scroll there by n notches, down if negative |
| `key <key> [times]` | press a key: `down`, `tab`, `enter`, `esc`, `a`, `shift+tab`, `ctrl+r` |
| `type <text>` | type where the keyboard focus is |
| `wait <seconds> <text>` | wait until a text with this in it is in the window |
| `sleep <ms>`, `size <width> <height>` | pause; resize the window |
| `clip` | print what the app last copied |
| `cli <arguments>` | run the command-line tool, on the same saved runs as the app |

Pictures go to `dist/driver/shots/<name>.png`. **Look at them.** Git ignores `dist`. What the app logs is in `dist/driver/log.txt` while it is open, and `stop` prints it.

### Getting to a state

| to see | use |
|---|---|
| a page | `"key ctrl+1"` to `"key ctrl+5"`: Chart, Table, Findings, Resolvers, History |
| the app recommending other resolvers | `slowdns` before `start`: it saves a copy of the latest run in which your DNS is the slowest |
| a first launch, without saved runs | `"start -fresh"` |
| a run underway | `"key ctrl+r" "wait 60 Phase 3" "shot running"`, and `"key ctrl+r"` again to stop it |
| light or dark | `"click Settings" "click Light" "click Save"` |
| an exported report | `"click Export" "click Report as text" "click Save"` saves one in `dist/driver/profile` |

### Before and after a change

`-from` opens another checkout, on the same saved runs. Take the same steps in both, to where the change shows:

```sh
git worktree add --detach dist/before origin/main
go run ./.claude/skills/run-querymark/driver "start -from dist/before" "key ctrl+2" "shot before" stop start "key ctrl+2" "shot after" stop
git worktree remove --force dist/before
```

### The engine alone

For a change to the benchmark itself, use the command-line tool. This takes a second, and asks two public servers and this computer's own DNS:

```sh
go run ./.claude/skills/run-querymark/driver cli run -quiet -rounds 5 -no-builtin -add 9.9.9.9 -add 1.1.1.1
go run ./.claude/skills/run-querymark/driver cli compare
```

`compare` compares the last two runs. `cli -h` lists the other commands.

## Run (human path)

See "Build from source" in `README.md`.

## Test

```sh
go vet ./...
go test ./...
```

The tests take 21 s, and use fake resolvers on this computer. CI runs these too, on Linux:

```sh
go test -race ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
```

`./...` leaves out the driver, so check a change to it by its path:

```sh
go vet ./.claude/skills/run-querymark/driver
```

## Gotchas

- **Runs made while the app is open don't show up.** It reads saved runs only when it starts, so use `cli run` and `slowdns` before `start`.
- **A real run may never make the app recommend anything.** Where the router answers DNS, as here, it beats every public resolver. Use `slowdns`.
- **Many resolvers without an answer are no bug.** Networks often block IPv6 and encrypted DNS. A full run measured 42 of 95 here.
- **Rows out of order during a run are no bug.** The chart sorts them again only every 2 s, so that they don't jump about.
- **Runs ask real public servers**, up to 95 of them. Keep `-rounds` low, and don't run in a loop.
- **`texts`, `click` and `wait` know only what is in view.** Scroll with `wheel`. Shortened texts are listed as drawn, with their "…", and wrapped ones line by line.
- **`click History` fails on the History page**, and `click Resolvers` on its own, since the heading says the same. Use `key ctrl+5` and `key ctrl+4`.
- **Arrow keys do nothing right after clicking a tab.** Click a row first.
- **A row on the History page reacts late to a click**, because it takes double clicks as well. Put `"sleep 400"` before `"click Load run"`.
- **Escape closes Settings and menus, but not message boxes.** Use `click OK`.
- **`gofmt -l .` lists files nobody touched**, because git checks them out with Windows line endings. In Bash, this shows only what CI would complain about:

  ```sh
  git ls-files -co --exclude-standard '*.go' | while read -r f; do tr -d '\r' <"$f" | gofmt -d; done
  ```

## Troubleshooting

- **`go` or `gcc` is not found, or `cgo: C compiler "gcc" not found`, though they are installed**: the shell is older than the installation. In PowerShell:

  ```powershell
  $env:PATH = [Environment]::GetEnvironmentVariable('PATH', 'Machine') + ';' + [Environment]::GetEnvironmentVariable('PATH', 'User')
  ```

- **`the app has ended by itself`**: it crashed. The panic follows, from its log.
- **`the app does not answer`**: it hangs. `stop` ends it by force after 10 s.
- **`the app is open already`**, though you didn't open it: an earlier call did, perhaps one that was cut off. `stop` closes it.
- **`that is in several places`**: click one of the positions listed.
