package script

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"screencaster/internal/domain/failure"
)

// canary is a secret value that no message may repeat (decision 100).
const canary = "S3cr3t-canary-9f2"

const authBase = "name: demo\nsteps:\n  - goto: http://h/\n"

func auth(t *testing.T, extra string) (Script, error) {
	t.Helper()
	return Parse([]byte(authBase + extra))
}

func TestAuth_validFieldsParseAndGroup(t *testing.T) {
	s, err := auth(t, `httpCredentials:
  username: bob
  password: `+canary+`
  origin: http://172.17.0.1:3000
extraHTTPHeaders:
  X-Token: `+canary+`
  Authorization: Bearer `+canary+`
`)
	if err != nil {
		t.Fatal(err)
	}
	a := s.HTTPAuth()
	if a == nil || a.Credentials == nil || a.Credentials.Username != "bob" || a.Credentials.Origin != "http://172.17.0.1:3000" {
		t.Fatalf("HTTPAuth() = %+v", a)
	}
	if a.Headers["X-Token"] != canary || len(a.Headers) != 2 {
		t.Errorf("headers = %v", a.Headers)
	}
}

// Backward compatibility (FR-002): a script without the fields has no auth.
func TestAuth_absentFieldsGiveNilAuth(t *testing.T) {
	s, err := auth(t, "")
	if err != nil || s.HTTPAuth() != nil {
		t.Errorf("HTTPAuth() = %+v, %v; want nil", s.HTTPAuth(), err)
	}
	if s, _ := auth(t, "httpCredentials: null\n"); s.HTTPAuth() != nil {
		t.Errorf("null credentials gave %+v", s.HTTPAuth())
	}
}

func TestAuth_headersOnlyAndCredentialsOnly(t *testing.T) {
	s, err := auth(t, "extraHTTPHeaders: {X-A: b}\n")
	if err != nil || s.HTTPAuth() == nil || s.HTTPAuth().Credentials != nil {
		t.Errorf("headers only: %+v, %v", s.HTTPAuth(), err)
	}
	s, err = auth(t, "httpCredentials: {username: u, password: p, origin: 'https://app.example'}\n")
	if err != nil || s.HTTPAuth() == nil || s.HTTPAuth().Headers != nil {
		t.Errorf("credentials only: %+v, %v", s.HTTPAuth(), err)
	}
}

// Every failing sample reports its pointer and never repeats a secret.
func TestAuth_rulesNameTheFieldAndNeverTheValue(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		pointer string
		want    string // part of the message
	}{
		{"empty username", "httpCredentials: {username: '', password: " + canary + ", origin: 'http://h'}\n", "/httpCredentials/username", "minLength"},
		{"empty password", "httpCredentials: {username: u, password: '', origin: 'http://h'}\n", "/httpCredentials/password", "minLength"},
		{"missing origin", "httpCredentials: {username: u, password: " + canary + "}\n", "/httpCredentials", "origin"},
		{"username with colon", "httpCredentials: {username: 'a:" + canary + "', password: p, origin: 'http://h'}\n", "/httpCredentials/username", "colon"},
		{"password with newline", "httpCredentials: {username: u, password: \"" + canary + "\\nx\", origin: 'http://h'}\n", "/httpCredentials/password", "control"},
		{"origin with user info", "httpCredentials: {username: u, password: p, origin: 'http://u:" + canary + "@h'}\n", "/httpCredentials/origin", "no path, query or user info"},
		{"origin with path", "httpCredentials: {username: u, password: p, origin: 'http://h/x'}\n", "/httpCredentials/origin", "no path"},
		{"origin not http", "httpCredentials: {username: u, password: p, origin: 'ftp://h'}\n", "/httpCredentials/origin", "http or https"},
		{"origin without host", "httpCredentials: {username: u, password: p, origin: 'http://'}\n", "/httpCredentials/origin", "scheme://host"},
		{"unknown key", "httpCredentials: {username: u, password: p, origin: 'http://h', token: " + canary + "}\n", "/httpCredentials", "token"},
		{"header name not a token", "extraHTTPHeaders: {'X Bad': " + canary + "}\n", "/extraHTTPHeaders", "header #1: name must be an HTTP token"},
		{"reserved header", "extraHTTPHeaders: {Cookie: " + canary + "}\n", "/extraHTTPHeaders", "header Cookie: name is reserved"},
		{"duplicate header", "extraHTTPHeaders: {X-A: " + canary + ", x-a: " + canary + "}\n", "/extraHTTPHeaders", "twice"},
		{"CR LF in value", "extraHTTPHeaders: {X-A: \"" + canary + "\\r\\nX-B: 1\"}\n", "/extraHTTPHeaders", "control characters"},
		{"padded value", "extraHTTPHeaders: {X-A: ' " + canary + "'}\n", "/extraHTTPHeaders", "start or end"},
		{"empty value", "extraHTTPHeaders: {X-A: ''}\n", "/extraHTTPHeaders/X-A", "minLength"},
		{"value not a string", "extraHTTPHeaders: {X-A: 5}\n", "/extraHTTPHeaders/X-A", "string"},
		{"no headers", "extraHTTPHeaders: {}\n", "/extraHTTPHeaders", "minProperties"},
		{"too many headers", tooMany(), "/extraHTTPHeaders", "maxProperties"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := auth(t, tt.yaml)
			var ve failure.ValidationErrors
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want ValidationErrors", err)
			}
			if strings.Contains(err.Error(), canary) {
				t.Fatalf("error repeats the secret: %v", err)
			}
			found := false
			for _, e := range ve {
				if e.Pointer == tt.pointer && strings.Contains(e.Message, tt.want) {
					found = true
				}
			}
			if !found {
				t.Errorf("want %q at %q, got %v", tt.want, tt.pointer, ve)
			}
		})
	}
}

func tooMany() string {
	var b strings.Builder
	b.WriteString("extraHTTPHeaders:\n")
	for i := range MaxHeaders + 1 {
		b.WriteString("  X-H" + string(rune('a'+i)) + ": " + canary + "\n")
	}
	return b.String()
}

// The step-count message of a step must not leak onto the headers.
func TestAuth_headerCountErrorIsNotTheOneActionMessage(t *testing.T) {
	_, err := auth(t, "extraHTTPHeaders: {}\n")
	if err == nil || strings.Contains(err.Error(), "exactly one action") {
		t.Errorf("err = %v", err)
	}
}

// A broken YAML line must not drag the neighbouring lines, which may hold a
// password, into the message (goccy quotes the source around the fault).
func TestParse_yamlErrorKeepsOnlyTheFirstLine(t *testing.T) {
	_, err := Parse([]byte("name: x\nhttpCredentials:\n  username: bob\n  password: " + canary + "\n  : [\n"))
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), "\n") {
		t.Errorf("error = %q", err)
	}
	if !strings.Contains(err.Error(), "invalid YAML: [") {
		t.Errorf("error lost the position: %q", err)
	}
}

// ParseAuth gives explore_page the script's messages and pointers.
func TestParseAuth_sharesTheScriptRules(t *testing.T) {
	ss, a, err := ParseAuth(nil,
		json.RawMessage(`{"username":"u","password":"`+canary+`","origin":"http://h:3000"}`),
		json.RawMessage(`{"X-A":"1"}`))
	if err != nil || ss != nil || a == nil || a.Credentials.Origin != "http://h:3000" || a.Headers["X-A"] != "1" {
		t.Fatalf("ParseAuth() = %v, %+v, %v", ss, a, err)
	}
	if _, a, err := ParseAuth(nil, nil, nil); err != nil || a != nil {
		t.Errorf("empty = %+v, %v; want nil, nil", a, err)
	}
	_, _, err = ParseAuth(nil, json.RawMessage(`{"username":"u","password":"`+canary+`","origin":"http://u:x@h"}`), nil)
	var ve failure.ValidationErrors
	if !errors.As(err, &ve) || ve[0].Pointer != "/httpCredentials/origin" || strings.Contains(err.Error(), canary) {
		t.Errorf("err = %v", err)
	}
	_, _, err = ParseAuth(nil, nil, json.RawMessage(`{"Cookie":"`+canary+`"}`))
	if !errors.As(err, &ve) || ve[0].Pointer != "/extraHTTPHeaders" || strings.Contains(err.Error(), canary) {
		t.Errorf("reserved: %v", err)
	}
}

// MaxHeaders is the schema's maxProperties (a test holds them equal, like
// MaxWaitMs).
func TestSchema_maxHeadersEqualsSchema(t *testing.T) {
	var doc struct {
		Defs struct {
			Headers struct {
				MaxProperties int `json:"maxProperties"`
			} `json:"httpHeaders"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(SchemaJSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Defs.Headers.MaxProperties != MaxHeaders {
		t.Errorf("schema maxProperties = %d, MaxHeaders = %d", doc.Defs.Headers.MaxProperties, MaxHeaders)
	}
}

func TestExampleScripts_stillHaveNoAuth(t *testing.T) {
	for _, b := range [][]byte{ExampleYAML(), ExampleScreenshotsYAML()} {
		s, err := Parse(b)
		if err != nil || s.HTTPAuth() != nil {
			t.Errorf("example: %+v, %v", s.HTTPAuth(), err)
		}
	}
}
