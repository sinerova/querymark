package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/sysdns"
)

// parseFlags parses a subcommand's flags, which at most maxArgs arguments
// may follow. It maps -h to errHelp and other problems to a usage error.
func parseFlags(fs *flag.FlagSet, args []string, maxArgs int) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return errHelp
		}
		return exitf(exitUsage, "%v", err)
	}
	if fs.NArg() > maxArgs {
		return exitf(exitUsage, "unexpected argument %q", fs.Arg(maxArgs))
	}
	return nil
}

func cmdList(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var sel selection
	sel.register(fs)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: querymark-cli list [flags]\n\nShows the resolvers \"run\" would test with the same flags.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args, 0); err != nil {
		return err
	}
	list, err := sel.resolvers(stderr)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Name\tProto\tSpec\tSystem")
	counts := make(map[resolver.Protocol]int)
	for _, r := range list {
		sys := ""
		if r.System {
			sys = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Name, r.Protocol.Label(), r.Spec(), sys)
		counts[r.Protocol]++
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "\n%d resolvers:", len(list))
	for _, p := range resolver.AllProtocols {
		if counts[p] > 0 {
			fmt.Fprintf(stdout, " %d %s", counts[p], p.Label())
		}
	}
	fmt.Fprintln(stdout)
	return nil
}

func cmdSysDNS(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sysdns", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args, 0); err != nil {
		return err
	}
	addrs, err := sysdns.Servers()
	if err != nil {
		return err
	}
	if len(addrs) == 0 {
		return exitf(exitNoResolvers, "no DNS resolvers are configured")
	}
	for _, a := range addrs {
		fmt.Fprintln(stdout, a)
	}
	return nil
}

func cmdHistory(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args, 0); err != nil {
		return err
	}
	dir, err := history.Dir()
	if err != nil {
		return err
	}
	entries, err := history.List(dir)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Fprintf(stdout, "No saved runs in %s\n", dir)
		return nil
	}
	fmt.Fprintf(stdout, "Saved runs in %s:\n\n", dir)
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tStarted\tTested\tMeasured\tFastest")
	for _, e := range entries {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\n", e.ID, e.Started.Local().Format("2006-01-02 15:04"), e.Tested, e.Measured, e.Best)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "\nCompare runs with: querymark-cli compare <ID or latest~N> [<ID>]")
	return nil
}

func cmdCompare(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "table", "output `format`: table or json")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: querymark-cli compare [flags] [A] [B]

Compares the cached lookup times of two runs. A and B are saved run IDs
(see "history"), report files written with -format json, or latest~N.
The defaults are A = latest~1 and B = latest.

Flags:
`)
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args, 2); err != nil {
		return err
	}
	refA, refB := "latest~1", "latest"
	switch fs.NArg() {
	case 1:
		refA = fs.Arg(0)
	case 2:
		refA, refB = fs.Arg(0), fs.Arg(1)
	}
	if *format != "table" && *format != "json" {
		return exitf(exitUsage, "unknown format %q", *format)
	}
	dir, err := history.Dir()
	if err != nil {
		return err
	}
	load := func(ref string) (*report.Document, error) {
		path, err := history.Resolve(dir, ref)
		if err != nil {
			return nil, exitf(exitFileNotFound, "%v", err)
		}
		return history.Load(path)
	}
	a, err := load(refA)
	if err != nil {
		return err
	}
	b, err := load(refB)
	if err != nil {
		return err
	}
	deltas := analysis.Compare(a.Result, b.Result)
	if *format == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(deltas)
	}
	return report.CompareTable(stdout, a, b, deltas)
}
