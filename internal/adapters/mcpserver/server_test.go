package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"screencaster/internal/adapters/osfs"
	"screencaster/internal/adapters/sqlite"
	"screencaster/internal/app/derive"
	"screencaster/internal/app/explorer"
	"screencaster/internal/app/jobs"
	"screencaster/internal/app/reach"
	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/executor"
	"screencaster/internal/domain/failure"
	"screencaster/internal/domain/script"
	"screencaster/internal/domain/voices"
)

const validScript = `name: demo-one
steps:
  - goto: http://host.docker.internal:3000/projects
    narration:
      en: Hello.
`

// fakePage is the explorer's browser: goto and click only, click "#missing"
// fails.
type fakePage struct {
	executor.Page
	png []byte // what ViewportPNG returns; nil: a 1200x800 white picture
}

func (fakePage) Goto(string) error { return nil }
func (fakePage) Click(sel string) error {
	if sel == "#missing" {
		return errors.New("element not found")
	}
	return nil
}
func (fakePage) Start() error                 { return nil }
func (fakePage) VisibleText() (string, error) { return "Projects\nNew project", nil }
func (f fakePage) ViewportPNG() ([]byte, error) {
	if f.png != nil {
		return f.png, nil
	}
	return whitePNG(1200, 800), nil
}
func (fakePage) Abort()                        {}
func (fakePage) AriaSnapshot() (string, error) { return `- button "New project"`, nil }
func (fakePage) Count(string) (int, error)     { return 1, nil }
func (fakePage) Title() (string, error)        { return "Projects", nil }
func (fakePage) URL() string                   { return "http://app/projects" }

// testHostAddress is the Deps.HostAddress every test server gets.
const testHostAddress = "172.17.0.1"

type env struct {
	work   string
	store  *sqlite.Store
	worker *jobs.Worker
	render jobs.RenderFunc // what the worker does per job
	cs     *mcp.ClientSession
	cat    voices.Catalog
	// launched records what the explorer's browser was opened with.
	launched []explorer.LaunchOptions
	// busy makes the derivative tools find the render lock held.
	busy bool
	// png is what the explorer page shows; nil: a white picture.
	png []byte
	// probe is what check_url's one request does; nil answers 200.
	probe func(ctx context.Context, u *url.URL) (reach.Response, error)
}

// probeFunc adapts a function to reach.Prober.
type probeFunc func(ctx context.Context, u *url.URL) (reach.Response, error)

func (f probeFunc) Probe(ctx context.Context, u *url.URL) (reach.Response, error) { return f(ctx, u) }

// catalog is a provider catalog of the named voices with the en and pl
// defaults; the language is the name up to the first "_".
func catalog(names ...string) voices.Catalog {
	c := voices.Catalog{Defaults: map[string]string{"en": "en_US-ryan-high", "pl": "pl_PL-darkman-medium"}}
	for _, n := range names {
		lang, _, _ := strings.Cut(n, "_")
		c.Voices = append(c.Voices, voices.Voice{Name: n, Lang: lang})
	}
	return c
}

// newEnv starts the server over the in-memory transport with an empty project
// dir. The returned cat can be changed before the first call that reads voices.
func newEnv(t *testing.T) *env { return newEnvAt(t, time.Now) }

// newEnvAt is newEnv with the store's clock, for fixed timestamps.
func newEnvAt(t *testing.T, now func() time.Time) *env {
	t.Helper()
	e := &env{work: t.TempDir(), cat: catalog("en_US-ryan-high", "pl_PL-darkman-medium")}
	var err error
	e.store, err = sqlite.Open(filepath.Join(e.work, ".screencaster", "jobs.db"), now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.store.Close() })
	// The worker only runs in tests that start it; they set e.render first.
	e.worker = jobs.NewWorker(e.store,
		func(ctx context.Context, j jobs.Job) ([]renderer.Output, error) { return e.render(ctx, j) },
		func(context.Context) (func(), error) { return func() {}, nil })

	var n atomic.Int32
	srv := New(Deps{
		WorkDir: e.work, Store: e.store, Worker: e.worker,
		Explorer: explorer.Explorer{Launch: func(_ context.Context, o explorer.LaunchOptions) (explorer.Session, error) {
			e.launched = append(e.launched, o)
			return fakePage{png: e.png}, nil
		}},
		Files: osfs.FS{},
		Derive: derive.Service{
			WorkDir: e.work, TmpDir: filepath.Join(e.work, ".screencaster", "tmp", "derive"), Files: osfs.FS{},
			Enc: fakeEncoder{dur: 40 * time.Second},
			Lock: func() (func(), error) {
				if e.busy {
					return nil, derive.ErrBusy
				}
				return func() {}, nil
			},
		},
		Voices:      func() (voices.Catalog, error) { return e.cat, nil },
		NewID:       func() string { return "job-" + string(rune('a'+n.Add(1)-1)) },
		HostAddress: testHostAddress,
		Reach: reach.Checker{HostAddress: testHostAddress, Prober: probeFunc(func(ctx context.Context, u *url.URL) (reach.Response, error) {
			if e.probe == nil {
				return reach.Response{Status: 200, StatusText: "OK", FinalURL: u.String()}, nil
			}
			return e.probe(ctx, u)
		})},
	}, "test")

	ctx, cancel := context.WithCancel(context.Background())
	t1, t2 := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.cs, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.cs.Close(); _ = ss.Wait(); cancel() })
	return e
}

func (e *env) writeFile(rel, content string) {
	p := filepath.Join(e.work, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		panic(err)
	}
}

func (e *env) call(t *testing.T, tool string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", tool, err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// decode reads the structured output of a successful call into T.
func decode[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %s", text(res))
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	return v
}

// FR-016 AC1: the names a client sees.
func TestServer_listsToolsAndPrompt(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	var tools []string
	var renderDesc string
	for tool, err := range e.cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools = append(tools, tool.Name)
		if tool.Name == "render_video" {
			renderDesc = tool.Description
		}
	}
	slices.Sort(tools)
	if want := []string{"cancel_render", "check_url", "contact_sheet", "create_plan", "explore_page", "get_options", "get_render_status", "get_script_schema", "mp4_to_gif", "render_video", "take_screenshots", "wait_for_render"}; !slices.Equal(tools, want) {
		t.Errorf("tools = %v, want %v", tools, want)
	}

	// FR-012: example and the three rules, and the pointer to the schema tool.
	for _, want := range []string{
		"get_script_schema",
		"name: create-project",
		"Every goto is an absolute http(s) URL",
		"narration text for every selected language",
		"No login steps",
	} {
		if !strings.Contains(renderDesc, want) {
			t.Errorf("render_video description lacks %q", want)
		}
	}
	// Decision 96: no copy of the schema in a description.
	for _, bad := range []string{`"$defs"`, `"$schema"`} {
		if strings.Contains(renderDesc, bad) {
			t.Errorf("render_video description carries schema text %s", bad)
		}
	}

	var prompts []string
	for p, err := range e.cs.Prompts(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		prompts = append(prompts, p.Name)
	}
	if !slices.Equal(prompts, []string{"create_demo"}) {
		t.Errorf("prompts = %v, want [create_demo]", prompts)
	}
}

// FR-024: the tool returns the embedded schema, byte for byte, and takes no input.
func TestGetScriptSchema_returnsTheEmbeddedSchema(t *testing.T) {
	e := newEnv(t)
	res := e.call(t, "get_script_schema", map[string]any{})
	if res.IsError || text(res) != string(script.SchemaJSON()) {
		t.Errorf("get_script_schema = %v, %d bytes, want the %d embedded bytes", res.IsError, len(text(res)), len(script.SchemaJSON()))
	}
}

// FR-012 AC1: all validation errors in one tool error, no job row.
func TestRenderVideo_invalidScriptIsToolErrorAndNoRow(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/bad.yaml", "name: Bad Name\nsteps:\n  - dance: \"#x\"\n")
	e.writeFile("demos/ok.yaml", validScript)

	res := e.call(t, "render_video", map[string]any{"script": "demos/bad.yaml"})
	if !res.IsError {
		t.Fatalf("want tool error, got %s", text(res))
	}
	msg := text(res)
	if !strings.Contains(msg, "/name:") || !strings.Contains(msg, "/steps/0: additional properties 'dance' not allowed") {
		t.Errorf("error should list every problem as pointer: message, got %q", msg)
	}

	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"}))
	if out.Position != 1 || out.Status != "queued" || out.JobID == "" {
		t.Errorf("first valid job = %+v, want queued at position 1 (the invalid call left no row)", out)
	}
}

func TestRenderVideo_taskFolderChecksAreToolErrorsAndNoRow(t *testing.T) { // decision 88
	e := newEnv(t)
	e.writeFile(".screencaster/other/schema/other.yaml", validScript) // name demo-one, folder other
	e.writeFile(".screencaster/tmp/schema/tmp.yaml", strings.Replace(validScript, "demo-one", "tmp", 1))
	e.writeFile(".screencaster/demo-one/schema/demo-one.yaml", validScript)

	for _, tt := range []struct{ script, want string }{
		{".screencaster/other/schema/other.yaml", "/name: name must equal its task folder: other"},
		{".screencaster/tmp/schema/tmp.yaml", "/name: task folder name is reserved: tmp"},
	} {
		res := e.call(t, "render_video", map[string]any{"script": tt.script})
		if !res.IsError || !strings.Contains(text(res), tt.want) {
			t.Errorf("render_video(%s) = error %v, %q; want a tool error containing %q", tt.script, res.IsError, text(res), tt.want)
		}
	}

	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": ".screencaster/demo-one/schema/demo-one.yaml"}))
	if out.Position != 1 || out.Status != "queued" || out.JobID == "" {
		t.Errorf("first valid job = %+v, want queued at position 1 (the refused calls left no row)", out)
	}
}

func TestRenderVideo_missingScriptIsToolError(t *testing.T) {
	e := newEnv(t)
	if res := e.call(t, "render_video", map[string]any{"script": "demos/none.yaml"}); !res.IsError || !strings.Contains(text(res), "script not found") {
		t.Errorf("missing script: %v %q", res.IsError, text(res))
	}
}

// Decision 58: the script path is LLM-written, so a path outside the working
// directory is refused before any file is read, and no job row is created.
func TestRenderVideo_scriptOutsideWorkDirIsRefused(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)
	outside := filepath.Join(t.TempDir(), "other.yaml")
	if err := os.WriteFile(outside, []byte(validScript), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{"../other.yaml", "/etc/passwd", outside} {
		res := e.call(t, "render_video", map[string]any{"script": p})
		want := "script must stay inside the working directory: " + p
		if !res.IsError || text(res) != want {
			t.Errorf("script %q: %v %q, want error %q", p, res.IsError, text(res), want)
		}
	}

	// An absolute path inside the working directory is fine.
	inside := filepath.Join(e.work, "demos/ok.yaml")
	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": inside}))
	if out.Position != 1 {
		t.Errorf("absolute path inside the work dir = %+v, want queued at 1 (the refused calls left no row)", out)
	}
}

// M3: a path that looks like it stays inside the working directory can still
// escape it through a symlink.
func TestRenderVideo_symlinkedScriptOutsideWorkDirIsRefused(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(t.TempDir(), "other.yaml")
	if err := os.WriteFile(outside, []byte(validScript), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.work, "demos", "evil.yaml")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	res := e.call(t, "render_video", map[string]any{"script": "demos/evil.yaml"})
	want := "script must stay inside the working directory: demos/evil.yaml"
	if !res.IsError || text(res) != want {
		t.Errorf("symlinked script: %v %q, want error %q", res.IsError, text(res), want)
	}
}

// Decision 63: a card image that is missing or outside the working directory
// is refused at submit time, with its pointer and no job row (FR-002).
func TestRenderVideo_cardImageProblemsAreRefusedBeforeAJob(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/missing.yaml", strings.Replace(validScript, "steps:", "intro:\n  image: assets/logo.png\nsteps:", 1))
	e.writeFile("demos/outside.yaml", strings.Replace(validScript, "steps:", "outro:\n  image: ../../logo.png\nsteps:", 1))
	e.writeFile("demos/ok.yaml", strings.Replace(validScript, "steps:", "intro:\n  image: assets/logo.png\nsteps:", 1))

	for _, c := range []struct{ script, want string }{
		{"demos/missing.yaml", "/intro/image: image not found: " + filepath.Join(e.work, "demos/assets/logo.png")},
		{"demos/outside.yaml", "/outro/image: outro.image must stay inside the working directory: ../../logo.png"},
	} {
		res := e.call(t, "render_video", map[string]any{"script": c.script})
		if !res.IsError || text(res) != c.want {
			t.Errorf("%s: %v %q, want error %q", c.script, res.IsError, text(res), c.want)
		}
	}

	e.writeFile("demos/assets/logo.png", "\x89PNG\r\n\x1a\ndata")
	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"}))
	if out.Position != 1 {
		t.Errorf("script with an existing image = %+v, want queued at 1 (the refused calls left no row)", out)
	}
}

// Decision 58: the work dir holds the demo and nothing else, and a bad
// storageState is refused at submit time with no job row.
func TestRenderVideo_needsNoProjectConfig(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)
	e.writeFile("demos/login.yaml", strings.Replace(validScript, "steps:", "storageState: auth/gone.json\nsteps:", 1)) // the old path form

	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"}))
	if out.Position != 1 {
		t.Errorf("render without screencaster.yaml = %+v, want queued at 1", out)
	}
	res := e.call(t, "render_video", map[string]any{"script": "demos/login.yaml"})
	if !res.IsError || !strings.HasPrefix(text(res), "/storageState: ") {
		t.Errorf("path storageState: %v %q, want a validation error at /storageState", res.IsError, text(res))
	}
}

func TestRenderVideo_languagesOverrideIsResolvedAtSubmit(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)

	// narration has no pl text: the override makes the script invalid.
	res := e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml", "languages": []string{"en", "pl"}})
	if !res.IsError || !strings.Contains(text(res), "missing narration for language pl") {
		t.Errorf("override pl: %v %q", res.IsError, text(res))
	}
}

func TestRenderVideo_subtitlesOverrideIsResolvedAndStored(t *testing.T) { // FR-021
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)

	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml", "subtitles": true}))
	j, err := e.store.Get(context.Background(), out.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if !j.Subtitles {
		t.Errorf("Subtitles = %v, want true (override)", j.Subtitles)
	}
}

func TestRenderVideo_subtitlesDefaultOffWhenNeitherSetsIt(t *testing.T) { // FR-021
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript) // no subtitles key

	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"}))
	j, err := e.store.Get(context.Background(), out.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Subtitles {
		t.Errorf("Subtitles = %v, want false (no override, no script key)", j.Subtitles)
	}
}

// FR-012 AC2 and FR-013: a job is running, the next one waits at position 1.
func TestRenderVideo_secondJobWhileRunningHasPositionOne(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)

	running, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e.render = func(context.Context, jobs.Job) ([]renderer.Output, error) {
		running <- struct{}{}
		<-release
		return []renderer.Output{{Lang: "en", Path: "/work/output/x.mp4", DurationMs: 900}}, nil
	}
	go func() {
		e.worker.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })

	first := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"}))
	<-running
	second := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"}))
	if second.Position != 1 {
		t.Errorf("second job position = %d, want 1", second.Position)
	}

	st := decode[statusOut](t, e.call(t, "get_render_status", map[string]any{"jobId": second.JobID}))
	if st.Status != "queued" || st.Position != 1 || st.Script != "demos/ok.yaml" {
		t.Errorf("queued status = %+v", st)
	}
	if st := decode[statusOut](t, e.call(t, "get_render_status", map[string]any{"jobId": first.JobID})); st.Status != "running" || st.StartedAt == nil {
		t.Errorf("running status = %+v", st)
	}

	release <- struct{}{} // finish the first job; the second then starts
	<-running
	release <- struct{}{}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st := decode[statusOut](t, e.call(t, "get_render_status", map[string]any{"jobId": first.JobID}))
		if st.Status == "succeeded" {
			if len(st.Outputs) != 1 || st.Outputs[0].DurationMs != 900 || st.FinishedAt == nil {
				t.Errorf("succeeded status = %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never succeeded: %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// FR-013 AC.
// Output paths are shown relative to the project directory in every layout, so
// the developer opens <project>/<path> on the host; a path outside the project
// stays as stored (decision 93).
func TestRelativeOutput(t *testing.T) {
	const work = "/work"
	tests := []struct {
		name, abs, want string
	}{
		{"task layout", "/work/.screencaster/x/output/x.en.20261205-101500.mp4", ".screencaster/x/output/x.en.20261205-101500.mp4"},
		{"demos layout", "/work/demos/output/x.en.20261205-101500.mp4", "demos/output/x.en.20261205-101500.mp4"},
		{"screenshots", "/work/demos/output/x/screenshots/01.png", "demos/output/x/screenshots/01.png"},
		{"the project directory itself", "/work", "."},
		{"outside the project", "/elsewhere/x.mp4", "/elsewhere/x.mp4"},
		{"sibling with the project as a name prefix", "/work2/x.mp4", "/work2/x.mp4"},
		{"a file named like a parent", "/work/..x/y.mp4", "..x/y.mp4"},
		{"already relative", "demos/output/x.mp4", "demos/output/x.mp4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := relativeOutput(work, tt.abs); got != tt.want {
				t.Errorf("relativeOutput(%q, %q) = %q, want %q", work, tt.abs, got, tt.want)
			}
		})
	}
}

func TestGetRenderStatus_unknownJob(t *testing.T) {
	e := newEnv(t)
	res := e.call(t, "get_render_status", map[string]any{"jobId": "nope"})
	if !res.IsError || text(res) != "job not found: nope" {
		t.Errorf("unknown job: %v %q", res.IsError, text(res))
	}
}

// FR-018 acceptance criteria.
func TestGetOptions(t *testing.T) {
	stock := []string{"en_US-ryan-high", "pl_PL-darkman-medium"}
	find := func(o optionsOut, code string) languageOut {
		for _, l := range o.Languages {
			if l.Code == code {
				return l
			}
		}
		t.Fatalf("language %s not listed in %+v", code, o.Languages)
		return languageOut{}
	}

	t.Run("stock image", func(t *testing.T) {
		e := newEnv(t)
		e.cat = catalog(stock...)
		e.writeFile("demos/ok.yaml", validScript)
		e.writeFile("demos/broken.yaml", "name: [")
		o := decode[optionsOut](t, e.call(t, "get_options", map[string]any{}))
		en, pl := find(o, "en"), find(o, "pl")
		if en.DefaultVoice == nil || *en.DefaultVoice != "en_US-ryan-high" || !en.SelectedByDefault {
			t.Errorf("en = %+v", en)
		}
		if pl.DefaultVoice == nil || *pl.DefaultVoice != "pl_PL-darkman-medium" || pl.SelectedByDefault {
			t.Errorf("pl = %+v", pl)
		}
		if !slices.Equal(o.Audiences, []string{"release-notes", "sales", "marketing"}) {
			t.Errorf("audiences = %v", o.Audiences)
		}
		if !slices.Equal(o.ExistingDemo, []string{"demo-one"}) {
			t.Errorf("existingDemos = %v, want only the valid demo", o.ExistingDemo)
		}
		if o.HostAddress != testHostAddress {
			t.Errorf("hostAddress = %q, want %q", o.HostAddress, testHostAddress)
		}
		// Decision 107: the defaults come from the constants the tools use.
		d := o.Derivatives
		if d.GIF.Width != derive.DefaultGIF.Width || d.GIF.FPS != 8 || d.GIF.Colors != 64 || d.GIF.MaxSizeMB != nil ||
			d.ContactSheet.Every != 5 || d.ContactSheet.Width != 480 || d.ContactSheet.Cols != 4 || d.ContactSheet.MaxFrames != 12 {
			t.Errorf("derivatives = %+v", d)
		}
		raw, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "baseUrl") {
			t.Errorf("get_options has no baseUrl any more (decision 58): %s", raw)
		}
	})

	t.Run("existing demos include task scripts (decision 88)", func(t *testing.T) {
		e := newEnv(t)
		e.cat = catalog(stock...)
		e.writeFile("demos/ok.yaml", validScript)
		e.writeFile(".screencaster/tour/schema/tour.yaml", "name: tour\nsteps:\n  - goto: http://host.docker.internal:3000/\n    narration:\n      en: Hi.\n")
		e.writeFile(".screencaster/broken/schema/broken.yaml", "name: [")
		e.writeFile(".screencaster/tour/helpers/page.yaml", "name: not-a-task-script\nsteps:\n  - goto: http://host.docker.internal:3000/\n    narration:\n      en: Hi.\n")
		o := decode[optionsOut](t, e.call(t, "get_options", map[string]any{}))
		if want := []string{"demo-one", "tour"}; !slices.Equal(o.ExistingDemo, want) {
			t.Errorf("existingDemos = %v, want %v", o.ExistingDemo, want)
		}
	})

	t.Run("extra voices", func(t *testing.T) {
		e := newEnv(t)
		e.cat = catalog(append(slices.Clone(stock), "pl_PL-gosia-medium", "de_DE-thorsten-medium")...)
		o := decode[optionsOut](t, e.call(t, "get_options", map[string]any{}))
		if pl := find(o, "pl"); !slices.Contains(pl.Voices, "pl_PL-gosia-medium") {
			t.Errorf("pl voices = %v, want gosia listed", pl.Voices)
		}
		if de := find(o, "de"); de.DefaultVoice != nil || !slices.Equal(de.Voices, []string{"de_DE-thorsten-medium"}) {
			t.Errorf("de = %+v, want null default and its voice", de)
		}
	})

	t.Run("no voices at all", func(t *testing.T) {
		e := newEnv(t)
		e.cat = catalog()
		o := decode[optionsOut](t, e.call(t, "get_options", map[string]any{}))
		if en := find(o, "en"); len(en.Voices) != 0 || en.DefaultVoice != nil {
			t.Errorf("en = %+v, want empty voices", en)
		}
	})
}

// FR-017 acceptance criteria 1 and 2 (3 is the e2e test).
func TestExplorePage(t *testing.T) {
	e := newEnv(t)

	out := decode[exploreOut](t, e.call(t, "explore_page", map[string]any{"url": "http://app/projects"}))
	if !strings.Contains(out.Snapshot, `role=button[name="New project"]`) || out.Title != "Projects" {
		t.Errorf("explore = %+v", out)
	}

	res := e.call(t, "explore_page", map[string]any{
		"url":     "http://app/projects",
		"actions": []map[string]any{{"click": "#missing"}},
	})
	msg := text(res)
	if !res.IsError || !strings.Contains(msg, "step 1") || !strings.Contains(msg, "click #missing") || !strings.Contains(msg, "New project") {
		t.Errorf("failing action: %v %q, want step, action, target and snapshot", res.IsError, msg)
	}

	res = e.call(t, "explore_page", map[string]any{"url": "http://app/", "actions": []map[string]any{{"click": ""}}})
	if !res.IsError || !strings.Contains(text(res), "click") {
		t.Errorf("invalid action: %v %q", res.IsError, text(res))
	}
}

// Decision 59: the url is absolute; a relative one is a tool error that names
// the rule, and no browser is opened.
func TestExplorePage_relativeURLIsToolError(t *testing.T) {
	e := newEnv(t)
	res := e.call(t, "explore_page", map[string]any{"url": "/projects"})
	if want := "url must be an absolute http or https URL: /projects"; !res.IsError || text(res) != want {
		t.Errorf("relative url: %v %q, want %q", res.IsError, text(res), want)
	}
	if len(e.launched) != 0 {
		t.Errorf("a browser was launched for an invalid url: %+v", e.launched)
	}
}

func TestExplorePage_storageState(t *testing.T) {
	e := newEnv(t)
	state := map[string]any{"cookies": []map[string]any{{"name": "session", "value": "abc", "domain": "app", "path": "/"}}}
	tests := []struct {
		name string
		args map[string]any
		want *script.StorageState
	}{
		{"omitted means a logged-out session", map[string]any{}, nil},
		{"inline state reaches the browser", map[string]any{"storageState": state},
			&script.StorageState{Cookies: []script.Cookie{{Name: "session", Value: "abc", Domain: "app", Path: "/"}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e.launched = nil
			tt.args["url"] = "http://app/projects"
			res := e.call(t, "explore_page", tt.args)
			if res.IsError || len(e.launched) != 1 {
				t.Fatalf("got %v %q, launched %+v", res.IsError, text(res), e.launched)
			}
			if got := e.launched[0].StorageState; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("explorer StorageState = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// There is no base URL (decision 78): a relative goto in actions is a tool
// error, and no browser is launched for it.
func TestExplorePage_relativeGotoInActionsIsRejected(t *testing.T) {
	e := newEnv(t)
	res := e.call(t, "explore_page", map[string]any{
		"url":     "http://app:3000/projects",
		"actions": []map[string]any{{"goto": "/other"}},
	})
	if want := "/steps/0/goto: goto must be an absolute http or https URL: /other"; !res.IsError || !strings.Contains(text(res), want) {
		t.Errorf("got %v %q, want an error containing %q", res.IsError, text(res), want)
	}
	if len(e.launched) != 0 {
		t.Errorf("a browser was launched: %+v", e.launched)
	}
}

// FR-019 acceptance criteria.
func TestPrompt_createDemo(t *testing.T) {
	e := newEnv(t)
	res, err := e.cs.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name: "create_demo", Arguments: map[string]string{"description": "invite a user"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, m := range res.Messages {
		b.WriteString(m.Content.(*mcp.TextContent).Text)
	}
	got := b.String()
	if !strings.Contains(got, "invite a user") {
		t.Error("prompt lacks the description")
	}
	// One marker per instruction 1-7 of FR-019 (decision 89).
	for i, want := range []string{
		"1. Call `get_options`",
		"2. Interview the developer, one question per call with `AskUserQuestion`",
		"3. Call `check_url` with the app's URL",
		"4. Write the storyboard into the plan",
		"5. Write the demo to `.screencaster/<name>/schema/<name>.yaml`",
		"6. Call `render_video`",
		"7. If the developer wants screenshots",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("instruction %d missing: %q", i+1, want)
		}
	}
	// The interview asks in a fixed order, one marker per question (decision 89).
	at := -1
	for _, want := range []string{
		"topic and goal",
		"audience (release-notes",
		"length (about 150 spoken words per minute",
		"the app's address",
		"languages (default: English only)",
		"audio: narration yes or no, and subtitles on or off",
		"start and end cards",
		"the picture, if a card uses one",
		"what to show and what to avoid",
	} {
		i := strings.Index(got, want)
		if i < 0 || i < at {
			t.Errorf("interview question %q missing or out of order (at %d, previous at %d)", want, i, at)
		}
		at = i
	}
	// The storyboard gate, the fallback and the no-YAML-approval rule.
	for _, want := range []string{
		"`Approve and build` or `Change something`",
		"Render only after approval",
		"Never show the YAML for approval",
		"Without `AskUserQuestion`, ask the same questions one per message",
		"write `audio: false` and no `narration` or `subtitles`",
		"helpers/image.yaml`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	// The plan file and its gate (FR-023, decision 95): created right after
	// the topic, filled and approved in the file, and nothing is written or
	// queued before it says approved.
	for _, want := range []string{
		"Right after the topic, propose a task name",
		"call `create_plan` with it",
		"Read that file and continue from it",
		"propose another name",
		"Read `.screencaster/<name>/specs/<name>.md`, then fill every section",
		"leave no `TODO`",
		"Never write cookies, localStorage, tokens, a storageState, a password or a header value into specs/<name>.md",
		"httpCredentials",
		"extraHTTPHeaders",
		"read specs/<name>.md again (the developer may have edited it; the file wins)",
		"change its line to `Status: approved`",
		"Write no YAML and call neither `render_video` nor `take_screenshots` unless specs/<name>.md says `Status: approved`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	// create_plan comes before the app is explored, and both before the first
	// render; the gate comes before the YAML is written.
	prev := -1
	for _, want := range []string{"call `create_plan` with it", "explore_page", "Status: approved", "5. Write the demo to", "6. Call `render_video`"} {
		i := strings.Index(got, want)
		if i < 0 || i <= prev {
			t.Errorf("%q missing or out of order in the prompt (at %d, previous at %d)", want, i, prev)
		}
		prev = i
	}
	for _, old := range []string{"Ask the developer once", "in a single message"} {
		if strings.Contains(got, old) {
			t.Errorf("prompt still says %q (the interview asks one question per call)", old)
		}
	}
	// The per-task layout and the helper rules (decision 88).
	for _, want := range []string{
		"`.screencaster/<name>/output/`",
		"`.screencaster/<name>/helpers/`",
		"`.screencaster/helpers/`",
		"this task only (default) or shared with other demos",
		"`../helpers/<file>`",
		"`../../helpers/<file>`",
		"Docker bridge address",
		"never on all interfaces",
		"`hostAddress`, the address the app's browser reaches",
		"Then explore the running app with `explore_page`",
		"check that it answers with `check_url`",
		"Stop the mock, also when the job failed",
		"is not `tmp`, `helpers` or `manual`",
		".screencaster/<name>/output/<name>/screenshots/",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	for _, old := range []string{"demos/<name>.yaml", "demos/output", "demos/assets"} {
		if strings.Contains(got, old) {
			t.Errorf("prompt still names the old layout %q", old)
		}
	}
	if len(createDemoPrompt) >= 7168 { // the prompt is injected into context on every use
		t.Errorf("create_demo.md is %d bytes, want under 7168", len(createDemoPrompt))
	}

	res, err = e.cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "create_demo"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Messages[0].Content.(*mcp.TextContent).Text, noDescription) {
		t.Error("prompt without description should say none was given")
	}
}

// ARCHITECTURE §12: nothing but protocol frames may reach stdout. The
// protocol runs over the in-memory transport here, so any byte on os.Stdout
// came from the handlers.
func TestHandlers_writeNothingToStdout(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	captured := make(chan []byte)
	go func() { b, _ := io.ReadAll(r); captured <- b }()

	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)
	e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"})
	e.call(t, "render_video", map[string]any{"script": "demos/none.yaml"})
	e.call(t, "take_screenshots", map[string]any{"script": "demos/ok.yaml"})
	e.call(t, "get_render_status", map[string]any{"jobId": "job-a"})
	e.call(t, "get_options", map[string]any{})
	e.call(t, "check_url", map[string]any{"url": "http://" + testHostAddress + ":3000/"})
	e.call(t, "check_url", map[string]any{"url": "/relative"})
	e.call(t, "explore_page", map[string]any{"url": "http://app/"})
	e.call(t, "create_plan", map[string]any{"name": "quiet-demo"})
	e.call(t, "create_plan", map[string]any{"name": "quiet-demo"}) // refused: the folder exists
	if _, err := e.cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "create_demo"}); err != nil {
		t.Fatal(err)
	}

	os.Stdout = orig
	_ = w.Close()
	if b := <-captured; len(b) != 0 {
		t.Errorf("handlers wrote %d bytes to stdout: %q", len(b), b)
	}
}

// Decision 96: explore_page's input schema holds no copy of the script schema.
func TestExploreSchema_hasNoCopyOfTheScriptSchema(t *testing.T) {
	for _, bad := range []string{`$defs`, `$ref`} {
		if strings.Contains(string(exploreSchema), bad) {
			t.Errorf("explore_page input schema contains %s", bad)
		}
	}
	var schema struct {
		Properties struct {
			Actions struct {
				Type  string `json:"type"`
				Items struct {
					Type string `json:"type"`
				} `json:"items"`
			} `json:"actions"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(exploreSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if a := schema.Properties.Actions; a.Type != "array" || a.Items.Type != "object" {
		t.Errorf("actions = %+v, want an array of objects", a)
	}
}

// Guards drift: every step of the example script, the form the render_video
// description teaches, passes script.ParseSteps, the check explore_page runs
// in place of the schema it no longer carries.
func TestExplorePage_acceptsTheExampleSteps(t *testing.T) {
	ex, err := script.Parse(script.ExampleYAML())
	if err != nil {
		t.Fatal(err)
	}
	stepsJSON, err := json.Marshal(ex.Steps)
	if err != nil {
		t.Fatal(err)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(stepsJSON, &raw); err != nil {
		t.Fatal(err)
	}
	if steps, err := script.ParseSteps(raw); err != nil || len(steps) != len(ex.Steps) {
		t.Errorf("ParseSteps(example steps) = %d steps, %v, want %d", len(steps), err, len(ex.Steps))
	}
}

// Decision 70 and 96: the input schema lets any object through, so the flat
// step form and a bad storageState are refused by the server, with the error a
// script gets, and no browser is launched.
func TestExplorePage_badActionsAndStorageStateAreToolErrors(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{"flat step form", map[string]any{"actions": []map[string]any{{"action": "click", "selector": "#a"}}}, "old step form"},
		{"cookie without url or domain and path", map[string]any{"storageState": map[string]any{"cookies": []map[string]any{{"name": "s", "value": "1"}}}}, "/storageState/cookies/0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.args["url"] = "http://app/projects"
			res := e.call(t, "explore_page", tt.args)
			if !res.IsError || !strings.Contains(text(res), tt.want) {
				t.Errorf("got %v %q, want an error containing %q", res.IsError, text(res), tt.want)
			}
			if len(e.launched) != 0 {
				t.Errorf("a browser was launched: %+v", e.launched)
			}
		})
	}
}

// The job renders the YAML validated at submit time: editing the file while
// the job waits changes nothing (ARCHITECTURE §10).
func TestRenderVideo_jobRendersTheSubmittedScript(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)
	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"}))
	e.writeFile("demos/ok.yaml", strings.Replace(validScript, "en: Hello.", "en: Edited.", 1))

	got := make(chan jobs.Job, 1)
	e.render = func(_ context.Context, j jobs.Job) ([]renderer.Output, error) {
		got <- j
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.worker.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	j := <-got
	if j.ID != out.JobID || string(j.Script) != validScript || j.ScriptPath != "demos/ok.yaml" {
		t.Errorf("job = %s %q %q, want the submitted script", j.ID, j.ScriptPath, j.Script)
	}
}

// startWorker runs the env's worker until the test ends.
func (e *env) startWorker(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.worker.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

// queue submits demos/ok.yaml and returns the job id.
func (e *env) queue(t *testing.T) string {
	t.Helper()
	e.writeFile("demos/ok.yaml", validScript)
	return decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"})).JobID
}

// FR-A: the wait returns the terminal status of a job that ends meanwhile.
func TestWaitForRender_returnsWhenTheJobEnds(t *testing.T) {
	e := newEnv(t)
	release := make(chan struct{})
	e.render = func(context.Context, jobs.Job) ([]renderer.Output, error) {
		<-release
		return []renderer.Output{{Lang: "en", Path: filepath.Join(e.work, "x.mp4"), DurationMs: 5}}, nil
	}
	id := e.queue(t)
	e.startWorker(t)
	go func() { time.Sleep(50 * time.Millisecond); close(release) }()

	st := decode[statusOut](t, e.call(t, "wait_for_render", map[string]any{"jobId": id, "timeoutMs": 5000}))
	if st.Status != "succeeded" || len(st.Outputs) != 1 || st.Outputs[0].Path != "x.mp4" {
		t.Errorf("status = %+v", st)
	}
}

// FR-A: at the timeout a job that has not ended is returned, not an error.
func TestWaitForRender_timeoutReturnsCurrentStatus(t *testing.T) {
	e := newEnv(t)
	id := e.queue(t) // no worker: stays queued
	start := time.Now()
	res := e.call(t, "wait_for_render", map[string]any{"jobId": id, "timeoutMs": 50})
	st := decode[statusOut](t, res)
	if st.Status != "queued" || st.Position != 1 {
		t.Errorf("status = %+v, want queued at position 1", st)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("waited %s for a 50 ms timeout", time.Since(start))
	}
}

func TestWaitForRender_failureCarriesTheStep(t *testing.T) {
	e := newEnv(t)
	e.render = func(context.Context, jobs.Job) ([]renderer.Output, error) {
		step := 2
		return nil, &failure.Failure{Step: &step, Lang: "en", Action: "click", Target: "#new", Message: "timeout"}
	}
	id := e.queue(t)
	e.startWorker(t)
	st := decode[statusOut](t, e.call(t, "wait_for_render", map[string]any{"jobId": id}))
	if st.Status != "failed" || st.Error == nil || *st.Error.Step != 2 || st.Error.Target != "#new" {
		t.Errorf("status = %+v", st)
	}
}

func TestWaitForRender_rangeAndUnknownJobAreToolErrors(t *testing.T) {
	e := newEnv(t)
	id := e.queue(t)
	for _, ms := range []int{0, -1, 300001} {
		res := e.call(t, "wait_for_render", map[string]any{"jobId": id, "timeoutMs": ms})
		if !res.IsError || !strings.Contains(text(res), "timeoutMs must be between 1 and 300000") {
			t.Errorf("timeoutMs %d: %v %q", ms, res.IsError, text(res))
		}
	}
	for _, tool := range []string{"wait_for_render", "cancel_render"} {
		res := e.call(t, tool, map[string]any{"jobId": "nope"})
		if !res.IsError || text(res) != "job not found: nope" {
			t.Errorf("%s unknown: %v %q", tool, res.IsError, text(res))
		}
	}
}

func TestCancelRender_queuedJobIsCancelledAndNeverRuns(t *testing.T) {
	e := newEnv(t)
	id := e.queue(t)
	if out := decode[cancelOut](t, e.call(t, "cancel_render", map[string]any{"jobId": id})); out.Status != "cancelled" || out.JobID != id {
		t.Fatalf("cancel = %+v", out)
	}
	var ran atomic.Bool
	e.render = func(context.Context, jobs.Job) ([]renderer.Output, error) { ran.Store(true); return nil, nil }
	e.startWorker(t)
	e.worker.Notify()
	st := decode[statusOut](t, e.call(t, "wait_for_render", map[string]any{"jobId": id}))
	if st.Status != "cancelled" || st.Position != 0 || st.Error != nil || st.Outputs != nil {
		t.Errorf("status = %+v", st)
	}
	time.Sleep(30 * time.Millisecond)
	if ran.Load() {
		t.Error("a cancelled queued job was rendered")
	}
	// Cancelling twice is harmless.
	if out := decode[cancelOut](t, e.call(t, "cancel_render", map[string]any{"jobId": id})); out.Status != "cancelled" {
		t.Errorf("second cancel = %+v", out)
	}
}

func TestCancelRender_runningJobStopsAndFreesTheQueue(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.render = func(ctx context.Context, j jobs.Job) ([]renderer.Output, error) {
		if j.ID == "job-a" {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []renderer.Output{{Lang: "en", Path: filepath.Join(e.work, "x.mp4")}}, nil
	}
	first := e.queue(t)
	second := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml"})).JobID
	e.startWorker(t)
	<-started

	if out := decode[cancelOut](t, e.call(t, "cancel_render", map[string]any{"jobId": first})); out.Status != "cancelled" {
		t.Fatalf("cancel = %+v", out)
	}
	if st := decode[statusOut](t, e.call(t, "wait_for_render", map[string]any{"jobId": second})); st.Status != "succeeded" {
		t.Errorf("next job = %+v, want succeeded", st)
	}
}

func TestCancelRender_finishedJobIsToolError(t *testing.T) {
	e := newEnv(t)
	e.render = func(context.Context, jobs.Job) ([]renderer.Output, error) { return nil, nil }
	id := e.queue(t)
	e.startWorker(t)
	decode[statusOut](t, e.call(t, "wait_for_render", map[string]any{"jobId": id}))
	res := e.call(t, "cancel_render", map[string]any{"jobId": id})
	if !res.IsError || text(res) != "job already finished: succeeded" {
		t.Errorf("cancel finished: %v %q", res.IsError, text(res))
	}
}

// Regression guard for an SDK bump: one session's calls run concurrently, so a
// cancel_render goes through while a wait_for_render blocks (the SDK handles
// every call but initialize asynchronously, go-sdk#26).
func TestCancelRender_worksWhileAWaitBlocks(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.render = func(ctx context.Context, _ jobs.Job) ([]renderer.Output, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	id := e.queue(t)
	e.startWorker(t)
	<-started

	waited := make(chan statusOut, 1)
	go func() {
		res, err := e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "wait_for_render", Arguments: map[string]any{"jobId": id, "timeoutMs": 20000}})
		if err != nil || res.IsError {
			waited <- statusOut{Status: "error"}
			return
		}
		waited <- decode[statusOut](t, res)
	}()
	time.Sleep(50 * time.Millisecond) // the wait is in flight

	if out := decode[cancelOut](t, e.call(t, "cancel_render", map[string]any{"jobId": id})); out.Status != "cancelled" {
		t.Fatalf("cancel = %+v", out)
	}
	select {
	case st := <-waited:
		if st.Status != "cancelled" {
			t.Errorf("wait returned %+v, want cancelled", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_render never returned after the cancel")
	}
}

// Decision 100: explore_page takes the script's httpCredentials and
// extraHTTPHeaders, parsed by the script's own rules, and they reach the
// explorer's browser.
func TestExplorePage_httpAuthReachesTheBrowser(t *testing.T) {
	e := newEnv(t)
	e.call(t, "explore_page", map[string]any{
		"url":              "http://172.17.0.1:3000/",
		"httpCredentials":  map[string]any{"username": "u", "password": "p", "origin": "http://172.17.0.1:3000"},
		"extraHTTPHeaders": map[string]any{"X-Token": "t"},
	})
	if len(e.launched) != 1 || e.launched[0].HTTP == nil {
		t.Fatalf("launched = %+v", e.launched)
	}
	a := e.launched[0].HTTP
	if a.Credentials.Origin != "http://172.17.0.1:3000" || a.Headers["X-Token"] != "t" {
		t.Errorf("auth = %+v", a)
	}
	e.call(t, "explore_page", map[string]any{"url": "http://172.17.0.1:3000/"})
	if e.launched[1].HTTP != nil {
		t.Errorf("a call without the fields got %+v", e.launched[1].HTTP)
	}
}

func TestExplorePage_badAuthIsToolErrorWithoutTheValue(t *testing.T) {
	e := newEnv(t)
	const secret = "S3cr3t-canary-9f2"
	for name, args := range map[string]map[string]any{
		"origin with user info": {"httpCredentials": map[string]any{"username": "u", "password": secret, "origin": "http://u:" + secret + "@h"}},
		"reserved header":       {"extraHTTPHeaders": map[string]any{"Cookie": secret}},
		"newline in value":      {"extraHTTPHeaders": map[string]any{"X-A": secret + "\r\nX-B: 1"}},
	} {
		args["url"] = "http://172.17.0.1:3000/"
		res := e.call(t, "explore_page", args)
		if !res.IsError || strings.Contains(text(res), secret) || !strings.HasPrefix(text(res), "/") {
			t.Errorf("%s: %v %q", name, res.IsError, text(res))
		}
	}
	if len(e.launched) != 0 {
		t.Errorf("a browser was launched for invalid auth: %+v", e.launched)
	}
}

func TestExploreSchema_listsTheAuthInputs(t *testing.T) {
	for _, want := range []string{`"httpCredentials"`, `"extraHTTPHeaders"`} {
		if !strings.Contains(string(exploreSchema), want) {
			t.Errorf("exploreSchema lacks %s", want)
		}
	}
}

func whitePNG(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func noisePNG(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = uint8(rnd.Intn(256)), uint8(rnd.Intn(256)), uint8(rnd.Intn(256)), 255
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// Decision 102: text adds the visible text to the JSON and no image.
func TestExplorePage_textFlagAddsTheVisibleText(t *testing.T) {
	e := newEnv(t)
	res := e.call(t, "explore_page", map[string]any{"url": "http://app/projects", "text": true})
	out := decode[exploreOut](t, res)
	if out.Text != "Projects\nNew project" || out.TextTruncated || out.ScreenshotOmitted {
		t.Errorf("out = %+v", out)
	}
	if len(res.Content) != 1 || !strings.Contains(text(res), `"text":"Projects\nNew project"`) {
		t.Errorf("content = %d items, text %q", len(res.Content), text(res))
	}
}

// Decision 102: screenshot adds one image/png content item, 960 px wide, after
// the same JSON text a plain call gets.
func TestExplorePage_screenshotFlagAddsAnImage(t *testing.T) {
	e := newEnv(t)
	res := e.call(t, "explore_page", map[string]any{"url": "http://app/projects", "screenshot": true})
	if res.IsError || len(res.Content) != 2 {
		t.Fatalf("content = %d items, error %v", len(res.Content), res.IsError)
	}
	if text(res) != goldenExplore {
		t.Errorf("text = %s, want the flags-off text %s", text(res), goldenExplore)
	}
	img, ok := res.Content[1].(*mcp.ImageContent)
	if !ok || img.MIMEType != "image/png" {
		t.Fatalf("second item = %#v, want image/png", res.Content[1])
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(img.Data))
	if err != nil || cfg.Width != 960 || cfg.Height != 640 {
		t.Errorf("image = %+v, %v; want 960x640", cfg, err)
	}
	if out := decode[exploreOut](t, res); out.ScreenshotOmitted {
		t.Errorf("out = %+v", out)
	}
}

func TestExplorePage_oversizedScreenshotIsLeftOutWithAFlag(t *testing.T) {
	e := newEnv(t)
	e.png = noisePNG(1000, 450)
	res := e.call(t, "explore_page", map[string]any{"url": "http://app/projects", "screenshot": true})
	out := decode[exploreOut](t, res)
	if len(res.Content) != 1 || !out.ScreenshotOmitted || !strings.Contains(text(res), `"screenshotOmitted":true`) {
		t.Errorf("content = %d items, out = %+v", len(res.Content), out)
	}
}

func TestExploreSchema_listsTextAndScreenshot(t *testing.T) {
	for _, want := range []string{`"text": {"type": "boolean"`, `"screenshot": {"type": "boolean"`} {
		if !strings.Contains(string(exploreSchema), want) {
			t.Errorf("exploreSchema lacks %s", want)
		}
	}
}

// Decision 103: render_video's audio overrides the script's and is stored
// resolved, like subtitles, for the worker to replay.
func TestRenderVideo_audioOverrideIsResolvedAndStored(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/ok.yaml", validScript)
	stored := func(args map[string]any) bool {
		out := decode[renderOut](t, e.call(t, "render_video", args))
		j, err := e.store.Get(context.Background(), out.JobID)
		if err != nil {
			t.Fatal(err)
		}
		return j.Audio
	}
	if !stored(map[string]any{"script": "demos/ok.yaml"}) {
		t.Error("a plain script must store audio true")
	}
	if stored(map[string]any{"script": "demos/ok.yaml", "audio": false}) {
		t.Error("audio: false must be stored")
	}
	// A silent override makes narration optional: no pl text is needed.
	out := decode[renderOut](t, e.call(t, "render_video", map[string]any{"script": "demos/ok.yaml", "languages": []string{"en", "pl"}, "audio": false}))
	if out.Status != "queued" {
		t.Errorf("silent two-language render = %+v", out)
	}
	// The script's own key counts when there is no override.
	e.writeFile("demos/silent.yaml", strings.Replace(validScript, "steps:", "audio: false\nsteps:", 1))
	if stored(map[string]any{"script": "demos/silent.yaml"}) {
		t.Error("the script's audio: false must be stored")
	}
}

// A screenshots job stores audio true and replays it: accepted, a no-op (the
// decision 90 pattern).
func TestTakeScreenshots_storesAudioTrueAndReplaysIt(t *testing.T) {
	e := newEnv(t)
	e.writeFile("demos/shots.yaml", "name: shots\ntype: screenshots\nsteps:\n  - goto: http://host.docker.internal:3000/\n  - screenshot: true\n")
	out := decode[renderOut](t, e.call(t, "take_screenshots", map[string]any{"script": "demos/shots.yaml"}))
	j, err := e.store.Get(context.Background(), out.JobID)
	if err != nil || !j.Audio {
		t.Errorf("job = %+v, %v; want Audio true", j, err)
	}
}
