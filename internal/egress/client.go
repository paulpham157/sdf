package egress

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const logsPath = "/v1/logs"

// ErrRefusedAddress is a dial to an address the client must not reach.
var ErrRefusedAddress = errors.New("egress: refused address")

// Client posts to one configured server.
type Client struct {
	// Target is the server's /v1/logs URL.
	Target *url.URL
	// Remote reports that Target is off this machine.
	Remote bool
	HTTP   *http.Client
}

// New validates cfg and builds its client. A server off this machine
// needs https. Plain http is accepted only for the literal hosts
// 127.0.0.1 and [::1], after MapLocalhost.
func New(cfg Config, timeout time.Duration) (*Client, error) {
	target, err := url.Parse(cfg.ServerURL)
	if err != nil {
		return nil, errors.New("egress: server URL does not parse")
	}
	if target.Hostname() == "" || target.User != nil || target.Opaque != "" {
		return nil, errors.New("egress: server URL needs a host and no userinfo")
	}
	MapLocalhost(target)
	host := target.Hostname()
	remote := host != "127.0.0.1" && host != "::1"
	switch {
	case target.Scheme == "https":
	case target.Scheme == "http" && !remote:
	default:
		return nil, errors.New("egress: server URL must use https")
	}
	if addr, err := netip.ParseAddr(host); err == nil && remote && refused(addr) {
		return nil, ErrRefusedAddress
	}
	target.Path = strings.TrimSuffix(target.Path, "/")
	if !strings.HasSuffix(target.Path, logsPath) {
		target.Path += logsPath
	}
	target.RawPath = ""
	target.Fragment, target.RawFragment = "", ""

	dialer := &net.Dialer{Timeout: timeout}
	if remote {
		// Control sees the resolved address just before connect, so a
		// name cannot pass a check and then resolve elsewhere.
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || refused(ap.Addr()) {
				return ErrRefusedAddress
			}
			return nil
		}
	}
	transport := &http.Transport{
		// A proxy would resolve the name itself and skip the dial check.
		Proxy:               nil,
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: timeout,
	}
	if target.Scheme == "https" {
		if transport.TLSClientConfig, err = TLSConfig(cfg); err != nil {
			return nil, err
		}
	}
	return &Client{Target: target, Remote: remote, HTTP: &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

// MapLocalhost rewrites a plain http localhost host to 127.0.0.1 without
// resolving it.
func MapLocalhost(u *url.URL) {
	if u.Scheme != "http" || !strings.EqualFold(u.Hostname(), "localhost") {
		return
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort("127.0.0.1", port)
	} else {
		u.Host = "127.0.0.1"
	}
}

// Close releases idle connections.
func (c *Client) Close() { c.HTTP.CloseIdleConnections() }

// metadataAddrs are cloud metadata services outside the link-local range.
var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("100.100.100.200"),
}

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// refused reports loopback, link-local (169.254.169.254 among them),
// unspecified, multicast, and cloud metadata addresses.
func refused(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	if nat64.Contains(addr) {
		b := addr.As16()
		addr = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !addr.IsGlobalUnicast() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return true
	}
	if addr.Is4() && addr.As4()[0] == 0 {
		return true
	}
	for _, m := range metadataAddrs {
		if addr == m {
			return true
		}
	}
	return false
}

// TLSConfig is TLS 1.2 or newer with the CA and pin of cfg.
func TLSConfig(cfg Config) (*tls.Config, error) {
	out := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.CAFile != "" {
		path := cfg.CAFile
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			path = filepath.Join(home, rest)
		}
		if !filepath.IsAbs(path) {
			return nil, errors.New("egress: CA file path must be absolute")
		}
		pem, err := readLimited(path, 4<<20)
		if err != nil {
			return nil, err
		}
		out.RootCAs = x509.NewCertPool()
		if !out.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("egress: %s holds no PEM certificate", path)
		}
	}
	if cfg.SPKIPin != "" {
		pin, err := base64.StdEncoding.DecodeString(cfg.SPKIPin)
		if err != nil || len(pin) != sha256.Size {
			return nil, errors.New("egress: SPKI pin must be a base64 SHA-256")
		}
		// VerifyConnection runs after the usual chain and name checks.
		out.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("egress: no server certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
			if subtle.ConstantTimeCompare(sum[:], pin) != 1 {
				return errors.New("egress: SPKI pin mismatch")
			}
			return nil
		}
	}
	return out, nil
}
