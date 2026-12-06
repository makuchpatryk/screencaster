package derive

import (
	"fmt"
	"math"
	"time"
)

// The ranges of the parameters. A value outside is a tool error that names the
// range and the value, like the script's own messages.
const (
	minGIFWidth, maxGIFWidth     = 16, 1920
	minFPS, maxFPS               = 1, 30
	minColors, maxColors         = 2, 256
	minEvery, maxEvery           = 0.5, 600.0 // seconds
	minSheetWidth, maxSheetWidth = 160, 960
	minCols, maxCols             = 1, 6
	tenth                        = 100 * time.Millisecond
)

func orInt(p *int, def int) int {
	if p != nil {
		return *p
	}
	return def
}

func inRange(name string, v, lo, hi int) error {
	if v < lo || v > hi {
		return fmt.Errorf("%s must be between %d and %d: %d", name, lo, hi, v)
	}
	return nil
}

// gifOpts is a checked mp4_to_gif request. end 0 means to the end of the video.
type gifOpts struct {
	width, fps, colors int
	maxBytes           int64 // 0: no limit
	start, end         time.Duration
}

// checkGIF checks every number that needs no video: ranges, and start before
// end. The video's length comes later (within).
func checkGIF(req GIFRequest) (gifOpts, error) {
	o := gifOpts{
		width:  orInt(req.Width, DefaultGIF.Width),
		fps:    orInt(req.FPS, DefaultGIF.FPS),
		colors: orInt(req.Colors, DefaultGIF.Colors),
	}
	for _, c := range []struct {
		name   string
		v      int
		lo, hi int
	}{
		{"width", o.width, minGIFWidth, maxGIFWidth},
		{"fps", o.fps, minFPS, maxFPS},
		{"colors", o.colors, minColors, maxColors},
	} {
		if err := inRange(c.name, c.v, c.lo, c.hi); err != nil {
			return gifOpts{}, err
		}
	}
	if req.MaxSizeMB != nil {
		if *req.MaxSizeMB <= 0 || math.IsNaN(*req.MaxSizeMB) {
			return gifOpts{}, fmt.Errorf("maxSizeMB must be greater than 0: %g", *req.MaxSizeMB)
		}
		o.maxBytes = int64(*req.MaxSizeMB * (1 << 20))
	}
	if req.Start != nil {
		if *req.Start < 0 {
			return gifOpts{}, fmt.Errorf("start must not be negative: %g", *req.Start)
		}
		o.start = seconds(*req.Start)
	}
	if req.End != nil {
		if *req.End <= *orFloat(req.Start, 0) {
			return gifOpts{}, fmt.Errorf("end must be after start: %g", *req.End)
		}
		o.end = seconds(*req.End)
	}
	return o, nil
}

func orFloat(p *float64, def float64) *float64 {
	if p != nil {
		return p
	}
	return &def
}

// seconds is s as a Duration, to the millisecond.
func seconds(s float64) time.Duration {
	return time.Duration(math.Round(s*1000)) * time.Millisecond
}

// within checks start and end against the video's length.
func (o gifOpts) within(dur time.Duration) error {
	if o.start >= dur {
		return fmt.Errorf("start must be before the end of the video (%.1f s): %g", dur.Seconds(), o.start.Seconds())
	}
	if o.end > dur {
		return fmt.Errorf("end must not be past the end of the video (%.1f s): %g", dur.Seconds(), o.end.Seconds())
	}
	return nil
}

// sheetOpts is a checked contact_sheet request; every 0 means the default for
// the video's length.
type sheetOpts struct {
	every       time.Duration // a whole number of tenths of a second, or 0
	width, cols int
}

func checkSheet(req SheetRequest) (sheetOpts, error) {
	o := sheetOpts{width: orInt(req.Width, DefaultSheet.Width), cols: orInt(req.Cols, DefaultSheet.Cols)}
	if req.Every != nil {
		if *req.Every < minEvery || *req.Every > maxEvery || math.IsNaN(*req.Every) {
			return sheetOpts{}, fmt.Errorf("every must be between %g and %g seconds: %g", minEvery, maxEvery, *req.Every)
		}
		// A whole number of tenths: fps=10/<tenths> then samples exactly, and the
		// timestamps returned are the ones the sheet shows.
		o.every = time.Duration(math.Round(*req.Every*10)) * tenth
	}
	if err := inRange("width", o.width, minSheetWidth, maxSheetWidth); err != nil {
		return sheetOpts{}, err
	}
	if err := inRange("cols", o.cols, minCols, maxCols); err != nil {
		return sheetOpts{}, err
	}
	if o.cols*o.width > MaxSheetWidth {
		return sheetOpts{}, fmt.Errorf("cols x width must be at most %d px: %d x %d", MaxSheetWidth, o.cols, o.width)
	}
	return o, nil
}

// sheetLayout is where a sheet's frames come from and how they are laid out.
type sheetLayout struct {
	every      time.Duration
	times      []float64 // seconds, one per frame
	cols, rows int
}

func (l sheetLayout) frames() int { return len(l.times) }

// layout fits the sheet to a video of length dur. With no every, the interval
// is defaultEvery(dur), so any length fits the frame cap; an explicit every
// that would need more than MaxFrames is refused, naming the one that fits.
func (o sheetOpts) layout(dur time.Duration) (sheetLayout, error) {
	every := o.every
	if every == 0 {
		every = defaultEvery(dur)
	}
	times := sampleTimes(dur, every)
	if len(times) > MaxFrames {
		return sheetLayout{}, fmt.Errorf("contact sheet would have %d frames, over the %d cap: use an interval of at least %.1f s",
			len(times), MaxFrames, fitEvery(dur).Seconds())
	}
	cols := min(o.cols, len(times))
	return sheetLayout{every: every, times: times, cols: cols, rows: (len(times) + cols - 1) / cols}, nil
}

// fitEvery is the smallest interval, to a tenth of a second, that gives at most
// MaxFrames frames for a video of length dur.
func fitEvery(dur time.Duration) time.Duration {
	n := int64(math.Ceil(float64(dur) / float64(MaxFrames) / float64(tenth)))
	return time.Duration(n) * tenth
}

// defaultEvery is DefaultSheet.Every, widened for a long video so the sheet
// still fits MaxFrames: max(5 s, duration/12 to a tenth of a second).
func defaultEvery(dur time.Duration) time.Duration {
	return max(seconds(DefaultSheet.Every), fitEvery(dur))
}

// sampleTimes are the frames' times in seconds: 0, every, 2*every, ... below
// dur. Computed in tenths of a second, so 9.7 s steps carry no float error.
func sampleTimes(dur, every time.Duration) []float64 {
	var times []float64
	for k := time.Duration(0); k*every < dur; k++ {
		times = append(times, float64(k*every/tenth)/10)
	}
	return times
}
