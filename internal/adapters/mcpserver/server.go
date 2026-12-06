// Package mcpserver registers the MCP tools and the create_demo prompt
// (FR-012, FR-013, FR-017, FR-018, FR-019, FR-023). It maps use-case results to tool
// results and holds no render logic or SQL (CODE_QUALITY, Separation).
package mcpserver

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"screencaster/internal/adapters/sqlite"
	"screencaster/internal/app/explorer"
	"screencaster/internal/app/jobs"
	"screencaster/internal/app/reach"
	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/failure"
	"screencaster/internal/domain/script"
	"screencaster/internal/domain/voices"
)

//go:embed create_demo.md
var createDemoPrompt string

const (
	serverName    = "screencaster"
	demosDir      = "demos"
	stateDir      = ".screencaster"
	noDescription = "(none given)"
)

// Deps are the collaborators of the server, wired in main.
type Deps struct {
	WorkDir  string
	Store    *sqlite.Store
	Worker   *jobs.Worker
	Explorer explorer.Explorer
	// Files reads the script and card images for render_video's check.
	Files renderer.Files
	// Voices lists the active TTS provider's voices.
	Voices func() (voices.Catalog, error)
	// NewID returns a fresh job ID (UUID v4).
	NewID func() string
	// Reach does check_url's one guarded request.
	Reach reach.Checker
	// HostAddress is the address the app's browser reaches the developer's
	// machine by, found once at startup (decision 94); "" when undetected.
	HostAddress string
}

type handlers struct{ Deps }

// New returns the MCP server with its eight tools and one prompt.
func New(d Deps, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: version},
		&mcp.ServerOptions{Logger: slog.Default()})
	h := handlers{d}

	mcp.AddTool(s, &mcp.Tool{Name: "render_video", Description: renderDescription()}, h.renderVideo)
	mcp.AddTool(s, &mcp.Tool{Name: "take_screenshots", Description: screenshotsDescription()}, h.takeScreenshots)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_script_schema",
		Description: "The JSON Schema of the YAML script format (video and screenshots scripts). Read it before writing a script for render_video or take_screenshots.",
	}, scriptSchema)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_render_status",
		Description: "Status of a render job: queued (with position), running, succeeded (with output paths, relative to the project directory) or failed (with the failing step).",
	}, h.renderStatus)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "explore_page",
		InputSchema: exploreSchema,
		Description: "Open a page of the app in a fresh browser and return its accessibility tree. " +
			"Every interactive line ends with `-> <selector>`, a selector that is unique on the page and works unchanged in a script step. " +
			"`url` must be an absolute http(s) URL on the app's address (`get_options` returns it as `hostAddress`), and pass its storageState if the app needs a login. " +
			"`actions` (script steps without narration) are replayed first to reach a deeper page state; a goto there must be absolute too. Every call starts from scratch. " +
			"A failing action returns an error naming the step plus the snapshot at that point.",
	}, h.explorePage)
	mcp.AddTool(s, &mcp.Tool{
		Name: "check_url",
		Description: "Check that the app answers at `url` before it goes into a script: one GET from the server's side, the network the browser uses. " +
			"`url` must be http or https on the app's address (`get_options` returns it as `hostAddress`), localhost, host.docker.internal or a private IP; any other address is refused without a request. " +
			"Returns the HTTP status (a 404 or 500 still means the app is up), the final URL after up to 3 redirects and the redirect count. " +
			"A failure to connect says why (refused, timed out, DNS, TLS); the app must listen on 0.0.0.0, not 127.0.0.1, to be reachable from the container.",
	}, h.checkURL)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_options",
		Description: "Installed languages and voices (with defaults), audiences, names of existing demos, and `hostAddress`: the address the app's browser reaches the developer's machine by, to use in every goto and explore_page url. Call before asking the developer what to render.",
	}, h.options)
	mcp.AddTool(s, &mcp.Tool{
		Name: "create_plan",
		Description: "Create the plan of a new demo before its storyboard: `.screencaster/<name>/specs/<name>.md`, an empty template with `Status: draft` and TODO sections, in the demo's task folder. " +
			"`name` is the task name (lowercase letters, digits, hyphens; not tmp, helpers or manual; not in `existingDemos`). " +
			"Fails without writing when the task folder already exists; the error names its specs/<name>.md if there is one, to read and continue. " +
			"Fill the file with your file tools; never write secrets into it. The server never reads it back.",
	}, h.createPlan)

	s.AddPrompt(&mcp.Prompt{
		Name:        "create_demo",
		Description: "Guided creation of a narrated demo video",
		Arguments: []*mcp.PromptArgument{
			{Name: "description", Description: "What the demo should show"},
		},
	}, createDemo)
	return s
}

// renderDescription carries the rules and the embedded example (a test keeps
// it valid). The schema is not here: get_script_schema returns it (decision 96).
func renderDescription() string {
	return "Queue a narrated demo video. `script` is the path of a YAML script relative to the project directory; " +
		"`languages` (e.g. [\"en\",\"pl\"]) overrides the script's `languages` (default [\"en\"]). " +
		"`subtitles` overrides the script's `subtitles` on/off. " +
		"The script is validated now; on success the job is queued and its id and queue position are returned. " +
		"Poll `get_render_status` with the id: its output paths are relative to the project directory.\n\n" +
		"Rules:\n" +
		"- Every goto is an absolute http(s) URL on the app's address, which `get_options` returns as `hostAddress`, for example http://<hostAddress>:3000/projects. A relative path is rejected.\n" +
		"- Every narrated step needs narration text for every selected language.\n" +
		"- No login steps: authentication comes from the script's optional `storageState`.\n\n" +
		"Script format: JSON Schema from get_script_schema.\n\n" +
		"Example script:\n" + string(script.ExampleYAML())
}

// screenshotsDescription points at get_script_schema instead of repeating the
// schema, and shows the screenshots example (a test keeps it valid).
func screenshotsDescription() string {
	return "Queue PNG screenshots of the app instead of a video. `script` is the path of a YAML script with `type: screenshots`, " +
		"relative to the project directory. Each `screenshot` step captures a PNG (the viewport, the full page, one element or a clip region, " +
		"optionally annotated with a box, arrow, label or dim) into <outputDir>/<name>/screenshots/01.png, 02.png, ... in step order. " +
		"A rerun overwrites those files and removes numbered shots it no longer produces. There is no narration, language, voice, card or subtitle track (`subtitles: false` is accepted and does nothing). " +
		"The script is validated now; on success the job is queued and its id and queue position are returned. " +
		"Poll `get_render_status` with the id: its outputs list the PNG paths, relative to the project directory. " +
		"The script format (JSON Schema) is in get_script_schema.\n\n" +
		"Example script:\n" + string(script.ExampleScreenshotsYAML())
}

// scriptTools names the tool that queues each script type, for the message a
// script sent to the wrong one gets.
var scriptTools = map[string]string{
	script.TypeVideo:       "render_video",
	script.TypeScreenshots: "take_screenshots",
}

// ---- render_video, take_screenshots ----

type renderIn struct {
	Script    string   `json:"script" jsonschema:"path of the YAML script relative to the project directory"`
	Languages []string `json:"languages,omitempty" jsonschema:"language codes overriding the script's languages"`
	Subtitles *bool    `json:"subtitles,omitempty" jsonschema:"overrides the script's subtitles on/off"`
}

type renderOut struct {
	JobID    string `json:"jobId"`
	Status   string `json:"status"`
	Position int    `json:"position"`
}

func (h handlers) renderVideo(ctx context.Context, _ *mcp.CallToolRequest, in renderIn) (*mcp.CallToolResult, renderOut, error) {
	out, err := h.enqueue(ctx, in.Script, in.Languages, in.Subtitles, script.TypeVideo)
	return nil, out, err
}

type shotsIn struct {
	Script string `json:"script" jsonschema:"path of the YAML script (type: screenshots) relative to the project directory"`
}

func (h handlers) takeScreenshots(ctx context.Context, _ *mcp.CallToolRequest, in shotsIn) (*mcp.CallToolResult, renderOut, error) {
	out, err := h.enqueue(ctx, in.Script, nil, nil, script.TypeScreenshots)
	return nil, out, err
}

// enqueue validates the script now and queues a job for it, or fails with a
// tool error and no job row (FR-012). kind is the script type the calling tool
// takes; a script of the other type is refused with the tool to use instead.
func (h handlers) enqueue(ctx context.Context, scriptPath string, languages []string, subtitles *bool, kind string) (renderOut, error) {
	// The tool input is LLM-written, so the script path is not trusted (decision 58).
	path, err := renderer.ScriptPath(h.Files, h.WorkDir, scriptPath)
	if err != nil {
		return renderOut{}, err
	}
	installed, err := h.Voices()
	if err != nil {
		return renderOut{}, err
	}
	// Read once: the bytes validated here are the bytes the job renders, even
	// if the file changes while the job waits (ARCHITECTURE §10).
	data, err := renderer.ReadScript(h.Files, path)
	if err != nil {
		return renderOut{}, err
	}
	// The type check comes before Prepare, so a script sent to the wrong tool
	// is told so instead of getting that tool's voice or language errors. A
	// script that does not parse falls through to Prepare for its own errors.
	if s, err := script.Parse(data); err == nil && s.Kind() != kind {
		return renderOut{}, fmt.Errorf("script type is %s; use %s", s.Kind(), scriptTools[s.Kind()])
	}
	plan, err := renderer.Prepare(renderer.Request{WorkDir: h.WorkDir, ScriptPath: scriptPath, Script: data, LangOverride: languages, Subtitles: subtitles}, installed, h.Files)
	if err != nil {
		return renderOut{}, err
	}
	// A screenshots job stores no languages: the worker passes them back as the
	// override, which a screenshots script rejects.
	langs := plan.Languages
	if langs == nil {
		langs = []string{}
	}
	id := h.NewID()
	pos, err := h.Store.Insert(ctx, jobs.NewJob{
		ID: id, ScriptPath: scriptPath, Script: data, DemoName: plan.Script.Name, Languages: langs,
		// Stores the resolved value, like Languages (FR-021): the worker
		// replays it as the override on re-render.
		Subtitles: plan.Subtitles != nil,
	})
	if err != nil {
		return renderOut{}, err
	}
	h.Worker.Notify()
	return renderOut{JobID: id, Status: string(jobs.Queued), Position: pos}, nil
}

// ---- get_script_schema ----

// scriptSchema returns the embedded schema as text, the one place it is
// offered (decision 96). Out is any, so the tool has no output schema.
func scriptSchema(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(script.SchemaJSON())}}}, nil, nil
}

// ---- get_render_status ----

type statusIn struct {
	JobID string `json:"jobId" jsonschema:"id returned by render_video or take_screenshots"`
}

type statusOut struct {
	JobID      string      `json:"jobId"`
	Status     string      `json:"status"`
	Script     string      `json:"script"`
	Position   int         `json:"position,omitempty"`
	Outputs    []outputOut `json:"outputs,omitempty"`
	Error      *errorOut   `json:"error,omitempty"`
	CreatedAt  time.Time   `json:"createdAt"`
	StartedAt  *time.Time  `json:"startedAt,omitempty"`
	FinishedAt *time.Time  `json:"finishedAt,omitempty"`
}

// outputOut and errorOut are the tool's JSON for renderer.Output and
// failure.Failure; the domain types carry no tags (ARCHITECTURE §9).
// A video output always has a language and a duration; a screenshot has
// neither, so both are omitted when empty. Path is relative to the project
// (working) directory, whatever the layout; the store keeps it absolute
// (decision 93).
type outputOut struct {
	Lang       string `json:"lang,omitempty"`
	Path       string `json:"path"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type errorOut struct {
	Step    *int   `json:"step,omitempty"`
	Lang    string `json:"lang,omitempty"`
	Action  string `json:"action,omitempty"`
	Target  string `json:"target,omitempty"`
	Message string `json:"message"`
}

// relativeOutput is abs as a slash path relative to workDir, so the developer
// opens it as <project>/<path> on the host. A path outside workDir (a moved
// native project's old row) or one that cannot be made relative stays as
// stored (decision 93).
func relativeOutput(workDir, abs string) string {
	rel, err := filepath.Rel(workDir, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return abs
	}
	return filepath.ToSlash(rel)
}

func toStatusOut(j jobs.Job, workDir string) statusOut {
	out := statusOut{
		JobID: j.ID, Status: string(j.Status), Script: j.ScriptPath, Position: j.Position,
		CreatedAt: j.CreatedAt, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt,
	}
	for _, o := range j.Outputs {
		out.Outputs = append(out.Outputs, outputOut{Lang: o.Lang, Path: relativeOutput(workDir, o.Path), DurationMs: o.DurationMs})
	}
	if f := j.Error; f != nil {
		out.Error = &errorOut{Step: f.Step, Lang: f.Lang, Action: f.Action, Target: f.Target, Message: f.Message}
	}
	return out
}

func (h handlers) renderStatus(ctx context.Context, _ *mcp.CallToolRequest, in statusIn) (*mcp.CallToolResult, statusOut, error) {
	j, err := h.Store.Get(ctx, in.JobID)
	if errors.Is(err, sqlite.ErrNotFound) {
		return nil, statusOut{}, fmt.Errorf("job not found: %s", in.JobID)
	}
	if err != nil {
		return nil, statusOut{}, err
	}
	return nil, toStatusOut(j, h.WorkDir), nil
}

// ---- explore_page ----

type exploreIn struct {
	URL          string            `json:"url"`
	StorageState json.RawMessage   `json:"storageState,omitempty"` // decoded by script.ParseStorageState
	Actions      []json.RawMessage `json:"actions,omitempty"`      // decoded by script.ParseSteps
}

// exploreSchema is explore_page's input schema. It holds no copy of the script
// schema (decision 96): actions and storageState are loose objects, and
// explorePage checks them with the script's own parsers, so a bad shape gets
// the error a script would (CODE_QUALITY, DRY). The form is in get_script_schema.
var exploreSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["url"],
  "properties": {
    "url": {"type": "string", "description": "absolute http(s) URL of the page to open"},
    "storageState": {"type": "object", "description": "Playwright storage state (cookies, localStorage) to start logged in, same shape as the script's storageState; omit for a logged-out session"},
    "actions": {"type": "array", "items": {"type": "object"}, "description": "script steps to replay before the snapshot, in the script's step form (narration is ignored); the form is in get_script_schema"}
  }
}`)

type exploreOut struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Snapshot  string `json:"snapshot"`
	Truncated bool   `json:"truncated"`
}

func (h handlers) explorePage(ctx context.Context, _ *mcp.CallToolRequest, in exploreIn) (*mcp.CallToolResult, exploreOut, error) {
	actions, err := script.ParseSteps(in.Actions)
	if err != nil {
		return nil, exploreOut{}, err
	}
	// The input schema no longer checks the storageState, so the script's rules
	// run here.
	var state *script.StorageState
	if len(in.StorageState) > 0 {
		if state, err = script.ParseStorageState(in.StorageState); err != nil {
			return nil, exploreOut{}, err
		}
	}
	if !script.AbsoluteHTTP(in.URL) {
		return nil, exploreOut{}, fmt.Errorf("url must be an absolute http or https URL: %s", in.URL)
	}
	out, err := h.Explorer.Explore(ctx, explorer.Input{
		StorageState: state, URL: in.URL, Actions: actions,
	})
	var f *failure.Failure
	if errors.As(err, &f) {
		// FR-017: name the step and show the page as it stood.
		return nil, exploreOut{}, fmt.Errorf("%w\n\nPage snapshot at the failure:\n%s", f, out.Snapshot)
	}
	if err != nil {
		return nil, exploreOut{}, err
	}
	return nil, exploreOut{URL: out.URL, Title: out.Title, Snapshot: out.Snapshot, Truncated: out.Truncated}, nil
}

// ---- check_url ----

type checkIn struct {
	URL string `json:"url" jsonschema:"absolute http(s) URL of the app, on the address get_options returns as hostAddress"`
}

type checkOut struct {
	URL        string `json:"url"`
	FinalURL   string `json:"finalUrl"`
	Status     int    `json:"status"`
	StatusText string `json:"statusText"`
	Redirects  int    `json:"redirects"`
}

// listenHint is added to every connection failure: the usual cause is an app
// bound to 127.0.0.1, which the container cannot reach.
const listenHint = " (the app must listen on 0.0.0.0)"

func (h handlers) checkURL(ctx context.Context, _ *mcp.CallToolRequest, in checkIn) (*mcp.CallToolResult, checkOut, error) {
	resp, err := h.Reach.Check(ctx, in.URL)
	var unreachable *reach.UnreachableError
	if errors.As(err, &unreachable) {
		return nil, checkOut{}, fmt.Errorf("%w%s", err, listenHint)
	}
	if err != nil {
		return nil, checkOut{}, err
	}
	return nil, checkOut{
		URL: in.URL, FinalURL: resp.FinalURL, Status: resp.Status, StatusText: resp.StatusText, Redirects: resp.Redirects,
	}, nil
}

// ---- get_options ----

type languageOut struct {
	Code              string   `json:"code"`
	SelectedByDefault bool     `json:"selectedByDefault"`
	DefaultVoice      *string  `json:"defaultVoice"`
	Voices            []string `json:"voices"`
}

type optionsOut struct {
	Languages    []languageOut `json:"languages"`
	Audiences    []string      `json:"audiences"`
	ExistingDemo []string      `json:"existingDemos"`
	// HostAddress is "" when it could not be detected (decision 94).
	HostAddress string `json:"hostAddress"`
}

func (h handlers) options(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, optionsOut, error) {
	catalog, err := h.Voices()
	if err != nil {
		return nil, optionsOut{}, err
	}
	langs := []languageOut{}
	for _, o := range voices.Options(catalog) {
		l := languageOut{Code: o.Code, SelectedByDefault: o.SelectedByDefault, Voices: o.Voices}
		if o.DefaultVoice != "" {
			l.DefaultVoice = &o.DefaultVoice
		}
		langs = append(langs, l)
	}
	return nil, optionsOut{
		Languages:    langs,
		Audiences:    script.Audiences,
		ExistingDemo: existingDemos(h.WorkDir),
		HostAddress:  h.HostAddress,
	}, nil
}

// existingDemos is the name of every valid demos/*.yaml and
// .screencaster/<task>/schema/*.yaml (decision 88); invalid or unreadable
// files are skipped (FR-018).
func existingDemos(workDir string) []string {
	// Glob only fails on a bad pattern.
	paths, _ := filepath.Glob(filepath.Join(workDir, demosDir, "*.yaml"))
	tasks, _ := filepath.Glob(filepath.Join(workDir, stateDir, "*", "schema", "*.yaml"))
	paths = append(paths, tasks...)
	names := []string{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if s, err := script.Parse(data); err == nil {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// ---- create_demo prompt ----

func createDemo(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	desc := strings.TrimSpace(req.Params.Arguments["description"])
	if desc == "" {
		desc = noDescription
	}
	text := strings.ReplaceAll(createDemoPrompt, "{{description}}", desc)
	return &mcp.GetPromptResult{
		Description: "Guided creation of a narrated demo video",
		Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
	}, nil
}
