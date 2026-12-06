package wire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"screencaster/internal/adapters/assembler"
	"screencaster/internal/adapters/lock"
	"screencaster/internal/adapters/osfs"
	"screencaster/internal/app/derive"
)

// fakeTool is an executable that writes its arguments to <name>.args and prints
// out.
func fakeTool(t *testing.T, dir, name, out string) string {
	t.Helper()
	bin := filepath.Join(dir, name)
	body := "#!/bin/sh\necho \"$@\" > '" + bin + ".args'\necho '" + out + "'\n"
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func args(t *testing.T, bin string) string {
	t.Helper()
	b, err := os.ReadFile(bin + ".args")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// Every field of a derive job reaches the wrapper's command line, with values
// that differ from each other and from the defaults.
func TestDerivePort_everyFieldCrosses(t *testing.T) { // decisions 105, 106
	dir := t.TempDir()
	ffmpeg, ffprobe := fakeTool(t, dir, "ffmpeg", ""), fakeTool(t, dir, "ffprobe", "12.5")
	p := derivePort{ffmpeg: assembler.FFmpeg{Bin: ffmpeg, Probe: ffprobe}}
	ctx := context.Background()

	if d, err := p.Duration(ctx, "in.mp4"); err != nil || d != 12500*time.Millisecond {
		t.Errorf("Duration = %v, %v", d, err)
	}
	if err := p.GIF(ctx, derive.GIFJob{Video: "in.mp4", Out: "out.gif", Start: 2 * time.Second, Length: 7 * time.Second, Width: 333, FPS: 11, Colors: 77}); err != nil {
		t.Fatal(err)
	}
	got := args(t, ffmpeg)
	for _, want := range []string{"-ss 2", "-t 7", "-i in.mp4", "fps=11,scale=333:-1", "max_colors=77", "out.gif"} {
		if !strings.Contains(got, want) {
			t.Errorf("gif args %q lack %q", got, want)
		}
	}
	if err := p.Sheet(ctx, derive.SheetJob{Video: "in.mp4", Out: "out.jpg", Every: 2500 * time.Millisecond, Frames: 5, Width: 222, Cols: 3, Rows: 2}); err != nil {
		t.Fatal(err)
	}
	got = args(t, ffmpeg)
	for _, want := range []string{"-i in.mp4", "fps=10/25", "lt(n,5)", "scale=222:-2", "tile=3x2", "out.jpg"} {
		if !strings.Contains(got, want) {
			t.Errorf("sheet args %q lack %q", got, want)
		}
	}
}

// A render or another tool holding the flock is derive.ErrBusy, at once; once
// it is released the next call gets the lock.
func TestDerive_lockHeldIsErrBusy(t *testing.T) { // BR-008, ARCHITECTURE §6.3
	state := filepath.Join(t.TempDir(), ".screencaster")
	s := Derive(osfs.FS{}, filepath.Dir(state), state)
	if want := filepath.Join(state, "tmp", "derive"); s.TmpDir != want || s.WorkDir != filepath.Dir(state) {
		t.Errorf("service = %+v", s)
	}

	held, err := lock.TryAcquire(filepath.Join(state, "render.lock"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := s.Lock(); !errors.Is(err, derive.ErrBusy) {
		t.Errorf("Lock() with the lock held = %v, want ErrBusy", err)
	}
	if time.Since(start) > time.Second {
		t.Error("the lock waited instead of failing at once")
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	release, err := s.Lock()
	if err != nil {
		t.Fatalf("Lock() after release = %v", err)
	}
	release()
	if _, err := lock.TryAcquire(filepath.Join(state, "render.lock")); err != nil {
		t.Errorf("the service did not release the lock: %v", err)
	}
}
