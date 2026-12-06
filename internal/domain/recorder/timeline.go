package recorder

import "time"

// FrameRate is the constant frame rate of every output video (decision 50).
// The assembler reads it too, so a cut and the frames it removes agree.
const FrameRate = 30

// Cut is one stretch of the recording that is dropped from the video, in
// recording time (from the end of the sync marker) and on the FrameRate grid:
// the frames whose time lies in [Start, End) are removed (decision 104). Both
// ends are multiples of 1/FrameRate, so the arithmetic of the frames and of the
// narration offsets is the same.
type Cut struct{ Start, End time.Duration }

// quantise returns the cut that drops exactly the frames whose time lies in
// [from, to): both ends round up to the next frame boundary.
func quantise(from, to time.Duration) Cut {
	return Cut{Start: frameTime(frameCeil(from)), End: frameTime(frameCeil(to))}
}

// frameCeil is the index of the first frame at or after d.
func frameCeil(d time.Duration) int64 {
	n := d.Nanoseconds() * FrameRate
	f := n / int64(time.Second)
	if n%int64(time.Second) != 0 && n > 0 {
		f++
	}
	return f
}

// frameTime is the time of frame n.
func frameTime(n int64) time.Duration {
	return time.Duration(n) * time.Second / FrameRate
}

// timeline maps recording time to output time once some stretches are cut. It
// is the one place that knows both, so the clip offsets, the subtitle cues and
// the assembler's frame list cannot disagree (CODE_QUALITY, DRY).
type timeline struct{ cuts []Cut }

// add records a cut; cuts arrive in recording order. An empty cut (a skip that
// lasted under a frame) is ignored.
func (t *timeline) add(c Cut) {
	if c.End > c.Start {
		t.cuts = append(t.cuts, c)
	}
}

// toOutput is the output time of recording time rec: rec less every cut before
// it. A time inside a cut maps to where that cut begins in the output, and the
// result is never negative.
func (t *timeline) toOutput(rec time.Duration) time.Duration {
	var removed time.Duration
	for _, c := range t.cuts {
		switch {
		case rec < c.Start:
			return max(rec-removed, 0)
		case rec < c.End:
			return max(c.Start-removed, 0)
		}
		removed += c.End - c.Start
	}
	return max(rec-removed, 0)
}
