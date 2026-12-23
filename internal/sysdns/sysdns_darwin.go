package sysdns

import (
	"bytes"
	"context"
	"net/netip"
	"os"
	"os/exec"
	"time"
)

func servers() ([]netip.Addr, error) {
	// The app asks as a run starts, so a stuck scutil must not hold it up.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--dns").Output()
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
