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
	"screencaster/internal/app/derive"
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
	// Derive makes the GIF and the contact sheet of a rendered MP4 (FR-027,
	// FR-028).
	Derive derive.Service
}

type handlers struct{ Deps }

// New returns the MCP server with its twelve tools and one prompt.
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
		Description: "Status of a render job: queued (with position), running, succeeded (with output paths, relative to the project directory), failed (with the failing step) or cancelled.",
	}, h.renderStatus)
	mcp.AddTool(s, &mcp.Tool{
		Name: "wait_for_render",
		Description: "Wait for a render job to end: blocks until it succeeds, fails or is cancelled, or until `timeoutMs` (default 30000, at most 300000) passes. " +
			"Returns the status exactly like get_render_status; a job still queued or running at the timeout comes back with its current status, not as an error, so call again to keep waiting.",
	}, h.waitForRender)
	mcp.AddTool(s, &mcp.Tool{
		Name: "cancel_render",
		Description: "Cancel a render job: a queued job is removed from the queue and never starts; a running one is stopped (browser and encoder processes end, its temp files go, no video or screenshot is written) and the next queued job runs. " +
			"Returns the job's status, `cancelled`. A job that already succeeded or failed is an error; cancelling a cancelled job is harmless.",
	}, h.cancelRender)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "explore_page",
		InputSchema: exploreSchema,
		Description: "Open a page of the app in a fresh browser and return its accessibility tree. " +
			"Every interactive line ends with `-> <selector>`, a selector that is unique on the page and works unchanged in a script step. " +
			"`url` must be an absolute http(s) URL on the app's address (`get_options` returns it as `hostAddress`), and pass its storageState, httpCredentials or extraHTTPHeaders if the app needs a login. " +
			"`actions` (script steps without narration) are replayed first to reach a deeper page state; a goto there must be absolute too. Every call starts from scratch. " +
			"Set `text` to also get the page's visible text (DOM text only) and `screenshot` for a 960 px PNG of the viewport: a canvas, or a terminal drawn on one, has an empty accessibility tree and only the screenshot shows it. " +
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
		Name: "mp4_to_gif",
		Description: "Make an animated GIF of a rendered MP4, for a README (GitHub does not play an MP4 in a repo). No audio, no subtitles, loops for ever. " +
			"`video` is the MP4's path relative to the project directory. Defaults: width 800 px, 8 fps, 64 colors (get_options lists them); `start` and `end` in seconds cut a segment, which a long demo needs. " +
			"`maxSizeMB` fails the call, and deletes the GIF, when the result is bigger: then lower `fps`, `width` or `colors` and try again. " +
			"The GIF is written next to the MP4 as `<name>.gif`; an existing file is never overwritten (remove it first). Runs in the call, not in the queue; it fails at once, `another render is running`, while a render holds the lock. " +
			"Returns the path relative to the project directory and the size in bytes.",
	}, h.mp4ToGIF)
	mcp.AddTool(s, &mcp.Tool{
		Name: "contact_sheet",
		Description: "Tile frames of a rendered MP4 into one small JPEG, to check its layout and flow without watching it. `video` is the MP4's path relative to the project directory. " +
			"One frame every `every` seconds (default 5, widened to duration/12 for a video over 60 s so the sheet fits), each `width` px wide (default 480), `cols` per row (default 4); at most 12 frames, so an explicit `every` below duration/12 is refused with the interval that fits. " +
			"Written next to the MP4 as `<name>.sheet.jpg`; an existing file is never overwritten (remove it first). Runs in the call; it fails at once, `another render is running`, while a render holds the lock. " +
			"Returns the path relative to the project directory, the frame count and the time in seconds of each frame.",
	}, h.contactSheet)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_options",
		Description: "Installed languages and voices (with defaults), audiences, names of existing demos, the defaults of mp4_to_gif and contact_sheet, and `hostAddress`: the address the app's browser reaches the developer's machine by, to use in every goto and explore_page url. Call before asking the developer what to render.",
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
		"`subtitles` overrides the script's `subtitles` on/off, and `audio: false` renders a silent video (no narration, no voice, no audio stream). " +
		"The script is validated now; on success the job is queued and its id and queue position are returned. " +
		"Poll `get_render_status` with the id: its output paths are relative to the project directory.\n\n" +
		"Rules:\n" +
		"- Every goto is an absolute http(s) URL on the app's address, which `get_options` returns as `hostAddress`, for example http://<hostAddress>:3000/projects. A relative path is rejected.\n" +
		"- Every narrated step needs narration text for every selected language.\n" +
		"- No login steps: authentication comes from the script's optional `storageState`, `httpCredentials` or `extraHTTPHeaders`.\n\n" +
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
	Audio     *bool    `json:"audio,omitempty" jsonschema:"overrides the script's audio on/off; false renders a silent video with no audio stream"`
}

type renderOut struct {
	JobID    string `json:"jobId"`
	Status   string `json:"status"`
	Position int    `json:"position"`
}

func (h handlers) renderVideo(ctx context.Context, _ *mcp.CallToolRequest, in renderIn) (*mcp.CallToolResult, renderOut, error) {
	out, err := h.enqueue(ctx, in.Script, in.Languages, in.Subtitles, in.Audio, script.TypeVideo)
	return nil, out, err
}

type shotsIn struct {
	Script string `json:"script" jsonschema:"path of the YAML script (type: screenshots) relative to the project directory"`
}

func (h handlers) takeScreenshots(ctx context.Context, _ *mcp.CallToolRequest, in shotsIn) (*mcp.CallToolResult, renderOut, error) {
	out, err := h.enqueue(ctx, in.Script, nil, nil, nil, script.TypeScreenshots)
	return nil, out, err
}

// enqueue validates the script now and queues a job for it, or fails with a
// tool error and no job row (FR-012). kind is the script type the calling tool
// takes; a script of the other type is refused with the tool to use instead.
func (h handlers) enqueue(ctx context.Context, scriptPath string, languages []string, subtitles, audio *bool, kind string) (renderOut, error) {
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
	plan, err := renderer.Prepare(renderer.Request{WorkDir: h.WorkDir, ScriptPath: scriptPath, Script: data, LangOverride: languages, Subtitles: subtitles, Audio: audio}, installed, h.Files)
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
		// And the resolved audio, replayed the same way (decision 103).
		Audio: plan.Audio,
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

// ---- wait_for_render, cancel_render ----

// The wait limits of wait_for_render (decision D1): the default is below a
// typical client's tool timeout, and the cap keeps one call from holding the
// session for long.
const (
	defaultWaitMs = 30000
	maxWaitMs     = 300000
)

type waitIn struct {
	JobID     string `json:"jobId" jsonschema:"id returned by render_video or take_screenshots"`
	TimeoutMs *int   `json:"timeoutMs,omitempty" jsonschema:"how long to wait, 1 to 300000 ms; default 30000"`
}

func (h handlers) waitForRender(ctx context.Context, _ *mcp.CallToolRequest, in waitIn) (*mcp.CallToolResult, statusOut, error) {
	ms := defaultWaitMs
	if in.TimeoutMs != nil {
		ms = *in.TimeoutMs
	}
	if ms < 1 || ms > maxWaitMs {
		return nil, statusOut{}, fmt.Errorf("timeoutMs must be between 1 and %d: %d", maxWaitMs, ms)
	}
	j, err := jobs.WaitTerminal(ctx, h.Store, in.JobID, time.Duration(ms)*time.Millisecond)
	if errors.Is(err, jobs.ErrNotFound) {
		return nil, statusOut{}, fmt.Errorf("job not found: %s", in.JobID)
	}
	if err != nil {
		return nil, statusOut{}, err
	}
	return nil, toStatusOut(j, h.WorkDir), nil
}

type cancelOut struct {
	JobID  string `json:"jobId"`
	Status string `json:"status"`
}

func (h handlers) cancelRender(ctx context.Context, _ *mcp.CallToolRequest, in statusIn) (*mcp.CallToolResult, cancelOut, error) {
	j, err := h.Worker.Cancel(ctx, in.JobID)
	if errors.Is(err, jobs.ErrNotFound) {
		return nil, cancelOut{}, fmt.Errorf("job not found: %s", in.JobID)
	}
	if err != nil {
		return nil, cancelOut{}, err
	}
	return nil, cancelOut{JobID: j.ID, Status: string(j.Status)}, nil
}

// ---- explore_page ----

type exploreIn struct {
	URL          string          `json:"url"`
	StorageState json.RawMessage `json:"storageState,omitempty"` // decoded by script.ParseAuth
	// HTTPCredentials and ExtraHTTPHeaders are the script's fields of the same
	// name, decoded by script.ParseAuth too (decision 100).
	HTTPCredentials  json.RawMessage   `json:"httpCredentials,omitempty"`
	ExtraHTTPHeaders json.RawMessage   `json:"extraHTTPHeaders,omitempty"`
	Actions          []json.RawMessage `json:"actions,omitempty"` // decoded by script.ParseSteps
	// Text and Screenshot ask for the visible text and a downscaled PNG of the
	// page (decision 102); both are off unless set.
	Text       bool `json:"text,omitempty"`
	Screenshot bool `json:"screenshot,omitempty"`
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
    "httpCredentials": {"type": "object", "description": "HTTP basic authentication for a page behind it, same shape as the script's httpCredentials: username, password and origin (scheme://host:port, the only origin the password goes to)"},
    "extraHTTPHeaders": {"type": "object", "description": "headers sent with every request of the page, same shape as the script's extraHTTPHeaders, for example an Authorization token"},
    "text": {"type": "boolean", "description": "also return the page's visible text (innerText, cut at 50000 characters): the way to read a terminal or any page the accessibility tree does not show; a canvas has none"},
    "screenshot": {"type": "boolean", "description": "also return a PNG of the viewport, 960 px wide, as an image: the way to see a canvas or a terminal; left out above 1 MiB"},
    "actions": {"type": "array", "items": {"type": "object"}, "description": "script steps to replay before the snapshot, in the script's step form (narration is ignored); the form is in get_script_schema"}
  }
}`)

type exploreOut struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Snapshot  string `json:"snapshot"`
	Truncated bool   `json:"truncated"`
	// Only with the text and screenshot flags (decision 102).
	Text              string `json:"text,omitempty"`
	TextTruncated     bool   `json:"textTruncated,omitempty"`
	ScreenshotOmitted bool   `json:"screenshotOmitted,omitempty"`
}

func (h handlers) explorePage(ctx context.Context, _ *mcp.CallToolRequest, in exploreIn) (*mcp.CallToolResult, exploreOut, error) {
	actions, err := script.ParseSteps(in.Actions)
	if err != nil {
		return nil, exploreOut{}, err
	}
	// The input schema checks none of the three, so the script's rules run here
	// (and no message repeats a secret value).
	state, httpAuth, err := script.ParseAuth(in.StorageState, in.HTTPCredentials, in.ExtraHTTPHeaders)
	if err != nil {
		return nil, exploreOut{}, err
	}
	if !script.AbsoluteHTTP(in.URL) {
		return nil, exploreOut{}, fmt.Errorf("url must be an absolute http or https URL: %s", in.URL)
	}
	out, err := h.Explorer.Explore(ctx, explorer.Input{
		StorageState: state, HTTP: httpAuth, URL: in.URL, Actions: actions, Text: in.Text, Screenshot: in.Screenshot,
	})
	var f *failure.Failure
	if errors.As(err, &f) {
		// FR-017: name the step and show the page as it stood.
		return nil, exploreOut{}, fmt.Errorf("%w\n\nPage snapshot at the failure:\n%s", f, out.Snapshot)
	}
	if err != nil {
		return nil, exploreOut{}, err
	}
	res := exploreOut{
		URL: out.URL, Title: out.Title, Snapshot: out.Snapshot, Truncated: out.Truncated,
		Text: out.Text, TextTruncated: out.TextTruncated, ScreenshotOmitted: out.ScreenshotOmitted,
	}
	if len(out.PNG) == 0 {
		return nil, res, nil // the SDK writes the JSON text content
	}
	// A result with Content set is left alone by the SDK, so the JSON text it
	// would have written goes in by hand, then the image (decision 102).
	body, err := sortedJSON(res)
	if err != nil {
		return nil, exploreOut{}, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: body},
		&mcp.ImageContent{Data: out.PNG, MIMEType: "image/png"},
	}}, res, nil
}

// sortedJSON is v as the SDK writes a tool's structured output into its text
// content: keys in alphabetical order, so a call with an image has the same
// text as one without.
func sortedJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	sorted, err := json.Marshal(m)
	return string(sorted), err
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
	// Derivatives are the defaults of mp4_to_gif and contact_sheet (decision 107).
	Derivatives derivativesOut `json:"derivatives"`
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
		Derivatives:  derivatives(),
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
