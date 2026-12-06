package renderer

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"screencaster/internal/domain/failure"
	"screencaster/internal/domain/subtitle"
	"screencaster/internal/domain/voices"
)

const (
	enOnly = `name: demo
steps:
  - goto: http://host.docker.internal:3000/projects
    narration:
      en: Hello.
`
	enPl = `name: demo
languages: [en, pl]
steps:
  - goto: http://host.docker.internal:3000/projects
    narration:
      en: Hello.
      pl: Cześć.
`
	enPlMissingPl = `name: demo
languages: [en, pl]
steps:
  - goto: http://host.docker.internal:3000/projects
    narration:
      en: Hello.
`
)

// defaults stand in for a provider's built-in voices; the renderer only sees names.
var defaults = map[string]string{"en": "en_US-ryan-high", "pl": "pl_PL-darkman-medium"}

var stock = voices.Catalog{
	Voices: []voices.Voice{
		{Name: "en_US-ryan-high", Lang: "en"},
		{Name: "pl_PL-darkman-medium", Lang: "pl"},
	},
	Defaults: defaults,
}

// work is the fake working directory every test renders in.
const work = "/work"

// workDir builds a project holding demos/demo.yaml (when script != "") in an
// in-memory file system.
func workDir(script string) (string, *memFS) {
	files := newMemFS()
	// The working directory always exists for a real render; within's symlink
	// check (M3) needs something to resolve even when no script is written.
	if err := files.MkdirAll(work, 0o755); err != nil {
		panic(err)
	}
	if script != "" {
		files.write(work+"/demos/demo.yaml", script)
	}
	return work, files
}

func TestPrepare_validPlan(t *testing.T) {
	tests := []struct {
		name      string
		script    string
		override  []string
		wantLangs []string
	}{
		{"default languages are en only (BR-002)", enOnly, nil, []string{"en"}},
		{"script languages", enPl, nil, []string{"en", "pl"}},
		{"override beats script (BR-002)", enPl, []string{"pl"}, []string{"pl"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(tt.script)
			plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml", LangOverride: tt.override}, stock, files)
			if err != nil {
				t.Fatalf("Prepare() error = %v", err)
			}
			if !reflect.DeepEqual(plan.Languages, tt.wantLangs) {
				t.Errorf("Languages = %v, want %v", plan.Languages, tt.wantLangs)
			}
			for _, lang := range tt.wantLangs {
				if plan.Voices[lang] == "" {
					t.Errorf("no voice resolved for %s: %v", lang, plan.Voices)
				}
			}
			if len(plan.Voices) != len(tt.wantLangs) {
				t.Errorf("Voices = %v, want only selected languages", plan.Voices)
			}
			if plan.Script.Name != "demo" {
				t.Errorf("plan = %+v", plan)
			}
		})
	}
}

func TestPrepare_usesBuiltInVoicePerLanguage(t *testing.T) {
	dir, files := workDir(enPl)
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files) // FR-001 AC2
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"en": "en_US-ryan-high", "pl": "pl_PL-darkman-medium"}
	if !reflect.DeepEqual(plan.Voices, want) {
		t.Errorf("Voices = %v, want %v", plan.Voices, want)
	}
}

func TestPrepare_absoluteScriptPath(t *testing.T) {
	dir, files := workDir(enOnly)
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: filepath.Join(dir, "demos/demo.yaml")}, stock, files)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if want := filepath.Join(dir, "demos", "output"); plan.OutputDir != want {
		t.Errorf("OutputDir = %q, want %q (paths resolve against the demo's folder)", plan.OutputDir, want)
	}
}

// A script outside the working directory is allowed for the CLI, but its
// default output folder would be outside too (decision 62).
func TestPrepare_scriptOutsideWorkDirHasNoOutputInsideIt(t *testing.T) {
	dir, files := workDir(enOnly)
	other := "/elsewhere"
	_, err := Prepare(Request{WorkDir: other, ScriptPath: filepath.Join(dir, "demos/demo.yaml")}, stock, files)
	var ve failure.ValidationErrors
	if !errors.As(err, &ve) || len(ve) != 1 || ve[0].Pointer != "/outputDir" ||
		ve[0].Message != "outputDir must stay inside the working directory: "+filepath.Join(dir, "demos", "output") {
		t.Fatalf("Prepare() error = %v, want the outputDir error naming the default folder", err)
	}
}

func TestPrepare_failsBeforeAnyWork(t *testing.T) {
	tests := []struct {
		name     string
		script   string
		override []string
		cat      voices.Catalog
		want     func(dir string) string
	}{
		{
			name:   "goto must be absolute (BR-010)",
			script: "name: demo\nsteps:\n  - goto: /\n",
			cat:    stock,
			want:   func(string) string { return "/steps/0/goto: goto must be an absolute http or https URL: /" },
		},
		{
			name:   "baseUrl was removed: the hint and nothing else (decision 78)",
			script: "name: demo\nbaseUrl: /app\nsteps:\n  - goto: /\n",
			cat:    stock,
			want: func(string) string {
				return "/baseUrl: baseUrl was removed: put the app's address into each goto URL, e.g. goto: http://172.17.0.1:3000/projects"
			},
		},
		{
			name: "script file missing",
			want: func(dir string) string { return "script not found: " + filepath.Join(dir, "demos/demo.yaml") },
		},
		{
			name:   "narration missing for a selected language points at the step (FR-002 AC1)",
			script: enPlMissingPl,
			cat:    stock,
			want:   func(string) string { return "/steps/0/narration: missing narration for language pl" },
		},
		{
			name:     "override can select a language the script has no narration for",
			script:   enOnly,
			override: []string{"en", "pl"},
			cat:      stock,
			want:     func(string) string { return "/steps/0/narration: missing narration for language pl" },
		},
		{
			name:   "voice not installed (BR-011)",
			script: enOnly,
			cat:    voices.Catalog{Defaults: defaults},
			want:   func(string) string { return "voice not installed: en_US-ryan-high" },
		},
		{
			name:   "narration and voice problems are reported together",
			script: enPlMissingPl,
			cat:    voices.Catalog{Voices: []voices.Voice{{Name: "en_US-ryan-high", Lang: "en"}}, Defaults: defaults},
			want: func(string) string {
				return "/steps/0/narration: missing narration for language pl\nvoice not installed: pl_PL-darkman-medium"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(tt.script)
			_, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml", LangOverride: tt.override}, tt.cat, files)
			if err == nil {
				t.Fatal("Prepare() error = nil")
			}
			if got, want := err.Error(), tt.want(dir); got != want {
				t.Errorf("Prepare() error = %q, want %q", got, want)
			}
		})
	}
}

// withTarget returns enOnly with extra top-level script fields.
func withTarget(extra string) string {
	return strings.Replace(enOnly, "steps:", extra+"steps:", 1)
}

func TestPrepare_storageStateOptional(t *testing.T) {
	dir, files := workDir(enOnly)
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	if err != nil {
		t.Fatalf("Prepare() error = %v, want none: a public site needs no storageState", err)
	}
	if plan.Script.StorageState != nil {
		t.Errorf("StorageState = %+v, want nil", plan.Script.StorageState)
	}
}

func TestPrepare_storageStateIsInline(t *testing.T) {
	dir, files := workDir(withTarget("storageState:\n  cookies:\n    - {name: session, value: abc, url: http://host.docker.internal:3000}\n"))
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	if err != nil {
		t.Fatal(err)
	}
	st := plan.Script.StorageState
	if st == nil || len(st.Cookies) != 1 || st.Cookies[0].Name != "session" {
		t.Errorf("StorageState = %+v, want the inline session cookie", st)
	}
}

// A path string, the old form, is rejected next to the other problems.
func TestPrepare_storageStatePathIsValidationError(t *testing.T) {
	dir, files := workDir(withTarget("storageState: auth/storageState.json\n"))
	_, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	var ve failure.ValidationErrors
	if !errors.As(err, &ve) || len(ve) == 0 || ve[0].Pointer != "/storageState" {
		t.Errorf("Prepare() error = %v, want a validation error at /storageState", err)
	}
}

func TestPrepare_outputDirDefaultsToDemoOutput(t *testing.T) { // decision 62
	dir, files := workDir(enOnly)
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "demos", "output"); plan.OutputDir != want {
		t.Errorf("OutputDir = %q, want %q", plan.OutputDir, want)
	}
	if want := filepath.Join(dir, "demos"); plan.DemoDir != want {
		t.Errorf("DemoDir = %q, want %q", plan.DemoDir, want)
	}
}

func TestPrepare_outputDirRelativeToDemoDir(t *testing.T) { // decision 62
	tests := []struct {
		name, field string
		want        func(dir string) string
	}{
		{"relative", "outputDir: videos/out\n", func(dir string) string { return filepath.Join(dir, "demos/videos/out") }},
		{"dot is the demo folder", "outputDir: .\n", func(dir string) string { return filepath.Join(dir, "demos") }},
		{"parent may reach the work dir", "outputDir: ../out\n", func(dir string) string { return filepath.Join(dir, "out") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(withTarget(tt.field))
			plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
			if err != nil {
				t.Fatal(err)
			}
			if want := tt.want(dir); plan.OutputDir != want {
				t.Errorf("OutputDir = %q, want %q", plan.OutputDir, want)
			}
		})
	}
}

func TestPrepare_absolutePathInsideWorkDirIsKept(t *testing.T) {
	dir, files := workDir("")
	files.write(filepath.Join(dir, "demos/demo.yaml"), withTarget("outputDir: "+filepath.Join(dir, "videos")+"\n"))
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "videos"); plan.OutputDir != want {
		t.Errorf("OutputDir = %q, want %q", plan.OutputDir, want)
	}
}

// The script is LLM-written: paths that leave the working directory are
// validation errors, reported with the other problems (FR-001, fail early).
func TestPrepare_pathsOutsideWorkDirAreValidationErrors(t *testing.T) {
	tests := []struct {
		name, field, pointer, value string
	}{
		{"outputDir parent of the work dir", "outputDir: ../../out\n", "/outputDir", "../../out"},
		{"outputDir deep parent", "outputDir: videos/../../../out\n", "/outputDir", "videos/../../../out"},
		{"outputDir absolute", "outputDir: /srv/videos\n", "/outputDir", "/srv/videos"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(withTarget(tt.field))
			_, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
			var ve failure.ValidationErrors
			if !errors.As(err, &ve) {
				t.Fatalf("Prepare() error = %v, want ValidationErrors", err)
			}
			field := strings.TrimPrefix(tt.pointer, "/")
			want := failure.ValidationErrors{{
				Pointer: tt.pointer,
				Message: field + " must stay inside the working directory: " + tt.value,
			}}
			if !reflect.DeepEqual(ve, want) {
				t.Errorf("errors = %v, want %v", ve, want)
			}
		})
	}
}

// screencaster.yaml is gone (decision 58): a stray one changes nothing.
func TestPrepare_ignoresScreencasterYAML(t *testing.T) {
	dir, files := workDir(enOnly)
	stray := "baseUrl: http://elsewhere:9\nstorageState: {cookies: [{name: x, value: y, url: http://elsewhere:9}]}\noutputDir: elsewhere\nvoices: {en: nope}\n"
	files.write(filepath.Join(dir, "screencaster.yaml"), stray)
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Script.StorageState != nil ||
		plan.OutputDir != filepath.Join(dir, "demos", "output") || plan.Voices["en"] != "en_US-ryan-high" {
		t.Errorf("a stray screencaster.yaml changed the plan: %+v", plan)
	}
}

func TestPrepare_schemaErrorsAreValidationErrors(t *testing.T) {
	dir, files := workDir("name: BAD NAME\nsteps: []\n")
	_, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	var ve failure.ValidationErrors
	if !errors.As(err, &ve) || len(ve) != 2 {
		t.Fatalf("Prepare() error = %v, want 2 validation errors", err)
	}
}

// writePNG puts a small PNG at rel below dir, e.g. an image under demos/assets.
func writePNG(files *memFS, dir, rel string) {
	files.write(filepath.Join(dir, rel), "\x89PNG\r\n\x1a\ndata")
}

const metaBlock = "meta:\n  title: Tour\n  description: A short tour.\n"

func TestPrepare_cards(t *testing.T) { // decisions 63, 81
	tests := []struct {
		name      string
		extra     string
		wantIntro Card
		wantOutro Card
	}{
		{
			"true: title and description from meta; outro title left for the language",
			metaBlock + "intro: true\noutro: true\n",
			Card{Title: "Tour", Subtitle: "A short tour.", Duration: 3 * time.Second},
			Card{Subtitle: "Tour", Duration: 3 * time.Second},
		},
		{
			"{} and no meta: the name is the title",
			"intro: {}\noutro: {}\n",
			Card{Title: "demo", Duration: 3 * time.Second},
			Card{Subtitle: "demo", Duration: 3 * time.Second},
		},
		{
			"omitted: no cards",
			metaBlock,
			Card{Off: true},
			Card{Off: true},
		},
		{
			"explicit text replaces each default field on its own, durationMs sets the time",
			metaBlock + "intro:\n  title: Hello\n  durationMs: 4500\noutro:\n  subtitle: Bye\n",
			Card{Title: "Hello", Subtitle: "A short tour.", Duration: 4500 * time.Millisecond},
			Card{Subtitle: "Bye", Duration: 3 * time.Second},
		},
		{
			"false turns a card off",
			"intro: false\noutro: false\n",
			Card{Off: true},
			Card{Off: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(withTarget(tt.extra))
			plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Intro != tt.wantIntro || plan.Outro != tt.wantOutro {
				t.Errorf("cards = %+v, %+v; want %+v, %+v", plan.Intro, plan.Outro, tt.wantIntro, tt.wantOutro)
			}
		})
	}
}

// ptrBool is a small helper: Request.Subtitles needs a *bool to distinguish
// "override to false" from "no override" (nil).
func ptrBool(b bool) *bool { return &b }

func TestPrepare_subtitles(t *testing.T) { // FR-021
	tests := []struct {
		name     string
		extra    string
		override *bool
		want     *subtitle.Style
	}{
		{"omitted: off", "", nil, nil},
		{"true: built-in style", "subtitles: true\n", nil, &subtitle.Style{}},
		{"object: style fields copied", "subtitles:\n  font: Arial\n  size: 32\n  color: \"#FFFFFF\"\n  background: \"#0000007F\"\n", nil,
			&subtitle.Style{Font: "Arial", Size: 32, Color: "#FFFFFF", Background: "#0000007F"}},
		{"false: off", "subtitles: false\n", nil, nil},
		{"no override, script off: off", "subtitles: false\n", nil, nil},
		{"override false beats script true (BR-002 pattern)", "subtitles: true\n", ptrBool(false), nil},
		{"override true beats script false, no style block", "subtitles: false\n", ptrBool(true), &subtitle.Style{}},
		{"override true with no script block at all", "", ptrBool(true), &subtitle.Style{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(withTarget(tt.extra))
			req := Request{WorkDir: dir, ScriptPath: "demos/demo.yaml", Subtitles: tt.override}
			plan, err := Prepare(req, stock, files)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(plan.Subtitles, tt.want) {
				t.Errorf("Subtitles = %+v, want %+v", plan.Subtitles, tt.want)
			}
		})
	}
}

func TestPrepare_cardImageResolvesAgainstDemoDir(t *testing.T) { // decision 62
	dir, files := workDir(withTarget("intro:\n  image: assets/logo.png\n  durationMs: 2000\n"))
	writePNG(files, dir, "demos/assets/logo.png")

	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
	if err != nil {
		t.Fatal(err)
	}
	want := Card{Image: filepath.Join(dir, "demos", "assets", "logo.png"), Duration: 2 * time.Second}
	if plan.Intro != want {
		t.Errorf("Intro = %+v, want %+v (the picture is the whole card, no text)", plan.Intro, want)
	}
	if plan.Outro != (Card{Off: true}) {
		t.Errorf("Outro = %+v, want no end card", plan.Outro)
	}
}

func TestPrepare_cardImageProblemsAreValidationErrors(t *testing.T) { // FR-002, decision 63
	tests := []struct {
		name    string
		field   string
		setup   func(t *testing.T, files *memFS, dir string)
		pointer string
		message func(dir string) string
	}{
		{
			name:    "missing file",
			field:   "intro:\n  image: assets/logo.png\n",
			pointer: "/intro/image",
			message: func(dir string) string { return "image not found: " + filepath.Join(dir, "demos/assets/logo.png") },
		},
		{
			name:    "outside the work dir",
			field:   "outro:\n  image: ../../logo.png\n",
			pointer: "/outro/image",
			message: func(string) string { return "outro.image must stay inside the working directory: ../../logo.png" },
		},
		{
			name:    "absolute path outside the work dir",
			field:   "intro:\n  image: /etc/logo.png\n",
			pointer: "/intro/image",
			message: func(string) string { return "intro.image must stay inside the working directory: /etc/logo.png" },
		},
		{
			name:  "a folder",
			field: "intro:\n  image: assets/logo.png\n",
			setup: func(t *testing.T, files *memFS, dir string) {
				if err := files.MkdirAll(filepath.Join(dir, "demos/assets/logo.png"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			pointer: "/intro/image",
			message: func(dir string) string {
				return "image is not a regular file: " + filepath.Join(dir, "demos/assets/logo.png")
			},
		},
		{
			name:  "not a picture",
			field: "intro:\n  image: assets/logo.png\n",
			setup: func(t *testing.T, files *memFS, dir string) {
				files.write(filepath.Join(dir, "demos/assets/logo.png"), "<html>404</html>")
			},
			pointer: "/intro/image",
			message: func(dir string) string {
				return "image is not a PNG or JPEG: " + filepath.Join(dir, "demos/assets/logo.png")
			},
		},
		{
			name:  "empty file",
			field: "outro:\n  image: assets/logo.png\n",
			setup: func(t *testing.T, files *memFS, dir string) {
				files.write(filepath.Join(dir, "demos/assets/logo.png"), "")
			},
			pointer: "/outro/image",
			message: func(dir string) string {
				return "image is not a PNG or JPEG: " + filepath.Join(dir, "demos/assets/logo.png")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := workDir(withTarget(tt.field))
			if tt.setup != nil {
				tt.setup(t, files, dir)
			}
			_, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml"}, stock, files)
			want := failure.ValidationErrors{{Pointer: tt.pointer, Message: tt.message(dir)}}
			var ve failure.ValidationErrors
			if !errors.As(err, &ve) || !reflect.DeepEqual(ve, want) {
				t.Errorf("Prepare() error = %v, want %v", err, want)
			}
		})
	}
}

// An MCP job renders the bytes taken at submit time, not the file as it is
// now; the path still anchors the demo folder (decision 62).
func TestPrepare_scriptBytesWinOverTheFile(t *testing.T) {
	dir, files := workDir(strings.Replace(enOnly, "name: demo", "name: edited", 1))
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml", Script: []byte(enOnly)}, stock, files)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Script.Name != "demo" {
		t.Errorf("Name = %q, want the snapshot's demo", plan.Script.Name)
	}
	if want := filepath.Join(dir, "demos", "output"); plan.OutputDir != want {
		t.Errorf("OutputDir = %q, want %q", plan.OutputDir, want)
	}
}

func TestPrepare_scriptBytesNeedNoFile(t *testing.T) {
	dir, files := workDir("")
	if _, err := Prepare(Request{WorkDir: dir, ScriptPath: "demos/demo.yaml", Script: []byte(enOnly)}, stock, files); err != nil {
		t.Fatalf("Prepare() error = %v, want none: the file may be gone by run time", err)
	}
}

// taskScript is the script path of a task laid out by create_demo (decision 88).
func taskScript(task string) string { return ".screencaster/" + task + "/schema/" + task + ".yaml" }

// taskWorkDir builds a project holding content at rel.
func taskWorkDir(rel, content string) (string, *memFS) {
	dir, files := workDir("")
	files.write(filepath.Join(dir, rel), content)
	return dir, files
}

func TestPrepare_taskOutputDefaultsToSiblingOutput(t *testing.T) { // decision 88
	tests := []struct{ name, script string }{
		{"video", strings.Replace(enOnly, "name: demo", "name: x", 1)},
		{"screenshots", strings.Replace(shotsScript, "name: shots", "name: x", 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := taskWorkDir(taskScript("x"), tt.script)
			plan, err := Prepare(Request{WorkDir: dir, ScriptPath: taskScript("x")}, stock, files)
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(dir, ".screencaster", "x", "output"); plan.OutputDir != want {
				t.Errorf("OutputDir = %q, want %q", plan.OutputDir, want)
			}
			if want := filepath.Join(dir, ".screencaster", "x", "schema"); plan.DemoDir != want {
				t.Errorf("DemoDir = %q, want %q", plan.DemoDir, want)
			}
		})
	}
}

func TestPrepare_taskExplicitOutputDirIsHonoured(t *testing.T) { // decision 88: the default only
	script := strings.Replace(withTarget("outputDir: videos\n"), "name: demo", "name: x", 1)
	dir, files := taskWorkDir(taskScript("x"), script)
	plan, err := Prepare(Request{WorkDir: dir, ScriptPath: taskScript("x")}, stock, files)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, ".screencaster", "x", "schema", "videos"); plan.OutputDir != want {
		t.Errorf("OutputDir = %q, want %q", plan.OutputDir, want)
	}
}

func TestPrepare_scriptsOutsideTheTaskLayoutKeepTheOldDefault(t *testing.T) { // decision 88
	tests := []struct {
		name, rel string
	}{
		{"deeper than schema", ".screencaster/x/schema/sub/x.yaml"},
		{"not named schema", ".screencaster/x/scripts/x.yaml"},
		{"one level too deep", ".screencaster/x/y/schema/x.yaml"},
		{".screencaster below another folder", "other/.screencaster/x/schema/x.yaml"},
		{"demos", "demos/x.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// name differs from the folder: no task check applies, so it must pass.
			dir, files := taskWorkDir(tt.rel, enOnly)
			plan, err := Prepare(Request{WorkDir: dir, ScriptPath: tt.rel}, stock, files)
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(dir, filepath.Dir(tt.rel), "output"); plan.OutputDir != want {
				t.Errorf("OutputDir = %q, want %q", plan.OutputDir, want)
			}
		})
	}
}

func TestPrepare_taskNameChecks(t *testing.T) { // decision 88
	tests := []struct {
		name, folder, script, message string
	}{
		{"name differs from the folder", "x", "name: other\n", "name must equal its task folder: x"},
		{"tmp is reserved", "tmp", "name: tmp\n", "task folder name is reserved: tmp"},
		{"helpers is reserved", "helpers", "name: helpers\n", "task folder name is reserved: helpers"},
		{"manual is reserved", "manual", "name: manual\n", "task folder name is reserved: manual"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := strings.Replace(enOnly, "name: demo\n", tt.script, 1)
			dir, files := taskWorkDir(taskScript(tt.folder), content)
			_, err := Prepare(Request{WorkDir: dir, ScriptPath: taskScript(tt.folder)}, stock, files)
			want := failure.ValidationErrors{{Pointer: "/name", Message: tt.message}}
			var ve failure.ValidationErrors
			if !errors.As(err, &ve) || !reflect.DeepEqual(ve, want) {
				t.Errorf("Prepare() error = %v, want %v", err, want)
			}
		})
	}
}

func TestPrepare_taskNameChecksApplyToScreenshotsScripts(t *testing.T) { // decision 88
	dir, files := taskWorkDir(taskScript("x"), shotsScript) // name: shots
	_, err := Prepare(Request{WorkDir: dir, ScriptPath: taskScript("x")}, voices.Catalog{}, files)
	want := failure.ValidationErrors{{Pointer: "/name", Message: "name must equal its task folder: x"}}
	var ve failure.ValidationErrors
	if !errors.As(err, &ve) || !reflect.DeepEqual(ve, want) {
		t.Errorf("Prepare() error = %v, want %v", err, want)
	}
}

func TestPrepare_taskCardImagesLiveInHelpers(t *testing.T) { // decisions 62, 88
	tests := []struct {
		name, image, file string
	}{
		{"per task helpers", "../helpers/logo.png", ".screencaster/x/helpers/logo.png"},
		{"shared helpers", "../../helpers/logo.png", ".screencaster/helpers/logo.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			script := strings.Replace(withTarget("intro:\n  image: "+tt.image+"\n"), "name: demo", "name: x", 1)
			dir, files := taskWorkDir(taskScript("x"), script)
			writePNG(files, dir, tt.file)
			plan, err := Prepare(Request{WorkDir: dir, ScriptPath: taskScript("x")}, stock, files)
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(dir, tt.file); plan.Intro.Image != want {
				t.Errorf("Intro.Image = %q, want %q", plan.Intro.Image, want)
			}
		})
	}
}

func TestPrepare_taskCardImageOutsideWorkDirIsRefused(t *testing.T) { // decision 62 still holds in a task
	// schema/ is three folders below the work dir, so four ".." leave it.
	script := strings.Replace(withTarget("intro:\n  image: ../../../../logo.png\n"), "name: demo", "name: x", 1)
	dir, files := taskWorkDir(taskScript("x"), script)
	_, err := Prepare(Request{WorkDir: dir, ScriptPath: taskScript("x")}, stock, files)
	want := failure.ValidationErrors{{Pointer: "/intro/image", Message: "intro.image must stay inside the working directory: ../../../../logo.png"}}
	var ve failure.ValidationErrors
	if !errors.As(err, &ve) || !reflect.DeepEqual(ve, want) {
		t.Errorf("Prepare() error = %v, want %v", err, want)
	}
}

func TestIsReservedTask(t *testing.T) { // decision 88
	for name, want := range map[string]bool{
		"tmp": true, "helpers": true, "manual": true,
		"invite-user": false, "": false, "Tmp": false,
	} {
		if got := IsReservedTask(name); got != want {
			t.Errorf("IsReservedTask(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestPathInside(t *testing.T) { // M3: the symlink case is in symlink_test.go
	dir, files := workDir("")
	tests := []struct {
		name, p, want, err string
	}{
		{"relative inside", ".screencaster/x", work + "/.screencaster/x", ""},
		{"absolute inside", work + "/a/b", work + "/a/b", ""},
		{"the work dir itself", ".", work, ""},
		{"parent refused", "../x", "", "name must stay inside the working directory: ../x"},
		{"absolute outside refused", "/etc/passwd", "", "name must stay inside the working directory: /etc/passwd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PathInside(files, dir, "name", tt.p)
			if tt.err != "" {
				if err == nil || err.Error() != tt.err {
					t.Fatalf("PathInside() error = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("PathInside() = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}
