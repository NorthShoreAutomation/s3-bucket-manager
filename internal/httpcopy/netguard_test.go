package httpcopy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

// allowOnly permits the given test servers and applies the normal rules to
// every other address.
func allowOnly(servers ...*httptest.Server) func(netip.AddrPort) bool {
	return func(a netip.AddrPort) bool {
		for _, s := range servers {
			u, _ := url.Parse(s.URL)
			if a.String() == u.Host {
				return true
			}
		}
		return false
	}
}

func okServer(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("data")) }))
	t.Cleanup(s.Close)
	return s
}

func redirectServer(t *testing.T, target string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.RedirectHandler(target, http.StatusFound))
	t.Cleanup(s.Close)
	return s
}

func TestBlockedAddresses(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "127.9.9.9", "::1", "0.0.0.0", "::", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "fe80::1", "100.64.0.1", "100.127.255.254", "fc00::1", "fd00:ec2::254", "224.0.0.1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:10.0.0.1", "64:ff9b::a9fe:a9fe", "255.255.255.255",
		// RFC 8215 local-use NAT64, with IMDS embedded at /96 and /48, and a
		// public address: the prefix length is the operator's choice, so the
		// whole /48 is refused.
		"64:ff9b:1::a9fe:a9fe", "64:ff9b:1:a9fe:a9:fe00::", "64:ff9b:1::808:808",
		// Deprecated site-local.
		"fec0::1", "feff:ffff::1",
		// IPv6 forms that embed an IPv4 address are refused as whole ranges,
		// even when the embedded address is public: IPv4-compatible ::/96,
		// SIIT IPv4-translated ::ffff:0:0:0/96, 6to4 2002::/16, Teredo
		// 2001::/32, and 64:ff9b::/32 outside the well-known /96.
		"::a9fe:a9fe", "::808:808", "::ffff:0:a9fe:a9fe", "::ffff:0:808:808",
		"2002:a9fe:a9fe::1", "2002:808:808::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", "2001::1",
		"64:ff9b:2::808:808", "64:ff9b:ffff::1", "64:ff9b:0:1::808:808"} {
		if !blockedAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s should be blocked", a)
		}
	}
	for _, a := range []string{"93.184.216.34", "8.8.8.8", "100.128.0.1", "2606:4700::1111", "64:ff9b::808:808",
		// IPv4-mapped is IPv4 itself and is checked as such; Google's
		// 2001:4860::/32 is outside Teredo.
		"::ffff:8.8.8.8", "2001:4860:4860::8888"} {
		if blockedAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s should be allowed", a)
		}
	}
}

func TestDirectPrivateURLIsRefused(t *testing.T) {
	s := okServer(t)
	_, err := Resolve(context.Background(), Options{URL: s.URL + "/f", Key: "k"})
	if !errors.Is(err, ErrPrivateNetwork) {
		t.Fatalf("err = %v, want ErrPrivateNetwork", err)
	}
	_, err = Resolve(context.Background(), Options{URL: s.URL + "/f", Key: "k", AllowPrivateNetwork: true})
	if err != nil {
		t.Fatalf("AllowPrivateNetwork: %v", err)
	}
}

func TestRedirectToPrivateAddressIsRefused(t *testing.T) {
	for _, target := range []string{"http://127.0.0.1:1/latest", "http://169.254.169.254/latest/meta-data/", "http://[::1]:1/", "http://10.0.0.1/", "http://[fd00:ec2::254]/"} {
		t.Run(target, func(t *testing.T) {
			s := redirectServer(t, target)
			client := guardedClient(netPolicy{allowAddr: allowOnly(s)})
			_, err := Resolve(context.Background(), Options{URL: s.URL + "/f", Key: "k", HTTPClient: client})
			if !errors.Is(err, ErrPrivateNetwork) {
				t.Fatalf("err = %v, want ErrPrivateNetwork", err)
			}
		})
	}
}

func TestRedirectLimits(t *testing.T) {
	t.Run("more than five", func(t *testing.T) {
		var s *httptest.Server
		hops := 0
		s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hops++
			http.Redirect(w, r, fmt.Sprintf("%s/hop%d", s.URL, hops), http.StatusFound)
		}))
		defer s.Close()
		client := guardedClient(netPolicy{allowAddr: allowOnly(s)})
		_, err := Resolve(context.Background(), Options{URL: s.URL + "/start", Key: "k", HTTPClient: client})
		if err == nil || !strings.Contains(err.Error(), "redirect") {
			t.Fatalf("err = %v, want a redirect limit error", err)
		}
		if hops != 6 {
			t.Fatalf("followed %d requests, want 6 (5 redirects)", hops)
		}
	})
	t.Run("five is fine", func(t *testing.T) {
		var s *httptest.Server
		hops := 0
		s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hops == 5 {
				_, _ = w.Write([]byte("data"))
				return
			}
			hops++
			http.Redirect(w, r, fmt.Sprintf("%s/hop%d", s.URL, hops), http.StatusFound)
		}))
		defer s.Close()
		client := guardedClient(netPolicy{allowAddr: allowOnly(s)})
		if _, err := Resolve(context.Background(), Options{URL: s.URL + "/start", Key: "k", HTTPClient: client}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("https to http", func(t *testing.T) {
		plain := okServer(t)
		tlsServer := httptest.NewTLSServer(http.RedirectHandler(plain.URL+"/f", http.StatusFound))
		defer tlsServer.Close()
		client := guardedClient(netPolicy{allowAddr: allowOnly(plain, tlsServer)})
		client.Transport.(*guardTransport).base.TLSClientConfig = tlsServer.Client().Transport.(*http.Transport).TLSClientConfig
		_, err := Resolve(context.Background(), Options{URL: tlsServer.URL + "/f", Key: "k", HTTPClient: client})
		if err == nil || !strings.Contains(err.Error(), "HTTPS to HTTP") {
			t.Fatalf("err = %v, want a downgrade error", err)
		}
	})
	t.Run("other scheme", func(t *testing.T) {
		s := redirectServer(t, "file:///etc/passwd")
		client := guardedClient(netPolicy{allowAddr: allowOnly(s)})
		_, err := Resolve(context.Background(), Options{URL: s.URL + "/f", Key: "k", HTTPClient: client})
		if err == nil || !strings.Contains(err.Error(), "HTTP or HTTPS") {
			t.Fatalf("err = %v", err)
		}
	})
}

// With a proxy, the dialer only sees the proxy's address, so the
// destination is resolved and checked before the request is sent.
func TestProxiedRequestChecksDestination(t *testing.T) {
	proxyHit := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHit = true
		_, _ = w.Write([]byte("data"))
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	client := guardedClient(netPolicy{proxy: func(*http.Request) (*url.URL, error) { return proxyURL, nil }})
	_, err := Resolve(context.Background(), Options{URL: "http://169.254.169.254/latest/meta-data/", Key: "k", HTTPClient: client})
	if !errors.Is(err, ErrPrivateNetwork) || proxyHit {
		t.Fatalf("err = %v, proxy reached = %v", err, proxyHit)
	}
	// A public destination goes through the proxy, which is itself on a
	// private address.
	client = guardedClient(netPolicy{proxy: func(*http.Request) (*url.URL, error) { return proxyURL, nil }})
	if _, err := Resolve(context.Background(), Options{URL: "http://93.184.216.34/f", Key: "k", HTTPClient: client}); err != nil || !proxyHit {
		t.Fatalf("public destination via proxy: err = %v, proxy reached = %v", err, proxyHit)
	}
}

// A proxy's address is exempt from the address check only for the
// connections made to reach the proxy. A direct request to the same
// host:port, here a redirect that the proxy policy does not proxy, is
// checked like any other destination.
func TestRedirectToProxyAddressIsRefused(t *testing.T) {
	var proxy *httptest.Server
	internalHit := false
	proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.IsAbs() && r.URL.Path == "/ok" {
			_, _ = w.Write([]byte("data"))
			return
		}
		if r.URL.IsAbs() {
			// A proxied request: send the client to the proxy's own
			// address, which it reaches without the proxy.
			http.Redirect(w, r, proxy.URL+"/internal-secret", http.StatusFound)
			return
		}
		internalHit = true
		_, _ = w.Write([]byte("INTERNAL"))
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	client := guardedClient(netPolicy{proxy: func(r *http.Request) (*url.URL, error) {
		if r.URL.Hostname() == "127.0.0.1" {
			return nil, nil // as ProxyFromEnvironment does for loopback
		}
		return proxyURL, nil
	}})
	_, err := Resolve(context.Background(), Options{URL: "http://93.184.216.34/file", Key: "k", HTTPClient: client})
	if !errors.Is(err, ErrPrivateNetwork) || internalHit {
		t.Fatalf("err = %v, internal service reached = %v", err, internalHit)
	}
	// The proxy itself still works for a public destination afterwards.
	if _, err := Resolve(context.Background(), Options{URL: "http://93.184.216.34/ok", Key: "k", HTTPClient: client}); err != nil {
		t.Fatalf("public destination via proxy: %v", err)
	}
}

// An address literal is refused before a socket is opened, so the result
// does not depend on the host's address families: on a host without IPv6,
// socket() fails before the Control hook can run.
func TestDialRefusesLiteralBeforeDialling(t *testing.T) {
	client := guardedClient(netPolicy{})
	gt := client.Transport.(*guardTransport)
	for _, addr := range []string{"127.0.0.1:1", "169.254.169.254:80", "[::1]:1", "[fd00:ec2::254]:80", "[64:ff9b::a9fe:a9fe]:80"} {
		_, err := gt.dial(context.Background(), "tcp", addr)
		var private *privateAddrError
		if !errors.As(err, &private) {
			t.Fatalf("%s: err = %v, want a private address error", addr, err)
		}
		var opErr *net.OpError
		if errors.As(err, &opErr) {
			t.Fatalf("%s: refused by the dialer (%v), want before dialling", addr, err)
		}
	}
}

func TestAllowPrivateNetworkOverridesEmbeddedIPv4Ranges(t *testing.T) {
	for _, a := range []string{"::808:808", "::ffff:0:808:808", "2002:808:808::1", "2001::1", "64:ff9b:1::808:808"} {
		ap := netip.AddrPortFrom(netip.MustParseAddr(a), 443)
		if err := (netPolicy{}).check(ap); !errors.Is(err, ErrPrivateNetwork) {
			t.Errorf("%s: err = %v, want ErrPrivateNetwork", a, err)
		}
		if err := (netPolicy{allowPrivate: true}).check(ap); err != nil {
			t.Errorf("%s with --allow-private-network: %v", a, err)
		}
	}
}

// A redirect must not tell the next host where it came from: Go copies
// the previous URL, query included, into Referer, and a signed download
// URL carries its signature there. The first request sends none either.
func TestRedirectSendsNoReferer(t *testing.T) {
	var gotFirst, gotSecond []string
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSecond = append(gotSecond, r.Header.Get("Referer"))
		_, _ = w.Write([]byte("data"))
	}))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotFirst = append(gotFirst, r.Header.Get("Referer"))
		http.Redirect(w, r, second.URL+"/file.bin", http.StatusFound)
	}))
	defer first.Close()
	client := guardedClient(netPolicy{allowAddr: allowOnly(first, second)})
	if _, err := Resolve(context.Background(), Options{URL: first.URL + "/f?X-Amz-Signature=SECRET", Key: "k", HTTPClient: client}); err != nil {
		t.Fatal(err)
	}
	if len(gotFirst) != 1 || gotFirst[0] != "" {
		t.Errorf("first request Referer = %q, want none", gotFirst)
	}
	if len(gotSecond) != 1 || gotSecond[0] != "" {
		t.Errorf("redirected request Referer = %q, want none", gotSecond)
	}
}

// A redirect whose Location does not parse is reported by its status
// only: net/http's own error quotes the raw Location, which can hold a
// signed token.
func TestMalformedRedirectHidesLocation(t *testing.T) {
	const loc = "http://bad host/file?X-Amz-Signature=SECRET"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", loc)
		w.WriteHeader(http.StatusFound)
	}))
	defer s.Close()
	clients := map[string]*http.Client{
		"guarded": guardedClient(netPolicy{allowAddr: allowOnly(s)}),
		"caller's": {Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			resp := makeResponse(http.StatusFound, "", http.Header{"Location": {loc}})
			return resp, nil
		})},
	}
	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			_, err := Resolve(context.Background(), Options{URL: s.URL + "/f", Key: "k", HTTPClient: client})
			if err == nil {
				t.Fatal("want an error")
			}
			if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "bad host") {
				t.Fatalf("error quotes the Location: %v", err)
			}
			if !strings.Contains(err.Error(), "302") || !strings.Contains(err.Error(), "invalid redirect") {
				t.Fatalf("err = %v, want the status and an invalid redirect", err)
			}
		})
	}
}
