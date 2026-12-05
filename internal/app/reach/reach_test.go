package reach

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"screencaster/internal/domain/netpolicy"
)

// fakeProber records the URLs it was asked for.
type fakeProber struct {
	got  []string
	resp Response
	err  error
}

func (f *fakeProber) Probe(_ context.Context, u *url.URL) (Response, error) {
	f.got = append(f.got, u.String())
	return f.resp, f.err
}

func TestChecker_refusesBeforeAnyNetworkCall(t *testing.T) {
	tests := []struct {
		name, url, wantMsg string
		wantPolicy         bool // wraps netpolicy.ErrRefused
	}{
		{"relative URL", "/projects", "url must be an absolute http or https URL: /projects", false},
		{"no scheme", "localhost:3000/x", "url must be an absolute http or https URL", false},
		{"ftp scheme", "ftp://localhost/", "url must be an absolute http or https URL", false},
		{"public address", "http://8.8.8.8/", "refused by policy", true},
		{"name not on the list", "http://evil.example/", "refused by policy", true},
		{"link-local metadata", "http://169.254.169.254/latest/meta-data", "refused by policy", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &fakeProber{}
			_, err := Checker{Prober: p, HostAddress: "172.17.0.1"}.Check(context.Background(), tt.url)
			if err == nil || !strings.Contains(err.Error(), tt.wantMsg) {
				t.Fatalf("Check() error = %v, want it to contain %q", err, tt.wantMsg)
			}
			if errors.Is(err, netpolicy.ErrRefused) != tt.wantPolicy {
				t.Errorf("errors.Is(ErrRefused) = %v, want %v", !tt.wantPolicy, tt.wantPolicy)
			}
			if len(p.got) != 0 {
				t.Errorf("prober called with %v, want no call", p.got)
			}
		})
	}
}

func TestChecker_passesAnAllowedURLToTheProber(t *testing.T) {
	want := Response{Status: 200, StatusText: "OK", FinalURL: "http://localhost:1/"}
	p := &fakeProber{resp: want}

	got, err := Checker{Prober: p, HostAddress: "172.17.0.1"}.Check(context.Background(), "http://localhost:1/")
	if err != nil || got != want {
		t.Errorf("Check() = %+v, %v, want %+v", got, err, want)
	}
	if len(p.got) != 1 || p.got[0] != "http://localhost:1/" {
		t.Errorf("prober got %v, want the one URL", p.got)
	}
}

func TestChecker_aFailedRequestIsUnreachable(t *testing.T) {
	boom := errors.New("connection refused")

	_, err := Checker{Prober: &fakeProber{err: boom}}.Check(context.Background(), "http://127.0.0.1:1/")

	var ue *UnreachableError
	if !errors.As(err, &ue) || !errors.Is(err, boom) {
		t.Fatalf("Check() error = %v, want an UnreachableError wrapping the cause", err)
	}
	if want := "cannot reach http://127.0.0.1:1/: connection refused"; err.Error() != want {
		t.Errorf("message = %q, want %q", err.Error(), want)
	}
}

// A refusal the prober raises (a redirect to a place the policy forbids) is a
// refusal, not an unreachable app.
func TestChecker_aRefusalFromTheProberStaysARefusal(t *testing.T) {
	refused := fmt.Errorf("redirected to 169.254.169.254: %w", netpolicy.ErrRefused)

	_, err := Checker{Prober: &fakeProber{err: refused}}.Check(context.Background(), "http://127.0.0.1:1/")

	var ue *UnreachableError
	if errors.As(err, &ue) || !errors.Is(err, netpolicy.ErrRefused) {
		t.Errorf("Check() error = %v, want a refusal that is not an UnreachableError", err)
	}
}
