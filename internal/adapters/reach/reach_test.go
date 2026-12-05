package reach

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"screencaster/internal/domain/netpolicy"
)

// dialLog records every address the client opened a socket to.
type dialLog struct {
	mu    sync.Mutex
	addrs []string
}

func (d *dialLog) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.addrs = append(d.addrs, addr)
	d.mu.Unlock()
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

func (d *dialLog) got() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.addrs...)
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// serve starts a server on 127.0.0.1 only; the tests use no other network.
func serve(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestProbe_statusIsAResultWhateverItIs(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("the body is never needed"))
	}))
	tests := []struct {
		path       string
		wantStatus int
		wantText   string
	}{
		{"/", 200, "OK"},
		{"/missing", 404, "Not Found"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got, err := Client{}.Probe(context.Background(), mustURL(t, srv.URL+tt.path))
			if err != nil {
				t.Fatalf("Probe() error = %v", err)
			}
			if got.Status != tt.wantStatus || got.StatusText != tt.wantText || got.FinalURL != srv.URL+tt.path || got.Redirects != 0 {
				t.Errorf("Probe() = %+v, want %d %s at %s%s with no redirect", got, tt.wantStatus, tt.wantText, srv.URL, tt.path)
			}
		})
	}
}

func TestProbe_redirectsAreFollowedAndTheFinalURLLosesItsQuery(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a":
			http.Redirect(w, r, "/b?token=secret#frag", http.StatusFound)
		case "/b":
			_, _ = w.Write([]byte("ok"))
		}
	}))
	got, err := Client{}.Probe(context.Background(), mustURL(t, srv.URL+"/a"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != 200 || got.Redirects != 1 || got.FinalURL != srv.URL+"/b" {
		t.Errorf("Probe() = %+v, want 200 after 1 redirect at %s/b, with no query", got, srv.URL)
	}
}

func TestProbe_moreThanThreeRedirectsFail(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	_, err := Client{}.Probe(context.Background(), mustURL(t, srv.URL+"/"))
	if err == nil || !strings.Contains(err.Error(), "more than 3 redirects") {
		t.Errorf("Probe() error = %v, want it to name the redirect limit", err)
	}
}

// A redirect to a place the policy refuses stops before any socket is opened
// to it (the metadata address of a cloud host is the case that matters).
func TestProbe_redirectToARefusedAddressDialsNothing(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	log := &dialLog{}

	_, err := Client{Dial: log.dial}.Probe(context.Background(), mustURL(t, srv.URL+"/"))
	if !errors.Is(err, netpolicy.ErrRefused) {
		t.Fatalf("Probe() error = %v, want a policy refusal", err)
	}
	if got := log.got(); len(got) != 1 || got[0] != strings.TrimPrefix(srv.URL, "http://") {
		t.Errorf("dialled %v, want only the first server", got)
	}
}

// Name → address happens once, in the dialer, and every address must pass:
// an allowed name that resolves to a public address is refused at dial time
// (DNS rebinding).
func TestProbe_anAllowedNameResolvingToAPublicAddressIsRefusedAtDial(t *testing.T) {
	log := &dialLog{}
	c := Client{
		Dial: log.dial,
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		},
	}
	_, err := c.Probe(context.Background(), mustURL(t, "http://localhost:3000/"))
	if !errors.Is(err, netpolicy.ErrRefused) {
		t.Fatalf("Probe() error = %v, want a policy refusal", err)
	}
	if got := log.got(); len(got) != 0 {
		t.Errorf("dialled %v, want nothing", got)
	}
}

func TestProbe_oneBadAddressAmongGoodOnesRefusesTheName(t *testing.T) {
	log := &dialLog{}
	c := Client{
		Dial: log.dial,
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("169.254.169.254")}, nil
		},
	}
	_, err := c.Probe(context.Background(), mustURL(t, "http://localhost:3000/"))
	if !errors.Is(err, netpolicy.ErrRefused) || len(log.got()) != 0 {
		t.Errorf("Probe() error = %v, dialled %v, want a refusal and no dial", err, log.got())
	}
}

func TestProbe_anAllowedNameIsDialledAtTheAddressItResolvedTo(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	lookups := 0
	c := Client{
		HostAddress: "myapp.lan",
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			lookups++
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	got, err := c.Probe(context.Background(), mustURL(t, "http://myapp.lan:"+port+"/"))
	if err != nil || got.Status != 200 {
		t.Fatalf("Probe() = %+v, %v, want 200", got, err)
	}
	if lookups != 1 {
		t.Errorf("lookups = %d, want 1: the name is resolved once and the result dialled", lookups)
	}
}

func TestProbe_aSlowAppTimesOut(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(500 * time.Millisecond) }))

	_, err := Client{Timeout: 100 * time.Millisecond}.Probe(context.Background(), mustURL(t, srv.URL+"/"))
	if err == nil || !strings.Contains(err.Error(), "timed out after 100ms") {
		t.Errorf("Probe() error = %v, want a timeout", err)
	}
}

func TestProbe_aClosedPortIsConnectionRefused(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()

	_, err = Client{}.Probe(context.Background(), mustURL(t, "http://"+addr+"/"))
	if err == nil || err.Error() != "connection refused" {
		t.Errorf("Probe() error = %v, want %q", err, "connection refused")
	}
}

func TestProbe_aNameThatDoesNotResolveIsADNSFailure(t *testing.T) {
	c := Client{
		HostAddress: "myapp.lan",
		Lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		},
	}
	_, err := c.Probe(context.Background(), mustURL(t, "http://myapp.lan:3000/"))
	if err == nil || err.Error() != "DNS lookup failed for myapp.lan" {
		t.Errorf("Probe() error = %v, want a DNS failure naming the host", err)
	}
}

func TestProbe_aPlainServerOnHTTPSIsATLSFailure(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	_, err := Client{}.Probe(context.Background(), mustURL(t, "https://"+strings.TrimPrefix(srv.URL, "http://")+"/"))
	if err == nil || !strings.HasPrefix(err.Error(), "TLS handshake failed") {
		t.Errorf("Probe() error = %v, want a TLS failure", err)
	}
}

// The environment's proxy would send the request somewhere the policy never
// saw, so the client ignores it. A name that is not localhost is used: Go skips
// the proxy for loopback names anyway.
func TestProbe_theEnvironmentProxyIsIgnored(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	srv := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	c := Client{
		HostAddress: "myapp.lan",
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	got, err := c.Probe(context.Background(), mustURL(t, "http://myapp.lan:"+port+"/"))
	if err != nil || got.Status != 200 {
		t.Errorf("Probe() = %+v, %v, want 200 straight to the server", got, err)
	}
}
