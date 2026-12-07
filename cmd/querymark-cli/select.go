package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/sysdns"
)

var errHelp = flag.ErrHelp

// multiFlag collects a repeatable string flag.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(s string) error { *m = append(*m, s); return nil }

// selection holds the flags that choose which resolvers to test. Both run
// and list use it.
type selection struct {
	protocols string
	add       multiFlag
	lists     multiFlag
	noBuiltin bool
	noSystem  bool
}

func (s *selection) register(fs *flag.FlagSet) {
	fs.StringVar(&s.protocols, "protocols", "udp4,udp6,dot,doh,doq",
		"comma-separated `protocols` to test: udp4, udp6, dot, doh, doq")
	fs.Var(&s.add, "add", "add a resolver `spec` such as 9.9.9.9, tls://dns.quad9.net or\nhttps://dns.google/dns-query (repeatable)")
	fs.Var(&s.lists, "list", "add the resolvers listed in `file`, one spec per line; GRC DNS\nBenchmark .INI files work (repeatable)")
	fs.BoolVar(&s.noBuiltin, "no-builtin", false, "do not test the built-in resolver list")
	fs.BoolVar(&s.noSystem, "no-system", false, "do not test this system's own resolvers")
}

// resolvers assembles the resolvers to test: the system's first, then the
// built-in list, then any lists and specs given, filtered by protocol.
func (s *selection) resolvers(stderr io.Writer) ([]resolver.Resolver, error) {
	var protos []resolver.Protocol
	for _, p := range strings.Split(s.protocols, ",") {
		if strings.TrimSpace(p) == "" {
			continue
		}
		proto, err := resolver.ParseProtocol(p)
		if err != nil {
			return nil, exitf(exitUsage, "%v", err)
		}
		protos = append(protos, proto)
	}

	var list []resolver.Resolver
	if !s.noSystem {
		addrs, err := sysdns.Servers()
		if err != nil {
			fmt.Fprintf(stderr, "warning: cannot read the system's DNS resolvers: %v\n", err)
		}
		for _, ip := range addrs {
			r := resolver.Plain(ip)
			r.System = true
			list = append(list, r)
		}
	}
	if !s.noBuiltin {
		list = resolver.Merge(list, resolver.Builtin()...)
	}
	for _, path := range s.lists {
		rs, warnings, err := resolver.LoadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, exitf(exitFileNotFound, "resolver list %s does not exist", path)
		}
		if err != nil {
			return nil, err
		}
		for _, w := range warnings {
			fmt.Fprintf(stderr, "warning: %s\n", w)
		}
		if len(rs) == 0 {
			return nil, exitf(exitEmptyFile, "%s lists no resolvers", path)
		}
		list = resolver.Merge(list, rs...)
	}
	for _, spec := range s.add {
		r, err := resolver.ParseSpec(spec)
		if err != nil {
			return nil, exitf(exitUsage, "%v", err)
		}
		list = resolver.Merge(list, r)
	}
	list = resolver.Filter(list, protos)
	if len(list) == 0 {
		return nil, exitf(exitNoResolvers, "no resolvers to test")
	}
	return list, nil
}
