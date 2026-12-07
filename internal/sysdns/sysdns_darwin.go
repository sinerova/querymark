package sysdns

import (
	"bytes"
	"net/netip"
	"os"
	"os/exec"
)

func servers() ([]netip.Addr, error) {
	out, err := exec.Command("/usr/sbin/scutil", "--dns").Output()
	if err == nil {
		if addrs := clean(parseScutil(bytes.NewReader(out))); len(addrs) > 0 {
			return addrs, nil
		}
	}
	// Fall back to resolv.conf, which macOS keeps for compatibility.
	f, ferr := os.Open("/etc/resolv.conf")
	if ferr != nil {
		if err != nil {
			return nil, err
		}
		return nil, ferr
	}
	defer f.Close()
	return clean(parseResolvConf(f)), nil
}
