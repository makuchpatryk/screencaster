package assembler

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"
)

// GIFInput is one GIF to make from a rendered MP4 (decision 105). Length 0
// means to the end of the video; Start 0 the beginning.
type GIFInput struct {
	Video, Out    string
	Start, Length time.Duration
	Width, FPS    int
	Colors        int
}

// SheetInput is one contact sheet: a frame every Every, each Width px wide,
// Cols to a row, Rows rows. Frames is how many frames to take: a cell past it
// stays black, and a frame the sampler adds at the end is dropped.
type SheetInput struct {
	Video, Out string
	Every      time.Duration // a multiple of 100 ms
	Frames     int
	Width      int
	Cols, Rows int
}

// Duration is the length of a video, read with ffprobe.
func (f FFmpeg) Duration(ctx context.Context, video string) (time.Duration, error) {
	sec, err := probeSeconds(ctx, f.Probe, video)
	if err != nil {
		return 0, err
	}
	return time.Duration(math.Round(sec*1000)) * time.Millisecond, nil
}

// GIF writes the animated GIF. Subprocess output is captured; a failure is an
// *Error with the stderr tail, a cancelled ctx is ctx.Err().
func (f FFmpeg) GIF(ctx context.Context, in GIFInput) error {
	_, _, err := run(ctx, f.Bin, buildGIFArgs(in)...)
	return err
}

// Sheet writes the contact sheet.
func (f FFmpeg) Sheet(ctx context.Context, in SheetInput) error {
	_, _, err := run(ctx, f.Bin, buildSheetArgs(in)...)
	return err
}

// buildGIFArgs is the whole ffmpeg command line, pure for the golden test.
// One process: split feeds palettegen, whose palette paletteuse applies, so the
// palette sees the whole clip before any frame is written (the "two-pass"
// palette). Audio and subtitles are dropped, the loop is endless.
func buildGIFArgs(in GIFInput) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}
	if in.Start > 0 {
		args = append(args, "-ss", seconds(in.Start))
	}
	if in.Length > 0 {
		args = append(args, "-t", seconds(in.Length))
	}
	filter := fmt.Sprintf("[0:v]fps=%d,scale=%d:-1:flags=lanczos,split[s0][s1];"+
		"[s0]palettegen=max_colors=%d:stats_mode=diff[p];[s1][p]paletteuse=dither=none:diff_mode=rectangle",
		in.FPS, in.Width, in.Colors)
	return append(args, "-i", in.Video, "-filter_complex", filter, "-an", "-sn", "-loop", "0", in.Out)
}

// buildSheetArgs is the contact sheet's command line. fps=10/<tenths> samples
// every Every exactly (Every is a whole number of tenths of a second), select
// keeps the first Frames of them, tile lays them out, and one JPEG is written.
func buildSheetArgs(in SheetInput) []string {
	tenths := int(math.Round(in.Every.Seconds() * 10))
	filter := fmt.Sprintf("fps=10/%d,select='lt(n,%d)',scale=%d:-2,tile=%dx%d",
		tenths, in.Frames, in.Width, in.Cols, in.Rows)
	return []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y", "-i", in.Video,
		"-vf", filter, "-frames:v", "1", "-f", "image2", "-c:v", "mjpeg", "-q:v", strconv.Itoa(sheetQuality), in.Out}
}

// sheetQuality is mjpeg's quantiser: 3 is high quality at a few hundred KB.
const sheetQuality = 3
