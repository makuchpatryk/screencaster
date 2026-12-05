// Package reach implements check_url (FR-022): one guarded GET that tells the
// developer's LLM whether the app is reachable from the browser's side before a
// script uses its address. It decides what may be requested (domain/netpolicy)
// and leaves the request to a Prober port; it enqueues and records nothing.
package reach

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"screencaster/internal/domain/netpolicy"
	"screencaster/internal/domain/script"
)

// Response is what a reachable URL answered. A 4xx or 5xx is a Response, not
// an error: the app is up and said so.
type Response struct {
	Status     int
	StatusText string
	// FinalURL is where the request ended, without query or fragment, which
	// may hold a token.
	FinalURL  string
	Redirects int
}

// Prober makes the one request. adapters/reach implements it; it applies the
// same policy to every redirect hop and every dialled address, and returns an
// error that names the cause of a failure (refused, timed out, DNS, TLS).
type Prober interface {
	Probe(ctx context.Context, u *url.URL) (Response, error)
}

// Checker checks one URL at a time. HostAddress is the detected address of the
// developer's machine (decision 94), the one name besides localhost and
// host.docker.internal a check may use.
type Checker struct {
	Prober      Prober
	HostAddress string
}

// UnreachableError is a request that could not be completed: nothing
// answered, or not in time. Err names the cause (connection refused, timed
// out, DNS lookup failed, TLS handshake failed).
type UnreachableError struct {
	URL string
	Err error
}

func (e *UnreachableError) Error() string { return "cannot reach " + e.URL + ": " + e.Err.Error() }
func (e *UnreachableError) Unwrap() error { return e.Err }

// Check refuses a URL the policy does not allow without any network call, and
// otherwise probes it.
func (c Checker) Check(ctx context.Context, rawURL string) (Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !script.AbsoluteHTTP(rawURL) {
		return Response{}, fmt.Errorf("url must be an absolute http or https URL: %s", rawURL)
	}
	if err := netpolicy.AllowURL(u, c.HostAddress); err != nil {
		return Response{}, fmt.Errorf("cannot check %s: %w", rawURL, err)
	}
	resp, err := c.Prober.Probe(ctx, u)
	switch {
	case err == nil:
		return resp, nil
	case errors.Is(err, netpolicy.ErrRefused): // a redirect or a resolved address the policy refuses
		return Response{}, fmt.Errorf("cannot check %s: %w", rawURL, err)
	}
	return Response{}, &UnreachableError{URL: rawURL, Err: err}
}
