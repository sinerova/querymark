//go:build !windows && !darwin

package sysdns

import (
	"net/netip"
	"os"
	"slices"
)

// systemdStub is systemd-resolved's local stub listener.
var systemdStub = netip.MustParseAddr("127.0.0.53")

func servers() ([]netip.Addr, error) {
	addrs, err := readResolvConf("/etc/resolv.conf")
	if err != nil {
		return nil, err
	}
	// systemd-resolved: look through the stub to the real upstreams.
	if slices.Contains(addrs, systemdStub) {
		if upstream, err := readResolvConf("/run/systemd/resolve/resolv.conf"); err == nil && len(upstream) > 0 {
			addrs = upstream
		}
	}
	return clean(addrs), nil
}

func readResolvConf(path string) ([]netip.Addr, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseResolvConf(f), nil
}
