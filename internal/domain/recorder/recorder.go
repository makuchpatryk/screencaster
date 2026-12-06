// Package recorder runs the steps of one language in a fresh recorded browser
// and decides when each step starts (BR-003, FR-007). It does not synthesize
// audio, assemble video or choose output names.
package recorder

import (
	"context"
	"errors"
	"fmt"
	"time"

	"screencaster/internal/domain/executor"
	"screencaster/internal/domain/failure"
	"screencaster/internal/domain/script"
)

// MarkerHold is how long the sync marker stays on screen after the page opens.
// Playwright's video starts 0.5-1.5 s after the page in some runs (bimodal,
// ARCHITECTURE §17.1), so a shorter marker could end before the video begins
// and the assembler would find nothing to align on (decision 69).
const MarkerHold = 2 * time.Second

// narrationLag is how long after a step starts its narration is placed. The
// effect of an action reaches the video later than the step start: the call
// returns, the page paints, the screencast delivers the frame. Placing the clip
// at the start made the picture trail the voice by 10-180 ms, and the FR-007
// bound (+-100 ms) failed about every second render. One fixed value for every
// action; the wait between steps does not include it (decision 80).
const narrationLag = 70 * time.Millisecond

// Session is the browser the recorder drives. adapters/browser implements it; tests
// use a fake. Close returns the finished video's path.
type Session interface {
	executor.Page
	// Start opens the page; recording begins here, on the sync marker.
	Start() error
	// HideMarker removes the sync marker and returns once a frame without it
	// has been painted.
	HideMarker() error
	// Close finishes the video and returns its path.
	Close() (videoPath string, err error)
	// Abort drops the session fast and discards the video.
	Abort()
}

// LaunchOptions configure the fresh browser context of one recording
// (FR-004).
type LaunchOptions struct {
	VideoDir     string
	StorageState *script.StorageState
	HTTP         *script.HTTPAuth
	StartImage   string // picture the page shows until the first goto paints; "": plain
}

// Recorder records one language at a time. Launch, Now and Sleep are injected
// so timing is testable with a fake clock; New fills in the real ones.
type Recorder struct {
	// Launch opens a session that records video into o.VideoDir.
	Launch func(ctx context.Context, o LaunchOptions) (Session, error)
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration) error
}

// New returns a Recorder on the real clock.
func New(launch func(ctx context.Context, o LaunchOptions) (Session, error)) Recorder {
	return Recorder{Launch: launch, Now: time.Now, Sleep: sleep}
}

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

// Input is one language's recording job. Clips maps a step index (0-based, into
// Steps) to the duration of its narration clip. OnStep, when set, is called
// with the 0-based index right before each step runs (CLI progress).
type Input struct {
	Steps        []script.Step
	Clips        map[int]time.Duration
	Lang         string
	Dir          string               // video output directory
	StorageState *script.StorageState // nil: logged-out session
	HTTP         *script.HTTPAuth     // nil: no basic auth, no extra headers (decision 100)
	StartImage   string               // the start card's picture, continued until the first page loads
	OnStep       func(i int)
}

// Output is a finished recording. Offsets[i] is where the narration of Steps[i]
// is placed in the video: the step's start plus narrationLag, measured from the
// end of the sync marker (never negative), for placing the narration clips
// (FR-009.1). The assembler cuts the video at the same point (decision 69).
// Cuts are the stretches of the recording a `skip` wait dropped, in recording
// time, in order; Offsets are already moved earlier by every cut before them,
// so they are positions in the cut video (decision 104).
type Output struct {
	WebmPath string
	Offsets  []time.Duration
	Cuts     []Cut
}

// Record runs the steps. The first failing step stops everything: the browser
// is aborted and a *failure.Failure with Lang set is returned (BR-004). If ctx
// ends, ctx.Err() is returned. Temp files live under in.Dir; the caller removes
// them.
func (r Recorder) Record(ctx context.Context, in Input) (Output, error) {
	sess, err := r.Launch(ctx, LaunchOptions{VideoDir: in.Dir, StorageState: in.StorageState, HTTP: in.HTTP, StartImage: in.StartImage})
	if err != nil {
		return Output{}, fmt.Errorf("launch browser (%s): %w", in.Lang, err)
	}
	ex := executor.New(sess, executor.Mode{Visuals: true})
	ex.UseClock(r.Now, r.Sleep)

	if err := sess.Start(); err != nil {
		sess.Abort()
		return Output{}, fmt.Errorf("start page (%s): %w", in.Lang, err)
	}
	// The page opens on the sync marker. Its end is time 0 for the offsets
	// here and for the video cut in the assembler (ARCHITECTURE §5, decision 69).
	if err := r.Sleep(ctx, MarkerHold); err != nil {
		sess.Abort()
		return Output{}, err
	}
	if err := sess.HideMarker(); err != nil {
		sess.Abort()
		return Output{}, fmt.Errorf("hide sync marker (%s): %w", in.Lang, err)
	}
	t0 := r.Now()

	offsets := make([]time.Duration, len(in.Steps))
	var tl timeline
	// narrationEnd is where the last placed clip ends, from t0, in recording
	// time: the tail wait below compares it with the recording clock, not with
	// the cut video's.
	var narrationEnd time.Duration
	for i, step := range in.Steps {
		start := r.Now()
		at := max(start.Sub(t0), 0) + narrationLag // recording time
		offsets[i] = tl.toOutput(at)
		if clip := in.Clips[i]; clip > 0 {
			narrationEnd = max(narrationEnd, at+clip)
		}
		if in.OnStep != nil {
			in.OnStep(i)
		}

		err := ex.Run(ctx, i+1, step)
		if err == nil {
			err = r.waitForClip(ctx, start, in.Clips[i])
		}
		if err != nil {
			sess.Abort()
			return Output{}, stepError(ctx, in.Lang, err)
		}
		if step.Skip {
			// The app has waited; its frames leave the video. Both ends are
			// measured on the recording clock the offsets use.
			tl.add(quantise(max(start.Sub(t0), 0), r.Now().Sub(t0)))
		}
	}

	// The assembler does not trim or pad audio, so the video must cover it. The
	// last clip is placed narrationLag late and can end after the last step does
	// (ARCHITECTURE §5: the video always covers the audio).
	if rest := narrationEnd - r.Now().Sub(t0); rest > 0 {
		if err := r.Sleep(ctx, rest); err != nil {
			sess.Abort()
			return Output{}, err
		}
	}

	path, err := sess.Close()
	if err != nil {
		return Output{}, fmt.Errorf("close browser (%s): %w", in.Lang, err)
	}
	if path == "" {
		return Output{}, fmt.Errorf("no video recorded (%s)", in.Lang)
	}
	return Output{WebmPath: path, Offsets: offsets, Cuts: tl.cuts}, nil
}

// waitForClip holds the next step back until start+clip, so a narrated step
// lasts max(action, clip) (FR-007). An un-narrated step has clip 0.
func (r Recorder) waitForClip(ctx context.Context, start time.Time, clip time.Duration) error {
	if rest := clip - r.Now().Sub(start); rest > 0 {
		return r.Sleep(ctx, rest)
	}
	return nil
}

// stepError reports a cancelled ctx as itself and anything else with the
// language filled in.
func stepError(ctx context.Context, lang string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var f *failure.Failure
	if errors.As(err, &f) {
		f.Lang = lang
	}
	return err
}
