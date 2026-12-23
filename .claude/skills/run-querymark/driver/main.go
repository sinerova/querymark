//go:build windows

// Command driver builds Querymark's app, opens it where the user neither
// sees it nor is disturbed by it, and uses it as a person would: with the
// pointer and the keyboard. ../SKILL.md shows how.
package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const usage = `Usage: go run ./.claude/skills/run-querymark/driver <command>...

Each argument is a command; quote those with arguments of their own.

  start [-fresh] [-run] [-from <folder>]
                         build the app and open it; -fresh forgets its settings
                         and saved runs, -run starts a benchmark, and -from
                         builds another checkout, such as a worktree of main
  stop                   close the window, and say how the app ended
  texts                  list the texts in the window: height, then [across] text
  shot [-full] [name]    save a picture, in which pixels are positions;
                         -full has all of the pixels
  click <place>          a place is a position, such as 170 24, or a text, such
  move <place>           as Table; move only points at it
  wheel <x> <y> <n>      turn the wheel n notches there; up is positive
  key <key> [times]      such as down, a, shift+tab or ctrl+r
  type <text>
  wait <seconds> <text>  wait until the window has a text with this in it
  sleep <milliseconds>
  size <width> <height>  resize the window
  clip                   print what the app last copied
  slowdns                save a copy of the latest run in which your DNS is the
                         slowest, so that the app recommends other resolvers

  cli <arguments>...     run the command-line tool, on the same saved runs`

// repo is the checkout that this is run in. Everything made here goes to
// dir, in a folder that git ignores.
var repo, dir string

func main() {
	runtime.LockOSThread() // each thread has a desktop of its own
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "driver:", strings.TrimSpace(err.Error()))
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "-help", "--help"}, args[0]) {
		fmt.Println(usage)
		return nil
	}
	var err error
	if repo, err = os.Getwd(); err != nil {
		return err
	}
	for !exists(filepath.Join(repo, "cmd", "querymark", "main.go")) {
		up := filepath.Dir(repo)
		if up == repo {
			return errors.New("run it in a checkout of Querymark")
		}
		repo = up
	}
	dir = filepath.Join(repo, "dist", "driver")
	if err := makeFolders(); err != nil {
		return err
	}
	if args[0] == "cli" {
		return cli(args[1:])
	}
	for _, line := range args {
		if err := do(line); err != nil {
			return fmt.Errorf("%s: %w", line, err)
		}
	}
	return nil
}

// makeFolders makes those the app expects of a user, and one for pictures.
func makeFolders() error {
	for _, d := range []string{"AppData/Roaming", "AppData/Local", "Desktop", "Documents", "Downloads", "Music", "Pictures", "Videos", "../shots"} {
		if err := os.MkdirAll(filepath.Join(dir, "profile", d), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// do carries out one command.
func do(line string) error {
	name, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	args := strings.Fields(rest)
	numbers := func(n int) ([]float64, error) {
		if len(args) != n {
			return nil, fmt.Errorf("wants %d numbers", n)
		}
		list := make([]float64, n)
		for i, s := range args {
			var err error
			if list[i], err = strconv.ParseFloat(s, 64); err != nil {
				return nil, err
			}
		}
		return list, nil
	}
	switch name {
	case "stop", "texts", "clip", "slowdns":
		if rest != "" {
			return errors.New("it takes nothing more; each command is an argument of its own")
		}
	case "click", "move", "type":
		if rest == "" {
			return errors.New(`it wants more, inside the same quotes, such as "click Table"`)
		}
	}
	switch name {
	case "start":
		return start(args)
	case "stop":
		return stop()
	case "slowdns":
		return slowDNS()
	case "sleep":
		n, err := numbers(1)
		if err == nil {
			time.Sleep(time.Duration(n[0]) * time.Millisecond)
		}
		return err
	}

	a, err := connect()
	if err != nil {
		return err
	}
	if a.handle == 0 {
		return errors.New("the app has no window, so it seems stuck while closing; stop ends it")
	}
	if err := a.ask("/scale", &a.scale); err != nil {
		return err
	}
	switch name {
	case "texts":
		all, err := a.texts()
		show(all)
		return err
	case "shot":
		return a.shot(args)
	case "click", "move":
		x, y, err := a.place(rest)
		if err != nil {
			return err
		}
		if name == "move" {
			return a.move(x, y)
		}
		return a.click(x, y)
	case "wheel":
		n, err := numbers(3)
		if err != nil {
			return err
		}
		return a.wheel(n[0], n[1], int(n[2]))
	case "key":
		times := 1
		if len(args) == 2 {
			if times, err = strconv.Atoi(args[1]); err != nil {
				return err
			}
		} else if len(args) != 1 {
			return errors.New("wants a key, and how many times if not once")
		}
		return a.key(args[0], times)
	case "type":
		return a.text(rest)
	case "wait":
		seconds, what, _ := strings.Cut(rest, " ")
		n, err := strconv.ParseFloat(seconds, 64)
		if err != nil || what == "" {
			return errors.New("wants a number of seconds and a text")
		}
		return a.wait(time.Duration(n*float64(time.Second)), what)
	case "size":
		n, err := numbers(2)
		if err != nil {
			return err
		}
		return a.resize(n[0], n[1])
	case "clip":
		s, err := clipboard()
		if err == nil {
			fmt.Println(s)
		}
		return err
	}
	return errors.New("no such command")
}

// build compiles a package of the checkout at from to file in dir.
func build(file, from, pkg string, cgo bool, args ...string) (string, error) {
	out := filepath.Join(dir, file)
	c := exec.Command("go", append(append([]string{"build", "-o", out}, args...), pkg)...)
	c.Dir = from
	c.Env = append(os.Environ(), "CGO_ENABLED=0")
	if cgo {
		// Asked for, a missing C compiler is an error that says so.
		c.Env = append(c.Env, "CGO_ENABLED=1")
	}
	if msg, err := c.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w\n%s", err, msg)
	}
	return out, nil
}

// env is the user's environment, but with the folders for settings and
// saved runs in dir, so that theirs are left alone.
func env(more ...string) []string {
	home := filepath.Join(dir, "profile")
	more = append(more, "USERPROFILE="+home, "HOME="+home, "APPDATA="+home+`\AppData\Roaming`, "LOCALAPPDATA="+home+`\AppData\Local`)
	name := func(v string) string { n, _, _ := strings.Cut(v, "="); return strings.ToUpper(n) }
	theirs := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return slices.ContainsFunc(more, func(m string) bool { return name(m) == name(v) })
	})
	return append(theirs, more...)
}

func cli(args []string) error {
	exe, err := build("querymark-cli.exe", repo, "./cmd/querymark-cli", false)
	if err != nil {
		return err
	}
	c := exec.Command(exe, args...)
	c.Env = env()
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("querymark-cli: %w", err)
	}
	return nil
}

// app is the running app.
type app struct {
	process windows.Handle
	window
	addr string // where inapp.go answers
}

//go:embed inapp/inapp.go
var inapp []byte

// logged is the file with what the app logs. A line that starts with marker
// has what the app is found by: its process ID and addr. From start until
// the app ends, nothing else can open the file for writing, so that no
// second app is started, unseen. stop removes it, so if it is there and can
// be opened, the app ended by itself.
func logged() string { return filepath.Join(dir, "log.txt") }

const marker = "[driver] " // as in inapp.go

func openLog(how uint32) (windows.Handle, error) {
	return windows.CreateFile(windows.StringToUTF16Ptr(logged()), windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, how, windows.FILE_ATTRIBUTE_NORMAL, 0)
}

// said is what the app itself logged.
func said() string {
	b, _ := os.ReadFile(logged())
	before, after, _ := strings.Cut(string(b), marker)
	_, after, _ = strings.Cut(after, "\n")
	return before + after
}

func start(args []string) (err error) {
	options := flag.NewFlagSet("start", flag.ContinueOnError)
	options.SetOutput(io.Discard)
	fresh := options.Bool("fresh", false, "")
	run := options.Bool("run", false, "")
	from := options.String("from", repo, "")
	if err := options.Parse(args); err != nil {
		return err
	}
	if options.NArg() > 0 {
		return fmt.Errorf("no option %q", options.Arg(0))
	}
	checkout, err := filepath.Abs(*from)
	if err != nil {
		return err
	}
	log, err := openLog(windows.CREATE_ALWAYS)
	if err == windows.ERROR_SHARING_VIOLATION {
		return errors.New("the app is open already, or being started; stop it first")
	}
	if err != nil {
		return err
	}
	defer func() {
		windows.CloseHandle(log)
		if err != nil {
			os.Remove(logged())
		}
	}()
	if *fresh {
		if err := errors.Join(os.RemoveAll(filepath.Join(dir, "profile")), makeFolders()); err != nil {
			return err
		}
	}

	source, overlay := filepath.Join(dir, "inapp.txt"), filepath.Join(dir, "overlay.json")
	added, err := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(checkout, "cmd", "querymark", "zz_driver.go"): source}})
	if err != nil {
		return err
	}
	if err := errors.Join(os.WriteFile(source, inapp, 0o644), os.WriteFile(overlay, added, 0o644)); err != nil {
		return err
	}
	exe, err := build("querymark-driven.exe", checkout, "./cmd/querymark", true, "-tags", "no_emoji,driver", "-overlay", overlay, "-ldflags", "-H=windowsgui")
	if err != nil {
		return err
	}

	d, err := enter()
	if err != nil {
		return err
	}
	command := []string{exe}
	if *run {
		command = append(command, "-run")
	}
	process, err := d.start(command, env(), log)
	if err != nil {
		return err
	}
	for began := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		if ended, _ := windows.WaitForSingleObject(process, 0); ended == windows.WAIT_OBJECT_0 {
			return fmt.Errorf("it ended before its window opened\n%s", said())
		}
		if a, err := connect(); err == nil && a.handle != 0 {
			if all, err := a.texts(); err == nil && len(all) > 0 {
				break
			}
		}
		if time.Since(began) > 20*time.Second {
			kill(process)
			return fmt.Errorf("its window did not open within 20 s, so it was ended\n%s", said())
		}
	}
	time.Sleep(3 * settle) // for its first picture
	fmt.Println("the app is open")
	return nil
}

// kill ends a process that does not end by itself, and waits for that.
func kill(process windows.Handle) {
	windows.TerminateProcess(process, 1)
	windows.WaitForSingleObject(process, 5000)
}

var errNotRunning = errors.New("the app is not running; start it first")

// connect finds the app that start left running.
func connect() (*app, error) {
	switch log, err := openLog(windows.OPEN_EXISTING); err {
	case windows.ERROR_SHARING_VIOLATION: // it is running
	case windows.ERROR_FILE_NOT_FOUND:
		return nil, errNotRunning
	case nil:
		windows.CloseHandle(log)
		return nil, fmt.Errorf("the app has ended by itself; start it again\n%s", said())
	default:
		return nil, err
	}
	b, err := os.ReadFile(logged())
	if err != nil {
		return nil, err
	}
	_, line, _ := strings.Cut(string(b), marker)
	var pid uint32
	a := &app{}
	if _, err := fmt.Sscan(line, &pid, &a.addr); err != nil {
		return nil, errors.New("the app is still being started; try again when it is open")
	}
	if a.process, err = windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid); err != nil {
		return nil, err
	}
	d, err := enter()
	if err != nil {
		return nil, err
	}
	a.handle = d.find(pid)
	return a, nil
}

// get returns what inapp.go answers.
func (a *app) get(path string) ([]byte, error) {
	r, err := (&http.Client{Timeout: 10 * time.Second}).Get("http://" + a.addr + path)
	if err != nil {
		return nil, fmt.Errorf("the app does not answer: %w", err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err == nil && r.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s", bytes.TrimSpace(b))
	}
	return b, err
}

func (a *app) ask(path string, answer any) error {
	b, err := a.get(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, answer)
}

// stop closes the window as its close button does, and ends an app that
// does not end by that.
func stop() error {
	a, err := connect()
	if err == errNotRunning {
		fmt.Println("the app is not running")
		return nil
	}
	defer os.Remove(logged()) // which fails if the app is being started
	if err != nil {
		return err
	}
	began := time.Now()
	if a.handle != 0 {
		if err := a.post(wmClose, 0, 0); err != nil {
			return err
		}
	}
	if ended, _ := windows.WaitForSingleObject(a.process, 10_000); ended != windows.WAIT_OBJECT_0 {
		kill(a.process)
		return fmt.Errorf("the app was stuck: 10 s after its window was closed it was still running, so it was ended by force\n%s", said())
	}
	var code uint32
	if err := windows.GetExitCodeProcess(a.process, &code); err != nil {
		return err
	}
	fmt.Printf("the app ended after %v, with exit code %d\n", time.Since(began).Round(10*time.Millisecond), code)
	if s := said(); s != "" {
		fmt.Printf("it logged:\n%s", s)
	}
	if code != 0 {
		return errors.New("that is a crash")
	}
	return nil
}

// text is a text in the window: see inapp.go.
type text struct {
	Layer int
	X, Y  float64
	Text  string
}

func (a *app) texts() (all []text, err error) {
	return all, a.ask("/texts", &all)
}

// show prints texts laid out in lines as they are in the window.
func show(all []text) {
	const sameLine = 4
	slices.SortStableFunc(all, func(a, b text) int {
		return cmp.Or(cmp.Compare(a.Layer, b.Layer), cmp.Compare(a.Y, b.Y))
	})
	for len(all) > 0 {
		first := all[0]
		n := slices.IndexFunc(all, func(t text) bool { return t.Layer != first.Layer || t.Y > first.Y+sameLine })
		if n < 0 {
			n = len(all)
		}
		line := all[:n]
		slices.SortStableFunc(line, func(a, b text) int { return cmp.Compare(a.X, b.X) })
		fmt.Printf("%4.0f ", first.Y)
		for _, t := range line {
			fmt.Printf(" [%.0f] %s", t.X, t.Text)
		}
		fmt.Println()
		if all = all[n:]; len(all) > 0 && all[0].Layer != first.Layer {
			fmt.Println("--- open over that, and taking the clicks:")
		}
	}
}

// place is the position that s gives, or that of the text it names.
func (a *app) place(s string) (x, y float64, err error) {
	if n, _ := fmt.Sscanf(s+"\n", "%f %f\n", &x, &y); n == 2 {
		return x, y, nil
	}
	all, err := a.texts()
	if err != nil {
		return 0, 0, err
	}
	top := 0
	for _, t := range all {
		top = max(top, t.Layer)
	}
	pick := func(same func(string) bool) (some []text) {
		for _, t := range all {
			if t.Layer == top && same(t.Text) {
				some = append(some, t)
			}
		}
		return some
	}
	some := pick(func(t string) bool { return t == s })
	if len(some) == 0 {
		some = pick(func(t string) bool { return has(t, s) })
	}
	if len(some) == 1 {
		return some[0].X, some[0].Y, nil
	}
	if len(some) == 0 {
		return 0, 0, errors.New("there is no such text")
	}
	at := ""
	for _, t := range some {
		at += fmt.Sprintf("\n  %.0f %.0f  %s", t.X, t.Y, t.Text)
	}
	return 0, 0, fmt.Errorf("that is in several places, so give one of these positions:%s", at)
}

func has(text, part string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(part))
}

func (a *app) wait(limit time.Duration, what string) error {
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		all, err := a.texts()
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(all, func(t text) bool { return has(t.Text, what) }); i >= 0 {
			fmt.Printf("after %.1f s: %s\n", time.Since(began).Seconds(), all[i].Text)
			return nil
		}
		if time.Since(began) > limit {
			return errors.New("it did not appear in time")
		}
	}
}

func (a *app) shot(args []string) error {
	path, name := "/shot", "shot"
	for _, arg := range args {
		if arg == "-full" {
			path += "?full"
		} else {
			name = arg
		}
	}
	b, err := a.get(path)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "shots", strings.TrimSuffix(name, ".png")+".png")
	if err := os.WriteFile(file, b, 0o644); err != nil {
		return err
	}
	fmt.Println(file)
	return nil
}

// slowDNS saves a copy of the latest run with its slowest resolver as the
// user's own. The app compares the others with that one, and in real runs
// a resolver on the local network beats them all.
func slowDNS() error {
	runs, _ := filepath.Glob(filepath.Join(dir, `profile\AppData\Roaming\querymark\runs\2*.json`))
	if len(runs) == 0 {
		return errors.New("there is no saved run to copy; make one, such as with: cli run -rounds 5")
	}
	b, err := os.ReadFile(slices.Max(runs)) // they are named after the time
	if err != nil {
		return err
	}
	// Read only what is needed here, and keep the rest as it is.
	var doc, result map[string]json.RawMessage
	var results []map[string]json.RawMessage
	var started, finished time.Time
	if err := errors.Join(json.Unmarshal(b, &doc), json.Unmarshal(doc["result"], &result), json.Unmarshal(result["results"], &results),
		json.Unmarshal(result["started"], &started), json.Unmarshal(result["finished"], &finished)); err != nil {
		return err
	}
	resolvers := make([]map[string]any, len(results))
	slowest, worst := -1, 0.0
	for i, r := range results {
		var cached struct{ Mean float64 }
		if err := errors.Join(json.Unmarshal(r["resolver"], &resolvers[i]), json.Unmarshal(r["cached"], &cached)); err != nil {
			return err
		}
		delete(resolvers[i], "system")
		if cached.Mean > worst {
			slowest, worst = i, cached.Mean
		}
	}
	if slowest < 0 {
		return errors.New("the latest run measured no resolver")
	}
	resolvers[slowest]["system"] = true
	for i, r := range results {
		r["resolver"], _ = json.Marshal(resolvers[i])
	}
	now := time.Now()
	result["results"], _ = json.Marshal(results)
	result["started"], _ = json.Marshal(now)
	result["finished"], _ = json.Marshal(now.Add(finished.Sub(started)))
	doc["result"], _ = json.Marshal(result)
	b, err = json.Marshal(doc)
	if err != nil {
		return err
	}
	fmt.Printf("saved a run in which your DNS is %v, at %.0f ms\n", resolvers[slowest]["ip"], worst)
	return os.WriteFile(filepath.Join(filepath.Dir(runs[0]), now.UTC().Format("2006-01-02T15-04-05Z")+".json"), b, 0o644)
}
