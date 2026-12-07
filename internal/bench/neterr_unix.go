//go:build !windows

package bench

import (
	"errors"
	"syscall"
)

// describeNetErr names common socket errors in plain English.
func describeNetErr(err error) (string, bool) {
	switch {
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return "blocked by a firewall or security policy on this computer", true
	case errors.Is(err, syscall.ENETUNREACH):
		return "network unreachable (no route; for IPv6, check that IPv6 is available)", true
	case errors.Is(err, syscall.EHOSTUNREACH):
		return "host unreachable", true
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused (the service is not offered on this port)", true
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset by the server or a firewall", true
	}
	return "", false
}
