package bench

import (
	"errors"

	"golang.org/x/sys/windows"
)

// describeNetErr names common socket errors in plain English.
func describeNetErr(err error) (string, bool) {
	var errno windows.Errno
	if !errors.As(err, &errno) {
		return "", false
	}
	switch errno {
	case windows.WSAEACCES:
		return "blocked by a firewall or security software on this computer", true
	case windows.WSAENETUNREACH:
		return "network unreachable (no route; for IPv6, check that IPv6 is available)", true
	case windows.WSAEHOSTUNREACH:
		return "host unreachable", true
	case windows.WSAECONNREFUSED:
		return "connection refused (the service is not offered on this port)", true
	case windows.WSAECONNRESET:
		return "connection reset by the server or a firewall", true
	}
	return "", false
}
