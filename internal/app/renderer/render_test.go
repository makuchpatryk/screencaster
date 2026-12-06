package renderer

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"screencaster/internal/domain/failure"
)

const twoStepsEnPl = `name: demo
storageState:
  cookies:
    - {name: session, value: abc, domain: host.docker.internal, path: /}
languages: [en, pl]
meta:
  title: Demo title
  description: Demo description
intro: true
outro: true
steps:
  - goto: http://host.docker.internal:3000/projects
    narration:
      en: Hello.
      pl: Cześć.
  - click: "#new"
  - click: "#save"
    narration:
      en: Saved.
      pl: Zapisane.
`

// fakes records every call in log, in order, and writes the files the real
// tools would, so publish has something to move.
type fakes struct {
	log []string

	ttsErr   error  // returned by every Synthesize
	failRec  string // language whose recording fails
	asmErr   error
	cardsErr error
	cancel   context.CancelFunc // called during the first Record, if set
	recCuts  []Cut              // the cuts every Record reports

	recIn    []RecordRequest
	asmIn    []AssembleRequest
	shots    [][]Shot // one entry per Screenshot call
	subsData []string // the subs.ass content seen by Assemble, one per call with Subs set

	now   time.Time // fake clock; each tool call advances it
	files *memFS    // where the tools write their outputs
}

// advance moves the fake clock, so phase lines get a known elapsed time.
func (f *fakes) advance(d time.Duration) {
	if f.now.IsZero() {
		f.now = jobStart
	}
	f.now = f.now.Add(d)
}

func (f *fakes) clock() time.Time {
	f.advance(0)
	return f.now
}

func (f *fakes) Screenshot(_ context.Context, shots []Shot) error {
	var names []string
	for _, sh := range shots {
		names = append(names, filepath.Base(sh.Out))
	}
	f.log = append(f.log, "cards "+strings.Join(names, ","))
	f.advance(time.Second)
	f.shots = append(f.shots, shots)
	if f.cardsErr != nil {
		return f.cardsErr
	}
	for _, sh := range shots {
		f.files.write(sh.Out, sh.HTML)
	}
	return nil
}

func (f *fakes) Synthesize(_ context.Context, voice, text, out string) (time.Duration, error) {
	f.log = append(f.log, fmt.Sprintf("tts %s %s", voice, filepath.Base(out)))
	f.advance(500 * time.Millisecond)
	if f.ttsErr != nil {
		return 0, f.ttsErr
	}
	f.files.write(out, text)
	return time.Duration(len(text)) * time.Second, nil
}

func (f *fakes) Record(ctx context.Context, in RecordRequest) (Recording, error) {
	f.log = append(f.log, "record "+in.Lang)
	f.advance(15 * time.Second)
	f.recIn = append(f.recIn, in)
	if f.cancel != nil {
		f.cancel()
		return Recording{}, ctx.Err()
	}
	if in.Lang == f.failRec {
		step := 2
		return Recording{}, &failure.Failure{Step: &step, Lang: in.Lang, Action: "click", Target: "#new", Message: "timeout"}
	}
	for i := range in.Steps {
		if in.OnStep != nil {
			in.OnStep(i)
		}
	}
	webm := filepath.Join(in.Dir, "rec.webm")
	offsets := make([]time.Duration, len(in.Steps))
	for i := range offsets {
		offsets[i] = time.Duration(i) * time.Second
	}
	f.files.write(webm, "webm")
	return Recording{Video: webm, Offsets: offsets, Cuts: f.recCuts}, nil
}

func (f *fakes) Assemble(_ context.Context, in AssembleRequest) (Assembly, error) {
	f.log = append(f.log, "assemble "+filepath.Base(filepath.Dir(in.Out)))
	f.asmIn = append(f.asmIn, in)
	if in.Subs != nil {
		// Render's own cleanup removes the run dir once it returns, so the
		// subs.ass content is read here, while it still exists.
		data, _ := f.files.read(in.Subs.Path)
		f.subsData = append(f.subsData, data)
	}
	f.advance(2 * time.Second)
	if f.asmErr != nil {
		return Assembly{}, f.asmErr
	}
	f.files.write(in.Out, "mp4 "+in.Video)
	return Assembly{DurationMs: 4200, MarkerEnd: 1520 * time.Millisecond}, nil
}

var jobStart = time.Date(2026, 10, 3, 10, 15, 0, 0, time.UTC)

func (f *fakes) deps(files *memFS) Deps {
	f.files = files
	return Deps{
		TTS: f, Rec: f, Asm: f, Cards: f, Files: files,
		Voices: stock,
		Now:    f.clock,
		RunID:  func() string { return "run1" },
	}
}

func request(dir string) Request {
	return Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}
}

// assertNoLeftovers checks the temp dir is gone and outputDir holds only want.
func assertNoLeftovers(t *testing.T, files *memFS, dir string, want ...string) {
	t.Helper()
	if files.exists(filepath.Join(dir, ".screencaster", "tmp", "run1")) {
		t.Error("temp dir still exists")
	}
	if got := files.list(filepath.Join(dir, "demos", "output")); !reflect.DeepEqual(got, want) {
		t.Errorf("output dir = %v, want %v", got, want)
	}
}

func TestRender_validationFailsBeforeAnyWork(t *testing.T) { // FR-002, BR-011
	dir, files := workDir(enPlMissingPl)
	f := &fakes{}

	_, err := Render(context.Background(), f.deps(files), request(dir))
	var verrs failure.ValidationErrors
	if !errors.As(err, &verrs) {
		t.Fatalf("err = %v, want ValidationErrors", err)
	}
	if len(f.log) != 0 {
		t.Errorf("work started before validation passed: %v", f.log)
	}
}

func TestRender_ttsRunsBeforeRecordingPerLanguage(t *testing.T) { // FR-003, FR-004, ARCHITECTURE §4
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{}

	if _, err := Render(context.Background(), f.deps(files), request(dir)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"tts en_US-ryan-high 1.wav", "tts en_US-ryan-high 3.wav", "cards intro.png,outro.png", "record en", "assemble en",
		"tts pl_PL-darkman-medium 1.wav", "tts pl_PL-darkman-medium 3.wav", "cards intro.png,outro.png", "record pl", "assemble pl",
	}
	if !reflect.DeepEqual(f.log, want) {
		t.Errorf("calls =\n%q\nwant\n%q", f.log, want)
	}
}

func TestRender_httpAuthReachesTheRecorderOnly(t *testing.T) { // decision 100
	dir, files := workDir(twoStepsEnPl + "httpCredentials: {username: u, password: p, origin: 'http://h:3000'}\nextraHTTPHeaders: {X-Token: t}\n")
	f := &fakes{}
	if _, err := Render(context.Background(), f.deps(files), request(dir)); err != nil {
		t.Fatal(err)
	}
	a := f.recIn[0].HTTP
	if a == nil || a.Credentials == nil || a.Credentials.Origin != "http://h:3000" || a.Headers["X-Token"] != "t" {
		t.Errorf("recorder auth = %+v", a)
	}
	f2 := &fakes{}
	dir2, files2 := workDir(twoStepsEnPl)
	if _, err := Render(context.Background(), f2.deps(files2), request(dir2)); err != nil {
		t.Fatal(err)
	}
	if f2.recIn[0].HTTP != nil {
		t.Errorf("a script without auth got %+v", f2.recIn[0].HTTP)
	}
}

func TestRender_clipsReachRecorderAndAssembler(t *testing.T) { // FR-007, FR-009.1, FR-009.5
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{}

	if _, err := Render(context.Background(), f.deps(files), request(dir)); err != nil {
		t.Fatal(err)
	}
	en := f.recIn[0]
	if want := map[int]time.Duration{0: 6 * time.Second, 2: 6 * time.Second}; !reflect.DeepEqual(en.Clips, want) {
		t.Errorf("recorder clips = %v, want %v (keyed by step, unnarrated step absent)", en.Clips, want)
	}
	if en.StorageState == nil || len(en.StorageState.Cookies) != 1 || en.StorageState.Cookies[0].Name != "session" {
		t.Errorf("recorder storage state = %+v", en.StorageState)
	}

	asm := f.asmIn[0]
	var offsets []time.Duration
	for _, c := range asm.Clips {
		offsets = append(offsets, c.Offset)
	}
	if want := []time.Duration{0, 2 * time.Second}; !reflect.DeepEqual(offsets, want) {
		t.Errorf("clip offsets = %v, want the recorded offsets of steps 1 and 3 %v", offsets, want)
	}
	if asm.Title != "Demo title" || asm.Comment != "Demo description" {
		t.Errorf("meta = %q, %q", asm.Title, asm.Comment)
	}
}

func TestRender_publishesWithSharedTimestamp(t *testing.T) { // FR-010
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{}

	outs, err := Render(context.Background(), f.deps(files), request(dir))
	if err != nil {
		t.Fatal(err)
	}
	want := []Output{
		{Lang: "en", Path: filepath.Join(dir, "demos", "output", "demo.en.20261003T101500Z.mp4"), DurationMs: 4200},
		{Lang: "pl", Path: filepath.Join(dir, "demos", "output", "demo.pl.20261003T101500Z.mp4"), DurationMs: 4200},
	}
	if !reflect.DeepEqual(outs, want) {
		t.Errorf("outputs = %+v, want %+v", outs, want)
	}
	assertNoLeftovers(t, files, dir, "demo.en.20261003T101500Z.mp4", "demo.pl.20261003T101500Z.mp4")
}

func TestRender_plFailureDiscardsEn(t *testing.T) { // BR-004, FR-008
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{failRec: "pl"}

	_, err := Render(context.Background(), f.deps(files), request(dir))
	var fl *failure.Failure
	if !errors.As(err, &fl) || fl.Lang != "pl" || *fl.Step != 2 {
		t.Fatalf("err = %v, want the pl step 2 failure", err)
	}
	assertNoLeftovers(t, files, dir)
}

func TestRender_neverOverwrites(t *testing.T) { // BR-006
	dir, files := workDir(twoStepsEnPl)
	existing := filepath.Join(dir, "demos", "output", "demo.pl.20261003T101500Z.mp4")
	files.write(existing, "old")
	f := &fakes{}

	_, err := Render(context.Background(), f.deps(files), request(dir))
	if err == nil || !strings.Contains(err.Error(), "output already exists") {
		t.Fatalf("err = %v, want output already exists", err)
	}
	if b, _ := files.read(existing); b != "old" {
		t.Errorf("existing output changed to %q", b)
	}
	assertNoLeftovers(t, files, dir, "demo.pl.20261003T101500Z.mp4") // en not published either
}

func TestRender_cancelRemovesTempDir(t *testing.T) { // FR-008
	dir, files := workDir(twoStepsEnPl)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakes{cancel: cancel}

	_, err := Render(ctx, f.deps(files), request(dir))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	assertNoLeftovers(t, files, dir)
}

func TestRender_toolFailuresBecomeFailures(t *testing.T) { // FR-003, FR-009 edge cases
	tests := []struct {
		name string
		f    *fakes
		want string
	}{
		{"tts", &fakes{ttsErr: errors.New("Model file doesn't exist")}, "tts failed at step 1 (en): Model file doesn't exist"},
		{"assembly", &fakes{asmErr: errors.New("line 1\nline 2")}, "assembly failed (en): line 1\nline 2"},
		{"sync marker (decision 69)", &fakes{asmErr: ErrNoMarker}, "sync marker not found in recording (en)"},
		{"cards", &fakes{cardsErr: errors.New("chromium crashed")}, "build cards (en): chromium crashed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(twoStepsEnPl)

			_, err := Render(context.Background(), tt.f.deps(files), request(dir))
			var fl *failure.Failure
			if !errors.As(err, &fl) || fl.Error() != tt.want {
				t.Fatalf("err = %v, want Failure %q", err, tt.want)
			}
			assertNoLeftovers(t, files, dir)
		})
	}
}

func TestRender_progressNamesEachStep(t *testing.T) { // FR-011 progress on stderr
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{}
	req := request(dir)
	req.LangOverride = []string{"en"}
	var lines []string
	req.Progress = func(lang string, i, n int, action, target string) {
		lines = append(lines, fmt.Sprintf("[%s] %d/%d %s %s", lang, i, n, action, target))
	}

	if _, err := Render(context.Background(), f.deps(files), req); err != nil {
		t.Fatal(err)
	}
	want := []string{"[en] 1/3 goto http://host.docker.internal:3000/projects", "[en] 2/3 click #new", "[en] 3/3 click #save"}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("progress = %q, want %q", lines, want)
	}
}

func TestRender_logsStartPhasesAndEnd(t *testing.T) { // decision 64
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{}
	req := request(dir)
	var lines []string
	req.Log = func(msg string) { lines = append(lines, msg) }

	if _, err := Render(context.Background(), f.deps(files), req); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "demos", "output")
	want := []string{
		"render start: demos/demo.yaml name=demo languages=en,pl voices=en=en_US-ryan-high,pl=pl_PL-darkman-medium steps=3 output=" + out,
		"[en] narration: 2 clips in 1s (1 at a time, 1s of synthesis)",
		"[en] cards: 2 built in 1s",
		"[en] recording",
		"[en] recorded in 15s",
		"[en] assembled 4.2s video in 2s (sync marker ends at 1.52s)",
		"[pl] narration: 2 clips in 1s (1 at a time, 1s of synthesis)",
		"[pl] cards: 2 built in 1s",
		"[pl] recording",
		"[pl] recorded in 15s",
		"[pl] assembled 4.2s video in 2s (sync marker ends at 1.52s)",
		"render done in 38s",
		"[en] " + filepath.Join(out, "demo.en.20261003T101500Z.mp4") + " (4.2s)",
		"[pl] " + filepath.Join(out, "demo.pl.20261003T101500Z.mp4") + " (4.2s)",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("log =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestRender_logsEndLineOnFailure(t *testing.T) { // decision 64
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{failRec: "pl"}
	req := request(dir)
	var lines []string
	req.Log = func(msg string) { lines = append(lines, msg) }

	if _, err := Render(context.Background(), f.deps(files), req); err == nil {
		t.Fatal("Render() error = nil")
	}
	if last := lines[len(lines)-1]; last != "render failed after 36s" { // en 19 s, then pl narration, cards and the failing recording 17 s
		t.Errorf("last line = %q, want the failed end line", last)
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "render done") {
			t.Errorf("a failed render logged %q", l)
		}
	}
}

func TestRender_validationFailureLogsNothing(t *testing.T) { // the CLI prints the error itself
	dir, files := workDir(enPlMissingPl)
	req := request(dir)
	req.Log = func(msg string) { t.Errorf("logged %q before validation passed", msg) }

	_, _ = Render(context.Background(), (&fakes{}).deps(files), req)
}

func TestRender_nilLogIsFine(t *testing.T) {
	dir, files := workDir(twoStepsEnPl)
	req := request(dir) // neither Log nor Progress set

	if _, err := Render(context.Background(), (&fakes{}).deps(files), req); err != nil {
		t.Fatal(err)
	}
}

func TestRender_cardsBuiltBeforeRecording(t *testing.T) { // FR-002 spirit: fail early
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{cardsErr: errors.New("chromium crashed")}

	_, err := Render(context.Background(), f.deps(files), request(dir))
	var fl *failure.Failure
	if !errors.As(err, &fl) || fl.Lang != "en" || fl.Error() != "build cards (en): chromium crashed" {
		t.Fatalf("err = %v, want a Failure for en with the card message", err)
	}
	for _, c := range f.log {
		if strings.HasPrefix(c, "record") || strings.HasPrefix(c, "assemble") {
			t.Errorf("work went on after the card failed: %v", f.log)
		}
	}
	assertNoLeftovers(t, files, dir) // BR-004
}

func TestRender_cardsGetTheirTextAndAssemblerGetsStills(t *testing.T) { // decision 63
	dir, files := workDir(twoStepsEnPl)
	f := &fakes{}

	if _, err := Render(context.Background(), f.deps(files), request(dir)); err != nil {
		t.Fatal(err)
	}
	if len(f.shots) != 2 || len(f.shots[0]) != 2 {
		t.Fatalf("screenshots = %d calls, want one call with two cards per language", len(f.shots))
	}
	en, pl := f.shots[0], f.shots[1]
	for _, c := range []struct{ got, want string }{
		{en[0].HTML, "Demo title"}, {en[0].HTML, "Demo description"}, // intro: title and description
		{en[1].HTML, "Thank you for watching"}, {en[1].HTML, "Demo title"}, // outro: closing line, then the title
		{pl[1].HTML, "Dziękujemy za uwagę"},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("card page lacks %q:\n%s", c.want, c.got)
		}
	}

	asm := f.asmIn[0]
	if asm.Intro == nil || asm.Intro.Path != en[0].Out || asm.Intro.Duration != 3*time.Second ||
		asm.Outro == nil || asm.Outro.Path != en[1].Out || asm.Outro.Duration != 3*time.Second {
		t.Errorf("stills = %+v, %+v; want the two screenshots for 3 s each", asm.Intro, asm.Outro)
	}
}

func TestRender_customImageSkipsScreenshot(t *testing.T) { // decision 63
	script := strings.Replace(twoStepsEnPl, "intro: true\n", "intro:\n  image: assets/logo.png\n  durationMs: 2000\n", 1)
	if script == twoStepsEnPl {
		t.Fatal("fixture has no intro: true line to replace")
	}
	dir, files := workDir(script)
	writePNG(files, dir, "demos/assets/logo.png")
	f := &fakes{}
	req := request(dir)
	req.LangOverride = []string{"en"}

	if _, err := Render(context.Background(), f.deps(files), req); err != nil {
		t.Fatal(err)
	}
	if len(f.shots) != 1 || len(f.shots[0]) != 1 || filepath.Base(f.shots[0][0].Out) != "outro.png" {
		t.Errorf("screenshots = %v, want only the outro, drawn", f.shots)
	}
	want := &Still{Path: filepath.Join(dir, "demos", "assets", "logo.png"), Duration: 2 * time.Second}
	if got := f.asmIn[0].Intro; !reflect.DeepEqual(got, want) {
		t.Errorf("Intro = %+v, want the custom image %+v", got, want)
	}
	if got := f.recIn[0].StartImage; got != want.Path {
		t.Errorf("StartImage = %q, want the intro picture %q", got, want.Path)
	}
}

func TestRender_omittedCardsGiveNoStills(t *testing.T) { // decision 81
	script := strings.Replace(twoStepsEnPl, "intro: true\noutro: true\n", "", 1)
	if script == twoStepsEnPl {
		t.Fatal("fixture has no card keys to remove")
	}
	dir, files := workDir(script)
	f := &fakes{}
	req := request(dir)
	req.LangOverride = []string{"en"}
	var lines []string
	req.Log = func(msg string) { lines = append(lines, msg) }

	if _, err := Render(context.Background(), f.deps(files), req); err != nil {
		t.Fatal(err)
	}
	if len(f.shots) != 0 {
		t.Errorf("screenshots = %v, want none (no browser launch for cards)", f.shots)
	}
	if asm := f.asmIn[0]; asm.Intro != nil || asm.Outro != nil {
		t.Errorf("stills = %+v, %+v, want none", asm.Intro, asm.Outro)
	}
	if got := f.recIn[0].StartImage; got != "" {
		t.Errorf("StartImage = %q, want none without an intro", got)
	}
	for _, line := range lines {
		if strings.Contains(line, "cards:") {
			t.Errorf("log line %q, want no cards line", line)
		}
	}
}

func TestRender_cardsOffGiveNoStills(t *testing.T) { // decisions 63, 81
	script := strings.Replace(twoStepsEnPl, "intro: true\noutro: true\n", "intro: false\noutro: false\n", 1)
	if script == twoStepsEnPl {
		t.Fatal("fixture has no card keys to replace")
	}
	dir, files := workDir(script)
	f := &fakes{}
	req := request(dir)
	req.LangOverride = []string{"en"}

	if _, err := Render(context.Background(), f.deps(files), req); err != nil {
		t.Fatal(err)
	}
	if len(f.shots) != 0 {
		t.Errorf("screenshots = %v, want none", f.shots)
	}
	if asm := f.asmIn[0]; asm.Intro != nil || asm.Outro != nil {
		t.Errorf("stills = %+v, %+v, want none", asm.Intro, asm.Outro)
	}
	if got := f.recIn[0].StartImage; got != "" {
		t.Errorf("StartImage = %q, want none without an intro", got)
	}
}

// withSubtitles adds `subtitles: true` to twoStepsEnPl.
func withSubtitles(script string) string {
	return strings.Replace(script, "outro: true\n", "outro: true\nsubtitles: true\n", 1)
}

func TestRender_subtitlesOff_producesNoTrack(t *testing.T) { // FR-021
	dir, files := workDir(twoStepsEnPl) // no subtitles key
	f := &fakes{}

	if _, err := Render(context.Background(), f.deps(files), request(dir)); err != nil {
		t.Fatal(err)
	}
	for i, asm := range f.asmIn {
		if asm.Subs != nil {
			t.Errorf("asmIn[%d].Subs = %+v, want nil", i, asm.Subs)
		}
	}
	if len(f.subsData) != 0 {
		t.Errorf("subsData = %v, want none written", f.subsData)
	}
}

func TestRender_subtitlesOnProducesCuesAndLangTag(t *testing.T) { // FR-021
	dir, files := workDir(withSubtitles(twoStepsEnPl))
	f := &fakes{}
	req := request(dir)
	var lines []string
	req.Log = func(msg string) { lines = append(lines, msg) }

	if _, err := Render(context.Background(), f.deps(files), req); err != nil {
		t.Fatal(err)
	}
	en, pl := f.asmIn[0], f.asmIn[1]
	if en.Subs == nil || en.Subs.Lang != "eng" {
		t.Errorf("en: Subs = %+v, want Lang eng", en.Subs)
	}
	if pl.Subs == nil || pl.Subs.Lang != "pol" {
		t.Errorf("pl: Subs = %+v, want Lang pol", pl.Subs)
	}
	if len(f.subsData) != 2 {
		t.Fatalf("subsData has %d entries, want 2", len(f.subsData))
	}
	// Step 2 (click, no narration) gets no cue; steps 1 and 3 do.
	enASS := f.subsData[0]
	if !strings.Contains(enASS, "Hello.") || !strings.Contains(enASS, "Saved.") {
		t.Errorf("en subs.ass = %q, want both cues", enASS)
	}
	if n := strings.Count(enASS, "Dialogue:"); n != 2 {
		t.Errorf("en subs.ass has %d cues, want 2 (the un-narrated step has none)", n)
	}
	found := false
	for _, l := range lines {
		if strings.HasPrefix(l, "[en] subtitles: 2 cues (eng)") {
			found = true
		}
	}
	if !found {
		t.Errorf("log =\n%s\nwant a subtitles cue count line", strings.Join(lines, "\n"))
	}
}

func TestRender_subtitlesZeroCuesLogsAndSkipsTrack(t *testing.T) { // FR-021
	// pl's narration is silent on the one narrated step, so pl gets no cue.
	script := strings.Replace(withSubtitles(twoStepsEnPl), "pl: Cześć.", `pl: ""`, 1)
	script = strings.Replace(script, "pl: Zapisane.", `pl: ""`, 1)
	dir, files := workDir(script)
	f := &fakes{}
	req := request(dir)
	var lines []string
	req.Log = func(msg string) { lines = append(lines, msg) }

	if _, err := Render(context.Background(), f.deps(files), req); err != nil {
		t.Fatal(err)
	}
	pl := f.asmIn[1]
	if pl.Subs != nil {
		t.Errorf("pl: Subs = %+v, want nil (no narration in pl)", pl.Subs)
	}
	found := false
	for _, l := range lines {
		if l == "[pl] subtitles: no narration in this language, no subtitle track" {
			found = true
		}
	}
	if !found {
		t.Errorf("log =\n%s\nwant the no-track note for pl", strings.Join(lines, "\n"))
	}
}

// A write failure (here, a stale file already at the subs.ass path) fails
// the render like any other temp-file problem, and the temp dir is still
// removed (BR-004).
func TestRender_subtitlesWriteFailureAbortsAndCleansUp(t *testing.T) { // FR-021
	dir, files := workDir(withSubtitles(twoStepsEnPl))
	files.write(filepath.Join(dir, ".screencaster", "tmp", "run1", "en", "subs.ass"), "stale")
	f := &fakes{}

	_, err := Render(context.Background(), f.deps(files), request(dir))
	if err == nil || !strings.Contains(err.Error(), "write subtitles (en)") {
		t.Fatalf("err = %v, want a write subtitles (en) error", err)
	}
	assertNoLeftovers(t, files, dir)
}
