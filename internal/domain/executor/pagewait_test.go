package executor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"screencaster/internal/domain/failure"
	"screencaster/internal/domain/script"
)

// fakeClock is the clock of the page waits: sleep advances it, so a wait of
// minutes runs instantly and the timeout rule is exact.
type fakeClock struct {
	t      time.Time
	sleeps int
}

func (c *fakeClock) now() time.Time { return c.t }
func (c *fakeClock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.sleeps++
	c.t = c.t.Add(d)
	return nil
}

func withClock(p Page) (*Executor, *fakeClock) {
	e := New(p, Mode{})
	c := &fakeClock{t: time.Unix(1000, 0)}
	e.now, e.sleep = c.now, c.sleep
	return e, c
}

func TestRun_waitTextFoundOnTheThirdPoll(t *testing.T) { // decision 101
	p := &fakePage{texts: []string{"Loading", "Loading.", "All Done. Bye"}}
	e, c := withClock(p)
	step := script.Step{Action: script.WaitText{Text: "Done.", Timeout: 30 * time.Second}}
	if err := e.Run(context.Background(), 1, step); err != nil {
		t.Fatal(err)
	}
	if p.nText != 3 || c.sleeps != 2 {
		t.Errorf("polls = %d, sleeps = %d; want 3 and 2", p.nText, c.sleeps)
	}
}

// The page's own line wrap and spacing do not hide the text; the match stays
// case-sensitive.
func TestRun_waitTextNormalisesWhitespaceAndKeepsCase(t *testing.T) {
	e, _ := withClock(&fakePage{texts: []string{"Build\n  finished   OK\n"}})
	if err := e.Run(context.Background(), 1, script.Step{Action: script.WaitText{Text: "finished OK", Timeout: time.Second}}); err != nil {
		t.Errorf("wrapped text: %v", err)
	}
	e, _ = withClock(&fakePage{texts: []string{"build finished ok"}})
	if err := e.Run(context.Background(), 1, script.Step{Action: script.WaitText{Text: "Finished OK", Timeout: time.Second}}); err == nil {
		t.Error("a different case matched")
	}
}

func TestRun_waitTextTimeoutFailsWithTheVisibleText(t *testing.T) {
	p := &fakePage{texts: []string{"Still running..."}}
	e, c := withClock(p)
	err := e.Run(context.Background(), 4, script.Step{Action: script.WaitText{Text: "Done.", Timeout: 1050 * time.Millisecond}})
	var f *failure.Failure
	if !errors.As(err, &f) || f.Step == nil || *f.Step != 4 || f.Action != "wait" || f.Target != "Done." {
		t.Fatalf("err = %v, want a step failure for wait Done.", err)
	}
	for _, want := range []string{"timed out after 1050 ms", `"Done."`, "Still running..."} {
		if !strings.Contains(f.Message, want) {
			t.Errorf("message %q lacks %q", f.Message, want)
		}
	}
	if got := c.t.Sub(time.Unix(1000, 0)); got != 1050*time.Millisecond {
		t.Errorf("waited %v, want exactly the timeout (the last poll is shortened)", got)
	}
}

func TestRun_waitTextEvidenceIsCut(t *testing.T) {
	p := &fakePage{texts: []string{strings.Repeat("line of text\n", 1000)}}
	e, _ := withClock(p)
	err := e.Run(context.Background(), 1, script.Step{Action: script.WaitText{Text: "zzz", Timeout: time.Millisecond}})
	var f *failure.Failure
	if !errors.As(err, &f) || len(f.Message) > MaxEvidence+200 {
		t.Errorf("message length = %d, want about %d at most", len(f.Message), MaxEvidence)
	}
}

// A page wait is bounded by its own timeout, never by ActionTimeout.
func TestRun_pageWaitIsNotBoundedByActionTimeout(t *testing.T) {
	old := ActionTimeout
	ActionTimeout = time.Millisecond
	defer func() { ActionTimeout = old }()
	p := &fakePage{texts: []string{"", "", "", "ready"}}
	e, _ := withClock(p)
	if err := e.Run(context.Background(), 1, script.Step{Action: script.WaitText{Text: "ready", Timeout: 120 * time.Second}}); err != nil {
		t.Errorf("a 120 s text wait with ActionTimeout 1 ms: %v", err)
	}
}

func frame(s string) []byte { return []byte(s) }

func TestRun_waitIdleSettlesAfterTheLastChange(t *testing.T) {
	// Probes every 200 ms: a, b, c, c, c, c, c, c: it changes until the 3rd
	// probe (t=400); idle 1000 ms is reached at t=1400, the 8th probe.
	p := &fakePage{frames: [][]byte{frame("a"), frame("b"), frame("c")}}
	e, c := withClock(p)
	if err := e.Run(context.Background(), 1, script.Step{Action: script.WaitIdle{Quiet: time.Second, Timeout: 30 * time.Second}}); err != nil {
		t.Fatal(err)
	}
	if got := c.t.Sub(time.Unix(1000, 0)); got != 1400*time.Millisecond {
		t.Errorf("settled at %v, want 1.4 s", got)
	}
}

// A page that is already still still waits the quiet time.
func TestRun_waitIdleOnAStillPageWaitsTheQuietTime(t *testing.T) {
	e, c := withClock(&fakePage{frames: [][]byte{frame("still")}})
	if err := e.Run(context.Background(), 1, script.Step{Action: script.WaitIdle{Quiet: 600 * time.Millisecond, Timeout: 30 * time.Second}}); err != nil {
		t.Fatal(err)
	}
	if got := c.t.Sub(time.Unix(1000, 0)); got != 600*time.Millisecond {
		t.Errorf("settled at %v, want 600 ms", got)
	}
}

func TestRun_waitIdleTimeoutFailsWithTheSnapshot(t *testing.T) {
	var frames [][]byte
	for i := range 50 {
		frames = append(frames, []byte{byte(i)}) // never the same twice
	}
	p := &fakePage{frames: frames, snapshot: `- button "Busy"`}
	e, _ := withClock(p)
	err := e.Run(context.Background(), 2, script.Step{Action: script.WaitIdle{Quiet: time.Second, Timeout: 2 * time.Second}})
	var f *failure.Failure
	if !errors.As(err, &f) || f.Action != "wait" {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"timed out after 2000 ms", "idle for 1000 ms", `- button "Busy"`} {
		if !strings.Contains(f.Message, want) {
			t.Errorf("message %q lacks %q", f.Message, want)
		}
	}
}

func TestRun_pageWaitsStopOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, a := range []script.Action{
		script.WaitText{Text: "x", Timeout: time.Minute},
		script.WaitIdle{Quiet: time.Second, Timeout: time.Minute},
	} {
		e, _ := withClock(&fakePage{frames: [][]byte{frame("a"), frame("b")}})
		if err := e.Run(ctx, 1, script.Step{Action: a}); err == nil {
			t.Errorf("%T: a cancelled ctx did not stop the wait", a)
		}
	}
}

func TestQuiet_observe(t *testing.T) {
	var q quiet
	steps := []struct {
		at    time.Duration
		frame string
		want  time.Duration
	}{
		{0, "a", 0}, // the first frame starts the count
		{200 * time.Millisecond, "a", 200 * time.Millisecond},
		{400 * time.Millisecond, "b", 0}, // a change restarts it
		{600 * time.Millisecond, "b", 200 * time.Millisecond},
		{800 * time.Millisecond, "a", 0}, // changing back is a change
		{1000 * time.Millisecond, "", 0}, // an empty frame differs from "a"
		{1200 * time.Millisecond, "", 200 * time.Millisecond},
	}
	for _, s := range steps {
		if got := q.observe(s.at, []byte(s.frame)); got != s.want {
			t.Errorf("observe(%v, %q) = %v, want %v", s.at, s.frame, got, s.want)
		}
	}
}

func TestCut_atALineBoundary(t *testing.T) {
	long := strings.Repeat("0123456789\n", 20)
	got, cut := Cut(long, 35)
	if !cut || got != strings.Repeat("0123456789\n", 3)[:32] || len(got) > 35 {
		t.Errorf("Cut = %q, %v", got, cut)
	}
	if got, cut := Cut("short", 35); got != "short" || cut {
		t.Errorf("Cut(short) = %q, %v", got, cut)
	}
	if got, cut := Cut(strings.Repeat("x", 50), 10); got != "" || !cut {
		t.Errorf("no newline: %q, %v", got, cut)
	}
}
