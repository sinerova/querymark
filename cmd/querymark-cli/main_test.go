package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/dnstest"
)

func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = runMain(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// known is what the fake resolvers know: the one popular domain that
// quickRun looks up.
var known = map[string]netip.Addr{"a.test": netip.MustParseAddr("192.0.2.1")}

// quickRun runs a short benchmark with flags, which name the resolvers.
func quickRun(t *testing.T, flags ...string) (code int, stdout, stderr string) {
	t.Helper()
	domains := filepath.Join(t.TempDir(), "domains.txt")
	if err := os.WriteFile(domains, []byte("a.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return run(t, append([]string{"run", "-no-builtin", "-no-system", "-quiet", "-domains", domains,
		"-rounds", "5", "-interval", "3ms", "-timeout", "300ms"}, flags...)...)
}

func TestExitCodes(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.ini")
	empty := filepath.Join(t.TempDir(), "empty.ini")
	if err := os.WriteFile(empty, []byte("; nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		args []string
		code int
	}{
		{nil, exitUsage},
		{[]string{"bogus"}, exitUsage},
		{[]string{"version"}, exitOK},
		{[]string{"run", "-h"}, exitOK},
		{[]string{"run", "-format", "xml"}, exitUsage},
		{[]string{"run", "-protocols", "carrier-pigeon"}, exitUsage},
		{[]string{"run", "-add", "not a resolver"}, exitUsage},
		{[]string{"run", "-list", missing}, exitFileNotFound},
		{[]string{"run", "-list", empty}, exitEmptyFile},
		{[]string{"run", "-no-builtin", "-no-system"}, exitNoResolvers},
		{[]string{"list", "-no-builtin", "-no-system", "-add", "quic://dns.adguard-dns.com"}, exitOK},
		{[]string{"run", "extra"}, exitUsage},
		{[]string{"list", "extra"}, exitUsage},
		{[]string{"sysdns", "extra"}, exitUsage},
		{[]string{"history", "extra"}, exitUsage},
		{[]string{"compare", "a", "b", "extra"}, exitUsage},
		{[]string{"compare", "-format", "xml"}, exitUsage},
	}
	for _, c := range cases {
		if code, _, stderr := run(t, c.args...); code != c.code {
			t.Errorf("%v: exit %d, want %d (stderr: %s)", c.args, code, c.code, stderr)
		}
	}
}

// TestRunOffline benchmarks two fake resolvers end to end through the CLI.
func TestRunOffline(t *testing.T) {
	fast := &dnstest.Resolver{Latency: 2 * time.Millisecond, Known: known}
	slow := &dnstest.Resolver{Latency: 20 * time.Millisecond, Known: known}
	// The report replaces an older, longer one.
	out := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(out, bytes.Repeat([]byte("older,report\n"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	slowAddr, fastAddr := dnstest.UDP(t, slow.Handle).String(), dnstest.UDP(t, fast.Handle).String()
	code, stdout, stderr := quickRun(t, "-add", slowAddr, "-add", fastAddr, "-no-save", "-format", "csv", "-out", out)
	if code != exitOK {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("with -out, stdout should be empty, got %q", stdout)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d CSV rows, want 3", len(rows))
	}
	// The fast resolver is ranked first.
	if rows[1][0] != "1" || rows[1][2] != fastAddr || rows[2][0] != "2" || rows[2][2] != slowAddr {
		t.Errorf("rows = %v", rows[1:])
	}
}

// TestNothingUsable checks a run that finds no resolver to measure says what
// is wrong with each, and leaves an older report alone.
func TestNothingUsable(t *testing.T) {
	const older = "an older report\n"
	out := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(out, []byte(older), 0o644); err != nil {
		t.Fatal(err)
	}
	refuses := dnstest.UDP(t, (&dnstest.Resolver{Refuse: true}).Handle).String()
	code, _, stderr := run(t, "run", "-no-builtin", "-no-system", "-no-save", "-quiet",
		"-add", refuses, "-timeout", "300ms", "-out", out)
	if code != exitNoConnectivity || !strings.Contains(stderr, refuses+"  DNS queries are being actively refused.") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != older {
		t.Errorf("the older report is now %q (%v)", b, err)
	}
}

// TestHistoryUnavailable checks a run that cannot be saved still reports,
// and says it was not saved.
func TestHistoryUnavailable(t *testing.T) {
	saveRunsIn(t, "")
	works := &dnstest.Resolver{Known: known}
	code, stdout, stderr := quickRun(t, "-add", dnstest.UDP(t, works.Handle).String())
	if code != exitOK || !strings.HasPrefix(stdout, "Querymark dev: ") || !strings.Contains(stderr, "warning: could not save the run") {
		t.Errorf("exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}

// saveRunsIn has the CLI save runs under dir, not among the user's own.
func saveRunsIn(t *testing.T, dir string) {
	for _, k := range []string{"APPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, dir)
	}
}

// TestHistoryAndCompare checks that runs are saved and listed, newest
// first, and that compare takes the last two unless told otherwise.
func TestHistoryAndCompare(t *testing.T) {
	home := t.TempDir()
	saveRunsIn(t, home)
	if code, stdout, stderr := run(t, "history"); code != exitOK || !strings.HasPrefix(stdout, "No saved runs in "+home) {
		t.Errorf("nothing saved: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if code, stdout, stderr := run(t, "compare"); code != exitFileNotFound || stdout != "" || stderr == "" {
		t.Errorf("nothing to compare: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	// One resolver, much slower in the second run.
	var slow atomic.Bool
	res := &dnstest.Resolver{Known: known}
	addr := dnstest.UDP(t, func(q []byte) []byte {
		if slow.Load() {
			time.Sleep(40 * time.Millisecond)
		}
		return res.Handle(q)
	}).String()
	for _, s := range []bool{false, true} {
		slow.Store(s)
		if code, _, stderr := quickRun(t, "-add", addr); code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
	}
	code, stdout, stderr := run(t, "history")
	var ids []string
	for _, line := range strings.Split(stdout, "\n") {
		if f := strings.Fields(line); len(f) == 6 && f[5] == addr { // the fastest, and only, resolver
			ids = append(ids, f[0])
		}
	}
	if code != exitOK || len(ids) != 2 || ids[0] <= ids[1] {
		t.Fatalf("exit %d, runs %q\nstdout: %s\nstderr: %s", code, ids, stdout, stderr)
	}

	for _, c := range []struct {
		args   []string
		change float64 // which way the resolver's time went
	}{
		{nil, 1},
		{[]string{ids[1]}, 1}, // with the latest
		{[]string{ids[0], ids[1]}, -1},
		{[]string{"latest", "latest~1"}, -1},
	} {
		code, stdout, stderr := run(t, append([]string{"compare", "-format", "json"}, c.args...)...)
		var deltas []analysis.Delta
		if err := json.Unmarshal([]byte(stdout), &deltas); code != exitOK || err != nil {
			t.Fatalf("compare %q: exit %d, %v, stderr %s", c.args, code, err, stderr)
		}
		if len(deltas) != 1 || deltas[0].Spec != addr || !deltas[0].Significant || deltas[0].Change*c.change < 10 {
			t.Errorf("compare %q: %+v, want a change of %v", c.args, deltas, c.change)
		}
	}
	if code, stdout, stderr := run(t, "compare"); code != exitOK || !strings.HasPrefix(stdout, "A: ") || !strings.Contains(stdout, addr) {
		t.Errorf("compare: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if code, _, stderr := run(t, "compare", "bogus"); code != exitFileNotFound || !strings.Contains(stderr, `no saved run or file "bogus"`) {
		t.Errorf("compare bogus: exit %d, stderr %q", code, stderr)
	}
}
