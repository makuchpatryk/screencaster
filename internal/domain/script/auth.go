package script

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"screencaster/internal/domain/failure"
)

// MaxHeaders is how many extraHTTPHeaders a script may set; the schema's
// maxProperties is held equal to it by a test.
const MaxHeaders = 16

// HTTPCredentials is HTTP basic authentication for one origin (Playwright's
// httpCredentials with its origin option). All three fields are required: there
// is no baseUrl to scope the password to (decision 78), and without an origin
// Playwright would answer a challenge from any host the page loads.
type HTTPCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Origin   string `json:"origin"` // scheme://host[:port]
}

// HTTPAuth is what the browser context gets from the script besides the
// storageState: nil when the script sets neither field. It holds secrets, so
// nothing may print it (decision 100).
type HTTPAuth struct {
	Credentials *HTTPCredentials
	Headers     map[string]string
}

// HTTPAuth returns the script's credentials and headers, or nil when it has
// neither.
func (s Script) HTTPAuth() *HTTPAuth {
	if s.HTTPCredentials == nil && len(s.ExtraHTTPHeaders) == 0 {
		return nil
	}
	return &HTTPAuth{Credentials: s.HTTPCredentials, Headers: s.ExtraHTTPHeaders}
}

// reservedHeaders are the names extraHTTPHeaders refuses: hop-by-hop and
// framing headers the browser owns, and cookie, which belongs in the
// domain-scoped storageState: a Cookie header would reach every origin.
var reservedHeaders = []string{
	"host", "content-length", "transfer-encoding", "connection", "keep-alive", "upgrade",
	"te", "trailer", "proxy-authorization", "proxy-connection", "cookie",
}

// authErrors checks httpCredentials and extraHTTPHeaders. The schema only
// checks shapes and lengths: a pattern or enum failure would put the value into
// its message, so the character rules live here and no message below names a
// username, password or header value (decision 100).
func authErrors(s Script) failure.ValidationErrors {
	var errs failure.ValidationErrors
	add := func(pointer, format string, a ...any) {
		errs = append(errs, failure.ValidationError{Pointer: pointer, Message: fmt.Sprintf(format, a...)})
	}

	if c := s.HTTPCredentials; c != nil {
		if strings.Contains(c.Username, ":") {
			add("/httpCredentials/username", "username must not contain a colon (basic authentication joins username and password with one)")
		}
		if hasControl(c.Username) {
			add("/httpCredentials/username", "username must not contain control characters")
		}
		if hasControl(c.Password) {
			add("/httpCredentials/password", "password must not contain control characters")
		}
		if !validOrigin(c.Origin) {
			add("/httpCredentials/origin", "origin must be scheme://host or scheme://host:port with http or https, and no path, query or user info")
		}
	}

	names := make([]string, 0, len(s.ExtraHTTPHeaders))
	for n := range s.ExtraHTTPHeaders {
		names = append(names, n)
	}
	slices.Sort(names) // the #index below is the position in this order
	seen := map[string]bool{}
	for i, n := range names {
		label := fmt.Sprintf("header #%d", i+1)
		if validToken(n) {
			label = fmt.Sprintf("header %s", n)
		}
		lower := strings.ToLower(n)
		switch {
		case !validToken(n):
			add("/extraHTTPHeaders", "%s: name must be an HTTP token (letters, digits and !#$%%&'*+-.^_`|~)", label)
		case slices.Contains(reservedHeaders, lower):
			add("/extraHTTPHeaders", "%s: name is reserved (the browser owns it, or it belongs in storageState)", label)
		case seen[lower]:
			add("/extraHTTPHeaders", "%s: name appears twice, differing only in case", label)
		}
		seen[lower] = true
		v := s.ExtraHTTPHeaders[n]
		if hasControl(v) {
			add("/extraHTTPHeaders", "%s: value must not contain control characters", label)
		}
		if v != strings.Trim(v, " \t") {
			add("/extraHTTPHeaders", "%s: value must not start or end with a space or tab", label)
		}
	}
	return errs
}

// hasControl reports a character below space (a tab aside) or DEL: CR and LF
// would split a header, NUL and the rest have no place in a credential.
func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return (r < ' ' && r != '\t') || r == 0x7f })
}

// validToken is RFC 7230's token: the characters a header name may have.
func validToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}
	return true
}

// validOrigin reports whether raw is scheme://host[:port] with http or https:
// the shape of Playwright's origin option. User info is refused, so a secret
// cannot ride in the origin.
func validOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return false
	}
	return u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && !strings.HasSuffix(raw, "#")
}

// ParseAuth checks the loose storageState, httpCredentials and extraHTTPHeaders
// of an explore_page call against the script's own rules, the schema's and
// authErrors included, and decodes them. An empty argument is absent. Pointers
// read /storageState/..., /httpCredentials/... like a script's.
func ParseAuth(storageState, httpCredentials, extraHTTPHeaders json.RawMessage) (*StorageState, *HTTPAuth, error) {
	// A placeholder name and one goto satisfy the script's required fields; only
	// the three fields are being checked (as in ParseSteps).
	doc := map[string]any{
		"name":  "explore",
		"steps": []map[string]any{{"goto": "http://explore.invalid/"}},
	}
	for k, raw := range map[string]json.RawMessage{
		"storageState": storageState, "httpCredentials": httpCredentials, "extraHTTPHeaders": extraHTTPHeaders,
	} {
		if len(raw) > 0 {
			doc[k] = raw
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("encode explore auth: %w", err)
	}
	s, err := Parse(data)
	if err != nil {
		return nil, nil, err
	}
	return s.StorageState, s.HTTPAuth(), nil
}
