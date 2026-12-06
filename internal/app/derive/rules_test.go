package derive

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func ip(v int) *int               { return &v }
func fp(v float64) *float64       { return &v }
func sec(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

func TestCheckGIF_defaultsAndRanges(t *testing.T) { // decision 105
	o, err := checkGIF(GIFRequest{})
	if err != nil || o.width != 800 || o.fps != 8 || o.colors != 64 || o.maxBytes != 0 || o.start != 0 || o.end != 0 {
		t.Fatalf("defaults = %+v, %v; want 800 px / 8 fps / 64 colors, no cut, no size limit", o, err)
	}
	tests := []struct {
		name string
		req  GIFRequest
		want string // error substring; empty: valid
	}{
		{"width at the minimum", GIFRequest{Width: ip(16)}, ""},
		{"width at the maximum", GIFRequest{Width: ip(1920)}, ""},
		{"width 15", GIFRequest{Width: ip(15)}, "width must be between 16 and 1920: 15"},
		{"width 1921", GIFRequest{Width: ip(1921)}, "width must be between 16 and 1920: 1921"},
		{"fps 0", GIFRequest{FPS: ip(0)}, "fps must be between 1 and 30: 0"},
		{"fps 30", GIFRequest{FPS: ip(30)}, ""},
		{"fps 31", GIFRequest{FPS: ip(31)}, "fps must be between 1 and 30: 31"},
		{"colors 1", GIFRequest{Colors: ip(1)}, "colors must be between 2 and 256: 1"},
		{"colors 2", GIFRequest{Colors: ip(2)}, ""},
		{"colors 256", GIFRequest{Colors: ip(256)}, ""},
		{"colors 257", GIFRequest{Colors: ip(257)}, "colors must be between 2 and 256: 257"},
		{"maxSizeMB 0", GIFRequest{MaxSizeMB: fp(0)}, "maxSizeMB must be greater than 0: 0"},
		{"maxSizeMB negative", GIFRequest{MaxSizeMB: fp(-1)}, "maxSizeMB must be greater than 0: -1"},
		{"maxSizeMB 8.5", GIFRequest{MaxSizeMB: fp(8.5)}, ""},
		{"start negative", GIFRequest{Start: fp(-1)}, "start must not be negative: -1"},
		{"end equal to start", GIFRequest{Start: fp(3), End: fp(3)}, "end must be after start: 3"},
		{"end before start", GIFRequest{Start: fp(5), End: fp(2)}, "end must be after start: 2"},
		{"end alone is after zero", GIFRequest{End: fp(2)}, ""},
		{"end zero", GIFRequest{End: fp(0)}, "end must be after start: 0"},
		{"a segment", GIFRequest{Start: fp(2.5), End: fp(12.5)}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := checkGIF(tt.req)
			if tt.want == "" {
				if err != nil {
					t.Errorf("err = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestGIFOpts_within(t *testing.T) {
	dur := 10 * time.Second
	for _, tt := range []struct {
		name       string
		start, end time.Duration
		want       string
	}{
		{"whole", 0, 0, ""},
		{"inside", sec(2), sec(9), ""},
		{"end at the end", sec(2), sec(10), ""},
		{"start at the end", sec(10), 0, "start must be before the end of the video (10.0 s): 10"},
		{"end past the end", sec(2), sec(11), "end must not be past the end of the video (10.0 s): 11"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := gifOpts{start: tt.start, end: tt.end}.within(dur)
			if (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestCheckSheet_rangesAndWidthCap(t *testing.T) { // decision 106
	o, err := checkSheet(SheetRequest{})
	if err != nil || o.width != 480 || o.cols != 4 || o.every != 0 {
		t.Fatalf("defaults = %+v, %v", o, err)
	}
	tests := []struct {
		name string
		req  SheetRequest
		want string
	}{
		{"every 0.4", SheetRequest{Every: fp(0.4)}, "every must be between 0.5 and 600 seconds: 0.4"},
		{"every 0.5", SheetRequest{Every: fp(0.5)}, ""},
		{"every 600", SheetRequest{Every: fp(600)}, ""},
		{"every 601", SheetRequest{Every: fp(601)}, "every must be between 0.5 and 600 seconds: 601"},
		{"width 159", SheetRequest{Width: ip(159)}, "width must be between 160 and 960: 159"},
		{"width 961", SheetRequest{Width: ip(961), Cols: ip(1)}, "width must be between 160 and 960: 961"},
		{"cols 0", SheetRequest{Cols: ip(0)}, "cols must be between 1 and 6: 0"},
		{"cols 7", SheetRequest{Cols: ip(7), Width: ip(160)}, "cols must be between 1 and 6: 7"},
		{"cols x width at the cap", SheetRequest{Cols: ip(4), Width: ip(960)}, ""},
		{"cols x width over the cap", SheetRequest{Cols: ip(5), Width: ip(960)}, "cols x width must be at most 4096 px: 5 x 960"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := checkSheet(tt.req)
			if (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
	if o, _ := checkSheet(SheetRequest{Every: fp(9.74)}); o.every != 9700*time.Millisecond {
		t.Errorf("every 9.74 = %v, want rounded to a tenth: 9.7 s", o.every)
	}
}

func TestDefaultEvery_widensForLongVideos(t *testing.T) { // the user's rule: max(5 s, duration/12)
	for _, tt := range []struct{ dur, want float64 }{
		{12, 5}, {40, 5}, {60, 5}, {61, 5.1}, {116.4, 9.7}, {600, 50}, {0.5, 5},
	} {
		got := defaultEvery(sec(tt.dur))
		if got != sec(tt.want) {
			t.Errorf("defaultEvery(%v s) = %v, want %v s", tt.dur, got, tt.want)
		}
		if n := len(sampleTimes(sec(tt.dur), got)); n > MaxFrames {
			t.Errorf("defaultEvery(%v s) gives %d frames, over the cap", tt.dur, n)
		}
	}
}

func TestSampleTimes(t *testing.T) {
	tests := []struct {
		name       string
		dur, every float64
		want       []float64
	}{
		{"exact multiple stops before the end", 40, 5, []float64{0, 5, 10, 15, 20, 25, 30, 35}},
		{"a fraction over adds one", 41, 5, []float64{0, 5, 10, 15, 20, 25, 30, 35, 40}},
		{"one frame", 3, 5, []float64{0}},
		{"fractional steps carry no float error", 30, 9.7, []float64{0, 9.7, 19.4, 29.1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sampleTimes(sec(tt.dur), sec(tt.every)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("sampleTimes = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSheetOpts_layout(t *testing.T) {
	l, err := sheetOpts{width: 480, cols: 4}.layout(sec(40))
	if err != nil || l.frames() != 8 || l.cols != 4 || l.rows != 2 || l.every != 5*time.Second {
		t.Errorf("40 s default = %+v, %v; want 8 frames in 2 rows of 4", l, err)
	}
	// The 116 s demo of the issue: the default interval widens to fit 12 frames.
	l, err = sheetOpts{width: 480, cols: 4}.layout(sec(116.4))
	if err != nil || l.frames() != 12 || l.every != 9700*time.Millisecond || l.rows != 3 {
		t.Errorf("116 s default = %+v, %v; want 12 frames every 9.7 s", l, err)
	}
	// Fewer frames than columns: the sheet is no wider than it needs.
	l, _ = sheetOpts{width: 480, cols: 4}.layout(sec(8))
	if l.frames() != 2 || l.cols != 2 || l.rows != 1 {
		t.Errorf("8 s = %+v, want 2 frames in 1 row of 2", l)
	}
	// An explicit interval is never widened: over the cap it is refused, naming the one that fits.
	_, err = sheetOpts{every: sec(5), width: 480, cols: 4}.layout(sec(116.4))
	if err == nil || !strings.Contains(err.Error(), "contact sheet would have 24 frames, over the 12 cap: use an interval of at least 9.7 s") {
		t.Errorf("err = %v", err)
	}
	// At the cap exactly it passes; one frame more does not.
	if _, err := (sheetOpts{every: sec(5), width: 480, cols: 4}).layout(sec(60)); err != nil {
		t.Errorf("12 frames: %v", err)
	}
	if _, err := (sheetOpts{every: sec(5), width: 480, cols: 4}).layout(sec(60.5)); err == nil {
		t.Error("13 frames accepted")
	}
}
