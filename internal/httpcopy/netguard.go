package httpcopy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

// ErrPrivateNetwork is returned when a source, a redirect or a resolved
// share link points at a loopback, private, link-local or otherwise
// internal address. s3m runs with the user's network position and AWS
// credentials nearby, so a URL from someone else must not reach the
// instance metadata service (169.254.169.254, fd00:ec2::254), localhost
// services or the internal network.
var ErrPrivateNetwork = errors.New("source address is private, loopback or link-local; refusing to connect")

// privateAddrError is ErrPrivateNetwork for one address.
type privateAddrError struct{ addr netip.Addr }

func (e *privateAddrError) Error() string {
	return ErrPrivateNetwork.Error() + " (" + e.addr.String() + ")"
}
func (e *privateAddrError) Is(target error) bool { return target == ErrPrivateNetwork }

// maxRedirects is how many redirects a source may follow.
const maxRedirects = 5

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),         // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),     // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),      // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),     // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),       // reserved, and broadcast
	netip.MustParsePrefix("fd00:ec2::254/128"), // EC2 IMDS over IPv6 (also in fc00::/7)
	netip.MustParsePrefix("fec0::/10"),         // deprecated site-local
	// IPv6 forms that carry an IPv4 address. Where that address sits, or
	// how a relay or translator on the path treats it, is not something
	// s3m can rely on, so each range is refused whole rather than
	// unwrapped. IPv4-mapped ::ffff:0:0/96 is not listed: it is IPv4
	// itself and blockedAddr checks it as IPv4.
	netip.MustParsePrefix("::/96"),           // IPv4-compatible (deprecated); also :: and ::1
	netip.MustParsePrefix("::ffff:0:0:0/96"), // SIIT IPv4-translated
	netip.MustParsePrefix("2002::/16"),       // 6to4
	netip.MustParsePrefix("2001::/32"),       // Teredo
	// NAT64 outside the well-known 64:ff9b::/96, which blockedAddr
	// unwraps first. This takes in RFC 8215 local-use 64:ff9b:1::/48,
	// whose prefix length the operator picks.
	netip.MustParsePrefix("64:ff9b::/32"),
}

// nat64 is the well-known NAT64 prefix; the low 32 bits are an IPv4 address.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// blockedAddr reports whether a must not be connected to: loopback,
// private (RFC 1918, ULA fc00::/7), link-local (169.254/16, fe80::/10),
// CGNAT, unspecified, multicast and other special-use ranges, including
// IPv4-mapped and well-known NAT64 forms of those, deprecated site-local
// (fec0::/10), and every other IPv6 range that embeds an IPv4 address
// (IPv4-compatible, SIIT, 6to4, Teredo, the rest of 64:ff9b::/32).
func blockedAddr(a netip.Addr) bool {
	a = a.Unmap()
	if a.Is6() && nat64.Contains(a) {
		b := a.As16()
		return blockedAddr(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() || a.IsMulticast() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// netPolicy decides where a source request may connect.
type netPolicy struct {
	// allowPrivate turns the address checks off (--allow-private-network).
	allowPrivate bool
	// allowAddr permits specific addresses; tests use it for their
	// loopback servers.
	allowAddr func(netip.AddrPort) bool
	// proxy picks the proxy for a request; nil means the environment
	// (HTTP_PROXY, HTTPS_PROXY, NO_PROXY).
	proxy func(*http.Request) (*url.URL, error)
}

func (p netPolicy) check(ap netip.AddrPort) error {
	if p.allowPrivate || (p.allowAddr != nil && p.allowAddr(ap)) || !blockedAddr(ap.Addr()) {
		return nil
	}
	return &privateAddrError{addr: ap.Addr()}
}

// control runs after DNS resolution, just before each connection, so a
// name that resolves to a public address for a check and to a private one
// for the connection (DNS rebinding) is still refused.
func (p netPolicy) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("unexpected dial address %q", address)
	}
	return p.check(ap)
}

// checkHost resolves u's host and checks every address. It is used when a
// proxy makes the connection, because the dialer then only sees the
// proxy. It is best effort: the proxy resolves the name again itself, so
// DNS rebinding between the two lookups is not prevented.
func (p netPolicy) checkHost(ctx context.Context, u *url.URL) error {
	if p.allowPrivate {
		return nil
	}
	port := uint16(80)
	if u.Scheme == "https" {
		port = 443
	}
	host := u.Hostname()
	if a, err := netip.ParseAddr(host); err == nil {
		return p.check(netip.AddrPortFrom(a, port))
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("could not resolve %s: %w", host, err)
	}
	for _, a := range addrs {
		if err := p.check(netip.AddrPortFrom(a, port)); err != nil {
			return err
		}
	}
	return nil
}

// guardTransport applies a netPolicy to every request and connection.
type guardTransport struct {
	base   *http.Transport
	policy netPolicy
}

// proxyDialKey marks a request that goes through a proxy. Its value is
// the proxy's host:port, the one address the dialer lets through, and
// only for a dial made on behalf of that request (http.Transport passes
// the request's context values to the dial). Every other dial is checked,
// so a direct request to the proxy's host:port (a redirect to a loopback
// proxy, or to a NO_PROXY host) is refused.
//
// Safety rests on each connection being guarded when it is created, not
// on how connections are pooled: HTTP/2 pools by host:port, so a
// connection made for one request can carry another request to the same
// host:port. A direct connection was checked by the dialer against the
// address it reached, and a proxied one carries only requests whose
// destination checkHost approved.
type proxyDialKey struct{}

func (t *guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	proxyURL, err := t.base.Proxy(req)
	if err != nil {
		return nil, err
	}
	if proxyURL != nil {
		if err := t.policy.checkHost(req.Context(), req.URL); err != nil {
			return nil, err
		}
		req = req.WithContext(context.WithValue(req.Context(), proxyDialKey{}, canonicalHostPort(proxyURL)))
	}
	return t.base.RoundTrip(req)
}

func (t *guardTransport) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	if proxyAddr, _ := ctx.Value(proxyDialKey{}).(string); proxyAddr == "" || proxyAddr != addr {
		// An address literal is checked before any socket is opened, so
		// the refusal does not depend on the host supporting its address
		// family. Control still checks every address a name resolves to.
		if ap, err := netip.ParseAddrPort(addr); err == nil {
			if err := t.policy.check(ap); err != nil {
				return nil, err
			}
		}
		d.Control = t.policy.control
	}
	return d.DialContext(ctx, network, addr)
}

func canonicalHostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// checkRedirect allows at most maxRedirects redirects, only to HTTP or
// HTTPS, and never from HTTPS back to HTTP. Each new connection is checked
// by the dialer as well.
//
// It also removes Referer, which net/http sets to the previous URL, query
// included, just before calling it: a signed download URL would otherwise
// be sent to whatever host it redirects to.
func checkRedirect(req *http.Request, via []*http.Request) error {
	req.Header.Del("Referer")
	if len(via) > maxRedirects {
		return fmt.Errorf("source stopped after %d redirects", maxRedirects)
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return errors.New("source redirected to a URL that does not use HTTP or HTTPS")
	}
	if req.URL.Scheme == "http" {
		for _, prev := range via {
			if prev.URL.Scheme == "https" {
				return errors.New("source redirected from HTTPS to HTTP; refusing the downgrade")
			}
		}
	}
	return nil
}

// guardedClient is the HTTP client for sources: no overall timeout (large
// files take hours), short connection-level timeouts, the environment's
// proxy, and the policy's address and redirect checks.
//
// With a proxy (HTTP_PROXY/HTTPS_PROXY), the dialer sees the proxy's
// address rather than the source's, so the source host is resolved and
// checked before each request instead. That check is best effort: the
// proxy resolves the name again.
func guardedClient(p netPolicy) *http.Client {
	proxy := p.proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	t := &guardTransport{policy: p}
	t.base = &http.Transport{
		Proxy:                 proxy,
		DialContext:           t.dial,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{Transport: t, CheckRedirect: checkRedirect}
}
