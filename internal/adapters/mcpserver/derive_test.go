package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"screencaster/internal/app/derive"
)

// fakeEncoder writes a few bytes where ffmpeg would write the file.
type fakeEncoder struct{ dur time.Duration }

func (f fakeEncoder) Duration(context.Context, string) (time.Duration, error) { return f.dur, nil }
func (fakeEncoder) GIF(_ context.Context, j derive.GIFJob) error {
	return os.WriteFile(j.Out, []byte("GIF89a"), 0o644)
}
func (fakeEncoder) Sheet(_ context.Context, j derive.SheetJob) error {
	return os.WriteFile(j.Out, []byte("jpeg"), 0o644)
}

const outMP4 = "demos/output/demo.en.20261206T101500Z.mp4"

func (e *env) withMP4() { e.writeFile(outMP4, "mp4") }

func TestMP4ToGIF_returnsARelativePath(t *testing.T) { // decision 105
	e := newEnv(t)
	e.withMP4()
	out := decode[gifOut](t, e.call(t, "mp4_to_gif", map[string]any{"video": outMP4, "width": 640, "maxSizeMB": 8.5, "start": 1, "end": 4}))
	if out.Path != "demos/output/demo.en.20261206T101500Z.gif" || out.Bytes != 6 {
		t.Errorf("out = %+v", out)
	}
	if _, err := os.Stat(filepath.Join(e.work, out.Path)); err != nil {
		t.Errorf("the GIF is not where it says: %v", err)
	}
	// The temp folder holds nothing afterwards.
	if entries, _ := os.ReadDir(filepath.Join(e.work, ".screencaster", "tmp", "derive")); len(entries) != 0 {
		t.Errorf("temp files left: %v", entries)
	}
}

func TestContactSheet_returnsFramesAndTimestamps(t *testing.T) { // decision 106
	e := newEnv(t)
	e.withMP4()
	out := decode[sheetOut](t, e.call(t, "contact_sheet", map[string]any{"video": outMP4}))
	if out.Path != "demos/output/demo.en.20261206T101500Z.sheet.jpg" || out.Frames != 8 || !slices.Equal(out.Timestamps, []float64{0, 5, 10, 15, 20, 25, 30, 35}) {
		t.Errorf("out = %+v", out)
	}
}

func TestDerivatives_refusalsAreToolErrors(t *testing.T) {
	e := newEnv(t)
	e.withMP4()
	for name, tc := range map[string]struct {
		tool string
		args map[string]any
		want string
	}{
		"existing output": {"mp4_to_gif", map[string]any{"video": outMP4}, ""},
		"outside":         {"contact_sheet", map[string]any{"video": "../x.mp4"}, "video must stay inside the working directory: ../x.mp4"},
		"bad width":       {"mp4_to_gif", map[string]any{"video": outMP4, "width": 5}, "width must be between 16 and 1920: 5"},
		"too many frames": {"contact_sheet", map[string]any{"video": outMP4, "every": 1}, "contact sheet would have 40 frames, over the 12 cap"},
	} {
		if name == "existing output" {
			decode[gifOut](t, e.call(t, tc.tool, tc.args)) // the first one works
			tc.want = "output already exists: demos/output/demo.en.20261206T101500Z.gif"
		}
		res := e.call(t, tc.tool, tc.args)
		if !res.IsError || !strings.Contains(text(res), tc.want) {
			t.Errorf("%s: %v %q, want %q", name, res.IsError, text(res), tc.want)
		}
	}
}

// While a render holds the lock the call fails at once and writes nothing.
func TestDerivatives_busyLockIsAToolError(t *testing.T) { // BR-008
	e := newEnv(t)
	e.withMP4()
	e.busy = true
	for _, tool := range []string{"mp4_to_gif", "contact_sheet"} {
		res := e.call(t, tool, map[string]any{"video": outMP4})
		if !res.IsError || text(res) != "another render is running" {
			t.Errorf("%s: %v %q", tool, res.IsError, text(res))
		}
	}
	if _, err := os.Stat(filepath.Join(e.work, "demos/output/demo.en.20261206T101500Z.gif")); err == nil {
		t.Error("a GIF was written while the lock was held")
	}
}

func TestDerivativeTools_inputSchemasNameTheirParameters(t *testing.T) {
	e := newEnv(t)
	for tool, err := range e.cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		raw := ""
		if tool.Name == "mp4_to_gif" || tool.Name == "contact_sheet" {
			b, _ := tool.InputSchema.(map[string]any)
			for k := range b["properties"].(map[string]any) {
				raw += k + " "
			}
		}
		switch tool.Name {
		case "mp4_to_gif":
			for _, p := range []string{"video", "width", "fps", "colors", "maxSizeMB", "start", "end"} {
				if !strings.Contains(raw, p) {
					t.Errorf("mp4_to_gif schema lacks %s: %s", p, raw)
				}
			}
		case "contact_sheet":
			for _, p := range []string{"video", "every", "width", "cols"} {
				if !strings.Contains(raw, p) {
					t.Errorf("contact_sheet schema lacks %s: %s", p, raw)
				}
			}
		}
	}
}
