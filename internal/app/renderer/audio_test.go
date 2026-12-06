package renderer

import (
	"context"
	"strings"
	"testing"
	"time"

	"screencaster/internal/domain/voices"
)

func ptr[T any](v T) *T { return &v }

// A script with narration in a language that has no voice and no narration for
// the other language: invalid with audio, fine without it.
const silentButNarrated = `name: demo
audio: false
languages: [en, pl]
voices: {pl: no_NO-nobody-low}
subtitles: true
steps:
  - goto: http://host.docker.internal:3000/
    narration:
      en: Hello.
  - click: "#a"
`

func TestPrepare_resolveAudio_overrideBeatsScript(t *testing.T) { // decision 103
	tests := []struct {
		name     string
		override *bool
		scriptOn string
		want     bool
	}{
		{"omitted everywhere is on", nil, "", true},
		{"script false", nil, "audio: false\n", false},
		{"script true", nil, "audio: true\n", true},
		{"override false beats script true", ptr(false), "audio: true\n", false},
		{"override true beats script false", ptr(true), "audio: false\n", true},
		{"override false on a plain script", ptr(false), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir("name: demo\n" + tt.scriptOn + "steps:\n  - goto: http://host.docker.internal:3000/\n")
			req := request(dir)
			req.Audio = tt.override
			plan, err := Prepare(req, stock, files)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Audio != tt.want {
				t.Errorf("Plan.Audio = %v, want %v", plan.Audio, tt.want)
			}
		})
	}
}

// Silent means silent: no narration coverage, no voice, no subtitles.
func TestPrepare_audioOffNeedsNoVoicesNarrationOrSubtitles(t *testing.T) {
	dir, files := workDir(silentButNarrated)
	plan, err := Prepare(request(dir), voices.Catalog{}, files)
	if err != nil {
		t.Fatalf("Prepare() error = %v; a silent video needs no voice and no narration for pl", err)
	}
	if plan.Audio || plan.Voices != nil || plan.Subtitles != nil {
		t.Errorf("plan = audio %v, voices %v, subtitles %v", plan.Audio, plan.Voices, plan.Subtitles)
	}
	if len(plan.Languages) != 2 {
		t.Errorf("Languages = %v, want en and pl still selected (BR-002)", plan.Languages)
	}

	// The same script with audio forced on is invalid again.
	req := request(dir)
	req.Audio = ptr(true)
	if _, err := Prepare(req, voices.Catalog{}, files); err == nil {
		t.Error("audio forced on accepted a script with a missing voice and narration")
	}
	// A subtitles override cannot turn the track on without audio.
	req = request(dir)
	req.Subtitles = ptr(true)
	if plan, err := Prepare(req, voices.Catalog{}, files); err != nil || plan.Subtitles != nil {
		t.Errorf("subtitles override with audio off: %v, %v", plan.Subtitles, err)
	}
}

// Decision 90's replay rule: a screenshots job stores the default (true) and
// replays it, so a screenshots script accepts either value and ignores it.
func TestPrepare_screenshotsAcceptAudioEitherWay(t *testing.T) {
	for _, override := range []*bool{nil, ptr(true), ptr(false)} {
		dir, files := workDir(shotsScript)
		req := request(dir)
		req.Audio = override
		if _, err := Prepare(req, voices.Catalog{}, files); err != nil {
			t.Errorf("override %v: %v", override, err)
		}
	}
	dir, files := workDir(strings.Replace(shotsScript, "steps:", "audio: false\nsteps:", 1))
	if _, err := Prepare(request(dir), voices.Catalog{}, files); err != nil {
		t.Errorf("audio: false in a screenshots script: %v", err)
	}
}

func TestRender_audioOffSkipsTTSAndAssemblesWithoutAudio(t *testing.T) { // decision 103
	dir, files := workDir(silentButNarrated)
	f := &fakes{}
	var logs []string
	req := request(dir)
	req.Log = func(m string) { logs = append(logs, m) }
	d := f.deps(files)
	d.Voices = voices.Catalog{} // no voice is installed: none is needed
	if _, err := Render(context.Background(), d, req); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.log {
		if strings.HasPrefix(l, "tts ") {
			t.Errorf("the synthesizer ran: %q", l)
		}
	}
	if len(f.asmIn) != 2 {
		t.Fatalf("assemblies = %d, want one per language", len(f.asmIn))
	}
	for _, a := range f.asmIn {
		if !a.NoAudio || len(a.Clips) != 0 || a.Subs != nil {
			t.Errorf("assemble request = %+v, want NoAudio and no clips or subtitles", a)
		}
	}
	for _, r := range f.recIn {
		if len(r.Clips) != 0 {
			t.Errorf("recorder clips = %v, want none: no step waits for a clip", r.Clips)
		}
	}
	if joined := strings.Join(logs, "\n"); !strings.Contains(joined, "audio=off") || !strings.Contains(joined, "narration: off (audio false)") {
		t.Errorf("log lacks the audio=off lines:\n%s", joined)
	}
}

// Audio on and no narrated step: the engine still never runs, and the video
// keeps today's silent audio stream (NoAudio stays false).
func TestRender_audioOnWithoutNarrationCallsNoTTS(t *testing.T) {
	dir, files := workDir("name: demo\nsteps:\n  - goto: http://host.docker.internal:3000/\n  - click: \"#a\"\n")
	f := &fakes{}
	if _, err := Render(context.Background(), f.deps(files), request(dir)); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.log {
		if strings.HasPrefix(l, "tts ") {
			t.Errorf("the synthesizer ran: %q", l)
		}
	}
	if f.asmIn[0].NoAudio {
		t.Error("audio on must keep the audio stream")
	}
}

// Decision 104: the recorder's cuts go to the assembler untouched.
func TestRender_cutsReachTheAssembler(t *testing.T) {
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{recCuts: []Cut{{Start: 4 * time.Second, End: 24 * time.Second}}}
	if _, err := Render(context.Background(), f.deps(files), request(dir)); err != nil {
		t.Fatal(err)
	}
	for _, a := range f.asmIn {
		if len(a.Cuts) != 1 || a.Cuts[0] != (Cut{Start: 4 * time.Second, End: 24 * time.Second}) {
			t.Errorf("assemble cuts = %v", a.Cuts)
		}
	}
}
