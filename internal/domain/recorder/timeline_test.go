package recorder

import (
	"context"
	"reflect"
	"testing"
	"time"

	"screencaster/internal/domain/script"
)

const ms = time.Millisecond

func TestQuantise(t *testing.T) { // both ends round up to the next frame
	tests := []struct {
		name     string
		from, to time.Duration
		want     Cut
	}{
		{"on the grid", 4000 * ms, 24000 * ms, Cut{4000 * ms, 24000 * ms}},
		{"off the grid", 4010 * ms, 24010 * ms, Cut{4033333333, 24033333333}},
		{"under a frame", 4001 * ms, 4010 * ms, Cut{4033333333, 4033333333}},
		{"from zero", 0, 1000 * ms, Cut{0, time.Second}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := quantise(tt.from, tt.to); got != tt.want {
				t.Errorf("quantise(%v, %v) = %v, want %v", tt.from, tt.to, got, tt.want)
			}
		})
	}
}

func TestFrameTime_isTheInverseOnTheGrid(t *testing.T) {
	for n := int64(0); n < 3000; n++ {
		if got := frameCeil(frameTime(n)); got != n {
			t.Fatalf("frameCeil(frameTime(%d)) = %d", n, got)
		}
	}
}

func TestTimeline_toOutput(t *testing.T) {
	var tl timeline
	// No cut: the identity.
	if got := tl.toOutput(5 * time.Second); got != 5*time.Second {
		t.Errorf("no cut: %v", got)
	}
	tl.add(Cut{4 * time.Second, 24 * time.Second})
	tl.add(Cut{30 * time.Second, 31 * time.Second})
	tl.add(Cut{40 * time.Second, 40 * time.Second}) // empty: ignored
	if len(tl.cuts) != 2 {
		t.Fatalf("cuts = %v, want the empty one dropped", tl.cuts)
	}
	tests := []struct{ rec, want time.Duration }{
		{0, 0},
		{3999 * ms, 3999 * ms},
		{4 * time.Second, 4 * time.Second},   // the cut's own start
		{10 * time.Second, 4 * time.Second},  // inside: where the cut begins
		{24 * time.Second, 4 * time.Second},  // exactly at End is outside, and moves up to Start
		{24070 * ms, 4070 * ms},              // after one cut
		{30 * time.Second, 10 * time.Second}, // second cut starts
		{31 * time.Second, 10 * time.Second}, // second cut ends
		{32 * time.Second, 11 * time.Second}, // after both (20 s + 1 s removed)
	}
	for _, tt := range tests {
		if got := tl.toOutput(tt.rec); got != tt.want {
			t.Errorf("toOutput(%v) = %v, want %v", tt.rec, got, tt.want)
		}
	}
	// Never negative, never going back: a sweep.
	prev := time.Duration(-1)
	for rec := time.Duration(0); rec < 60*time.Second; rec += 7 * ms {
		got := tl.toOutput(rec)
		if got < 0 || got < prev {
			t.Fatalf("toOutput(%v) = %v after %v", rec, got, prev)
		}
		prev = got
	}
}

func skipWait(d time.Duration) script.Step {
	return script.Step{Action: script.Pause{D: d}, Skip: true}
}

// The worked example of the spec: narrated A (4 s clip), a skipped 20 s wait,
// narrated B (2 s clip). B is placed at 4070 ms in the cut video, the cut is
// [4 s, 24 s), and the recording is held until B's clip ends in recording time.
func TestRecord_skipMovesLaterNarrationEarlier(t *testing.T) { // decision 104, FR-007
	clk := &clock{t: time.Unix(1000, 0)}
	sess := &fakeSession{clk: clk}
	out, err := newRecorder(sess).Record(context.Background(), Input{
		Steps: []script.Step{click("#a"), skipWait(20 * time.Second), click("#b")},
		Clips: map[int]time.Duration{0: 4 * time.Second, 2: 2 * time.Second}, Lang: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Cut{{4 * time.Second, 24 * time.Second}}; !reflect.DeepEqual(out.Cuts, want) {
		t.Errorf("cuts = %v, want %v", out.Cuts, want)
	}
	if out.Offsets[0] != narrationLag || out.Offsets[2] != 4*time.Second+narrationLag {
		t.Errorf("offsets = %v, want A at 70 ms and B at 4070 ms", out.Offsets)
	}
	// The recording runs 26070 ms (B's clip ends at 24070+2000 in recording
	// time); the cut video is 6070 ms, exactly where B's clip ends.
	if got := sess.closedAt.Sub(sess.hiddenAt); got != 26070*ms {
		t.Errorf("recording = %v, want 26.07 s", got)
	}
	if got := sess.closedAt.Sub(sess.hiddenAt) - 20*time.Second; got != out.Offsets[2]+2*time.Second {
		t.Errorf("cut video = %v, want it to end with B's clip at %v", got, out.Offsets[2]+2*time.Second)
	}
}

func TestRecord_skipAsFirstStepCutsFromTheStart(t *testing.T) {
	clk := &clock{t: time.Unix(1000, 0)}
	sess := &fakeSession{clk: clk}
	out, err := newRecorder(sess).Record(context.Background(), Input{
		Steps: []script.Step{skipWait(3 * time.Second), click("#a")}, Lang: "en",
		Clips: map[int]time.Duration{1: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Cut{{0, 3 * time.Second}}; !reflect.DeepEqual(out.Cuts, want) {
		t.Errorf("cuts = %v, want %v", out.Cuts, want)
	}
	if out.Offsets[1] != narrationLag {
		t.Errorf("offset after a leading skip = %v, want %v", out.Offsets[1], narrationLag)
	}
}

func TestRecord_skipAsLastStepCutsTheTail(t *testing.T) {
	clk := &clock{t: time.Unix(1000, 0)}
	sess := &fakeSession{clk: clk, actionTime: 500 * ms}
	out, err := newRecorder(sess).Record(context.Background(), Input{
		Steps: []script.Step{click("#a"), skipWait(5 * time.Second)}, Lang: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Cut{{500 * ms, 5500 * ms}}
	if !reflect.DeepEqual(out.Cuts, want) {
		t.Errorf("cuts = %v, want %v (the click takes 500 ms, then 5 s are cut)", out.Cuts, want)
	}
}

func TestRecord_twoSkipsAccumulate(t *testing.T) {
	clk := &clock{t: time.Unix(1000, 0)}
	sess := &fakeSession{clk: clk}
	out, err := newRecorder(sess).Record(context.Background(), Input{
		Steps: []script.Step{skipWait(2 * time.Second), click("#a"), skipWait(3 * time.Second), click("#b")}, Lang: "en",
		Clips: map[int]time.Duration{3: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Cut{{0, 2 * time.Second}, {2 * time.Second, 5 * time.Second}}; !reflect.DeepEqual(out.Cuts, want) {
		t.Errorf("cuts = %v, want %v", out.Cuts, want)
	}
	if out.Offsets[3] != narrationLag {
		t.Errorf("offset after both cuts = %v, want %v", out.Offsets[3], narrationLag)
	}
}

// A script with no skip keeps the offsets and the clock it always had.
func TestRecord_noSkipHasNoCuts(t *testing.T) {
	clk := &clock{t: time.Unix(1000, 0)}
	sess := &fakeSession{clk: clk, actionTime: 500 * ms}
	out, err := newRecorder(sess).Record(context.Background(), Input{
		Steps: []script.Step{click("#a"), click("#b")}, Lang: "en",
	})
	if err != nil || out.Cuts != nil {
		t.Errorf("cuts = %v, %v; want none", out.Cuts, err)
	}
}
