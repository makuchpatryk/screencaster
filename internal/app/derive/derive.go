// Package derive makes a GIF or a contact sheet from an MP4 that is already
// rendered: the tools mp4_to_gif and contact_sheet (FR-027, FR-028). Neither
// changes the render pipeline. Each call checks its numbers and the video path,
// takes the render lock without waiting (one ffmpeg at a time, BR-008), encodes
// into .screencaster/tmp/derive/ and publishes with one rename, so a killed
// process leaves nothing next to the video and an existing file is never
// overwritten (BR-006).
package derive

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"screencaster/internal/app/renderer"
)

const (
	// MaxFrames caps the frames of a contact sheet: the sheet is there to be
	// cheap to read.
	MaxFrames = 12
	// MaxSheetWidth caps the width of the whole sheet in px.
	MaxSheetWidth = 4096
	// encodeTimeout bounds one call: a GIF of a long demo can take a while, and
	// a hung ffmpeg must not hold the render lock for ever.
	encodeTimeout = 5 * time.Minute
)

// GIFDefaults and SheetDefaults are what a missing parameter means; get_options
// lists them, so a client can show them (one source, CODE_QUALITY DRY).
type (
	GIFDefaults   struct{ Width, FPS, Colors int }
	SheetDefaults struct {
		Every       float64 // seconds; a video over MaxFrames*Every long widens it
		Width, Cols int
	}
)

var (
	DefaultGIF   = GIFDefaults{Width: 800, FPS: 8, Colors: 64}
	DefaultSheet = SheetDefaults{Every: 5, Width: 480, Cols: 4}
)

// ErrBusy is the Locker's answer while a render or another tool holds the
// render lock.
var ErrBusy = errors.New("another render is running")

// Locker takes the render lock without waiting and returns its release, or
// ErrBusy. wire builds it over the flock (ARCHITECTURE §6.3).
type Locker func() (release func(), err error)

// GIFJob and SheetJob are what the Encoder is asked for (they repeat the
// wrapper's fields on purpose, ARCHITECTURE §3).
type (
	GIFJob struct {
		Video, Out    string
		Start, Length time.Duration // Length 0: to the end
		Width, FPS    int
		Colors        int
	}
	SheetJob struct {
		Video, Out string
		Every      time.Duration
		Frames     int
		Width      int
		Cols, Rows int
	}
)

// Encoder is the ffmpeg wrapper. Duration is the video's length; GIF and Sheet
// write Out.
type Encoder interface {
	Duration(ctx context.Context, video string) (time.Duration, error)
	GIF(ctx context.Context, j GIFJob) error
	Sheet(ctx context.Context, j SheetJob) error
}

// Service runs the two tools. WorkDir is the project folder, TmpDir the folder
// an encode is written to first.
type Service struct {
	WorkDir, TmpDir string
	Files           renderer.Files
	Enc             Encoder
	Lock            Locker
}

// GIFRequest is mp4_to_gif's input; a nil field takes its default.
type GIFRequest struct {
	Video      string
	Width, FPS *int
	Colors     *int
	MaxSizeMB  *float64
	Start, End *float64 // seconds
}

// SheetRequest is contact_sheet's input.
type SheetRequest struct {
	Video       string
	Every       *float64 // seconds
	Width, Cols *int
}

// Result is a written file: its absolute path and size.
type Result struct {
	Path  string
	Bytes int64
}

// SheetResult adds how many frames the sheet holds and when each was taken, in
// seconds, so a client can tell what it is looking at.
type SheetResult struct {
	Result
	Frames     int
	Timestamps []float64
}

// GIF makes <video>.gif next to the MP4.
func (s Service) GIF(ctx context.Context, req GIFRequest) (Result, error) {
	o, err := checkGIF(req)
	if err != nil {
		return Result{}, err
	}
	return s.run(ctx, req.Video, ".gif", func(ctx context.Context, video, out string, dur time.Duration) error {
		if err := o.within(dur); err != nil {
			return err
		}
		job := GIFJob{Video: video, Out: out, Start: o.start, Width: o.width, FPS: o.fps, Colors: o.colors}
		if o.end > 0 {
			job.Length = o.end - o.start
		}
		return s.Enc.GIF(ctx, job)
	}, o.maxBytes)
}

// Sheet makes <video>.sheet.jpg next to the MP4.
func (s Service) Sheet(ctx context.Context, req SheetRequest) (SheetResult, error) {
	o, err := checkSheet(req)
	if err != nil {
		return SheetResult{}, err
	}
	var layout sheetLayout
	res, err := s.run(ctx, req.Video, ".sheet.jpg", func(ctx context.Context, video, out string, dur time.Duration) error {
		if layout, err = o.layout(dur); err != nil {
			return err
		}
		return s.Enc.Sheet(ctx, SheetJob{
			Video: video, Out: out, Every: layout.every, Frames: layout.frames(), Width: o.width, Cols: layout.cols, Rows: layout.rows,
		})
	}, 0)
	if err != nil {
		return SheetResult{}, err
	}
	return SheetResult{Result: res, Frames: layout.frames(), Timestamps: layout.times}, nil
}

// run is the flow both tools share: check the video path, take the lock, read
// the duration, refuse an existing output, encode into the temp folder, check
// the size, publish. encode does the tool's own work into out.
func (s Service) run(ctx context.Context, rel, suffix string,
	encode func(ctx context.Context, video, out string, dur time.Duration) error, maxBytes int64) (Result, error) {
	video, err := s.video(rel)
	if err != nil {
		return Result{}, err
	}
	release, err := s.Lock()
	if err != nil {
		return Result{}, err
	}
	defer release()

	ctx, cancel := context.WithTimeout(ctx, encodeTimeout)
	defer cancel()
	dur, err := s.Enc.Duration(ctx, video)
	if err != nil {
		return Result{}, err
	}
	final := strings.TrimSuffix(video, filepath.Ext(video)) + suffix
	if _, err := s.Files.Lstat(final); err == nil {
		return Result{}, fmt.Errorf("output already exists: %s", s.rel(final))
	}
	if err := s.Files.MkdirAll(s.TmpDir, 0o700); err != nil {
		return Result{}, fmt.Errorf("create temp dir: %w", err)
	}
	tmp := filepath.Join(s.TmpDir, filepath.Base(final))
	_ = s.Files.Remove(tmp)                    // a leftover of a killed call
	defer func() { _ = s.Files.Remove(tmp) }() // gone on every path; after a publish there is nothing to remove

	if err := encode(ctx, video, tmp, dur); err != nil {
		return Result{}, err
	}
	info, err := s.Files.Stat(tmp)
	if err != nil {
		return Result{}, fmt.Errorf("encode wrote no file: %w", err)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return Result{}, fmt.Errorf("%s is %.1f MB, over maxSizeMB %.1f: lower fps, width or colors, or cut a segment with start and end",
			filepath.Base(final), float64(info.Size())/(1<<20), float64(maxBytes)/(1<<20))
	}
	if err := renderer.PublishFile(s.Files, tmp, final); err != nil {
		return Result{}, err
	}
	return Result{Path: final, Bytes: info.Size()}, nil
}

// video checks the MP4's path from the tool input: inside the working
// directory (symlinks resolved, like the script path), an .mp4 name, and a
// regular file. It returns the absolute path.
func (s Service) video(rel string) (string, error) {
	abs, err := renderer.PathInside(s.Files, s.WorkDir, "video", rel)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(abs), ".mp4") {
		return "", fmt.Errorf("video must be an .mp4 file: %s", rel)
	}
	info, err := s.Files.Stat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("video not found: %s", rel)
	}
	return abs, nil
}

// rel is p as a slash path relative to the project, for messages.
func (s Service) rel(p string) string {
	r, err := filepath.Rel(s.WorkDir, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(r)
}
