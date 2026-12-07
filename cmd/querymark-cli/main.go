// Command querymark-cli benchmarks DNS resolvers from the command line.
//
// It measures cached, uncached and dotcom lookup times for plain DNS
// (IPv4 and IPv6), DNS over TLS, DNS over HTTPS and DNS over QUIC, checks
// each resolver for NXDOMAIN redirection, DNS rebinding protection and
// DNSSEC validation, and concludes whether any resolver is significantly
// faster than the ones the system uses.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
)

// version is set at build time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

// Exit codes. 0 to 8 match GRC's DNS Benchmark so scripts written for it
// keep working.
const (
	exitOK               = 0
	exitFileNotFound     = 1 // a resolver list or domain file does not exist
	exitEmptyFile        = 2 // a list file holds no resolvers
	exitNoResolvers      = 4 // nothing left to test
	exitNoConnectivity   = 5 // no resolver answered at the start
	exitConnectivityLost = 6 // connectivity was lost during the run
	exitOutputCreate     = 7 // the output file could not be created
	exitOutputWrite      = 8 // the output could not be written
	exitUsage            = 10
	exitFailure          = 11 // any other error
	exitInterrupted      = 130
)

// exitError carries an exit code with an error message.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func exitf(code int, format string, args ...any) error {
	return &exitError{code: code, err: fmt.Errorf(format, args...)}
}

const usage = `Querymark benchmarks DNS resolvers.

Usage:
  querymark-cli run [flags]        benchmark resolvers
  querymark-cli list [flags]       show the resolvers a run would test
  querymark-cli sysdns             show the DNS resolvers this system uses
  querymark-cli history            list saved runs
  querymark-cli compare [A] [B]    compare two runs (default: the last two)
  querymark-cli version            show version information

Run "querymark-cli <command> -h" for a command's flags.
`

func main() {
	// quic-go warns on stderr when it cannot enlarge UDP buffers. That is
	// irrelevant at the tiny rates a DNS benchmark uses.
	if os.Getenv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING") == "" {
		os.Setenv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING", "true")
	}
	os.Exit(runMain(os.Args[1:], os.Stdout, os.Stderr))
}

func runMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "run":
		err = cmdRun(rest, stdout, stderr)
	case "list":
		err = cmdList(rest, stdout, stderr)
	case "sysdns":
		err = cmdSysDNS(rest, stdout, stderr)
	case "history":
		err = cmdHistory(rest, stdout, stderr)
	case "compare":
		err = cmdCompare(rest, stdout, stderr)
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, versionString())
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprintf(stderr, "querymark-cli: unknown command %q\n\n%s", cmd, usage)
		return exitUsage
	}
	if err == nil {
		return exitOK
	}
	if errors.Is(err, errHelp) {
		return exitOK
	}
	fmt.Fprintf(stderr, "querymark-cli %s: %v\n", cmd, err)
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	return exitFailure
}

func versionString() string {
	v := version
	if info, ok := debug.ReadBuildInfo(); ok && v == "dev" {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				v += "+" + s.Value[:7]
			}
		}
	}
	return fmt.Sprintf("querymark-cli %s (%s, %s/%s)", v, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}
