package mcpserver

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	"screencaster/internal/app/reach"
	"screencaster/internal/domain/netpolicy"
)

func TestCheckURL_isListedWithItsGuidance(t *testing.T) {
	e := newEnv(t)
	var desc string
	for tool, err := range e.cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "check_url" {
			desc = tool.Description
		}
	}
	for _, want := range []string{"hostAddress", "0.0.0.0", "404"} {
		if !strings.Contains(desc, want) {
			t.Errorf("check_url description lacks %q", want)
		}
	}
}

func TestCheckURL_answersWithTheStatus(t *testing.T) {
	e := newEnv(t)
	var got []string
	e.probe = func(_ context.Context, u *url.URL) (reach.Response, error) {
		got = append(got, u.String())
		return reach.Response{Status: 404, StatusText: "Not Found", FinalURL: "http://172.17.0.1:3000/login", Redirects: 1}, nil
	}

	out := decode[checkOut](t, e.call(t, "check_url", map[string]any{"url": "http://172.17.0.1:3000/projects?x=1"}))
	want := checkOut{
		URL: "http://172.17.0.1:3000/projects?x=1", FinalURL: "http://172.17.0.1:3000/login", Status: 404, StatusText: "Not Found", Redirects: 1,
	}
	if out != want {
		t.Errorf("check_url = %+v, want %+v", out, want)
	}
	if !slices.Equal(got, []string{"http://172.17.0.1:3000/projects?x=1"}) {
		t.Errorf("prober got %v, want the one URL", got)
	}
}

// A URL the policy forbids is a tool error and no request is made.
func TestCheckURL_refusedURLsAreToolErrorsWithNoRequest(t *testing.T) {
	tests := []struct{ name, url, want string }{
		{"relative", "/projects", "url must be an absolute http or https URL: /projects"},
		{"scheme", "ftp://172.17.0.1/", "url must be an absolute http or https URL"},
		{"public address", "http://8.8.8.8/", "refused by policy"},
		{"link-local", "http://169.254.169.254/", "refused by policy"},
		{"unlisted name", "http://evil.example/", "refused by policy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			e.probe = func(context.Context, *url.URL) (reach.Response, error) {
				t.Error("the prober was called")
				return reach.Response{}, nil
			}
			res := e.call(t, "check_url", map[string]any{"url": tt.url})
			if !res.IsError || !strings.Contains(text(res), tt.want) {
				t.Errorf("check_url(%s) = %v %q, want a tool error containing %q", tt.url, res.IsError, text(res), tt.want)
			}
		})
	}
}

func TestCheckURL_aConnectionFailureNamesTheCauseAndTheListenRule(t *testing.T) {
	e := newEnv(t)
	e.probe = func(context.Context, *url.URL) (reach.Response, error) {
		return reach.Response{}, errors.New("connection refused")
	}
	res := e.call(t, "check_url", map[string]any{"url": "http://172.17.0.1:3000/"})
	want := "cannot reach http://172.17.0.1:3000/: connection refused (the app must listen on 0.0.0.0)"
	if !res.IsError || text(res) != want {
		t.Errorf("check_url = %v %q, want tool error %q", res.IsError, text(res), want)
	}
}

// A refusal raised while the request runs (a redirect to a forbidden place) is
// not a listen problem, so it carries no listen hint.
func TestCheckURL_aRefusalDuringTheRequestHasNoListenHint(t *testing.T) {
	e := newEnv(t)
	e.probe = func(context.Context, *url.URL) (reach.Response, error) {
		return reach.Response{}, errors.Join(errors.New("redirected to 169.254.169.254"), netpolicy.ErrRefused)
	}
	res := e.call(t, "check_url", map[string]any{"url": "http://172.17.0.1:3000/"})
	if !res.IsError || !strings.Contains(text(res), "refused by policy") || strings.Contains(text(res), "0.0.0.0") {
		t.Errorf("check_url = %v %q, want a refusal without the listen hint", res.IsError, text(res))
	}
}
