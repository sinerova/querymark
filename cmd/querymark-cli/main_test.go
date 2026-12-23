package main

import (
	"bytes"
	"encoding/csv"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/dnstest"
)

func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = runMain(args, &out, &errOut)
	return code, out.String(), errOut.String()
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
	}
	for _, c := range cases {
		if code, _, stderr := run(t, c.args...); code != c.code {
			t.Errorf("%v: exit %d, want %d (stderr: %s)", c.args, code, c.code, stderr)
		}
	}
}

// TestRunOffline benchmarks two fake resolvers end to end through the CLI.
func TestRunOffline(t *testing.T) {
	known := map[string]netip.Addr{"a.test": netip.MustParseAddr("192.0.2.1")}
	fast := &dnstest.Resolver{Latency: 2 * time.Millisecond, Known: known}
	slow := &dnstest.Resolver{Latency: 20 * time.Millisecond, Known: known}
	domains := filepath.Join(t.TempDir(), "domains.txt")
	if err := os.WriteFile(domains, []byte("a.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The report replaces an older, longer one.
	out := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(out, bytes.Repeat([]byte("older,report\n"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	slowAddr, fastAddr := dnstest.UDP(t, slow.Handle).String(), dnstest.UDP(t, fast.Handle).String()
	code, stdout, stderr := run(t, "run",
		"-no-builtin", "-no-system", "-no-save", "-quiet",
		"-add", slowAddr, "-add", fastAddr,
		"-domains", domains, "-rounds", "5", "-interval", "3ms", "-timeout", "300ms",
		"-format", "csv", "-out", out)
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
	for _, k := range []string{"APPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, "")
	}
	works := &dnstest.Resolver{Known: map[string]netip.Addr{"a.test": netip.MustParseAddr("192.0.2.1")}}
	domains := filepath.Join(t.TempDir(), "domains.txt")
	if err := os.WriteFile(domains, []byte("a.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run(t, "run", "-no-builtin", "-no-system", "-quiet",
		"-add", dnstest.UDP(t, works.Handle).String(), "-domains", domains, "-rounds", "1", "-timeout", "300ms")
	if code != exitOK || !strings.HasPrefix(stdout, "Querymark dev: ") || !strings.Contains(stderr, "warning: could not save the run") {
		t.Errorf("exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}
