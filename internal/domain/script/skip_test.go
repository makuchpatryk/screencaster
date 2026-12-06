package script

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Decision 103: `audio` is a plain boolean; omitted and true are both on.
func TestParse_audioKey(t *testing.T) {
	for _, tt := range []struct {
		name, yaml string
		want       bool
	}{
		{"omitted", "name: d\nsteps:\n  - goto: http://h/\n", true},
		{"true", "name: d\naudio: true\nsteps:\n  - goto: http://h/\n", true},
		{"false", "name: d\naudio: false\nsteps:\n  - goto: http://h/\n", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, err := Parse([]byte(tt.yaml))
			if err != nil || s.AudioOn() != tt.want {
				t.Errorf("AudioOn() = %v, %v; want %v", s.AudioOn(), err, tt.want)
			}
		})
	}
	if _, err := Parse(readSample(t, "valid/audio-false.yaml")); err != nil {
		t.Errorf("audio-false sample: %v", err)
	}
	errs := parseErrors(t, readSample(t, "invalid/audio-string.yaml"))
	if len(errs) != 1 || errs[0].Pointer != "/audio" {
		t.Errorf("errors = %v, want one at /audio", errs)
	}
}

// Decision 104: skip sits beside `wait: <ms>` and nothing else.
func TestParse_skipStep(t *testing.T) {
	s, err := Parse(readSample(t, "valid/skip-wait.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Steps[2]; !got.Skip || got.Action != (Pause{D: 20 * time.Second}) {
		t.Errorf("step 2 = %+v, want a skipped 20 s pause", got)
	}
	if s.Steps[1].Skip || s.Steps[3].Skip {
		t.Error("skip leaked to its neighbours")
	}
}

func TestParse_skipRules(t *testing.T) {
	for _, tt := range []struct {
		file, ptr, msg string
	}{
		{"invalid/skip-selector-wait.yaml", "/steps/1/wait", ""},
		{"invalid/skip-with-narration.yaml", "/steps/1", skipShape},
		{"invalid/skip-false.yaml", "/steps/1/skip", ""},
		{"invalid/skip-on-click.yaml", "/steps/1", ""},
		{"invalid/skip-screenshots.yaml", "/steps/1/skip", "skip is not used by a screenshots script"},
	} {
		t.Run(tt.file, func(t *testing.T) {
			errs := parseErrors(t, readSample(t, tt.file))
			if len(errs) != 1 || errs[0].Pointer != tt.ptr || !strings.Contains(errs[0].Message, tt.msg) {
				t.Errorf("errors = %v, want exactly one at %s (%q)", errs, tt.ptr, tt.msg)
			}
		})
	}
}

// A skip wait is still a sleep: it counts toward the explicit-wait cap.
func TestParse_skipWaitsCountTowardTheCap(t *testing.T) {
	var b strings.Builder
	b.WriteString("name: d\nsteps:\n")
	for range 3 {
		b.WriteString("  - wait: 300000\n    skip: true\n")
	}
	b.WriteString("  - wait: 1\n    skip: true\n")
	errs := parseErrors(t, []byte(b.String()))
	if len(errs) != 1 || errs[0].Pointer != "/steps/3/wait" || !strings.Contains(errs[0].Message, "900001 ms") {
		t.Errorf("errors = %v", errs)
	}
}

// explore_page replays the steps and ignores the flag, like narration.
func TestParseSteps_acceptsASkipStep(t *testing.T) {
	steps, err := ParseSteps([]json.RawMessage{json.RawMessage(`{"wait": 1000, "skip": true}`)})
	if err != nil || len(steps) != 1 || !steps[0].Skip {
		t.Errorf("ParseSteps = %+v, %v", steps, err)
	}
}

func TestStep_skipRoundTrips(t *testing.T) {
	data, err := (Step{Action: Pause{D: 5 * time.Second}, Skip: true}).MarshalJSON()
	if err != nil || string(data) != `{"skip":true,"wait":5000}` {
		t.Fatalf("MarshalJSON = %s, %v", data, err)
	}
	var back Step
	if err := back.UnmarshalJSON(data); err != nil || !back.Skip || back.Action != (Pause{D: 5 * time.Second}) {
		t.Errorf("back = %+v, %v", back, err)
	}
}
