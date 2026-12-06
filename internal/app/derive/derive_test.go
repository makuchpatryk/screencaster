package derive

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"screencaster/internal/app/renderer"
)

// memFiles is the part of renderer.Files the service touches, in memory: files
// with a size, and directories. Every other method panics (the embedded nil
// interface), so a call outside the contract shows up.
type memFiles struct {
	renderer.Files
	mu    sync.Mutex
	files map[string]int64
	dirs  map[string]bool
}

func newMemFiles() *memFiles {
	return &memFiles{files: map[string]int64{}, dirs: map[string]bool{"/work": true}}
}

type info struct {
	name string
	size int64
	dir  bool
}

func (i info) Name() string { return i.name }
func (i info) Size() int64  { return i.size }
func (i info) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir
	}
	return 0o644
}
func (i info) ModTime() time.Time { return time.Time{} }
func (i info) IsDir() bool        { return i.dir }
func (i info) Sys() any           { return nil }

func (m *memFiles) stat(name string) (fs.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sz, ok := m.files[name]; ok {
		return info{name: path.Base(name), size: sz}, nil
	}
	if m.dirs[name] {
		return info{name: path.Base(name), dir: true}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
}
func (m *memFiles) Stat(name string) (fs.FileInfo, error)  { return m.stat(name) }
func (m *memFiles) Lstat(name string) (fs.FileInfo, error) { return m.stat(name) }
func (m *memFiles) EvalSymlinks(name string) (string, error) {
	if _, err := m.stat(name); err != nil {
		return "", err
	}
	return name, nil
}
func (m *memFiles) MkdirAll(name string, _ fs.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for p := name; p != "/" && p != "."; p = path.Dir(p) {
		m.dirs[p] = true
	}
	return nil
}
func (m *memFiles) Rename(from, to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sz, ok := m.files[from]
	if !ok {
		return &fs.PathError{Op: "rename", Path: from, Err: fs.ErrNotExist}
	}
	delete(m.files, from)
	m.files[to] = sz
	return nil
}
func (m *memFiles) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, name)
	return nil
}
func (m *memFiles) Open(string) (io.ReadCloser, error) { panic("not used: no cross-device move here") }

func (m *memFiles) names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for n := range m.files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// fakeEnc records what it was asked and writes the output file like ffmpeg.
type fakeEnc struct {
	files   *memFiles
	dur     time.Duration
	size    int64 // bytes the encode writes
	err     error
	durErr  error
	gifs    []GIFJob
	sheets  []SheetJob
	durCall int
}

func (e *fakeEnc) Duration(context.Context, string) (time.Duration, error) {
	e.durCall++
	return e.dur, e.durErr
}
func (e *fakeEnc) write(out string) {
	e.files.mu.Lock()
	e.files.files[out] = e.size
	e.files.mu.Unlock()
}
func (e *fakeEnc) GIF(_ context.Context, j GIFJob) error {
	e.gifs = append(e.gifs, j)
	if e.err != nil {
		e.write(j.Out) // a failed encode may leave a partial file
		return e.err
	}
	e.write(j.Out)
	return nil
}
func (e *fakeEnc) Sheet(_ context.Context, j SheetJob) error {
	e.sheets = append(e.sheets, j)
	if e.err != nil {
		e.write(j.Out)
		return e.err
	}
	e.write(j.Out)
	return nil
}

func setup(t *testing.T, dur time.Duration, size int64) (Service, *memFiles, *fakeEnc, *int) {
	t.Helper()
	files := newMemFiles()
	files.files["/work/demos/output/demo.en.20261206T101500Z.mp4"] = 1 << 20
	enc := &fakeEnc{files: files, dur: dur, size: size}
	released := new(int)
	s := Service{
		WorkDir: "/work", TmpDir: "/work/.screencaster/tmp/derive", Files: files, Enc: enc,
		Lock: func() (func(), error) { return func() { *released++ }, nil },
	}
	return s, files, enc, released
}

const video = "demos/output/demo.en.20261206T101500Z.mp4"

func TestGIF_writesNextToTheVideoAndReleasesTheLock(t *testing.T) { // decision 105
	s, files, enc, released := setup(t, 40*time.Second, 5<<20)
	res, err := s.GIF(context.Background(), GIFRequest{Video: video, Start: fp(2), End: fp(12)})
	if err != nil {
		t.Fatal(err)
	}
	if want := "/work/demos/output/demo.en.20261206T101500Z.gif"; res.Path != want || res.Bytes != 5<<20 {
		t.Errorf("result = %+v, want %s", res, want)
	}
	if len(enc.gifs) != 1 {
		t.Fatalf("encodes = %d", len(enc.gifs))
	}
	j := enc.gifs[0]
	if j.Video != "/work/"+video || j.Width != 800 || j.FPS != 8 || j.Colors != 64 || j.Start != 2*time.Second || j.Length != 10*time.Second {
		t.Errorf("job = %+v", j)
	}
	if !strings.HasPrefix(j.Out, "/work/.screencaster/tmp/derive/") {
		t.Errorf("the encode went to %s, want the temp folder", j.Out)
	}
	if got := files.names(); len(got) != 2 || got[0] != res.Path && got[1] != res.Path {
		t.Errorf("files = %v, want the video and the gif only (no temp file left)", got)
	}
	if *released != 1 {
		t.Errorf("lock released %d times, want 1", *released)
	}
}

func TestSheet_resultCarriesFramesAndTimestamps(t *testing.T) { // decision 106
	s, _, enc, _ := setup(t, 40*time.Second, 200<<10)
	res, err := s.Sheet(context.Background(), SheetRequest{Video: video})
	if err != nil {
		t.Fatal(err)
	}
	if want := "/work/demos/output/demo.en.20261206T101500Z.sheet.jpg"; res.Path != want {
		t.Errorf("path = %s, want %s", res.Path, want)
	}
	if res.Frames != 8 || len(res.Timestamps) != 8 || res.Timestamps[7] != 35 {
		t.Errorf("result = %+v", res)
	}
	j := enc.sheets[0]
	if j.Every != 5*time.Second || j.Frames != 8 || j.Cols != 4 || j.Rows != 2 || j.Width != 480 {
		t.Errorf("job = %+v", j)
	}
}

// Each refusal below writes nothing and leaves the lock free.
func TestService_refusalsWriteNothing(t *testing.T) {
	tests := []struct {
		name string
		call func(s Service) error
		prep func(f *memFiles, e *fakeEnc)
		want string
	}{
		{"video outside the project", func(s Service) error {
			_, err := s.GIF(context.Background(), GIFRequest{Video: "../x.mp4"})
			return err
		}, nil, "video must stay inside the working directory: ../x.mp4"},
		{"not an mp4", func(s Service) error {
			_, err := s.GIF(context.Background(), GIFRequest{Video: "demos/output/x.gif"})
			return err
		}, nil, "video must be an .mp4 file: demos/output/x.gif"},
		{"missing video", func(s Service) error {
			_, err := s.Sheet(context.Background(), SheetRequest{Video: "demos/output/none.mp4"})
			return err
		}, nil, "video not found: demos/output/none.mp4"},
		{"a directory named .mp4", func(s Service) error {
			_, err := s.GIF(context.Background(), GIFRequest{Video: "demos/dir.mp4"})
			return err
		},
			func(f *memFiles, _ *fakeEnc) { f.dirs["/work/demos/dir.mp4"] = true }, "video not found"},
		{"bad number before any I/O", func(s Service) error {
			_, err := s.GIF(context.Background(), GIFRequest{Video: video, FPS: ip(99)})
			return err
		}, nil, "fps must be between 1 and 30: 99"},
		{"end past the end", func(s Service) error {
			_, err := s.GIF(context.Background(), GIFRequest{Video: video, End: fp(99)})
			return err
		}, nil, "end must not be past the end of the video"},
		{"explicit every over the frame cap", func(s Service) error {
			_, err := s.Sheet(context.Background(), SheetRequest{Video: video, Every: fp(1)})
			return err
		}, nil, "contact sheet would have 40 frames, over the 12 cap"},
		{"existing gif is never overwritten", func(s Service) error { _, err := s.GIF(context.Background(), GIFRequest{Video: video}); return err },
			func(f *memFiles, _ *fakeEnc) { f.files["/work/demos/output/demo.en.20261206T101500Z.gif"] = 1 }, "output already exists: demos/output/demo.en.20261206T101500Z.gif"},
		{"existing sheet is never overwritten", func(s Service) error { _, err := s.Sheet(context.Background(), SheetRequest{Video: video}); return err },
			func(f *memFiles, _ *fakeEnc) { f.files["/work/demos/output/demo.en.20261206T101500Z.sheet.jpg"] = 1 }, "output already exists: demos/output/demo.en.20261206T101500Z.sheet.jpg"},
		{"gif over maxSizeMB is deleted", func(s Service) error {
			_, err := s.GIF(context.Background(), GIFRequest{Video: video, MaxSizeMB: fp(4)})
			return err
		},
			func(_ *memFiles, e *fakeEnc) { e.size = 9 << 20 }, "is 9.0 MB, over maxSizeMB 4.0: lower fps, width or colors"},
		{"encode failure removes the partial file", func(s Service) error { _, err := s.GIF(context.Background(), GIFRequest{Video: video}); return err },
			func(_ *memFiles, e *fakeEnc) { e.err = errors.New("ffmpeg: boom") }, "ffmpeg: boom"},
		{"an unreadable duration", func(s Service) error { _, err := s.Sheet(context.Background(), SheetRequest{Video: video}); return err },
			func(_ *memFiles, e *fakeEnc) { e.durErr = errors.New("ffprobe: bad") }, "ffprobe: bad"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, files, enc, released := setup(t, 40*time.Second, 5<<20)
			if tt.prep != nil {
				tt.prep(files, enc)
			}
			before := files.names()
			err := tt.call(s)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if got := files.names(); strings.Join(got, ",") != strings.Join(before, ",") {
				t.Errorf("files = %v, want %v (nothing written, no temp left)", got, before)
			}
			if lockTaken := enc.durCall > 0; lockTaken && *released != 1 {
				t.Errorf("lock released %d times after being taken", *released)
			}
		})
	}
}

// A held render lock stops the call before any ffmpeg, as ErrBusy.
func TestService_busyLockStopsBeforeFFmpeg(t *testing.T) { // BR-008
	s, files, enc, _ := setup(t, 40*time.Second, 5<<20)
	s.Lock = func() (func(), error) { return nil, ErrBusy }
	_, err := s.GIF(context.Background(), GIFRequest{Video: video})
	if !errors.Is(err, ErrBusy) || err.Error() != "another render is running" {
		t.Errorf("err = %v", err)
	}
	if enc.durCall != 0 || len(enc.gifs) != 0 || len(files.names()) != 1 {
		t.Errorf("work started: probes %d, gifs %d, files %v", enc.durCall, len(enc.gifs), files.names())
	}
}

func TestService_stuckEncodeIsBoundedByTheTimeout(t *testing.T) {
	s, _, _, _ := setup(t, 40*time.Second, 5<<20)
	s.Enc = ctxEnc{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.GIF(ctx, GIFRequest{Video: video}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the context's", err)
	}
}

type ctxEnc struct{}

func (ctxEnc) Duration(ctx context.Context, _ string) (time.Duration, error) {
	return 40 * time.Second, ctx.Err()
}
func (ctxEnc) GIF(ctx context.Context, _ GIFJob) error     { return ctx.Err() }
func (ctxEnc) Sheet(ctx context.Context, _ SheetJob) error { return ctx.Err() }

func TestGIF_nameKeepsTheDotsOfTheVideo(t *testing.T) {
	s, files, _, _ := setup(t, 40*time.Second, 1<<20)
	files.files["/work/demos/a.b.c.MP4"] = 1
	res, err := s.GIF(context.Background(), GIFRequest{Video: "demos/a.b.c.MP4"})
	if err != nil || res.Path != "/work/demos/a.b.c.gif" {
		t.Errorf("result = %+v, %v", res, err)
	}
}
