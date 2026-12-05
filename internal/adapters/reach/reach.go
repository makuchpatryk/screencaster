// Package reach is the one net-facing part of check_url (FR-022, decision 94):
// a single GET with a Go HTTP client, kept to the addresses domain/netpolicy
// allows. The URL is LLM-chosen, so the policy is applied where it cannot be
// bypassed: when a name is resolved and when a socket is opened, for the first
// request and for every redirect hop. It is one of two packages allowed to
// import net/http (the other is adapters/download; depguard, NFR-003).
package reach

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	appreach "screencaster/internal/app/reach"
	"screencaster/internal/domain/netpolicy"
)

const (
	// DefaultTimeout bounds the whole request, redirects included.
	DefaultTimeout = 5 * time.Second
	// maxRedirects is how many hops a check follows.
	maxRedirects = 3
)

// Client implements app/reach.Prober. The zero value of every field but
// HostAddress is the real thing; tests set Timeout, Lookup and Dial.
type Client struct {
	// HostAddress is the detected address of the developer's machine; it is
	// the one name besides localhost and host.docker.internal a URL may use.
	HostAddress string
	// Timeout is DefaultTimeout when zero.
	Timeout time.Duration
	// Lookup resolves a name, once per connection; net's resolver when nil.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// Dial opens a socket to an address already checked; net.Dialer when nil.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Probe sends one GET to u and reports the status the app answered. The body
// is never read. A 4xx or 5xx is a Response; a failure to connect is an error
// that names its cause, and a refusal by the policy wraps
// netpolicy.ErrRefused.
func (c Client) Probe(ctx context.Context, u *url.URL) (appreach.Response, error) {
	// The app layer has checked u already; the adapter does not rely on that.
	if err := netpolicy.AllowURL(u, c.HostAddress); err != nil {
		return appreach.Response{}, err
	}
	timeout := c.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	redirects := 0
	client := &http.Client{
		Timeout: timeout,
		// No Proxy (the environment's would send the request elsewhere), no
		// keep-alive (one request per call), no cookie jar.
		Transport: &http.Transport{
			Proxy:                  nil,
			DialContext:            c.dialChecked,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 1 << 16,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("more than %d redirects", maxRedirects)
			}
			if err := netpolicy.AllowURL(req.URL, c.HostAddress); err != nil {
				return fmt.Errorf("redirected to %s: %w", req.URL.Host, err)
			}
			redirects = len(via)
			return nil
		},
	}
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return appreach.Response{}, fmt.Errorf("build request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return appreach.Response{}, classify(err, timeout)
	}
	_ = resp.Body.Close() // unread: only the status matters

	final := *resp.Request.URL
	final.User, final.RawQuery, final.Fragment = nil, "", "" // may hold a token
	return appreach.Response{
		Status:     resp.StatusCode,
		StatusText: http.StatusText(resp.StatusCode),
		FinalURL:   final.String(),
		Redirects:  redirects,
	}, nil
}

// dialChecked resolves the host once, requires every address to pass the
// policy, and connects to those addresses only. Resolving here and dialling
// the result (never the name again) is what stops DNS rebinding.
func (c Client) dialChecked(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if a, perr := netip.ParseAddr(host); perr == nil {
		ips = []netip.Addr{a}
	} else {
		lookup := c.Lookup
		if lookup == nil {
			lookup = func(ctx context.Context, h string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
			}
		}
		if ips, err = lookup(ctx, host); err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, &net.DNSError{Err: "no addresses", Name: host, IsNotFound: true}
		}
	}
	for _, a := range ips {
		if !netpolicy.AllowAddr(a) {
			return nil, fmt.Errorf("%w: %s resolves to %s, which is not the host, loopback or a private address", netpolicy.ErrRefused, host, a)
		}
	}
	dial := c.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	// Every address passed, so any may be tried (localhost is often ::1 and
	// 127.0.0.1); the last failure is the one reported.
	for _, a := range ips {
		var conn net.Conn
		if conn, err = dial(ctx, network, net.JoinHostPort(a.String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// classify turns a client error into one that names the cause and leaves out
// the URL, which the caller already has (and whose query may be a secret).
func classify(err error, timeout time.Duration) error {
	var (
		dnsErr  *net.DNSError
		netErr  net.Error
		certErr *tls.CertificateVerificationError
		hdrErr  tls.RecordHeaderError
		alert   tls.AlertError
	)
	switch {
	case errors.Is(err, netpolicy.ErrRefused):
		return unwrapURLError(err)
	case errors.Is(err, syscall.ECONNREFUSED):
		return errors.New("connection refused")
	case errors.As(err, &dnsErr):
		return fmt.Errorf("DNS lookup failed for %s", dnsErr.Name)
	case errors.As(err, &certErr), errors.As(err, &hdrErr), errors.As(err, &alert), isTLSMismatch(err):
		return fmt.Errorf("TLS handshake failed: %w", unwrapURLError(err))
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Errorf("timed out after %s", timeout)
	}
	return unwrapURLError(err)
}

// unwrapURLError drops the *url.Error shell (operation and URL) that
// http.Client puts around every failure.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// isTLSMismatch reports a TLS failure that has no typed error: Go's own
// messages for a handshake problem and for https spoken to a plain http port.
func isTLSMismatch(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "tls:") || strings.Contains(msg, "server gave HTTP response to HTTPS client")
}
