package conf

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// Verbose: the core's own log too (api.Settings.Verbose).
var Verbose bool

// ParseDialTarget parses a dial target string and returns (host, port).
// Supported forms:
//  1. Raw IPv6 without port: "200:...:..."         → (host, defPort)
//  2. Bracketed IPv6 with port: "[200:...]:9999"   → (host, 9999)
//  3. Hostname/IPv4 without port: "host"           → (host, defPort)
//  4. Hostname/IPv4 with port: "host:1234"         → (host, 1234)
//
// For IPv6 with a port, brackets are required.
func ParseDialTarget(raw string, defPort int) (string, int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, fmt.Errorf("empty dial target")
	}
	// Bracketed form (IPv6 with optional port)
	if strings.HasPrefix(s, "[") {
		// Try [addr]:port first
		if h, p, err := net.SplitHostPort(s); err == nil {
			pi, err := strconv.Atoi(p)
			if err != nil {
				return "", 0, fmt.Errorf("bad port in dial target: %v", err)
			}
			return strings.Trim(h, "[]"), pi, nil
		}
		// Just [addr] without port
		return strings.Trim(s, "[]"), defPort, nil
	}
	// host:port (IPv4 or hostname)
	if strings.Count(s, ":") == 1 && !strings.Contains(s, " ") {
		if h, p, err := net.SplitHostPort(s); err == nil {
			pi, err := strconv.Atoi(p)
			if err != nil {
				return "", 0, fmt.Errorf("bad port in dial target: %v", err)
			}
			return h, pi, nil
		}
	}
	// Raw IPv6 or bare host without port → use default port
	return strings.Trim(s, "[]"), defPort, nil
}

// HostnameOr returns the system hostname or the provided default string on failure.
// hostname is os.Hostname (a test's own fails).
var hostname = os.Hostname

func HostnameOr(def string) string {
	h, err := hostname()
	if err != nil || h == "" {
		return def
	}
	return h
}
