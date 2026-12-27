package oidc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	defaultHTTPTimeout = 10 * time.Second
	maxResponseBytes   = 1 << 20 // 1 MiB
)

var (
	imdsIPv6Prefix = netip.MustParsePrefix("fd00:ec2::/32")
	zeroNetPrefix  = netip.MustParsePrefix("0.0.0.0/8")
)

// ValidateEndpointURL enforces strict URL hygiene for OIDC issuer and discovery
// endpoints: https-only (except loopback http in unit tests), no userinfo,
// query, or fragment.
func ValidateEndpointURL(rawURL string, allowLoopbackHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return err
	}
	if u.Host == "" {
		return fmt.Errorf("host is required")
	}
	if u.User != nil {
		return fmt.Errorf("userinfo is not allowed")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("query and fragment are not allowed")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowLoopbackHTTP && isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("https scheme is required")
	default:
		return fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
}

// ValidateVerificationURL ensures device verification URLs returned by an IdP
// cannot smuggle javascript:, data:, or non-HTTP(S) schemes into the browser.
func ValidateVerificationURL(rawURL string, allowLoopbackHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return err
	}
	if u.Host == "" || u.User != nil {
		return fmt.Errorf("invalid verification URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowLoopbackHTTP && isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("verification URL must use https")
	default:
		return fmt.Errorf("verification URL must use https")
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// NewHTTPClient builds an SSRF-hardened HTTP client that validates resolved IPs
// at dial time (blocking DNS rebinding, IMDS/link-local, multicast, and by
// default private/loopback addresses) and disables all HTTP redirects.
func NewHTTPClient(allowPrivateNetwork bool, allowLoopbackForTests bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 nil, // prevent proxy bypass of dial-time IP checks
		DialContext:           safeDialContext(dialer, allowPrivateNetwork, allowLoopbackForTests),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   defaultHTTPTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func safeDialContext(dialer *net.Dialer, allowPrivate, allowLoopback bool) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid target address: %w", err)
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("resolve %q: %w", host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP addresses resolved for %q", host)
		}
		var dialErr error
		for _, ip := range ips {
			ip = ip.Unmap()
			if err := checkTargetIP(ip, allowPrivate, allowLoopback); err != nil {
				return nil, fmt.Errorf("blocked OIDC target %q (%s): %w", host, ip.String(), err)
			}
		}
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			dialErr = err
		}
		return nil, dialErr
	}
}

func checkTargetIP(ip netip.Addr, allowPrivate, allowLoopback bool) error {
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return fmt.Errorf("disallowed address class")
	}
	if ip.Is4() && zeroNetPrefix.Contains(ip) {
		return fmt.Errorf("disallowed unspecified IPv4 range")
	}
	if ip.Is6() && imdsIPv6Prefix.Contains(ip) {
		return fmt.Errorf("disallowed cloud metadata IPv6 range")
	}
	if ip.IsLoopback() {
		if allowLoopback {
			return nil
		}
		return fmt.Errorf("loopback address is disallowed")
	}
	if ip.IsPrivate() {
		if allowPrivate {
			return nil
		}
		return fmt.Errorf("private network address is disallowed (enable allowPrivateNetwork to permit LAN IdPs)")
	}
	return nil
}

func readBoundedJSON(resp *http.Response, dst any) ([]byte, error) {
	limited := io.LimitReader(resp.Body, maxResponseBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxResponseBytes {
		return nil, fmt.Errorf("OIDC response exceeded %d bytes", maxResponseBytes)
	}
	if dst != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, dst); err != nil {
			return raw, err
		}
	}
	return raw, nil
}

func isJSONContentType(header string) bool {
	ct := strings.ToLower(strings.TrimSpace(header))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	return ct == "application/json" || strings.HasSuffix(ct, "+json")
}
