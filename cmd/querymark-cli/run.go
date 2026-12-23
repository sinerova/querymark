package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/sinerova/querymark/data"
	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/buildinfo"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/report"
)

func cmdRun(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var sel selection
	sel.register(flags)
	var (
		domainsFile = flags.String("domains", "", "read the popular domains for the cached and uncached tests\nfrom `file`, one per line")
		rounds      = flags.Int("rounds", bench.DefaultRounds, "times each resolver is timed per lookup kind")
		interval    = flags.Duration("interval", bench.DefaultInterval, "pause between queries; larger is gentler on the network")
		timeout     = flags.Duration("timeout", bench.DefaultTimeout, "how long to wait for each reply")
		inflight    = flags.Int("inflight", bench.DefaultMaxInFlight, "maximum concurrent queries during warm-up and measurement,\nand resolvers characterized at once")
		dnssec      = flags.Bool("dnssec", false, "also test whether resolvers validate DNSSEC")
		format      = flags.String("format", "table", "report `format`: table, csv or json")
		out         = flags.String("out", "", "write the report to `file` instead of standard output")
		quiet       = flags.Bool("quiet", false, "do not show progress")
		noSave      = flags.Bool("no-save", false, "do not save the run to the history")
	)
	flags.Usage = func() {
		fmt.Fprintf(stderr, "Usage: querymark-cli run [flags]\n\nBenchmarks this system's resolvers and the built-in list.\n\nFlags:\n")
		flags.PrintDefaults()
	}
	if err := parseFlags(flags, args, 0); err != nil {
		return err
	}
	f, err := report.ParseFormat(*format)
	if err != nil {
		return exitf(exitUsage, "%v", err)
	}
	if *rounds < 1 {
		return exitf(exitUsage, "-rounds must be at least 1")
	}

	resolvers, err := sel.resolvers(stderr)
	if err != nil {
		return err
	}
	cfg := bench.Config{
		Resolvers:   resolvers,
		Rounds:      *rounds,
		Interval:    *interval,
		Timeout:     *timeout,
		MaxInFlight: *inflight,
		DNSSEC:      *dnssec,
	}
	if *interval == 0 {
		cfg.Interval = -1 // no pacing
	}
	if *domainsFile != "" {
		b, err := os.ReadFile(*domainsFile)
		if errors.Is(err, fs.ErrNotExist) {
			return exitf(exitFileNotFound, "domain list %s does not exist", *domainsFile)
		}
		if err != nil {
			return err
		}
		if cfg.Domains = data.ParseDomains(string(b)); len(cfg.Domains) == 0 {
			return exitf(exitEmptyFile, "%s lists no domains", *domainsFile)
		}
	}

	// Open the output file before spending minutes on the benchmark, but
	// leave what it holds alone until there is a report to replace it.
	var w io.Writer = stdout
	var outFile *os.File
	if *out != "" {
		outFile, err = os.OpenFile(*out, os.O_WRONLY|os.O_CREATE, 0o666)
		if err != nil {
			return exitf(exitOutputCreate, "%v", err)
		}
		defer outFile.Close()
		w = outFile
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	run, err := bench.Start(ctx, cfg)
	if err != nil {
		return err
	}
	prog := newProgress(stderr, !*quiet && isTerminal(stderr), len(resolvers))
	for ev := range run.Events() {
		prog.handle(ev)
	}
	prog.finish()
	res, runErr := run.Wait()

	doc := report.NewDocument(buildinfo.Version(version), res)
	if runErr == nil && !*noSave {
		path, err := saveRun(doc)
		if err != nil {
			fmt.Fprintf(stderr, "warning: could not save the run: %v\n", err)
		} else if !*quiet {
			fmt.Fprintf(stderr, "Saved to history as %s\n", strings.TrimSuffix(filepath.Base(path), ".json"))
		}
	}
	// Report even a partial run: what was measured is still useful.
	if runErr == nil || len(doc.Analysis.Ranking) > 0 {
		if outFile != nil {
			if err := empty(outFile); err != nil {
				return exitf(exitOutputWrite, "%v", err)
			}
		}
		if err := report.Write(w, f, doc); err != nil {
			return exitf(exitOutputWrite, "%v", err)
		}
		if outFile != nil {
			if err := outFile.Close(); err != nil {
				return exitf(exitOutputWrite, "%v", err)
			}
			if !*quiet {
				fmt.Fprintf(stderr, "Report written to %s\n", *out)
			}
		}
	}
	switch {
	case runErr == nil:
		return nil
	case errors.Is(runErr, context.Canceled):
		return exitf(exitInterrupted, "interrupted; results are partial")
	case errors.Is(runErr, bench.ErrNoConnectivity):
		report.Unmeasured(stderr, res) // there is nothing to report but why
		fmt.Fprintln(stderr)
		return exitf(exitNoConnectivity, "%v", runErr)
	case errors.Is(runErr, bench.ErrConnectivityLost):
		return exitf(exitConnectivityLost, "%v; results are partial", runErr)
	}
	return runErr
}

// saveRun adds a run to the history, returning its path.
func saveRun(doc *report.Document) (string, error) {
	dir, err := history.Dir()
	if err != nil {
		return "", err
	}
	return history.Save(dir, doc)
}

// empty discards what f holds, if it is a regular file: a pipe or a device
// has nothing to discard.
func empty(f *os.File) error {
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return err
	}
	return f.Truncate(0)
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// progress renders a single, continuously updated status line.
type progress struct {
	w        io.Writer
	enabled  bool
	total    int
	statuses int
	unusable int
	phase    bench.Phase
	width    int
	start    time.Time
}

func newProgress(w io.Writer, enabled bool, total int) *progress {
	return &progress{w: w, enabled: enabled, total: total, start: time.Now()}
}

func (p *progress) handle(ev bench.Event) {
	switch e := ev.(type) {
	case bench.PhaseEvent:
		p.phase = e.Phase
		switch e.Phase {
		case bench.PhaseCharacterize:
			p.line(fmt.Sprintf("Checking %d resolvers...", p.total))
		case bench.PhaseWarmUp:
			p.line("Warming up resolver caches...")
		case bench.PhaseMeasure:
			p.line("Measuring...")
		}
	case bench.StatusEvent:
		if p.phase == bench.PhaseCharacterize {
			p.statuses++
			if e.Status.State != bench.StateOK {
				p.unusable++
			}
			p.line(fmt.Sprintf("Checking resolvers: %d/%d done, %d not usable", p.statuses, p.total, p.unusable))
		}
	case bench.ProgressEvent:
		var label string
		switch e.Phase {
		case bench.PhaseWarmUp:
			label = "Warming up caches"
		case bench.PhaseMeasure:
			label = "Measuring"
		default:
			return
		}
		pct := 100 * float64(e.Done) / float64(max(e.Total, 1))
		text := fmt.Sprintf("%s: %d/%d queries (%.0f%%)", label, e.Done, e.Total, pct)
		if e.Remaining > 0 {
			text += ", about " + e.Remaining.Round(time.Second).String() + " left"
		}
		p.line(text)
	}
}

func (p *progress) line(s string) {
	if !p.enabled {
		return
	}
	pad := ""
	if n := p.width - len(s); n > 0 {
		pad = strings.Repeat(" ", n)
	}
	fmt.Fprintf(p.w, "\r%s%s", s, pad)
	p.width = len(s)
}

func (p *progress) finish() {
	if !p.enabled {
		return
	}
	p.line(fmt.Sprintf("Done in %s.", time.Since(p.start).Round(time.Second)))
	fmt.Fprintln(p.w)
}
