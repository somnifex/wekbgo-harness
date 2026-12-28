package docparser

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
)

const reconnectTimeout = 5 * time.Second

var errReaderChanged = errors.New("document reader closed or reconnected")

// NormalizeReaderAddress keeps configured HTTP(S) defaults for bare hostnames.
// The transport family is fixed when the process starts.
func NormalizeReaderAddress(addr, transport string) (string, string, error) {
	addr = strings.TrimSpace(addr)
	transport = strings.ToLower(strings.TrimSpace(transport))
	if transport != "https" && transport != "http" {
		transport = "grpc"
	}
	if addr == "" {
		return "", transport, nil
	}
	if transport == "grpc" {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host == "" || port == "" || strings.ContainsAny(addr, "/@?#") {
			return "", transport, errors.New("invalid docreader gRPC address")
		}
		return addr, transport, nil
	}
	if !strings.Contains(addr, "://") {
		addr = transport + "://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", transport, errors.New("invalid docreader HTTP address")
	}
	return strings.TrimRight(u.String(), "/"), u.Scheme, nil
}
