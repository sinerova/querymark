# Working on Querymark

`README.md` describes the project's layout and how to build it.

## Running Go on Linux

Run every Go command through `tools/dev/run`:

```sh
tools/dev/run go test ./internal/bench
```

- It has Go and Fyne's headers. Don't download a toolchain, build an image or make a build cache of your own: compiling Fyne from nothing takes minutes of every CPU.
- All worktrees share its build cache, and commands take turns. If it says it is waiting, let it wait: don't work around it. Allow for that in the command's timeout.
- For benchmarks, build the test binaries of both versions first, then run them in turn within one command, so that nothing else runs meanwhile.

On Windows, use the `run-querymark` skill.

## Checking a change

- While you work, test the packages you change.
- Leave out `-count=1`. Go runs the tests again that a change can affect, and shows the others' last result as `(cached)`. Use it only to repeat a test on purpose, such as one that fails now and then.
- Before you push, run all of it once: `tools/dev/run bash -c 'go vet ./... && go test ./...'`. Add `go test -race` for the packages you changed if they use goroutines.
- CI runs everything on Linux, Windows and macOS, and the race detector and staticcheck on Linux.
- Some tests in `internal/bench` compare times to within 3 ms. If one fails, look at the load (`uptime`) before you look for a bug.

## Worktrees

Remove your worktree and its branch once its pull request is merged.
