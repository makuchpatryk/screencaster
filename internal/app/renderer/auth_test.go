package renderer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// canary stands for a password and a header value: no string a render produces
// may contain it (decision 100).
const canary = "S3cr3t-canary-9f2"

const authSecrets = "httpCredentials: {username: u, password: " + canary + ", origin: 'http://h:3000'}\n" +
	"extraHTTPHeaders: {X-Token: " + canary + "}\n"

// collect gathers everything a render reports: log lines, progress targets,
// the returned error and, for a Failure, every field of it.
func collect(t *testing.T, f *fakes, src string, mod func(*Request)) []string {
	t.Helper()
	dir, files := workDir(src)
	var seen []string
	req := request(dir)
	req.Log = func(msg string) { seen = append(seen, msg) }
	req.Progress = func(lang string, i, n int, action, target string) {
		seen = append(seen, fmt.Sprintf("%s %d/%d %s %s", lang, i, n, action, target))
	}
	if mod != nil {
		mod(&req)
	}
	_, err := Render(context.Background(), f.deps(files), req)
	if err != nil {
		seen = append(seen, err.Error(), fmt.Sprintf("%+v", err))
	}
	return seen
}

func assertNoCanary(t *testing.T, name string, seen []string) {
	t.Helper()
	for _, s := range seen {
		if strings.Contains(s, canary) {
			t.Errorf("%s: %q repeats the secret", name, s)
		}
	}
}

// A render that carries the secrets must not print them on any path: success,
// a failing step, TTS and assembly failures, a cancelled context and a
// validation error.
func TestRender_neverRepeatsAuthSecrets(t *testing.T) {
	cases := []struct {
		name string
		f    *fakes
		src  string
	}{
		{"success", &fakes{}, twoStepsEnPl + authSecrets},
		{"step failure", &fakes{failRec: "en"}, twoStepsEnPl + authSecrets},
		{"tts failure", &fakes{ttsErr: errors.New("piper died")}, twoStepsEnPl + authSecrets},
		{"assembly failure", &fakes{asmErr: errors.New("ffmpeg died")}, twoStepsEnPl + authSecrets},
		{"validation", &fakes{}, twoStepsEnPl + "extraHTTPHeaders: {Cookie: " + canary + "}\n"},
		{"yaml error", &fakes{}, twoStepsEnPl + "httpCredentials:\n  password: " + canary + "\n  : [\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			seen := collect(t, c.f, c.src, nil)
			if len(seen) == 0 {
				t.Fatal("nothing was reported")
			}
			assertNoCanary(t, c.name, seen)
		})
	}

	t.Run("cancel", func(t *testing.T) {
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		f := &fakes{cancel: stop}
		dir, files := workDir(twoStepsEnPl + authSecrets)
		var seen []string
		req := request(dir)
		req.Log = func(msg string) { seen = append(seen, msg) }
		_, err := Render(ctx, f.deps(files), req)
		seen = append(seen, fmt.Sprint(err), fmt.Sprintf("%+v", err))
		assertNoCanary(t, "cancel", seen)
	})
}

// Screenshots runs carry the auth too, and report nothing of it.
func TestRender_screenshotsNeverRepeatAuthSecrets(t *testing.T) {
	dir, files := workDir(shotsScript + authSecrets)
	sh := &fakeShooter{n: 2}
	var seen []string
	req := request(dir)
	req.Log = func(msg string) { seen = append(seen, msg) }
	if _, err := Render(context.Background(), shotsDeps(&fakes{}, sh, files), req); err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, "screenshots", seen)
	if a := sh.in[0].HTTP; a == nil || a.Credentials == nil || a.Headers["X-Token"] != canary {
		t.Errorf("shooter auth = %+v", a)
	}
}

// The start line is the same with and without the fields: it does not announce
// auth (decision 100).
func TestRender_startLineIgnoresAuth(t *testing.T) {
	var with, without []string
	collectLog := func(src string) []string {
		dir, files := workDir(src)
		var out []string
		req := request(dir)
		req.Log = func(msg string) { out = append(out, msg) }
		f := &fakes{}
		if _, err := Render(context.Background(), f.deps(files), req); err != nil {
			t.Fatal(err)
		}
		return out
	}
	with, without = collectLog(twoStepsEnPl+authSecrets), collectLog(twoStepsEnPl)
	if len(with) == 0 || with[0] != without[0] {
		t.Errorf("start line with auth = %q, without = %q", with, without)
	}
}
