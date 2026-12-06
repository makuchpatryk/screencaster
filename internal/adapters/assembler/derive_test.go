package assembler

import (
	"context"
	"errors"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const gifFilter = "[0:v]fps=8,scale=800:-1:flags=lanczos,split[s0][s1];" +
	"[s0]palettegen=max_colors=64:stats_mode=diff[p];[s1][p]paletteuse=dither=none:diff_mode=rectangle"

func TestBuildGIFArgs_golden(t *testing.T) { // decision 105
	tests := []struct {
		name string
		in   GIFInput
		want string
	}{
		{"defaults, whole video", GIFInput{Video: "v.mp4", Out: "o.gif", Width: 800, FPS: 8, Colors: 64},
			"-hide_banner -nostdin -loglevel error -y -i v.mp4 -filter_complex " + gifFilter + " -an -sn -loop 0 o.gif"},
		{"a segment: -ss and -t before -i", GIFInput{Video: "v.mp4", Out: "o.gif", Width: 800, FPS: 8, Colors: 64, Start: 2500 * time.Millisecond, Length: 10 * time.Second},
			"-hide_banner -nostdin -loglevel error -y -ss 2.5 -t 10 -i v.mp4 -filter_complex " + gifFilter + " -an -sn -loop 0 o.gif"},
		{"start only: to the end", GIFInput{Video: "v.mp4", Out: "o.gif", Width: 800, FPS: 8, Colors: 64, Start: 3 * time.Second},
			"-hide_banner -nostdin -loglevel error -y -ss 3 -i v.mp4 -filter_complex " + gifFilter + " -an -sn -loop 0 o.gif"},
		{"own width, fps and colors", GIFInput{Video: "v.mp4", Out: "o.gif", Width: 480, FPS: 15, Colors: 128},
			"-hide_banner -nostdin -loglevel error -y -i v.mp4 -filter_complex " +
				"[0:v]fps=15,scale=480:-1:flags=lanczos,split[s0][s1];[s0]palettegen=max_colors=128:stats_mode=diff[p];[s1][p]paletteuse=dither=none:diff_mode=rectangle" +
				" -an -sn -loop 0 o.gif"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildGIFArgs(tt.in); !reflect.DeepEqual(got, fields(tt.want)) {
				t.Errorf("args =\n%q\nwant\n%q", got, fields(tt.want))
			}
		})
	}
}

func TestBuildSheetArgs_golden(t *testing.T) { // decision 106
	tests := []struct {
		name string
		in   SheetInput
		want string
	}{
		{"every 5 s, 8 frames in 2 rows", SheetInput{Video: "v.mp4", Out: "o.jpg", Every: 5 * time.Second, Frames: 8, Width: 480, Cols: 4, Rows: 2},
			"-hide_banner -nostdin -loglevel error -y -i v.mp4 -vf fps=10/50,select='lt(n,8)',scale=480:-2,tile=4x2 -frames:v 1 -f image2 -c:v mjpeg -q:v 3 o.jpg"},
		{"fractional every is a whole number of tenths", SheetInput{Video: "v.mp4", Out: "o.jpg", Every: 9700 * time.Millisecond, Frames: 12, Width: 320, Cols: 4, Rows: 3},
			"-hide_banner -nostdin -loglevel error -y -i v.mp4 -vf fps=10/97,select='lt(n,12)',scale=320:-2,tile=4x3 -frames:v 1 -f image2 -c:v mjpeg -q:v 3 o.jpg"},
		{"one row", SheetInput{Video: "v.mp4", Out: "o.jpg", Every: 500 * time.Millisecond, Frames: 3, Width: 960, Cols: 3, Rows: 1},
			"-hide_banner -nostdin -loglevel error -y -i v.mp4 -vf fps=10/5,select='lt(n,3)',scale=960:-2,tile=3x1 -frames:v 1 -f image2 -c:v mjpeg -q:v 3 o.jpg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildSheetArgs(tt.in); !reflect.DeepEqual(got, fields(tt.want)) {
				t.Errorf("args =\n%q\nwant\n%q", got, fields(tt.want))
			}
		})
	}
}

func TestDuration_readsTheProbe(t *testing.T) {
	f := FFmpeg{Probe: fakeBin(t, "ffprobe", `echo 116.4237`)}
	got, err := f.Duration(context.Background(), "v.mp4")
	if err != nil || got != 116424*time.Millisecond {
		t.Errorf("Duration = %v, %v; want 116.424 s", got, err)
	}
	if _, err := (FFmpeg{Probe: fakeBin(t, "ffprobe", `echo nope`)}).Duration(context.Background(), "v.mp4"); err == nil {
		t.Error("an unreadable duration was accepted")
	}
	if _, err := (FFmpeg{Probe: fakeBin(t, "ffprobe", `exit 1`)}).Duration(context.Background(), "v.mp4"); err == nil {
		t.Error("a failing ffprobe was accepted")
	}
}

func TestGIFAndSheet_failureKeepsStderrTail(t *testing.T) {
	f := FFmpeg{Bin: fakeBin(t, "ffmpeg", `echo "bad filter" >&2; exit 1`)}
	for name, run := range map[string]func() error{
		"GIF":   func() error { return f.GIF(context.Background(), GIFInput{Video: "v", Out: "o"}) },
		"Sheet": func() error { return f.Sheet(context.Background(), SheetInput{Video: "v", Out: "o"}) },
	} {
		var e *Error
		if err := run(); !errors.As(err, &e) || !strings.Contains(e.Error(), "bad filter") {
			t.Errorf("%s: err = %v, want *Error with the stderr tail", name, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (FFmpeg{Bin: fakeBin(t, "ffmpeg", `sleep 5`)}).GIF(ctx, GIFInput{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled GIF = %v, want context.Canceled", err)
	}
}

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " not on PATH; runs in the dev image")
		}
	}
}

// Real ffmpeg over a generated 12 s clip with audio: the GIF has one gif video
// stream and no audio, the sheet is one JPEG of the right size. Generated input
// only, no Chromium or Piper.
func TestDerive_realFFmpegOnAGeneratedClip(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	mp4 := filepath.Join(dir, "v.mp4")
	gen := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=s=640x360:r=30:d=12", "-f", "lavfi", "-i", "sine=d=12",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", mp4)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate clip: %v\n%s", err, out)
	}
	f := FFmpeg{Bin: "ffmpeg", Probe: "ffprobe"}
	ctx := context.Background()

	if d, err := f.Duration(ctx, mp4); err != nil || d < 11900*time.Millisecond || d > 12100*time.Millisecond {
		t.Fatalf("Duration = %v, %v", d, err)
	}

	gif := filepath.Join(dir, "v.gif")
	if err := f.GIF(ctx, GIFInput{Video: mp4, Out: gif, Width: 320, FPS: 8, Colors: 64, Start: 2 * time.Second, Length: 3 * time.Second}); err != nil {
		t.Fatal(err)
	}
	streams, _, err := run(ctx, "ffprobe", "-v", "error", "-show_entries", "stream=codec_type,codec_name,width", "-of", "csv=p=0", gif)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(streams); got != "gif,video,320" {
		t.Errorf("GIF streams = %q, want only a 320 px gif video stream", got)
	}
	if d, err := f.Duration(ctx, gif); err != nil || d < 2800*time.Millisecond || d > 3300*time.Millisecond {
		t.Errorf("GIF duration = %v, %v; want about 3 s (a segment)", d, err)
	}
	if b, _ := os.ReadFile(gif); !strings.HasPrefix(string(b), "GIF89a") || !strings.Contains(string(b), "NETSCAPE2.0") {
		t.Error("the GIF has no loop extension (-loop 0)")
	}

	// 12 s, every 5 s: frames at 0, 5, 10 (three), in a row of 3.
	sheet := filepath.Join(dir, "v.sheet.jpg")
	if err := f.Sheet(ctx, SheetInput{Video: mp4, Out: sheet, Every: 5 * time.Second, Frames: 3, Width: 200, Cols: 3, Rows: 1}); err != nil {
		t.Fatal(err)
	}
	fh, err := os.Open(sheet)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fh.Close() }()
	cfg, err := jpeg.DecodeConfig(fh)
	if err != nil || cfg.Width != 600 || cfg.Height != 112 {
		t.Errorf("sheet = %+v, %v; want 600x112 (3 cells of 200x112)", cfg, err)
	}

	// 4 frames in a 2x2 grid: the sheet is 2 cells wide and 2 high.
	grid := filepath.Join(dir, "grid.jpg")
	if err := f.Sheet(ctx, SheetInput{Video: mp4, Out: grid, Every: 3 * time.Second, Frames: 4, Width: 160, Cols: 2, Rows: 2}); err != nil {
		t.Fatal(err)
	}
	gh, _ := os.Open(grid)
	defer func() { _ = gh.Close() }()
	if cfg, err := jpeg.DecodeConfig(gh); err != nil || cfg.Width != 320 || cfg.Height != 180 {
		t.Errorf("grid = %+v, %v; want 320x180", cfg, err)
	}
}
