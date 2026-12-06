// Package executor runs one script step against a Page (FR-005, FR-006). It is
// the single implementation of step semantics, shared by render and
// explore_page so a selector that works in one works in the other (ARCHITECTURE
// §7). It knows nothing about timing between steps or narration.
package executor

import (
	"context"
	"fmt"
	"strings"
	"time"

	"screencaster/internal/domain/failure"
	"screencaster/internal/domain/script"
)

// ActionTimeout bounds every page action; there is no retry (BR-004, FR-008).
// A variable only so the e2e tests can shorten it; production never sets it.
var ActionTimeout = 30 * time.Second

const (
	// GlideSteps is the number of interpolated mouse moves before an
	// interaction (FR-006).
	GlideSteps = 25
	// TypeDelay is the pause between typed characters (FR-006).
	TypeDelay = 60 * time.Millisecond
)

// Page is what the executor needs from a browser page. Each call is bounded by
// ActionTimeout. Selectors are strict: one matching several elements is an
// error, never a silent click on the first (ARCHITECTURE §7).
type Page interface {
	// Goto navigates and waits for the load event.
	Goto(url string) error
	Click(selector string) error
	// Fill types v into the element, delay apart per character.
	Fill(selector, v string, delay time.Duration) error
	Select(selector, v string) error
	// Press presses key, focused on selector when it is not empty.
	Press(selector, key string) error
	Hover(selector string) error
	ScrollIntoView(selector string) error
	ScrollTo(y int) error
	WaitVisible(selector string) error
	// MoveTo glides the mouse to the element's center in steps moves.
	MoveTo(selector string, steps int) error
	// VisibleText returns the text the page shows (document.body.innerText).
	VisibleText() (string, error)
	// ViewportPNG returns the viewport as a PNG with the caret hidden. It does
	// not stop animations or move the cursor overlay: the page is recorded.
	ViewportPNG() ([]byte, error)
	// AriaSnapshot returns the body's accessibility tree as indented text.
	AriaSnapshot() (string, error)
}

const (
	// TextPoll and ProbeInterval are how often wait {text} and wait {idle}
	// look at the page (decision 101).
	TextPoll      = 100 * time.Millisecond
	ProbeInterval = 200 * time.Millisecond
	// MaxEvidence caps the page text or snapshot a timed-out page wait puts
	// into its error.
	MaxEvidence = 4000
)

// Mode picks between rendering and exploring. Visuals turns on the cursor
// glide and the typing delay; the cursor overlay itself is an init script
// installed by the browser (FR-006).
type Mode struct{ Visuals bool }

// Executor runs steps against one page.
type Executor struct {
	page Page
	mode Mode
	// now and sleep are the clock of the page waits; tests replace them.
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// New returns an executor for page p. goto URLs are absolute, checked by
// script.Parse (BR-010), and go to the page as they are.
func New(p Page, m Mode) *Executor {
	return &Executor{page: p, mode: m, now: time.Now, sleep: sleep}
}

// UseClock replaces the clock the waits run on (a sleep, a text wait, an idle
// wait), so the recorder, whose own clock is injected, times a step and a wait
// on the same one (BR-003, decision 104). New starts with the real clock.
func (e *Executor) UseClock(now func() time.Time, sleep func(context.Context, time.Duration) error) {
	e.now, e.sleep = now, sleep
}

// Run executes step s, the i-th (1-based) of the script. Any error comes back
// as *failure.Failure without Lang; the recorder fills that in.
func (e *Executor) Run(ctx context.Context, i int, s script.Step) error {
	if err := ctx.Err(); err != nil {
		return failure.Step(i, "", s.Action.Name(), s.Action.Target(), err)
	}
	if err := e.dispatch(ctx, s.Action); err != nil {
		return failure.Step(i, "", s.Action.Name(), s.Action.Target(), err)
	}
	return nil
}

// dispatch is the one place that maps an action to page calls (FR-005).
func (e *Executor) dispatch(ctx context.Context, a script.Action) error {
	switch a := a.(type) {
	case script.Goto:
		return e.page.Goto(a.URL)
	case script.Click:
		return e.interact(a.Selector, func() error { return e.page.Click(a.Selector) })
	case script.Hover:
		return e.interact(a.Selector, func() error { return e.page.Hover(a.Selector) })
	case script.Fill:
		return e.interact(a.Selector, func() error { return e.page.Fill(a.Selector, a.Value, e.typeDelay()) })
	case script.Select:
		return e.interact(a.Selector, func() error { return e.page.Select(a.Selector, a.Value) })
	case script.Press:
		return e.page.Press(a.Selector, a.Key)
	case script.ScrollInto:
		return e.page.ScrollIntoView(a.Selector)
	case script.ScrollTo:
		return e.page.ScrollTo(a.Y)
	case script.WaitFor:
		return e.page.WaitVisible(a.Selector)
	case script.Pause:
		// A declared sleep is bounded by its own value and the script caps
		// (script.MaxWaitMs, script.MaxTotalWaitMs), not by ActionTimeout:
		// BR-004's 30 s bound is for page actions (decision 92).
		return e.sleep(ctx, a.D)
	case script.WaitText:
		return e.waitText(ctx, a)
	case script.WaitIdle:
		return e.waitIdle(ctx, a)
	}
	return fmt.Errorf("unknown action %T", a)
}

// waitText polls the page's visible text until it holds a.Text. Both are
// whitespace-normalised, so a wrapped line still matches; the match is a
// case-sensitive substring. A timeout fails the step with the text the page
// showed (decision 101).
func (e *Executor) waitText(ctx context.Context, a script.WaitText) error {
	start, want := e.now(), normalise(a.Text)
	for {
		text, err := e.page.VisibleText()
		if err != nil {
			return err
		}
		if strings.Contains(normalise(text), want) {
			return nil
		}
		elapsed := e.now().Sub(start)
		if elapsed >= a.Timeout {
			shown, _ := Cut(text, MaxEvidence)
			return fmt.Errorf("timed out after %d ms waiting for text %q; visible text at the timeout:\n%s", a.Timeout.Milliseconds(), a.Text, shown)
		}
		if err := e.sleep(ctx, min(TextPoll, a.Timeout-elapsed)); err != nil {
			return err
		}
	}
}

// waitIdle probes the viewport until it has not changed for a.Quiet. The
// cursor overlay is left alone: a wait sends no mouse event, so it sits still.
// A timeout fails the step with the page's accessibility snapshot.
func (e *Executor) waitIdle(ctx context.Context, a script.WaitIdle) error {
	start := e.now()
	var q quiet
	for {
		frame, err := e.page.ViewportPNG()
		if err != nil {
			return err
		}
		elapsed := e.now().Sub(start)
		if q.observe(elapsed, frame) >= a.Quiet {
			return nil
		}
		if elapsed >= a.Timeout {
			msg := fmt.Sprintf("timed out after %d ms waiting for the page to be idle for %d ms (no pixel change)", a.Timeout.Milliseconds(), a.Quiet.Milliseconds())
			if snap, err := e.page.AriaSnapshot(); err == nil {
				shown, _ := Cut(snap, MaxEvidence)
				msg += "; last page snapshot:\n" + shown
			}
			return fmt.Errorf("%s", msg)
		}
		if err := e.sleep(ctx, min(ProbeInterval, a.Timeout-elapsed)); err != nil {
			return err
		}
	}
}

// normalise collapses every run of whitespace to one space.
func normalise(s string) string { return strings.Join(strings.Fields(s), " ") }

// Cut shortens s to at most max bytes at a line boundary and says whether it
// cut. explore_page's snapshot and a timed-out wait's evidence share it.
func Cut(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	cut := strings.LastIndex(s[:max], "\n")
	if cut < 0 {
		cut = 0
	}
	return s[:cut], true
}

// interact glides the mouse to the element first when Visuals is on, so the
// video shows the cursor arriving before the action (FR-006).
func (e *Executor) interact(selector string, do func() error) error {
	if e.mode.Visuals {
		if err := e.page.MoveTo(selector, GlideSteps); err != nil {
			return err
		}
	}
	return do()
}

func (e *Executor) typeDelay() time.Duration {
	if e.mode.Visuals {
		return TypeDelay
	}
	return 0
}

// sleep waits d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
