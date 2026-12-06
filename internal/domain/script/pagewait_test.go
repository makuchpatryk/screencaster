package script

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"screencaster/internal/domain/failure"
)

func waitScript(wait string) string { return "name: demo\nsteps:\n  - wait: " + wait + "\n" }

// Decision 101: the object forms of wait, their defaults and limits.
func TestParse_pageWaitForms(t *testing.T) {
	tests := []struct {
		name    string
		wait    string
		want    Action // nil: an error at wantPtr
		wantPtr string
	}{
		{"text, default timeout", `{text: "Done."}`, WaitText{Text: "Done.", Timeout: 30 * time.Second}, ""},
		{"text with timeout", `{text: "Done.", timeout: 120000}`, WaitText{Text: "Done.", Timeout: 120 * time.Second}, ""},
		{"idle, default timeout", `{idle: 1500}`, WaitIdle{Quiet: 1500 * time.Millisecond, Timeout: 30 * time.Second}, ""},
		{"idle with timeout", `{idle: 1500, timeout: 120000}`, WaitIdle{Quiet: 1500 * time.Millisecond, Timeout: 120 * time.Second}, ""},
		{"idle at the minimum", `{idle: 200}`, WaitIdle{Quiet: 200 * time.Millisecond, Timeout: 30 * time.Second}, ""},
		{"idle below the minimum", `{idle: 199}`, nil, "/steps/0/wait/idle"},
		{"idle above the maximum", `{idle: 300001, timeout: 300000}`, nil, "/steps/0/wait/idle"},
		{"timeout zero", `{text: x, timeout: 0}`, nil, "/steps/0/wait/timeout"},
		{"timeout above the maximum", `{text: x, timeout: 300001}`, nil, "/steps/0/wait/timeout"},
		{"empty text", `{text: ""}`, nil, "/steps/0/wait/text"},
		{"blank text", `{text: "   "}`, nil, "/steps/0/wait"},
		{"idle longer than its timeout", `{idle: 5000, timeout: 1000}`, nil, "/steps/0/wait"},
		{"neither text nor idle", `{timeout: 1000}`, nil, "/steps/0/wait"},
		{"both text and idle", `{text: x, idle: 500}`, nil, "/steps/0/wait"},
		{"unknown key", `{text: x, selector: "#a"}`, nil, "/steps/0/wait"},
		{"ms still a sleep", `1500`, Pause{D: 1500 * time.Millisecond}, ""},
		{"selector still a selector wait", `"#done"`, WaitFor{Selector: "#done"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := Parse([]byte(waitScript(tt.wait)))
			if tt.want != nil {
				if err != nil {
					t.Fatalf("Parse() error = %v", err)
				}
				if got := s.Steps[0].Action; got != tt.want {
					t.Errorf("action = %#v, want %#v", got, tt.want)
				}
				return
			}
			var ve failure.ValidationErrors
			if !errors.As(err, &ve) {
				t.Fatalf("Parse() error = %v, want ValidationErrors", err)
			}
			found := false
			for _, e := range ve {
				found = found || strings.HasPrefix(e.Pointer, tt.wantPtr)
			}
			if !found {
				t.Errorf("errors = %v, want one at %s", ve, tt.wantPtr)
			}
		})
	}
}

func TestPageWait_nameAndTarget(t *testing.T) {
	if a := (WaitText{Text: "Done."}); a.Name() != "wait" || a.Target() != "Done." {
		t.Errorf("WaitText = %q, %q", a.Name(), a.Target())
	}
	if a := (WaitIdle{}); a.Name() != "wait" || a.Target() != "" {
		t.Errorf("WaitIdle = %q, %q", a.Name(), a.Target())
	}
}

// A step written back reads back the same, with the timeout always spelled out.
func TestPageWait_roundTrips(t *testing.T) {
	for _, a := range []Action{
		WaitText{Text: "Done.", Timeout: 45 * time.Second},
		WaitIdle{Quiet: time.Second, Timeout: 30 * time.Second},
	} {
		data, err := json.Marshal(Step{Action: a})
		if err != nil {
			t.Fatal(err)
		}
		var back Step
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		if back.Action != a {
			t.Errorf("round trip %s = %#v, want %#v", data, back.Action, a)
		}
	}
}

// Decision 101: a text or idle wait counts at its timeout toward the cap; a
// selector wait still counts for nothing.
func TestParse_pageWaitsCountAtTheirTimeout(t *testing.T) {
	cap := func(w ...string) string {
		return "name: demo\nsteps:\n  - wait: " + strings.Join(w, "\n  - wait: ") + "\n"
	}
	if _, err := Parse([]byte(cap(`{text: x, timeout: 300000}`, `{idle: 1000, timeout: 300000}`, `{text: y, timeout: 300000}`))); err != nil {
		t.Errorf("three timeouts of 300000 = the cap exactly: %v", err)
	}
	_, err := Parse([]byte(cap(`{text: x, timeout: 300000}`, `{idle: 1000, timeout: 300000}`, `{text: y, timeout: 300000}`, "1")))
	var ve failure.ValidationErrors
	if !errors.As(err, &ve) || len(ve) != 1 || ve[0].Pointer != "/steps/3/wait" || !strings.Contains(ve[0].Message, "900001 ms") {
		t.Errorf("err = %v, want one error at /steps/3/wait", err)
	}
	// With no timeout a text wait counts its 30 s default.
	_, err = Parse([]byte(cap("300000", "300000", "300000", `{text: x}`)))
	if !errors.As(err, &ve) || ve[0].Pointer != "/steps/3/wait" || !strings.Contains(ve[0].Message, "930000 ms") {
		t.Errorf("default timeout: %v", err)
	}
}

// The schema's maxima for the page waits are MaxPageWaitMs and MinIdleMs.
func TestSchema_pageWaitLimitsEqualTheConstants(t *testing.T) {
	var doc struct {
		Defs struct {
			Step struct {
				Properties struct {
					Wait struct {
						Else struct {
							Then struct {
								Properties struct {
									Idle struct {
										Minimum int `json:"minimum"`
										Maximum int `json:"maximum"`
									} `json:"idle"`
									Timeout struct {
										Maximum int `json:"maximum"`
									} `json:"timeout"`
								} `json:"properties"`
							} `json:"then"`
						} `json:"else"`
					} `json:"wait"`
				} `json:"properties"`
			} `json:"step"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(SchemaJSON(), &doc); err != nil {
		t.Fatal(err)
	}
	p := doc.Defs.Step.Properties.Wait.Else.Then.Properties
	if p.Idle.Maximum != MaxPageWaitMs || p.Timeout.Maximum != MaxPageWaitMs || p.Idle.Minimum != MinIdleMs {
		t.Errorf("schema idle %d..%d, timeout max %d; constants %d..%d", p.Idle.Minimum, p.Idle.Maximum, p.Timeout.Maximum, MinIdleMs, MaxPageWaitMs)
	}
	if DefaultPageWaitMs > MaxPageWaitMs {
		t.Error("the default page wait is above the maximum")
	}
}

// get_script_schema carries the new forms, derived from the one schema.
func TestSchemaJSON_namesThePageWaitForms(t *testing.T) {
	for _, want := range []string{`"idle"`, `"text"`, "DOM text only"} {
		if !strings.Contains(string(SchemaJSON()), want) {
			t.Errorf("schema lacks %s", want)
		}
	}
}
