# screencaster — PRD

**Version:** 1.11 | **Date:** 2026-12-06 | **Status:** Ready for implementation

**Related docs:** [ARCHITECTURE.md](ARCHITECTURE.md) · [CODE_QUALITY.md](CODE_QUALITY.md)

# Part I — Business

## 1. Problem & Goal
- **Who has the problem:** The user's own team, which ships its own product(s) with irregular / continuous deploys.
- **Current solution / workaround:** None. Demo videos are not produced at all because manual production (recording + voiceover + editing) costs too much.
- **Cost of the problem:** Release notes ship without video and are not read. Sales and marketing also have no demo videos.
- **Goal / target outcome:** A developer describes a demo in natural language in a Claude Code chat and receives a narrated 1080p MP4 (English by default, plus Polish when asked). When the UI changes, the demo is re-rendered from its stored script with ≤ 10 minutes of developer work.
- **Why now:** Not stated by user.

## 2. Value Proposition
- **For:** Developers on the user's team.
- **Who need:** Narrated product demo videos for release notes, sales and marketing.
- **The product:** Turns a natural-language description into a deterministic, re-renderable demo script (YAML). It then renders that script into narrated videos (English by default, Polish on request) using Playwright, local TTS and ffmpeg.
- **Unlike current solution:** Manual recording and voiceover is the only alternative, and it isn't done because of cost. Here a video costs one chat message, and a UI change costs a script fix and a re-render instead of a re-recording.

## 3. Users & Roles
| Role / Persona | Goals | Pays / Uses | Permissions |
|----------------|-------|-------------|-------------|
| Developer (single role) | Produce and re-render demo videos via Claude Code chat or CLI | Uses (internal tool, nobody pays) | Full access to all features and files in the mounted project directory |

Consumers of the videos (prospects, release-note readers, marketing audience) never interact with the tool.

## 4. Business Model & Monetization
N/A — confirmed by user. The MVP is an internal tool. A future commercial version is planned but excluded from this PRD, and no multi-tenant foundations are built.
- **Cost drivers:** $0 recurring. TTS runs locally (Piper), and Claude Code usage is covered by the user's existing plan.

## 5. Business Rules

### BR-001: Deterministic rendering
- **Rule:** A render must replay the stored YAML script exactly: the same script and voices give the same steps, timing and narration placement. No LLM may be called during rendering. Pixels and audio bytes may differ between runs (browser rendering, encoder, TTS build).
- **Applies to:** Every render (CLI and MCP).
- **Exceptions:** None.

### BR-002: Language selection
- **Rule:** A render must produce one MP4 per selected language. English (`en`) is the default; any other language is rendered only when explicitly selected. A language is supported when a Piper voice for it is installed (EN and PL voices are built in; others are added per FR-016). The selection is, in priority order: the render-time override (CLI `--lang`, MCP `languages` parameter), then the script's `languages` field, then `["en"]`. Every narrated step must have narration text for every selected language (unless the script is silent, `audio: false`, decision 103: then narration is ignored and no voice is needed).
- **Applies to:** Scripts, renders.
- **Exceptions:** None.

### BR-003: Narration–action synchronization
- **Rule:** For a narrated step, the narration clip must start at the same moment the step's action starts. The next step must start only after the later of two events: the clip ending, or the action completing. An un-narrated step must let the next step start as soon as its action completes.
- **Applies to:** Step execution.
- **Exceptions:** None.

### BR-004: Abort on step failure
- **Rule:** If any step's page action, or a `wait: <selector>`, does not complete within 30 seconds (e.g. selector not found), the whole job must abort immediately. No MP4 may be written for any language, and the failure must report the step index (1-based), the action, the selector/URL and the underlying error message.
- **Applies to:** Every render.
- **Exceptions:** A page wait, `wait: {text}` or `wait: {idle}` (FR-002), is bounded by its own `timeout` (default 30 s, at most 300 s) and fails the job when it passes, like `wait: <selector>`; it takes the place of the 30 s timeout, not of the abort (decision 101). A declared sleep, `wait: <ms>`, is not a page action: its own value (1–300000 ms) and the per-script cap on explicit waits (900000 ms, FR-002, decision 92) bound it, not the 30 s timeout.

### BR-005: No review gate on the output
- **Rule:** A successfully rendered MP4 is final. The only approval is the storyboard of a guided creation (BP-004), kept in the plan file `specs/<name>.md` (FR-023) and given before the first render; the script (YAML) is never submitted for approval. The developer reviews by watching the video and requests changes via chat.
- **Applies to:** Outputs.
- **Exceptions:** None.

### BR-006: Outputs are never overwritten
- **Rule:** Every render must write new files named `<demo>.<lang>.<timestamp>.mp4`. Existing files must not be overwritten or deleted by the tool.
- **Applies to:** Output folder.
- **Exceptions:** Screenshots (FR-020): the PNGs of a screenshots script go to `<outputDir>/<name>/screenshots/NN.png` and replace the previous run's files, so the paths stay stable (decision 73). Only `NN.png` files in that folder are overwritten or deleted.

### BR-007: Unlimited retention
- **Rule:** The tool must keep all MP4s and all job records forever. Cleanup is manual and outside the tool.
- **Applies to:** Outputs, job records.
- **Exceptions:** None.

### BR-008: Sequential rendering
- **Rule:** Only one job may render at a time. Additional `render_video` requests must be queued and run in FIFO order.
- **Applies to:** MCP server.
- **Exceptions:** None.

### BR-009: Interrupted jobs
- **Rule:** When the MCP server starts, every job with status `queued` or `running` must be set to `failed` with error message `interrupted`. Jobs must not resume automatically.
- **Applies to:** Job records.
- **Exceptions:** None.

### BR-010: Self-contained demo file
- **Rule:** A demo is one self-contained YAML file. Every `goto` is an absolute URL (decision 78). Authentication must come only from the script's optional inline secrets: `storageState` (Playwright's cookies and localStorage), `httpCredentials` (HTTP basic authentication for one origin) and `extraHTTPHeaders` (headers sent with every request) (decision 100). Scripts must not contain login steps. Retargeting a demo at another environment means editing its `goto` URLs.
- **Applies to:** Scripts.
- **Exceptions:** A `goto` step with an absolute URL (`http://` or `https://`) is used as-is.

### BR-011: Voice selection
- **Rule:** The Piper voice for each selected language must be resolved in priority order: script `voices.<lang>`, then the built-in default (only `en` → `en_US-ryan-high` and `pl` → `pl_PL-darkman-medium` have one). A selected language with no resolved voice, or with a resolved voice that is not installed, must fail validation before any browser or TTS work starts.
- **Applies to:** Scripts, renders.
- **Exceptions:** None.

## 6. Business Processes

### BP-001: Create a demo via chat
1. Developer writes a natural-language description in Claude Code (e.g. "show how to create a project and invite a user").
2. Claude Code reads the app's address from `get_options.hostAddress`, confirms it answers with `check_url` (FR-022), then explores the running app with the `explore_page` tool (UF-003) to find real selectors.
3. Claude Code writes `.screencaster/<demo>/schema/<demo>.yaml` following the JSON Schema that `get_script_schema` returns (FR-024, decisions 88 and 96). If the developer asked for Polish, it sets `languages: [en, pl]`.
4. Claude Code calls `render_video` with the script path (optionally `languages`) and receives a job ID, or a validation error to fix and retry.
5. Claude Code polls `get_render_status` until the status is `succeeded` or `failed`.
6. On `succeeded`, Claude Code reports the MP4 path(s). On `failed`, it reports the failing step, fixes the YAML and re-submits.
- **Statuses & allowed transitions:** `queued → running → succeeded`, `queued → running → failed`, `queued → failed` (interrupted), `running → failed` (interrupted), `queued → cancelled` and `running → cancelled` (`cancel_render`, FR-026).
- **Exceptions:** Container stops mid-job → BR-009.
- **Related rules:** BR-001…BR-010.

### BP-002: Re-render after a UI change
1. Developer asks Claude Code to re-render `demos/<demo>.yaml`, or runs the CLI.
2. If the render fails at a step, Claude Code updates only the affected step(s) and re-submits.
3. New timestamped MP4s are written next to the old ones.
- **Related rules:** BR-004, BR-006.

### BP-003: Render via CLI
1. Developer runs `screencaster render demos/<demo>.yaml` inside the Docker image (add `--lang en,pl` to include Polish).
2. The CLI renders synchronously (no queue, no job record), prints progress per step, and exits 0 with the output path(s), or exits 1 with the failure report from BR-004.
- **Related rules:** BR-001…BR-004, BR-006, BR-010.

### BP-004: Guided creation via slash command
1. Developer runs `/mcp__screencaster__create_demo [description]` in Claude Code.
2. Claude Code calls `get_options` to learn the installed voices, defaults and existing demo names.
3. Claude Code interviews the developer, one question per call with a recommended answer, only on what the description does not already answer: topic and goal (right after it, `create_plan` (FR-023) creates the plan file `.screencaster/<name>/specs/<name>.md`), audience, length, the app's address and login, languages and a voice per language, audio and subtitles, start and end cards and their picture, what to show and avoid and, only when the demo needs a mock environment, whether its helper files are for this task only (default) or shared with other demos.
4. Claude Code explores the app (`explore_page`), fills the plan file with the storyboard (scenes, narration, seconds), shows it and the developer approves or changes it (the developer may also edit the file by hand); Claude Code re-reads the file, sets `Status: approved` and only then writes the YAML with the answers (`languages`, `voices`, `meta`) to `.screencaster/<name>/schema/<name>.yaml`, writes any mock environment into `.screencaster/<name>/helpers/` (shared: `.screencaster/helpers/`) and starts it, and runs BP-001 steps 4–6, stopping the mock when the job ends.
- **Exceptions:** No description given → the first question is what the demo should show. Nothing is written or rendered before the plan file says `Status: approved`; the YAML is never submitted for approval (BR-005). The gate is in the prompt only: the server does not read the file (decision 95).
- **Related rules:** BR-002, BR-005, BR-011.

## 7. Assumptions & Risks
### Assumptions (stated by user)
None stated.
### Risks
None identified by user.

## 8. Success Metrics
| KPI | Target | Timeframe | Measurement |
|-----|--------|-----------|-------------|
| Developer work to re-render a demo after a UI change | ≤ 10 minutes | Per occurrence, from MVP release | Time from starting the fix to a successful render, self-reported |

## 9. Constraints
- Built and maintained by 1 developer. No deadline.
- TTS/AI API budget: $0 (local Piper).
- Rendering runs on Linux, inside Docker.
- Volume target: ≤ 10 videos/month. Do not design for higher scale.
- The engine must be environment-agnostic (BR-010).

# Part II — Product

## 10. Scope
### 10.1 MVP
- CLI render: YAML script → one MP4 per selected language (EN default; PL voice built in; other languages via extra voice files).
- MCP server with `render_video`, `get_render_status`, `explore_page` and `get_options`, plus the slash command `/mcp__screencaster__create_demo` (an MCP prompt), used from Claude Code.
- Step actions: `goto`, `click`, `fill`, `select`, `press`, `hover`, `scroll`, `wait`.
- Animated visible cursor and slowed-down typing.
- Piper TTS (EN and PL voices built in, other languages via extra voice files), narration synchronized per BR-003.
- SQLite-backed FIFO job queue.
- Docker image containing everything.
- An optional start card and end card per video (off unless set; built in, the developer's own picture, or custom text).
- Screenshots: a script with `type: screenshots` writes PNGs of the app (viewport, full page, one element or a clip, optionally annotated) instead of a video, and the MCP tool `take_screenshots` queues it (FR-020).
- An optional soft `mov_text` subtitle track per video, one cue per narrated step, off unless set (FR-021).
- Render log lines on stderr: start summary, one line per phase, end summary.
- Two tools on a rendered MP4: `mp4_to_gif` makes an animated GIF for a README, and `contact_sheet` tiles frames into one small JPEG to check a render cheaply (FR-027, FR-028).

### 10.2 Post-MVP
- Slides interleaved between browser segments (the start and end cards are MVP, decision 63).
- Overlays (captions, callouts, element highlights) in videos. Annotations on screenshots are in the MVP (FR-020, decision 74).
- Commercial / multi-tenant version.

### 10.3 Out of Scope
- A validation-only MCP tool or CLI command (`get_script_schema` returns the schema text only and validates nothing: FR-024, decision 96).
- Login steps in scripts, sensitive-data masking.
- Formats other than 16:9 1920×1080 MP4 (no vertical, no square), apart from the PNG screenshots of FR-020 (decision 72), the GIF of `mp4_to_gif` and the JPEG of `contact_sheet` (decisions 105, 106); no animated WebP or APNG, no other image format, size or scale.
- Multi-audio-track MP4s; languages without a Piper voice; automatic translation by the tool itself (Claude writes the narration text).
- Cloud TTS providers, voice cloning, human voiceover.
- Subtitle burn-in, sidecar `.srt`/`.ass` files, subtitle cue position/outline/bold, per-step subtitle text override (FR-021 is soft `mov_text` only).
- CI-triggered or automatic re-renders.
- Web UI, user accounts, approval workflows.
- Automatic deletion of outputs.

## 11. User Flows

### UF-001: Chat → video (MCP)
1. Developer: "Make a demo of creating a project."
2. Claude Code explores the app with `explore_page`, writes `demos/create-project.yaml`, and calls `render_video({ "script": "demos/create-project.yaml" })`.
3. Server validates the script, inserts a job with status `queued`, and returns `{ "jobId": "<uuid>", "status": "queued", "position": <n> }`.
4. Claude Code waits with `wait_for_render({ "jobId": "<uuid>" })` (FR-025) or polls `get_render_status({ "jobId": "<uuid>" })`; it can stop the job with `cancel_render({ "jobId": "<uuid>" })` (FR-026).
5. Server returns `succeeded` with output paths and durations.
- **Error states:** Script file missing or schema invalid → `render_video` returns an MCP tool error listing every validation error (JSON pointer + message), and no job is created. Step failure → status `failed` with the error details from BR-004. Unknown job ID → tool error `job not found: <id>`; `cancel_render` of a job that already succeeded or failed → tool error `job already finished: <status>`.
- **Empty states:** `get_render_status` for a `queued` job returns `position` (1 = next to run).

### UF-002: CLI render
1. `screencaster render demos/create-project.yaml`
2. Progress output: `[en] step 3/12 click role=button[name="New project"]`.
3. Success: prints the absolute output path(s) and exits 0.
- **Error states:** Validation errors → printed and exits 1. Step failure → BR-004 report and exits 1. A `screencaster.yaml` in the working directory is not read; a warning `screencaster.yaml is ignored; move its fields into the demo script` is printed to stderr.

### UF-003: Explore a page
1. Claude Code calls `explore_page({ "url": "http://host.docker.internal:3000/projects" })`, plus `storageState` when the app needs a login.
2. Server returns the page title and an accessibility snapshot with a ready-to-use selector for each interactive element.
3. For pages deeper in a flow, Claude Code calls it again with `actions` that reach them (e.g. click "New project") and receives the snapshot of the resulting page.
- **Error states:** An action fails or times out → tool error naming the step, plus the snapshot of the page at that moment. A relative `url` → tool error naming the rule.
- **Empty states:** Page with no accessible elements → empty snapshot, no error.

### UF-004: Guided creation
1. Developer types `/mcp__screencaster__create_demo invite a user to a project`.
2. Claude Code calls `get_options`, then interviews the developer one question at a time, each with a recommended answer:
   - topic and goal (a title is proposed from it; a task name is proposed and `create_plan` creates `.screencaster/<name>/specs/<name>.md`),
   - audience (release notes / sales / marketing),
   - length,
   - the app's address and, if it needs a login, the storage state (cookies and localStorage),
   - languages (EN selected; any language with an installed voice is optional) and a voice for each,
   - audio (narration yes or no: no means `audio: false`) and subtitles,
   - start and end cards, and their picture (the developer's, or generated),
   - what to show and what to avoid.
3. Developer answers each question, or replies "defaults" to accept the recommended answer for the rest.
4. Claude Code explores the app, fills the plan file with the storyboard (title, audience, length, languages, audio, cards, numbered scenes with narration and seconds) and shows it. The developer approves it or asks for changes, in chat or by editing the file.
5. After approval Claude Code re-reads the file, sets `Status: approved`, writes the script, renders, and reports the MP4 path(s).
- **Error states:** No voice installed for a requested language → Claude Code reports it and offers the languages that have voices.
- **Empty states:** No description passed → the first question is what the demo should show.

## 12. Functional Requirements

### FR-001: Demo target settings
- **Implements:** BR-010, Constraints
- **Description:** The system must read the target app, the login and the output location from the demo script itself. There is no project-level config file; a `screencaster.yaml` is never read.
- **Inputs / validation:** Top-level script fields:
  - `baseUrl` (string, required, absolute http/https URL; e.g. `http://host.docker.internal:3000`)
  - `storageState` (object, optional; Playwright's storage state: `cookies` and `origins` with `localStorage`, defined in the schema; omit for a fresh, logged-out session; it holds secrets, so the script stays out of git)
  - `httpCredentials` (object, optional: `{ username, password, origin }`, all required, at most 256 characters; HTTP basic authentication, sent only to `origin` (`scheme://host[:port]`, http or https, no path or user info) when it asks for it; the username has no colon; it holds a secret, so the script stays out of git)
  - `extraHTTPHeaders` (object, optional, 1–16 headers: name → value (1–4096 characters); added by the browser to every request of the page, to every host it loads from, third parties included (accepted risk, decision 100); names are HTTP tokens and not reserved (`host`, `content-length`, `transfer-encoding`, `connection`, `keep-alive`, `upgrade`, `te`, `trailer`, `proxy-authorization`, `proxy-connection`, `cookie`: cookies belong in `storageState`), no duplicates ignoring case, values without control characters or edge spaces; `Authorization` is allowed; it holds secrets, so the script stays out of git)
  - `outputDir` (string, optional, relative to the demo file's folder and inside the working dir, default `output`, so the videos of `demos/x.yaml` land in `demos/output/`; for a script in `.screencaster/<task>/schema/` the default is `../output`, so its videos land in `.screencaster/<task>/output/`, decision 88)
  - `intro`, `outro` (optional; omitted or `false` for no card, `true` or `{}` for the built-in card, or an object `{image?, title?, subtitle?, durationMs?}`; see FR-009). `image` is a path to a PNG or JPEG, relative to the demo file's folder and inside the working dir
  - `voices` (object, optional; keys are language codes, values are Piper voice names; built-in defaults: `en` → `en_US-ryan-high`, `pl` → `pl_PL-darkman-medium`)
  - `audio` (boolean, optional, default `true`; `false` makes a silent video: no audio stream, no TTS, no voice check, no narration coverage rule, no subtitles; decision 103)
  - `subtitles` (optional; omitted or `false` for no soft subtitle track, `true` or `{}` for the built-in style, or an object `{font?, size?, color?, background?}`; see FR-021)
- **Edge cases:** A voice not present in the image → validation error `voice not installed: <name>`. Only voices of selected languages are checked. A relative `baseUrl` → `/baseUrl: baseUrl must be an absolute http or https URL: <value>`. A `storageState` that is not an object of that shape (a path string, a cookie with neither `url` nor `domain` and `path`) → a schema validation error at `/storageState...`, reported together with the script and voice errors. An `outputDir` that resolves outside the working dir (`..` past it or an absolute path elsewhere) → `/outputDir: outputDir must stay inside the working directory: <value>`, because the script is written by an LLM; so is a script outside the working dir whose default `output` folder would be outside too. The same check follows a symlink: if `outputDir`, `intro`/`outro` `image`, or the screenshots folder resolves, through any in-path symlink, to somewhere outside the working directory, it is refused with the same message, before anything is written; a dangling symlink is refused the same way; a symlink that stays inside the working directory still works (security audit M3). An `intro` or `outro` `image` follows the same rule (`/intro/image: intro.image must stay inside the working directory: <value>`), must exist (`/intro/image: image not found: <absolute path>`) and must be a regular file with a `.png`, `.jpg` or `.jpeg` name whose first bytes are those of a PNG or JPEG (`/intro/image: image is not a PNG or JPEG: <absolute path>`); `image` together with `title` or `subtitle` and a `durationMs` outside 500–10000 are schema errors. All of it is checked before any browser or TTS work. If a `screencaster.yaml` exists in the working directory, the CLI prints `screencaster.yaml is ignored; move its fields into the demo script` to stderr on every render and the MCP server logs it once at startup.
- **Acceptance criteria:**
  - Given a script without `baseUrl`, when any render starts, then it fails schema validation (`/baseUrl`) before launching a browser.
  - Given a script without `voices`, when rendering `en`, then the audio uses `en_US-ryan-high`; when rendering `pl`, then it uses `pl_PL-darkman-medium`.
  - Given a work dir that holds only the demo file, when a public site is rendered, then it succeeds with no storageState.
  - Given `demos/x.yaml` with no `outputDir`, when it renders, then the MP4 is in `demos/output/`.
  - Given `.screencaster/x/schema/x.yaml` with no `outputDir`, when it renders, then the MP4 is in `.screencaster/x/output/`; with `outputDir: videos` it is in `.screencaster/x/schema/videos/`.
  - Given `intro.image: ../helpers/logo.png` in `.screencaster/x/schema/x.yaml` and that file in `.screencaster/x/helpers/`, when it renders, then the card uses that picture.

### FR-002: Script schema & validation
- **Implements:** BR-001, BR-002, BR-010
- **Description:** The system must parse the YAML script and validate it against a JSON Schema file (`internal/domain/script/script.schema.json`, embedded with `go:embed` in that package and so compiled into both binaries) using `santhosh-tekuri/jsonschema`, before any browser or TTS work.
- **Inputs / validation:**
  - `name` (string, required, `^[a-z0-9-]{1,64}$`; used in output filenames). For a script in `.screencaster/<task>/schema/` it must equal `<task>` (`/name: name must equal its task folder: <task>`), and `<task>` must not be `tmp`, `helpers` or `manual` (`/name: task folder name is reserved: <task>`): `tmp` is emptied at MCP start, `helpers` is the shared helpers folder, `manual` is a scratch folder (decision 88)
  - `type` (`video` | `screenshots`, optional, default `video`; a screenshots script writes PNGs, FR-020)
  - `baseUrl` (string, required), `storageState` (object, optional), `outputDir` (string, optional): see FR-001
  - `languages` (array, optional, lowercase ISO 639-1 codes such as `en`, `pl`, `de`; default `["en"]`; overridable per render, BR-002)
  - `voices` (object, optional, keys are language codes, values Piper voice names; installed check per BR-011)
  - `meta` (object, optional: `title` ≤ 120 chars, `description` ≤ 500 chars, `audience` one of `release-notes | sales | marketing`)
  - `subtitles` (optional, shaped like `intro`/`outro`: omitted or `false` for none, `true` or `{}` for the built-in style, or an object `{font?, size?, color?, background?}`; see FR-021)
  - `steps` (array, required, 1–200 items)
  - Each step (decision 70): exactly one action, written as the step's key, plus optional `narration` and optional `subtitles`:
    - `goto: <url>` (string)
    - `click: <selector>`, `hover: <selector>`
    - `fill: { selector, value }`, `select: { selector, value }` (an empty `value` clears a field)
    - `press: <key>`, or `press: { key, selector }` to press on an element. `key` is a Playwright key name, case-sensitive (`Enter`, `Tab`, `Escape`, `ArrowDown`, `PageUp`, `F5`, …), a combo joined with `+` (`Control+a`, `Shift+Tab`, `ControlOrMeta+a`), or one character. It is checked against a static list when the script is queued; an unknown name is an error at `/steps/<i>/press` with a hint when a near miss is known (`Down` → `ArrowDown`, `enter` → `Enter`) and is never auto-corrected (decision 91)
    - `scroll: <selector>` (into view), or `scroll: { y }` (window to `y` px, integer)
    - `wait: <ms>` (integer 1–300000), or `wait: <selector>` (until visible, 30 s limit), or one of two page waits (decision 101): `wait: { text, timeout? }` (until `text` is in the page's visible text: DOM `innerText`, whitespace-normalised, a case-sensitive substring; canvas has no text, so a terminal drawn on one needs `idle`) and `wait: { idle, timeout? }` (until the viewport has not changed for `idle` ms, 200–300000, by byte-comparing a viewport screenshot every 200 ms). `timeout` is 1–300000 ms, default 30000; `text` is 1–500 characters and not blank; `idle` is at most `timeout`; every rule is checked with a JSON pointer before a browser starts. A timeout fails the step with the visible text (text) or the accessibility snapshot (idle), each cut to 4000 characters. A page wait counts toward the 900000 ms cap at its `timeout`, below. The `<ms>` waits of one script add up to at most 900000 ms (15 min), the explicit-wait cap; the error names the step where the running sum first crosses it (`/steps/<i>/wait`, decision 92). Selector waits and page actions do not count toward it; total render time is the explicit waits plus page actions (up to 30 s each) plus TTS and assembly
    - `screenshot: true`, or `screenshot: { selector | fullPage | clip, annotate }` (screenshots scripts only, FR-020)
    - `narration` (optional object keyed by language code (`en`, `pl`, `de`, …), each a string ≤ 1000 chars, where an empty string keeps the step silent in that language; must contain an entry for every selected language; text for unselected languages is allowed and ignored; this cross-field rule is checked in code after schema validation)
    - `skip: true` (optional, only beside `wait: <ms>` and nothing else: no narration, no subtitles; the wait really happens but its frames are cut from the video, decision 104; refused in a screenshots script)
    - `subtitles: false` (optional; hides this step's subtitle cue only, narration is still spoken, FR-021)
    - Example: `- fill: { selector: "#email", value: demo@example.com }`
  - Selectors are Playwright selector strings (CSS, `role=`, `text=`).
- **Edge cases:** Unknown fields → invalid. Empty `steps` → invalid. A step with no action or two actions → invalid. A step in the old flat form (`action: click`) → invalid, with one hint to use the action as the key.
- **Acceptance criteria:**
  - Given `languages: [en, pl]` and a step with `narration.en` but no `narration.pl`, when validating, then validation fails with a JSON pointer to that step.
  - Given no `languages` field and a step with only `narration.en`, when validating, then the script is valid.
  - Given a valid script, when validating, then no errors are returned.

### FR-003: TTS generation
- **Implements:** BR-002, BR-003
- **Description:** Before recording a language, the system must generate one WAV clip per narrated step with the Piper binary and that language's voice, and measure each clip's duration in milliseconds.
- **Edge cases:** Piper exits non-zero → job fails with `tts failed at step <n> (<lang>): <stderr>`.
- **Acceptance criteria:**
  - Given a script with 5 narrated steps, when rendering `pl`, then 5 WAV clips are generated with `pl_PL-darkman-medium` before the browser launches.

### FR-004: Browser recording
- **Implements:** Goal, NFR-002
- **Description:** For each selected language, the system must launch Chromium via playwright-go with a new context using:
  - viewport 1920×1080
  - `recordVideo` with size 1920×1080
  - `storageState` from the script, passed inline (omitted: no stored session)
  - `httpCredentials` (with its `origin`) and `extraHTTPHeaders` from the script, as Playwright's context options of the same names (omitted: none)
  - `baseURL` from the script's `baseUrl`

  Each selected language is a separate recording, run sequentially in the order of `languages` (EN first by default), because narration lengths differ.
- **Acceptance criteria:**
  - Given a script with `languages: [en, pl]`, when rendering, then two independent browser recordings are made, each starting from a fresh context.
  - Given the default languages, when rendering, then one recording is made.

### FR-005: Step execution
- **Implements:** BR-003, BR-004, BR-010
- **Description:** The system must execute the steps in order with these semantics:
  - `goto: <url>`: navigate (relative URLs resolved against `baseUrl`) and wait for `load`.
  - `click: <selector>`: click the element.
  - `fill: { selector, value }`: type `value` into the element (FR-006).
  - `select: { selector, value }`: select the option by value or label.
  - `press: <key>` or `press: { key, selector }`: press the key, focused on `selector` if given.
  - `hover: <selector>`: hover the element.
  - `scroll: <selector>` or `scroll: { y }`: scroll the element into view, or scroll the window to `y`.
  - `wait: { text }` or `wait: { idle }`: poll the page until the text is visible, or the viewport has been still for `idle` ms, at most `timeout` (FR-002); the same in render and in `explore_page`.
  - `wait: <ms>` or `wait: <selector>`: sleep `ms` (bounded by its own value, not by FR-008's 30 s), or wait until the selector is visible (30 s, FR-008).
- **Acceptance criteria:**
  - Given `goto: /projects` and baseUrl `http://host.docker.internal:3000`, when executed, then the page URL is `http://host.docker.internal:3000/projects`.

### FR-006: Human-like visuals
- **Implements:** Goal (demo quality)
- **Description:** The system must inject (via an init script) a visible cursor element that follows mouse movement. Before every `click`, `hover`, `fill` and `select`, the mouse must move to the element's center in 25 interpolated steps. `fill` must type character by character with a 60 ms delay per character.
- **Acceptance criteria:**
  - Given a `click` step, when recorded, then the video shows the cursor moving to the element before the click.

### FR-007: Narration synchronization
- **Implements:** BR-003
- **Description:** For each step, the system must record the step start offset in ms relative to the recording start, then run the action. For a narrated step it must wait until `max(action end, start + clip duration)` before the next step.
- **Acceptance criteria:**
  - Given a narrated step with a 4000 ms clip and an action taking 500 ms, when executed, then the next step starts 4000 ms (±100 ms) after this step started.
  - Given an un-narrated step, when its action completes, then the next step starts immediately.
  - Given a narrated step, then `wait: 20000` with `skip: true`, then another narrated step, when rendered, then the video is 20 s (±1 frame) shorter than the recording, and the second narration starts 20 s earlier in the video than it did in the recording, within ±100 ms of its picture (decision 104).

### FR-008: Step timeout & abort
- **Implements:** BR-004
- **Description:** Every page action and every `wait: <selector>` must use a 30 000 ms timeout (a `wait: {text}` or `wait: {idle}` uses its own `timeout`, default 30 000 ms, decision 101); a declared `wait: <ms>` sleep is not a page action and is bounded by FR-002's limits instead (decision 92). On timeout or error, the system must:
  - stop the job,
  - close the browser,
  - delete the job's temp files,
  - write no MP4 for any language,
  - produce the error object `{ step, lang, action, target, message }`.
- **Acceptance criteria:**
  - Given step 4 clicks a non-existent selector, when rendering `en`, then the job fails within 31 s with `step: 4, lang: "en"`, and the output folder is unchanged.

### FR-009: Audio/video assembly
- **Implements:** BR-002, NFR-002
- **Description:** For each selected language, the system must use ffmpeg to:
  1. place every clip at its recorded step offset (`adelay`) and mix them into one track;
  2. transcode the recording to H.264 MP4, 30 fps, 1920×1080, AAC audio (a silent video, `audio: false`, has no audio stream at all and no clips, decision 103); a `skip` wait's frames are dropped in the same transcode, so the video is shorter by the skipped time (decision 104);
  3. mux them together;
  4. set the output duration to the video length;
  5. put a start card before the recording and an end card after it when the script sets `intro`/`outro` (decision 81), each shown for `durationMs` (default 3000 ms), scaled to fit 1920×1080 at 30 fps. The built-in card is an HTML page drawn by Chromium: the `intro` shows `meta.title` (or `name`) and `meta.description`, the `outro` shows a closing line in the language of the video (`en`: Thank you for watching, `pl`: Dziękujemy za uwagę, other languages: English) and the title. `title` and `subtitle` replace the text; `image` shows the picture instead, on a dark background where it does not fill the frame. Clip offsets are placed after the start card; the cards carry no narration;
  6. write `meta.title` and `meta.description` as the MP4 `title` and `comment` tags when present;
  7. when the script's resolved `subtitles` is on (FR-021), add one `mov_text` subtitle stream from the cues of that language, tagged with its ISO 639-2/T language code and flagged `default`.
- **Edge cases:** ffmpeg exits non-zero → job fails with `assembly failed (<lang>): <stderr last 20 lines>`. The card page cannot be drawn → the job fails with `build cards (<lang>): <message>` before the recording starts.
- **Acceptance criteria:**
  - Given a successful recording, when assembled, then `ffprobe` reports h264, 1920×1080, 30 fps, and an aac stream.
  - Given `audio: false` (or `--audio=false`), when rendered, then `ffprobe` reports one video stream and no audio stream, the synthesizer is never called and no voice is checked.
  - Given a script with no `intro` or `outro`, when rendered, then the video is the recording alone.
  - Given `intro: true` and `outro: true`, when rendered, then the video lasts the recording plus 6 s and its first and last 3 s are the built-in cards.
  - Given `intro: {image: assets/logo.png}` and `outro: false`, when rendered, then the first 3 s show that picture and the video ends with the recording.
  - Given `subtitles: true` and a narrated language, when assembled, then `ffprobe` reports one `mov_text` stream with `tag:language` set and `disposition:default=1` (FR-021).

### FR-010: Output naming
- **Implements:** BR-006, BR-007
- **Description:** Outputs must be written to `<outputDir>/<name>.<lang>.<timestamp>.mp4`, with `outputDir` resolved against the demo's folder (FR-001). `timestamp` is the job start time in UTC, format `YYYYMMDDTHHMMSSZ`, and is shared by all files of one job. Files are written to a temp path and moved into place only after all selected languages succeed.
- **Acceptance criteria:**
  - Given two default renders of `create-project`, when both succeed, then two EN files with different timestamps exist and none were overwritten.

### FR-011: CLI
- **Implements:** BP-003
- **Description:** The `screencaster` binary must provide `screencaster render <script-path> [--lang en,pl] [--subtitles | --subtitles=false] [--audio | --audio=false]` (`--lang` overrides the script's `languages`; `--audio=false` renders a silent video, overriding the script's `audio`; `--subtitles`/`--subtitles=false` overrides the script's `subtitles` on/off, FR-021), which runs FR-001…FR-010 synchronously without touching the job queue. Exit code 0 on success, 1 on any failure. It prints on stderr a start summary (script, languages, voices, step count, output dir), the step progress, one line per phase and language with its elapsed time (narration, cards, recording, assembly) and an end summary (output paths, video durations, total time); a failed render prints `render failed after <time>` and then the error once. The paths of the videos go to stdout. The MCP server writes the same lines to its stderr log with the job id. For a screenshots script (FR-020) the step progress has no `[lang]` prefix and stdout lists the PNG paths.
- **Acceptance criteria:**
  - Given a valid script, when `screencaster render` runs, then it prints the output path(s) and exits 0.

### FR-012: MCP tool `render_video`
- **Implements:** BP-001, BR-008
- **Description:** The `screencaster-mcp` binary (stdio transport, official `modelcontextprotocol/go-sdk`) must expose `render_video`.
  - **Input:** `{ "script": string, "languages"?: string[], "subtitles"?: boolean, "audio"?: boolean }` (`audio: false` makes a silent video); `script` is a path relative to the working dir (a path that resolves outside it → tool error `script must stay inside the working directory: <value>`), `languages` overrides the script's `languages` (BR-002), and `subtitles` overrides the script's `subtitles` on/off (FR-021).
  - **Validation:** It must validate the script, its voices and its storageState (FR-001, FR-002) synchronously.
  - **On success:** It must insert a `queued` job and return `{ jobId, status: "queued", position }`.
  - **Tool description:** It must contain an example script and these rules: relative URLs only, narration text required for every selected language (`languages`, default `["en"]`), no login steps. It carries no JSON Schema text; it points to `get_script_schema` (FR-024, decision 96).
- **Acceptance criteria:**
  - Given an invalid script, when called, then a tool error lists all validation errors and no job row is created.
  - Given a job already running, when called with a valid script, then the new job is `queued` with `position: 1`.

### FR-013: MCP tool `get_render_status`
- **Implements:** BP-001
- **Description:** Input `{ "jobId": string }`. The tool must return `{ jobId, status, script, position?, outputs?, error?, createdAt, startedAt?, finishedAt? }`:
  - `status` is `queued`, `running`, `succeeded`, `failed` or `cancelled`; a `cancelled` job has no `outputs` and no `error`.
  - `outputs` is `[{ lang, path, durationMs }]` when `succeeded`; for a screenshots job (FR-020) it is `[{ path }]`, with no `lang` or `durationMs`. `path` is relative to the project (working) directory, `/`-separated, in every layout (`.screencaster/<name>/output/<name>.en.<ts>.mp4`, `demos/output/...`, `demos/output/<name>/screenshots/01.png`), so the developer opens `<project>/<path>` on the host (decision 93). The store keeps absolute paths; a stored path outside the project is returned as stored. The CLI still prints absolute paths (FR-011).
  - `error` follows FR-008 when `failed`.
  - `position` is present when `queued`.
- **Acceptance criteria:**
  - Given an unknown jobId, when called, then a tool error `job not found: <id>` is returned.

### FR-014: Job queue
- **Implements:** BR-008
- **Description:** A single worker goroutine must take the oldest `queued` job, set it `running`, render it, and set it `succeeded` or `failed`. Job state is persisted in SQLite at `<working dir>/.screencaster/jobs.db`. Before calling the renderer, the worker must acquire an exclusive lock on `.screencaster/render.lock` to prevent a concurrent CLI render (Decision 45).
- **Acceptance criteria:**
  - Given three jobs submitted back-to-back, when processed, then they run strictly one at a time in submission order.
  - Given a CLI render holding the render lock, when a worker dequeues a job, then the job stays `queued` until the lock is released.

### FR-015: Startup recovery
- **Implements:** BR-009
- **Description:** On MCP server start, before accepting tool calls, the system must update all `queued` and `running` jobs to `failed` with error message `interrupted`.
- **Acceptance criteria:**
  - Given a job left in `running`, when the server starts, then its status is `failed` and its message is `interrupted`.

### FR-016: Docker image
- **Implements:** Constraints
- **Description:** One image must contain both binaries and their runtime dependencies:
  - binaries: `screencaster`, `screencaster-mcp`
  - playwright-go driver (Node) and Chromium with system deps
  - Piper with voices `en_US-ryan-high` and `pl_PL-darkman-medium` (extra voices can be added as `.onnx` + `.onnx.json` files in `/work/voices`)
  - ffmpeg/ffprobe

  The working dir is `/work`. The image's last `USER` is a fixed, unprivileged `65532:65532` (security audit M8): a `docker run` with no `--user` runs as that uid/gid instead of root. Chromium's sandbox is always on; in Docker this needs the tracked seccomp profile shipped alongside the image (`scripts/seccomp-chromium.json`), passed with `--security-opt seccomp=<path>` (security audit M1).

  The README must document this Claude Code entry, registered once at user scope (`claude mcp add --scope user`), so every project uses it:
  - command: `sh -c 'exec docker run -i --rm --init --user "$(id -u):$(id -g)" --security-opt seccomp=<path to seccomp-chromium.json> -v "$PWD":/work screencaster screencaster-mcp'`, where `$PWD` is the session's folder (the project)
- **Acceptance criteria:**
  - Given the image, when started with the command above from Claude Code, then `render_video`, `get_render_status`, `explore_page` and `get_options` are listed as tools, and the prompt `create_demo` is listed.
  - Given the image, when started with no `--security-opt seccomp=...`, then the render fails with the Chromium sandbox error and no partial output, rather than falling back to an unsandboxed launch.
  - Given a target app on host port 3000 and baseUrl `http://host.docker.internal:3000`, when rendering, then pages load.

### FR-017: MCP tool `explore_page`
- **Implements:** BP-001, BR-010
- **Description:** The `screencaster-mcp` server must expose `explore_page` so Claude Code can discover real selectors before writing a script.
  - **Input:** `{ "url": string, "storageState"?: object, "httpCredentials"?: object, "extraHTTPHeaders"?: object, "actions"?: Step[], "text"?: boolean, "screenshot"?: boolean }`. `text` and `screenshot` are off unless set (decision 102). `url` must be an absolute http(s) URL; the caller passes the demo's `baseUrl` joined with the path. `storageState`, `httpCredentials` and `extraHTTPHeaders` have the same inline shape and rules as the script's (`script.ParseAuth`; no message repeats a username, password or header value). `actions` use the script step schema without `narration` (FR-002). The input schema holds no copy of the script schema (no `$defs`): `actions` is an array of objects and `storageState` an object, and the server checks both with the script's own parsers, so a bad step (the flat form of decision 70 included) or a bad cookie gets the error a script would (decision 96). The `url` is also the base for relative `goto` URLs inside `actions` (BR-010).
  - **Behavior:** Launches a fresh, non-recorded Chromium context (1920×1080, the given storageState or none), navigates to `url`, runs `actions` in order with the FR-005 semantics and the 30 s timeout (no cursor animation, no typing delay), closes the browser, and returns the final page state.
  - **Output:** `{ url, title, snapshot, truncated }`. `snapshot` is the page's accessibility tree as indented text. Each interactive element line includes its role, accessible name and a ready-to-use Playwright selector (e.g. `role=button[name="New project"]`). Capped at 50 000 characters (`truncated: true` if cut). With `text: true` the output also has `text`, the page's visible text (`document.body.innerText`, DOM text only: a canvas has none), capped at 50 000 characters (`textTruncated: true` if cut). With `screenshot: true` the result carries a second content item, an `image/png` of the viewport cut down to 960 px wide (a 1920×1080 viewport gives 960×540); a PNG over 1 MiB is left out and `screenshotOmitted: true` is set. A call with neither flag returns exactly what it returned before.
  - **Stateless:** Every call starts from a fresh context. To inspect a page deeper in a flow, the caller passes the `actions` that reach it.
  - **Independence:** Runs immediately, outside the render queue. Concurrent explore calls run one at a time.
- **Edge cases:** A relative `url` → tool error `url must be an absolute http or https URL: <url>`. An action fails or times out → tool error with step index, action, target and message (as FR-008), plus the snapshot of the page at the failure. A page with no accessible elements → empty snapshot, no error.
- **Acceptance criteria:**
  - Given the fixture app with a "New project" button, when `explore_page` is called with the fixture's absolute `/projects` URL, then the snapshot contains `role=button[name="New project"]`.
  - Given `actions` that click a missing selector, when called, then a tool error names that step and includes the snapshot.
  - Given a selector returned by `explore_page`, when used in a script step, then the render executes that step successfully.

### FR-018: MCP tool `get_options`
- **Implements:** BP-004, BR-011
- **Description:** The `screencaster-mcp` server must expose `get_options` (no input) so Claude Code can offer real choices.
  - **Output:** `{ languages, audiences, existingDemos, hostAddress }`:
    - `languages` is `[{ code, selectedByDefault, defaultVoice, voices }]` for `en`, `pl` and every other language that has at least one installed voice. A voice's language code is the part of its name before the first `_` (`pl_PL-darkman-medium` → `pl`). `voices` lists the Piper voices for that language found in the image and in `/work/voices`. `defaultVoice` is resolved per BR-011 (built-in only), or `null` if none.
    - `audiences` is `["release-notes", "sales", "marketing"]`.
    - `existingDemos` is the `name` of every valid `demos/*.yaml` and `.screencaster/*/schema/*.yaml` (invalid files are skipped).
    - `hostAddress` is the address the app's browser reaches the developer's machine by, found once at startup (decision 94): `localhost` outside a container (no `/.dockerenv`, no `/run/.containerenv`); inside one, `host.docker.internal` when that name resolves within 1 s (Docker Desktop), else the default gateway from `/proc/net/route` (a Linux bridge, e.g. `172.17.0.1`); `""` when nothing is found, with a warning on stderr. Claude Code uses it in every `goto` and `explore_page` url.
- **Edge cases:** `en` and `pl` always appear; one with no installed voice has `voices: []`.
- **Acceptance criteria:**
  - Given the stock image, when called, then `en` lists `en_US-ryan-high` as `defaultVoice`, `pl` lists `pl_PL-darkman-medium`, and only `en` has `selectedByDefault: true`.
  - Given an extra voice file `pl_PL-gosia-medium.onnx` in `/work/voices`, when called, then `pl.voices` includes `pl_PL-gosia-medium`.
  - Given a voice file `de_DE-thorsten-medium.onnx` in `/work/voices`, when called, then `languages` includes `de` with that voice and `defaultVoice: null`.

### FR-019: MCP prompt `create_demo`
- **Implements:** BP-004
- **Description:** The `screencaster-mcp` server must expose an MCP prompt named `create_demo` (shown in Claude Code as `/mcp__screencaster__create_demo`) with one optional string argument `description`. The prompt text must instruct Claude Code to:
  1. call `get_options` (its `hostAddress` is the host the app's URL is built on);
  2. interview the developer, one question per call (`AskUserQuestion`, 2-4 options, recommended first), skipping anything the description already answers and never guessing, in this order: topic and goal (first when there is no description; right after it, propose a task name and call `create_plan`, FR-023), audience, length, the app's address and login, languages (default EN) and a voice for each (from `get_options`, default marked; a required choice when `defaultVoice` is `null`), audio (narration yes or no) and subtitles, start and end cards, the card picture (the developer's file or a generated one), what to show and avoid and, only when the demo needs a mock environment, whether its helper files are for this task only (default) or shared. Replying "defaults" accepts the recommended answer for the remaining questions; a client without `AskUserQuestion` gets the same questions one per message;
  3. confirm the app answers with `check_url`, then explore it with `explore_page`;
  4. fill `.screencaster/<name>/specs/<name>.md` (Read it first) with the storyboard in plain language (title, audience, length, languages, audio, cards, numbered scenes with the on-screen action, the narration line and the seconds), in the developer's language, with no `TODO` left and no secret (no cookies, localStorage, tokens, storageState, password or header value: only whether a login is needed, and which kind), and ask `Approve and build` or `Change something` before the first render; on a change, edit the file and ask again; after approval read the file again (the developer may have edited it; the file wins), set `Status: approved`, and write no YAML and call neither `render_video` nor `take_screenshots` unless it says so;
  5. call `get_script_schema` and follow its JSON Schema, then write `.screencaster/<name>/schema/<name>.yaml` with `languages`, `voices` (only when different from the default) and `meta`, using as `name` the task name chosen for the plan (not in `existingDemos`, not `tmp`, `helpers` or `manual`); put mock environments and card pictures in `.screencaster/<name>/helpers/` (shared: `.screencaster/helpers/`), refer to them as `../helpers/<file>` (shared: `../../helpers/<file>`), serve a mock only on the Docker bridge address (never on all interfaces) and stop it when the job ends;
  6. call `render_video`, poll `get_render_status`, and report the output paths;
  7. never show the YAML for approval (BR-005): the developer approves the storyboard and reviews the video.
- **Acceptance criteria:**
  - Given `prompts/get` for `create_demo` with `description: "invite a user"`, when called, then the returned messages include the description and instructions 1–7.
  - Given `prompts/get` for `create_demo`, when called, then the text asks the interview questions one per call in the order of instruction 2, requires the storyboard approval before the first `render_video`, and says to ask the same questions one per message when `AskUserQuestion` is unavailable.
  - Given `prompts/get` for `create_demo`, when called, then the text calls `create_plan` right after the topic question and before `explore_page`, fills `specs/<name>.md` with no `TODO` and no secrets, re-reads it after approval and sets `Status: approved`, and says to write no YAML and call neither `render_video` nor `take_screenshots` unless the file says `Status: approved`; the prompt stays under 7168 bytes.
  - Given `prompts/list`, when called, then `create_demo` is listed.

### FR-020: Screenshots
- **Implements:** BR-001, BR-004, BR-008
- **Description:** A script with `type: screenshots` (FR-002) must write PNG screenshots of the app instead of a narrated video. It runs the same steps through the same executor (FR-005) in a fresh, unrecorded browser (1920×1080, no cursor overlay), and each `screenshot` step captures a PNG. No TTS, recording or ffmpeg is involved. `screencaster render` runs it (FR-011); the MCP tool `take_screenshots` queues it on the same queue, worker and render lock as videos (FR-014) and `get_render_status` reports it (FR-013).
  - **Step:** `screenshot: true` captures the viewport, or `screenshot: { selector | fullPage: true | clip: { x, y, width, height }, annotate }` captures one element, the full page or a clip (integers in px from the viewport's top-left corner). At most one of `selector`, `fullPage` and `clip`.
  - **Annotate:** `annotate: { selector, box?, arrow?, label?, dim? }` draws markers around one element before the capture, in a DOM overlay in document coordinates that is removed again afterwards (decision 74): `box` (an outline), `arrow` (pointing at the element's top-left corner), `label` (a text pill, 1–120 chars) and `dim` (darkens everything but the element). At least one marker; one annotation per shot. Markers outside the element can be cropped out of a `selector` shot.
  - **Rules** (checked before any browser starts): a `screenshot` step needs `type: screenshots`; a screenshots script needs at least one `screenshot` step and has no `narration`, `intro`, `outro`, `languages` or `voices`, and refuses `subtitles` that turn the track on (`subtitles: false` is accepted and does nothing, decision 90); `--lang` is refused; `explore_page` actions cannot contain `screenshot`. Each error carries a JSON pointer.
  - **Output:** `<outputDir>/<name>/screenshots/NN.png`, numbered in step order from `01.png` (three digits when there are more than 99 shots). Animations are stopped and the caret hidden at capture, so a static page gives the same pixels on every run (BR-001). A rerun overwrites the same names and removes the numbered shots it no longer produces; any other file in the folder is left alone (BR-006 exception, decision 73). PNGs are written to the temp dir and published only after every step succeeded (BR-004).
  - **`take_screenshots`:** input `{ "script": string }`, output `{ jobId, status, position }` like `render_video`. A video script is a tool error `script type is video; use render_video`, and `render_video` answers a screenshots script with `script type is screenshots; use take_screenshots`.
- **Acceptance criteria:**
  - Given a screenshots script with a viewport, a `fullPage`, a `selector` and a `clip` step, when rendered, then `01.png`…`04.png` exist and measure 1920×1080, 1920 × the page height, the element's box and the clip's size.
  - Given a step with `annotate: { selector, box: true }`, when rendered, then that PNG shows the box and the next shot, which has no `annotate`, shows no marker.
  - Given a rerun with fewer shots, when it succeeds, then the extra numbered PNGs are gone and a `notes.txt` in the folder is untouched.
  - Given a `screenshot` step in a script without `type: screenshots`, when validating, then validation fails with a pointer to that step and no browser starts.

### FR-021: Subtitles
- **Implements:** BR-002, BR-004, BR-006, BR-010
- **Description:** A video script must be able to add one soft `mov_text` subtitle track per MP4, one cue per narrated step, timed on the step's own narration offset so it can never drift from the audio or the start card (BR-003's offsets are the only timing source). The script's `subtitles` field (FR-001, FR-002) is off unless set, mirroring `intro`/`outro` (decision 81's pattern): omitted or `false` means no track; `true` or `{}` means the built-in style (ffmpeg's own SRT→`mov_text` defaults: a plain `font`/`size`/`color`/`background` field left unset keeps that default); an object sets one or more of `font`, `size`, `color`, `background`. A step's own `subtitles: false` hides only that step's cue; its narration is still spoken. The render-time override — CLI `--subtitles`/`--subtitles=false`, MCP `render_video`'s `subtitles?: boolean` — wins over the script's `subtitles`, the same BR-002 precedence `--lang`/`languages` uses over the script's `languages`. The resolved boolean (on or off) is what a queued job stores, so a server-restart re-render replays the same decision, not a raw override.
- **Edge cases:** A `type: screenshots` script refuses `subtitles` that turn the track on — `subtitles: true`, `{}` or an object as the script key, a bare CLI `--subtitles`, MCP `subtitles: true` — with a validation error at a JSON pointer, the same shape as its `--lang`/`languages` refusal. `false` in every form (script key, a step's `subtitles: false`, `--subtitles=false`, MCP `subtitles: false`, and the stored `false` a worker replays for a queued screenshots job) is accepted and does nothing (decision 90). A language that ends up with zero cues (every narrated step hidden, un-narrated, or silent in that language) gets no subtitle stream and no error, only a render-log note; the render still succeeds. Only four style fields are exposed: `mov_text`'s `tx3g` sample description cannot carry cue position, outline or alignment, so those are not settable (not silently ignored: the schema has no such field).
- **Acceptance criteria:**
  - Given a script without `subtitles`, when rendered, then the ffmpeg argv and output bytes are unchanged from before this feature (backward compatibility).
  - Given `subtitles: true` (or `{}`), when rendered, then each language's MP4 has one `mov_text` stream whose `tag:language` is that language's ISO 639-2/T code and whose `disposition:default` is `1`.
  - Given a styled object (`font`, `size`, `color`, `background`), when rendered, then the `tx3g` sample description carries those values.
  - Given a step with `subtitles: false`, when rendered, then that step has no cue and its narration audio is unaffected.
  - Given `--subtitles=false` on a script whose own `subtitles` is `true`, when rendered, then no track is written; given `--subtitles` (bare) on a script with no `subtitles` key, then the built-in style is written.
  - Given `subtitles` that turns the track on (script `true`, `{}` or object, `--subtitles`, MCP `subtitles: true`) on a `type: screenshots` script, when validating, then validation fails with a JSON pointer and no browser starts; given `subtitles: false` in any form, then validation passes, the PNGs are written and nothing else changes.

### FR-022: MCP tool `check_url`
- **Implements:** BP-001, BP-004, NFR-003
- **Description:** The `screencaster-mcp` server must expose `check_url` so Claude Code can confirm the app answers at the address it is about to write into a script, before `explore_page` or a render fails on it.
  - **Input:** `{ "url": string }`.
  - **Behavior:** One `GET` from the server's side (the network the browser uses), with a 5 s timeout, no proxy, no cookies, at most 3 redirects, and the body unread. The URL is checked before any request and again for every redirect hop and every address a name resolves to: the scheme is `http` or `https`; the host is an IP literal in 127.0.0.0/8, `::1`, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 or fc00::/7, or exactly the `hostAddress` of FR-018, `localhost` or `host.docker.internal`. Any other name is refused without a DNS lookup. Public, link-local (169.254.0.0/16, fe80::/10), CGNAT, multicast, broadcast and `0.0.0.0` addresses are refused. A name is resolved once, every address must pass, and only those addresses are dialled (no second lookup, so no DNS rebinding).
  - **Output:** `{ url, finalUrl, status, statusText, redirects }`. `finalUrl` has no query or fragment. A 4xx or 5xx status is a result, not an error: the app is up.
- **Edge cases:** A relative URL or a scheme other than http(s) → tool error `url must be an absolute http or https URL: <url>`. A URL or redirect the policy refuses → tool error `cannot check <url>: refused by policy: <reason>`, with no request. A connection failure → tool error `cannot reach <url>: <cause> (the app must listen on 0.0.0.0)`, where the cause is `connection refused`, `timed out after 5s`, `DNS lookup failed for <name>` or `TLS handshake failed: <detail>`.
- **Acceptance criteria:**
  - Given a host app listening on `0.0.0.0:3000`, when `check_url` is called with `http://<hostAddress>:3000/`, then `status` is 200.
  - Given an app bound to `127.0.0.1` only, when called with the same URL, then the tool error says `connection refused` and names `0.0.0.0`.
  - Given `http://169.254.169.254/`, `http://8.8.8.8/` or `http://evil.example/`, when called, then a tool error is returned and no connection is made.
  - Given a URL that redirects to `http://169.254.169.254/`, when called, then a tool error is returned and no connection is made to it.

### FR-023: MCP tool `create_plan`
- **Implements:** BP-004, BR-005, BR-006
- **Description:** The `screencaster-mcp` server must expose `create_plan` so the guided creation (FR-019) keeps its storyboard in a file the developer can read and edit: an empty plan template at `.screencaster/<name>/specs/<name>.md`, in the demo's task folder (decision 88) beside `schema/`, `output/` and `helpers/`.
  - **Input:** `{ "name": string }`, the task name: `^[a-z0-9-]{1,64}$`, the same rule as the script's `name`, and not `tmp`, `helpers` or `manual`.
  - **Output:** `{ path, status }`: `path` is relative to the project directory, slash-separated (`.screencaster/<name>/specs/<name>.md`); `status` is always `draft`.
  - **Template:** a heading with the name, a `Status: draft` line, a comment that Claude fills the file in the developer's language and never writes cookies, localStorage, tokens or a storageState into it, then the sections Title, Audience, Length, App, Languages and voices, Audio and subtitles, Start and end cards, Helpers, Show and avoid and Scenes, each holding `TODO`. The server never reads the file back; whether it is filled or approved is the prompt's rule (FR-019, decision 95).
  - **Behavior:** Refuses, writing nothing, when the task folder `.screencaster/<name>/` exists in any state (BR-006); creates the folder and `specs/` with mode `0700` and the file with `CreateExcl`; removes a half-written file on a write error (BR-004); resolves symlinks like `render_video`'s script path (security audit M3).
- **Edge cases:** A bad name → tool error `name must match ^[a-z0-9-]{1,64}$: <name>`. A reserved name → `task folder name is reserved: <name>`. An existing folder → `task folder already exists: .screencaster/<name>/`, followed by `; its plan is .screencaster/<name>/specs/<name>.md: read it and continue from it` when that file exists. A path that resolves outside the project directory → `name must stay inside the working directory: .screencaster/<name>`.
- **Acceptance criteria:**
  - Given `create_plan { name: "invite-user" }` and no such folder, when called, then `.screencaster/invite-user/specs/invite-user.md` exists with `Status: draft`, every section heading and the name in its title, and the result is `{ path: ".screencaster/invite-user/specs/invite-user.md", status: "draft" }`.
  - Given a folder `.screencaster/invite-user/` with or without a plan, when called with that name, then a tool error is returned, the error names `specs/invite-user.md` only when it exists, and no file is created or changed.
  - Given `Bad_Name`, `a/b`, a 65-character name, `tmp`, `helpers` or `manual`, when called, then a tool error is returned and nothing is written.
  - Given `.screencaster/<name>` as a symlink to a folder outside the project, when called with that name, then a tool error is returned and nothing is written there.
  - Given the template, when read, then it holds no cookies, localStorage, tokens or storageState, only the instruction not to write them.

### FR-024: MCP tool `get_script_schema`
- **Implements:** BP-001
- **Description:** The `screencaster-mcp` server must expose `get_script_schema` so a client reads the script's JSON Schema on demand instead of carrying it in every tool description (issue #24, decision 96).
- **Input:** none.
- **Output:** the embedded `script.schema.json` as one text content, the same bytes `script.Parse` validates against. No output schema.
- **Edge cases:** none; the tool reads no file and has no error path.
- **Acceptance criteria:**
  - Given a client, when it calls `get_script_schema`, then the text equals the embedded schema byte for byte.
  - Given `tools/list`, when read, then no description or input schema contains the script's JSON Schema (`"$defs"`, `"$schema"`): `render_video` and `take_screenshots` point to `get_script_schema`, and `explore_page` takes loose `actions` and `storageState` that the server validates.

### FR-025: MCP tool `wait_for_render`
- **Implements:** BP-001
- **Description:** The `screencaster-mcp` server must expose `wait_for_render` so a client waits for a job in one call instead of polling `get_render_status`.
  - **Input:** `{ "jobId": string, "timeoutMs"?: integer }`; `timeoutMs` is 1–300000, default 30000; a value outside it is a tool error `timeoutMs must be between 1 and 300000: <n>` (never clamped).
  - **Output:** the same object as `get_render_status` (FR-013). The call returns as soon as the job is `succeeded`, `failed` or `cancelled`; when `timeoutMs` passes first, it returns the job's current status (`queued` or `running`), not an error, and the client calls again. A failure carries the failing step exactly as FR-013 does.
  - **Behavior:** the handler reads the job row about every 250 ms on the request goroutine (decision 99); it takes no lock and does not touch the worker.
- **Edge cases:** Unknown `jobId` → tool error `job not found: <id>` (as FR-013).
- **Acceptance criteria:**
  - Given a running job that succeeds 2 s later, when `wait_for_render` is called, then it returns `succeeded` with the outputs once it does.
  - Given a job still running when `timeoutMs` passes, when called, then the result is `running` and not a tool error.
  - Given a failing job, when called, then `error` holds the step, action, target and message of FR-013.

### FR-026: MCP tool `cancel_render`
- **Implements:** BP-001, BR-004, BR-008
- **Description:** The `screencaster-mcp` server must expose `cancel_render` so a client stops a job it no longer wants.
  - **Input:** `{ "jobId": string }`. **Output:** `{ jobId, status }`.
  - **Queued job:** it becomes `cancelled`, never starts, and the next queued job is unaffected (FIFO order of the rest unchanged).
  - **Running job:** its context is cancelled: the browser closes, ffmpeg and Piper end, the job's temp files go, no MP4 or PNG is written (BR-004 abort path), the render lock is released and the next queued job runs. The call returns once the lock is free, after at most 10 s, with the job's status.
  - **Too late:** a render that finished before the cancel took effect stays `succeeded`; publishing (moving the files into `outputDir`) is not cancellable, so a cancel that lands during it ends as `succeeded` too (decision 97).
- **Edge cases:** Unknown `jobId` → tool error `job not found: <id>`. A job that already `succeeded` or `failed` → tool error `job already finished: <status>`. A `cancelled` job → `cancelled` again (idempotent). The CLI has no job and no cancel (interrupt it).
- **Acceptance criteria:**
  - Given a queued job behind a running one, when cancelled, then `get_render_status` reports `cancelled` and the job never renders.
  - Given a running job, when cancelled, then it reports `cancelled` within a few seconds, `.screencaster/tmp/<jobId>/` is gone, nothing new is in `outputDir` and the next queued job starts.
  - Given a `succeeded` job, when cancelled, then the tool error is `job already finished: succeeded`.

### FR-027: MCP tool `mp4_to_gif`
- **Implements:** BR-001, BR-006, BR-008, NFR-003
- **Description:** The `screencaster-mcp` server must expose `mp4_to_gif`, which makes an animated GIF of an MP4 that is already rendered, because GitHub plays no MP4 in a README. It changes no script and no render; it uses ffmpeg only.
  - **Input:** `{ "video": string, "width"?: int, "fps"?: int, "colors"?: int, "maxSizeMB"?: number, "start"?: number, "end"?: number }`. `video` is the MP4's path relative to the working dir and follows the same rules as `render_video`'s script path (a path that resolves outside it, symlinks included → tool error `video must stay inside the working directory: <value>`); it must be an `.mp4` file that exists. `width` 16–1920 (default 800), `fps` 1–30 (default 8), `colors` 2–256 (default 64), `maxSizeMB` > 0 (none by default), `start` ≥ 0 and `end` > `start` in seconds, `end` at most the video's length (a segment; default the whole video). A number outside its range → tool error `<name> must be between <lo> and <hi>: <value>`.
  - **Behavior:** one ffmpeg run: `fps`, `scale=<width>:-1:flags=lanczos`, `palettegen` (stats_mode=diff, max_colors) and `paletteuse` (dither=none, diff_mode=rectangle) in one filter graph, `-an -sn -loop 0`. It runs inside the call, not in the queue, and takes the render lock without waiting: while a render holds it the call fails at once with `another render is running`. It encodes into `.screencaster/tmp/derive/`, then publishes with one rename.
  - **Output:** `{ path, bytes }`; `path` is relative to the project, `<mp4 name without .mp4>.gif` next to the MP4 (`demos/output/x.en.<ts>.gif`).
- **Edge cases:** The GIF exists already → tool error `output already exists: <path>` (BR-006: remove it first; it is never overwritten). The result is over `maxSizeMB` → the GIF is deleted and the error says `<name> is <n> MB, over maxSizeMB <m>: lower fps, width or colors, or cut a segment with start and end` (no automatic retry, so the result stays predictable). An encode that exceeds 5 minutes is stopped and nothing is published. A call that fails leaves no file in the project folder.
- **Acceptance criteria:**
  - Given a rendered `demos/output/x.en.<ts>.mp4`, when called with defaults, then `x.en.<ts>.gif` is beside it, `ffprobe` reports one `gif` video stream and no audio, and the GIF loops (`NETSCAPE2.0` extension).
  - Given `start: 2, end: 5`, when called, then the GIF is about 3 s long.
  - Given `maxSizeMB: 0.01` and a bigger result, when called, then a tool error is returned and no GIF exists.
  - Given an existing `.gif`, when called, then a tool error is returned and the file is unchanged.
  - Given a render in progress, when called, then the tool error is `another render is running` and no ffmpeg ran.

### FR-028: MCP tool `contact_sheet`
- **Implements:** BR-001, BR-006, BR-008, NFR-003
- **Description:** The `screencaster-mcp` server must expose `contact_sheet`, which tiles frames of a rendered MP4 into one small JPEG, so a client can check the layout and flow of a render in image tokens instead of watching it.
  - **Input:** `{ "video": string, "every"?: number, "width"?: int, "cols"?: int }`. `video` as in FR-027. `every` 0.5–600 seconds, rounded to a tenth; `width` of one frame 160–960 px (default 480); `cols` 1–6 (default 4), with `cols × width` at most 4096.
  - **Interval:** a sheet holds at most 12 frames (`derive.MaxFrames`). With no `every` the interval is `max(5 s, duration/12)` rounded up to a tenth of a second, so any length fits (a 116 s video gets 9.7 s); an explicit `every` is never changed: over the cap it is a tool error `contact sheet would have <n> frames, over the 12 cap: use an interval of at least <s> s`.
  - **Behavior:** frames at 0, `every`, 2·`every`, … below the video's length, one ffmpeg run (`fps=10/<tenths>`, `select`, `scale`, `tile`, one `mjpeg` image), laid out in rows of `cols` (a sheet with fewer frames than `cols` is no wider than its frames). Same lock, temp folder and publish as FR-027.
  - **Output:** `{ path, frames, timestamps }`: `path` is `<mp4 name without .mp4>.sheet.jpg` next to the MP4, relative to the project; `timestamps` are the seconds each frame was taken at (the interval used shows in them).
- **Edge cases:** As FR-027: an existing sheet, a held render lock, an input outside its range, a path outside the working dir.
- **Acceptance criteria:**
  - Given a 40 s MP4 and no parameters, when called, then the sheet has 8 frames in 2 rows of 4, `timestamps` is `[0, 5, …, 35]` and the JPEG is 4 × 480 px wide.
  - Given a 116 s MP4 and no `every`, when called, then the sheet has 12 frames and `timestamps` step by 9.7.
  - Given `every: 1` on a 40 s MP4, when called, then the tool error names `use an interval of at least 3.4 s` and nothing is written.
  - Given `get_options`, when called, then `derivatives` lists the defaults of both tools, read from the constants the tools use.

# Part III — Technical

## 13. Data Model

### Job (SQLite table `jobs`)
| Field | Type | Required | Constraints | Notes |
|-------|------|----------|-------------|-------|
| id | TEXT | yes | UUID v4, PK | |
| script_path | TEXT | yes | relative to working dir | |
| demo_name | TEXT | yes | from script `name` | |
| languages | TEXT | yes | JSON array of language codes | resolved per BR-002 |
| subtitles | BOOLEAN | yes | | resolved per FR-021, like languages; default `false` |
| audio | BOOLEAN | yes | | resolved per decision 103, like subtitles; default `true` (a job from before the column had narration) |
| status | TEXT | yes | `queued` \| `running` \| `cancelled` \| `succeeded` \| `failed` | `cancelled` has no `outputs_json` and no `error_json`; a `jobs.db` from before it is rebuilt on open (decision 99) |
| created_at | TEXT | yes | RFC 3339 UTC | FIFO order key |
| started_at | TEXT | no | RFC 3339 UTC | |
| finished_at | TEXT | no | RFC 3339 UTC | |
| outputs_json | TEXT | no | JSON `[{lang,path,durationMs}]` | set on success |
| error_json | TEXT | no | JSON `{step,lang,action,target,message}` | set on failure; `interrupted` uses `{message:"interrupted"}` |
| script | TEXT | no | the YAML as validated by `render_video` | the job renders these bytes, not the file at run time; `NULL` in rows from before the column (fail with `job has no script snapshot`) and also once the job reaches `succeeded` or `failed` — the row itself is kept forever (BR-007), only the snapshot (which may carry a `storageState` with live cookies, `httpCredentials` or `extraHTTPHeaders`) is blanked at that point (security audit M4) |

### Files (no DB)
- `demos/*.yaml` and `.screencaster/<name>/schema/<name>.yaml` (scripts, each with its own target settings; the second form is what `create_demo` writes, with the task's `helpers/` next to it), `<outputDir>/*.mp4` (default `demos/output/` for `demos/x.yaml`, `.screencaster/<name>/output/` for a task script), and for a screenshots script `<outputDir>/<name>/screenshots/NN.png` (FR-020).
- **Relations:** One job → zero or more MP4 files (one per selected language), or the PNGs of a screenshots script.
- **Retention / deletion:** Forever; manual deletion only (BR-007).

## 14. Auth & Access Control
N/A — confirmed by user (local single-user tool). Target-app auth comes from the three inline secret fields, `storageState`, `httpCredentials` and `extraHTTPHeaders` (BR-010, decision 100).

## 15. Integrations
| Service | Purpose | Data exchanged | Failure handling |
|---------|---------|----------------|------------------|
| Claude Code (MCP client) | Authoring via chat, triggering renders | MCP stdio tool calls | Standard MCP tool errors |
| Piper (local binary) | TTS | Text in, WAV out | FR-003 |
| ffmpeg / ffprobe (local) | Transcode, mux, durations | Media files | FR-009 |
| Target app (user's product) | Recorded subject | HTTP via Chromium | FR-008 |

## 16. Platforms & UI
- **Platforms:** Linux host, Docker. Interfaces: CLI and MCP (stdio). No GUI.
- **Responsiveness:** N/A — confirmed by user.
- **Languages:** Tool messages in English. Narration: any language with an installed Piper voice (EN and PL built in).
- **Accessibility:** N/A — confirmed by user.
- **Design reference:** N/A.

## 17. Non-Functional Requirements

### NFR-001: Render time
- **Requirement:** Total job time must be ≤ 2× the combined duration of all output videos (all selected languages), measured on a Linux Docker host. A script with `skip` waits is outside this ratio by design: the skipped time costs render time and no video time (decision 104).
- **Verification:** The e2e test logs job time and video durations and asserts the ratio.

### NFR-002: Video quality
- **Requirement:** 1920×1080, 30 fps, H.264 + AAC, MP4 (a silent video, `audio: false`, has no AAC stream: decision 103). Source is Playwright `recordVideo` (accepted trade-off: lower bitrate than CDP screencast).
- **Verification:** ffprobe assertion in the e2e test.

### NFR-003: Offline TTS
- **Requirement:** Rendering must make no network requests other than to the target app.
- **Verification:** Code review; no HTTP clients besides Chromium, except `adapters/download`, which only `screencaster setup` (the explicit install command) reaches, and `adapters/reach`, the one guarded GET of `check_url` (FR-022, decision 94), which is a tool call outside any render and reaches only the host, loopback and private addresses; `depguard` allows `net/http` in those two packages only. `setup` fetches the Playwright driver, Chromium, its headless shell and Playwright's ffmpeg itself, from pins checked against sha256 (security audit H2); it no longer calls `playwright.Install`, so a render never triggers a Playwright-managed download either.

### NFR-004: Compliance / availability
- N/A — confirmed by user.

## 18. Tech Stack
| Layer | Choice | Version (if fixed) |
|-------|--------|--------------------|
| Language | Go | latest stable |
| Browser automation | playwright-go (community; bundles the Node driver) + Chromium | — |
| MCP | modelcontextprotocol/go-sdk, stdio | — |
| Script validation | JSON Schema + santhosh-tekuri/jsonschema; YAML parser | — |
| Database | SQLite via modernc.org/sqlite (no cgo) | — |
| TTS | Piper | voices en_US-ryan-high, pl_PL-darkman-medium |
| Media | ffmpeg, ffprobe | — |
| Hosting / Deployment | Docker image, run locally | — |
| CI/CD | GitHub Actions: golangci-lint, go vet, go test, docker build, e2e in the dev image (ARCHITECTURE decision 68) | — |
| Testing | `go test` unit tests + 1 e2e render against a fixture HTML app (`make e2e`, also the CI `e2e` job) | — |

- **Repo structure:** one Go module (`module screencaster`, decision 67):
  - `cmd/screencaster/`, `cmd/screencaster-mcp/` (the two binaries)
  - `internal/domain/` (script + `script.schema.json`, voices, failure, card, executor, recorder)
  - `internal/app/` (renderer, explorer, jobs, wire)
  - `internal/adapters/` (browser, assembler, TTS, SQLite, MCP server, lock, file system)
  - `tests/e2e/` (end-to-end tests, `make e2e`)

  Also at the repo root: `testdata/` (fixture app, sample scripts), `Dockerfile`, `Makefile`, `.golangci.yml`.

## 19. Implementation Plan

### M1: Skeleton, config, schema
- **Includes:** FR-001, FR-002; go.work layout; CI.
- **Depends on:** —
- **Definition of done:** Valid and invalid sample scripts pass and fail as specified, and CI is green.

### M2: Recording without audio
- **Includes:** FR-004, FR-005, FR-006, FR-008.
- **Depends on:** M1
- **Definition of done:** A fixture-app script records a silent WebM with a visible cursor, and a missing selector aborts at the right step within 31 s.

### M3: TTS, sync, assembly, CLI
- **Includes:** FR-003, FR-007, FR-009, FR-010, FR-011.
- **Depends on:** M2
- **Definition of done:** `screencaster render` produces an EN MP4 by default and EN + PL MP4s with `--lang en,pl`, all passing the ffprobe assertion; the e2e test passes and NFR-001 is met.

### M4: Docker image
- **Includes:** FR-016 (image part).
- **Depends on:** M3
- **Definition of done:** The CLI e2e test passes inside the image, and a host app is reachable via host.docker.internal.

### M5: MCP server & queue
- **Includes:** FR-012, FR-013, FR-014, FR-015, FR-016 (README / MCP setup), FR-017, FR-018, FR-019, FR-022, FR-023, FR-024, FR-025, FR-026, FR-027, FR-028.
- **Depends on:** M4
- **Definition of done:** From Claude Code, a natural-language request produces an EN MP4, and asking for Polish adds a PL MP4. `explore_page` returns usable selectors, `/mcp__screencaster__create_demo` asks for languages and voices before rendering, three queued jobs run sequentially, and restart recovery is verified.

# Appendix

## 20. Decisions Log
| # | Decision | Alternatives considered | Rationale |
|---|----------|-------------------------|-----------|
| 1 | Internal tool now, sell later; commercial aspects N/A | Commercial from day one, agency | User choice |
| 2 | Demos of own products only | Clients' products | User choice |
| 3 | Audiences: release notes, sales, marketing | Onboarding/docs | User choice |
| 4 | Manual re-render trigger | CI, auto on breakage | User choice |
| 5 | Volume target ≤ 10/month | ≤ 50, 100+ | User choice; release cadence irregular |
| 6 | Developers author; AI (Claude Code) drafts from NL | Manual only, AI narration only | User choice |
| 7 | NL is input, YAML is the stored deterministic script | AI interprets NL on every render | Deterministic, cheap re-renders |
| 8 | No manual review; feedback via chat (supersedes "devs review the script") | Approve YAML before render | User choice |
| 9 | Piper local TTS | Google/Azure free tier, OpenAI, ElevenLabs | $0, offline; user accepted lower quality |
| 10 | Voices en_US-ryan-high, pl_PL-darkman-medium | Other Piper voices | User choice |
| 11 | EN by default, PL only on request; one script → one MP4 per selected language (updated v1.1) | Always both, separate scripts, multi-track | User choice |
| 12 | 16:9 1080p30 MP4 only | Vertical, square, 60 fps | User choice |
| 13 | Slides and overlays post-MVP | In MVP | User choice |
| 14 | Abort on step failure, 30 s timeout | Retry, skip | User choice |
| 15 | Configurable baseUrl + storageState in a per-project config (superseded by 58) | Fixed env, login steps | User choice |
| 16 | No sensitive-data masking in MVP | Masking | User choice |
| 17 | Actions goto/click/fill/select/press/hover/scroll/wait | Subset | User choice |
| 18 | Narration starts with action; next step waits for clip | Action first, configurable | User choice |
| 19 | Animated cursor + slow typing | Raw speed | User choice |
| 20 | Files for scripts/outputs; SQLite only for job state | Files only, in-memory, JSON, Redis | User choice; Redis rejected as extra service |
| 21 | Keep every render, timestamped, forever | Overwrite, last 5/10 | User choice |
| 22 | Render time ≤ 2× video length | ≤ 5 min, none | User choice |
| 23 | MCP exposes render_video, get_render_status and explore_page (updated v1.1; replaces reliance on Claude Code's Playwright MCP) | External Playwright MCP, separate validate/schema tools | User choice; the explorer shares the step executor, storageState and Docker network path with renders, so found selectors work in renders |
| 24 | Async jobs, FIFO sequential queue | Sync, reject concurrent, parallel | User choice |
| 25 | Interrupted jobs → failed | Auto-resume | User choice |
| 26 | MCP server in Docker via `docker run -i`, project mounted at /work | Host install | User choice |
| 27 | host.docker.internal in baseUrl (+ host-gateway flag on Linux) | --network host, remote only | User choice |
| 28 | Go + playwright-go | TypeScript (recommended), C#, Python, Go+chromedp | User choice; Node driver still bundled |
| 29 | Go workspace: core, cli, mcp modules | Single module | User choice. Superseded by ARCHITECTURE decision 67 (one module). |
| 30 | JSON Schema + santhosh-tekuri/jsonschema | Struct validation | Same schema reused by the `get_script_schema` tool (was: in the MCP tool description; amended by 96) |
| 31 | Official MCP go-sdk | mark3labs/mcp-go | User choice |
| 32 | modernc.org/sqlite | mattn/go-sqlite3 | No cgo |
| 33 | Playwright recordVideo | CDP screencast | User choice; accepted lower bitrate |
| 34 | go test + 1 e2e; GitHub Actions lint/test/docker build | Unit only, no CI | User choice |
| 35 | Name: screencaster | demoforge, narrate, playreel | User choice |
| 36 | Implementation defaults (not discussed): YAML field names, cursor 25 move steps, 60 ms/char typing, timestamp format, EN rendered before PL, jobs.db path, CLI bypasses queue | — | Chosen by Claude while writing; change freely |
| 37 | explore_page: stateless, replays `actions` on each call, accessibility snapshot only (no screenshot), capped at 50 000 chars, runs outside the render queue | Stateful sessions, screenshots | Chosen by Claude; simplest, reuses the step executor |
| 38 | Language precedence: render-time override > script `languages` > `["en"]` | Script-only setting | Chosen by Claude; lets "also in Polish" be a render-time request |
| 39 | Slash command shipped as an MCP prompt (`create_demo`) inside screencaster-mcp (v1.2) | Per-project Claude Code skill file, plugin | User request; ships with the image and stays in sync with the schema; a plugin bundle can come later |
| 40 | `get_options` tool feeds real voices/defaults/existing demos to the prompt | Hardcoded options in the prompt | Chosen by Claude; options are never stale |
| 41 | Voice per script (`voices`), resolved script > built-in (config level dropped by 60); extra voices via `/work/voices` | Config-only voices | Chosen by Claude; per-demo voice choice from the guided flow |
| 42 | Guided flow asks once (batch, with defaults), no YAML approval; script `meta` also written to MP4 tags | Multi-step wizard, approval gate | Chosen by Claude; consistent with decision 8 |
| 43 | Any language with an installed Piper voice is supported; EN and PL voices built into the image, others as files in `/work/voices`; no built-in default voice for other languages (v1.3) | Fixed EN + PL only, bundling many voices in the image | User approved; keeps the image small |
| 44 | `explore_page` may overlap a running render (two Chromiums, CPU contention may jitter timing); no shared browser lock | Shared semaphore to serialize; reject explore during render | User choice. Offsets come from timestamps, so correctness holds. Revisit if timing jitter shows up. See ARCHITECTURE.md §6.2. |
| 45 | `flock` lock file `.screencaster/render.lock` guards CLI against simultaneous MCP worker render. CLI fails fast, worker waits | No lock; CLI enqueues via SQLite | User choice. Kernel releases on crash. Keeps PRD rule that CLI has no queue or job record. See ARCHITECTURE.md §6.3. |
| 46 | Recording t0 = monotonic timestamp just before recorded page creation; no trimming; fixed compensation only if M2 spike finds lead-in > ~100 ms | Trim lead-in with ffmpeg -ss | User choice. Fewer moving parts. See ARCHITECTURE.md §5. Superseded by ARCHITECTURE decision 69 (sync marker). |
| 47 | `explore_page` snapshot = Playwright ARIA snapshot + derived selectors, with uniqueness check and `>> nth=N` for collisions | Screenshot + raw DOM; deprecated Accessibility snapshot | Supported API in playwright-go. Guarantees "selector found by explore works in render". Output format confirmed by spike S4 (ARCHITECTURE §17). |
| 48 | MCP server: logs to stderr only, subprocess stdout/stderr captured, never inherited | Logs to stdout | Required for MCP stdio hygiene. See ARCHITECTURE.md §12. |
| 49 | Narration clip duration read from WAV header, not ffprobe | Spawn ffprobe per clip | Avoids subprocess per clip. Piper emits PCM WAV, duration exact from header. See ARCHITECTURE.md §4. |
| 50 | Constant 30 fps forced during transcode with `fps=30` filter / `-r 30` | Pass VFR through | Keeps video time equal to wall time for adelay offsets. See ARCHITECTURE.md §5. |
| 51 | Commit `go.work` and `go.work.sum` | Ignore and generate in CI/Docker | One source of truth for CI, the image and contributors. Superseded by ARCHITECTURE decision 67. |
| 52 | Dev Docker image from M1; every `make` target runs in it | Host Go install | The host has only Docker; one toolchain everywhere. |
| 53 | `spf13/cobra` for the CLI | std `flag` | User choice; documented deviation from the KISS rule in CODE_QUALITY.md. |
| 54 | e2e tests in their own module `tests/e2e`, run locally with `make e2e`, not in CI | In-module e2e; e2e in CI | User choice; keeps CI fast and cheap. Deviates from ARCHITECTURE.md §13. Superseded by ARCHITECTURE decisions 67 (one module) and 68 (e2e in CI). |
| 55 | Schema at `core/script/script.schema.json` (now `internal/domain/script/`) | Root `schema/` | `go:embed` cannot reference parent directories. |
| 58 | Each demo is one self-contained YAML. `baseUrl` is required, `storageState` and `outputDir` are optional, and `screencaster.yaml` is removed (a warning is shown if one is present). Supersedes 15 | Optional `screencaster.yaml` fallback; paths relative to the demo file | User choice. No hidden project state; a public-site demo is one file and one command. Retargeting an environment means editing `baseUrl` (BR-010). |
| 59 | `explore_page` takes an absolute `url` plus an optional `storageState`. The url is also the base for relative gotos in `actions` | Relative path plus a config `baseUrl` | User choice. No config to read; the explorer needs no change. |
| 60 | No project-level voice defaults. Voice resolution is script, then built-in | Keep config `voices`; env-var defaults | Follows from 58. The script already carries per-demo `voices`, so a project level only added a second source. |
| 61 | `storageState` is an inline object in the script (and in `explore_page`), not a path to a file. Supersedes the file form of 15, 58 and 59 | Path to a Playwright JSON file | User choice. A demo is then truly one self-contained file, with no second file to mount, check or leak a path from. The schema defines the shape; secrets now live in the demo, so it stays out of git. |
| 62 | Every path in a demo resolves against the demo file's folder and must stay inside the working directory: `outputDir` (default `<demo dir>/output`) and a card `image`. Supersedes the "paths relative to the demo file" rejection in 58 | Paths relative to the working directory | User choice. A demo, its output and its pictures move together. The inside-the-work-dir rule stays because the script is LLM-written. A script outside the work dir has its default output outside too, so it needs an explicit absolute `outputDir` inside it. |
| 63 | Every video gets a 3 s start card and a 3 s end card by default. The built-in card is an HTML page screenshotted by Chromium, joined to the recording by ffmpeg; `intro`/`outro` set a picture, text, time, or `false`. Moves the start and end cards from 10.2 into the MVP; interleaved slides stay post-MVP (default amended by 81) | Opt-in cards; ffmpeg `drawtext`; Go image rendering; cards recorded as browser pages | User choice. The output looks finished without an editing step. Chromium is already in the image, wraps long text and has the Polish glyphs. |
| 64 | Render log lines are built in `app/renderer` and handed to `Request.Log`; the CLI prints them on stderr, the MCP worker writes them to `slog` with the job id | A `*slog.Logger` in the dependencies | One place for the wording, plain lines in the CLI (no `time=… level=…`), no stdout in the MCP server. |
| 72 | `type: video\|screenshots` on the script; keyed `screenshot: true \| {selector\|fullPage\|clip, annotate}` steps only in screenshots scripts; screenshots scripts forbid narration, intro, outro, languages and voices | `--screenshots-only` flag; screenshots as a side output of a video | User choice. One script, one output kind; the keyed object keeps one action key per step (decision 70). |
| 73 | Screenshots publish to `<outputDir>/<name>/screenshots/NN.png`, overwritten on rerun; stale `NN.png` removed, other files kept. Exception to BR-006 | Timestamped run folder | User choice. Stable paths for docs and READMEs that embed the images. |
| 74 | Annotations (box, arrow, label, dim) are a DOM overlay in document coordinates, injected before the capture and removed after; opt-in per step. Moves overlays from 10.2 into the MVP for screenshots only | Go image post-processing | User choice. Chromium already renders the text and glyphs; no new dependency. |
| 75 | `domain/shooter` runs a screenshots script and intercepts `screenshot` steps; the executor is unchanged; `app/renderer` reaches it through a `Shooter` port wired in `app/wire`. `take_screenshots` reuses the queue, worker, lock and `get_render_status`; no job-kind column | `Page.Screenshot` plus an executor case; the capture loop in `adapters/browser`; a separate queue | The executor stays file-agnostic and its fakes untouched; step semantics stay in one place; the renderer branches on the script type, so the worker needs no change. |
| 81 | Cards are off unless the script sets `intro`/`outro`: `true` or `{}` is the built-in card, an object customises it, and omitted or `false` is none. Amends 63's default | Keep default-on (63); reject `false`; only `{}` opts in | User choice (issue #2). A demo is plain unless cards are asked for; `false` stays valid so existing scripts keep working. |
| 82 | `setup` fetches and sha256-verifies the Playwright driver and browsers itself; no `playwright.Install` ships. Security audit H2. See ARCHITECTURE.md §16 decision 82. | Trust the installer's own download | User choice: no unverified bytes run as root. |
| 83 | Chromium's sandbox is always on, fail closed; Docker via a tracked seccomp profile, native Ubuntu 24.04+ via an AppArmor profile `setup` installs. Security audit M1. See ARCHITECTURE.md §16 decision 83. | `--no-sandbox` fallback; `--cap-add SYS_ADMIN` | User choice: security over a convenience flag. |
| 84 | Working-directory path checks resolve symlinks before the containment check (MCP script path, `outputDir`, card images, screenshots folder); archive extraction does the same for a symlinked parent. Security audit M2/M3. See ARCHITECTURE.md §16 decision 84. | Refuse every symlink | User choice: keeps in-tree links working. |
| 85 | `.screencaster/` and `jobs.db` get restrictive permissions, fail closed on a chmod error; a job's script snapshot is cleared once terminal. Security audit M4. See ARCHITECTURE.md §16 decision 85. | Strip cookies instead; warn instead of fail | User choice: keeps queued-job recovery working; no silent weak permissions. |
| 86 | `release.yml` is gated to `main`, runs vet/tests first, and publishes `SHA256SUMS`; actions and base images are pinned by SHA/digest; the runtime image is non-root by default. Security audit M5/M6/M7/M8. See ARCHITECTURE.md §16 decision 86. | Build provenance attestations | Attestations are a larger, separate effort; out of scope here. |
| 87 | Subtitles ship as one soft `mov_text` track per MP4, built from an ASS file (so ffmpeg's own SRT→mov_text converter carries the Default style's font, size, colour and background), not burned in; off unless the script sets `subtitles`, like `intro`/`outro` (decision 81) | Burn-in (`drawtext`/`subtitles` ffmpeg filters, needs libass or a bundled font); a sidecar `.srt`/`.ass` file; plain SRT with no style | Plays in any player that reads embedded tracks, with no new native or image dependency; matches issue #5's "ship as a soft track" option; a sidecar needs a second BR-006 naming concern and a player that reads it. |
| 88 | A demo made by `create_demo` lives in `.screencaster/<name>/{schema,output,helpers}`: the script in `schema/`, videos in `output/`, mock environments and card pictures in `helpers/` (shared helpers in `.screencaster/helpers/`). A script in `.screencaster/<task>/schema/` defaults `outputDir` to `../output` and must be named like its folder (`tmp`, `helpers`, `manual` reserved); every other script keeps the default `output` next to it. Helpers are plain files that Claude writes and runs; screencaster never starts them. Amends 62 (default depends on the folder), no migration of `demos/`. See ARCHITECTURE.md §16 decision 88. | `task:` key in the script; prompt writes `outputDir` each time; new default for every script; screencaster starts helpers | User choice. The folder states the task, so no second source of truth; `demos/` keeps working; the reserved names keep `tmp` (emptied at MCP start) safe. |
| 89 | The guided flow (`create_demo`) is an interview, one question per call, then a storyboard the developer approves before the first render; the YAML is never shown for approval. Amends 42 (asked once, no approval) and BR-005 (no approval step existed). The flow lives in the embedded prompt `create_demo.md`; no server code, tool or script key changes. See ARCHITECTURE.md §16 decision 89. | One batch of questions and an immediate render; approving the YAML; a client-side skill | User choice. A render takes minutes and cannot be cancelled, so a wrong guess is costly; the developer judges what happens on screen, not selectors and step syntax. |
| 90 | A screenshots script refuses only `subtitles` that turn the track on; `false` (script key, step, `--subtitles=false`, MCP override, the stored flag a worker replays) is a no-op. Fixes `take_screenshots` jobs failing at render time: the worker always replays the stored resolved flag (`false`) as the override, which `Prepare` used to refuse. Amends FR-020/FR-021. See ARCHITECTURE.md §16 decision 90. | Make the worker kind-aware (needs a job column or a re-parse, and is wrong for video where a stored `false` must override a script `true`); a tri-state `jobs.subtitles` with a migration; keep refusing `false` | User choice. Smallest change: two predicates; the worker and the stored column stay as they are. |
| 91 | `press` keys are validated when the script is parsed, against a static list of the pinned Playwright's key names: one character, or `+`-joined names (case-sensitive). An unknown key is an error at `/steps/<i>/press` with a hint (alias table, then a case-insensitive match); nothing is auto-corrected. The CLI, `render_video`, `take_screenshots` and `explore_page` all get it through `script.Parse`. See ARCHITECTURE.md §16 decision 91. | Schema `enum` (no hint, bloats the tool description); a Playwright dry run at queue time (needs a browser); auto-correcting aliases; validating only in `enqueue` (CLI and `explore_page` would still fail mid-run) | User choice. A script says what it means, and a typo costs seconds at queue time instead of a failed render. |
| 92 | One `wait: <ms>` may sleep up to 300000 ms (was 30000), and the explicit `wait: <ms>` of a script add up to at most 900000 ms (15 min), checked in `script.Parse` with the schema `maximum` held equal to the constant by a test. A declared sleep is exempt from BR-004's 30 s bound. Amends BR-004 and FR-008. See ARCHITECTURE.md §16 decision 92. | Raise the single limit only (many long waits make an unbounded job for the FIFO queue); count selector waits or measured time (not known at queue time); a hard runtime job timeout (larger change) | User choice. 300000 and a sum cap; 900000 proposed and accepted as the default. A long wait holds the FIFO queue (BR-008) for as long as it runs. |
| 93 | `get_render_status` returns `outputs[].path` relative to the project (working) directory in every layout; `jobs.db` keeps the absolute path the worker produced (conversion at the MCP presentation edge). A stored path outside the working directory is returned unchanged; the CLI output stays absolute (FR-011). Amends FR-013. See ARCHITECTURE.md §16 decision 93. | Store relative paths (a migration, and the worker, logs and CLI need absolute ones); a second `hostPath` field via a wrapper env | User choice. The developer opens `<project>/<path>` whatever the container mount; no schema change. |
| 94 | `get_options.hostAddress` is detected in Go at startup (`adapters/host`): `localhost` outside a container, else `host.docker.internal` if it resolves, else the default gateway from `/proc/net/route`, else `""`. New tool `check_url` (FR-022) makes one guarded GET with a Go HTTP client, restricted to the host, loopback and private addresses by a pure policy (`domain/netpolicy`), and is a named exception to NFR-003 beside `adapters/download`. Amends 79: the wrapper still sets no `--add-host`, but the server now reads the gateway for `hostAddress`. See ARCHITECTURE.md §16 decision 94. | The wrapper sets `SCREENCASTER_HOST_ADDRESS` (users without the wrapper get nothing); `check_url` through Chromium (slower, weaker redirect and IP control); allow any name that resolves to a private address (DNS for LLM-chosen names); no `check_url` | User choice. One answer for every client, and a check that fails with a cause instead of a render failing at step 1. |
| 95 | The storyboard of a guided creation is saved to `.screencaster/<name>/specs/<name>.md`. New tool `create_plan` (FR-023) writes an empty template (`Status: draft`, TODO sections); Claude fills it, the developer approves with `AskUserQuestion` or edits the file, Claude re-reads it (the file wins) and sets `Status: approved`. Only then does the prompt write YAML or queue a render. The gate is in the `create_demo` prompt only; `render_video`, `take_screenshots`, `existingDemos` and `demos/*.yaml` are unchanged. `create_plan` refuses any existing task folder. Amends 89 (the storyboard lived only in chat). See ARCHITECTURE.md §16 decision 95. | A gate in `render_video` (couples render to a Markdown file, breaks existing task folders); the whole storyboard as tool input (second schema, large call); an approve tool (one line of state); a separate `app` package for the plan | User choice. The plan outlives the session and the developer can edit it; the server stays free of Markdown parsing. A model that ignores the prompt can still render a draft: accepted. |
| 96 | The script's JSON Schema is returned by `get_script_schema` (FR-024) only; no tool description or input schema carries a copy. `explore_page`'s input schema drops the `$defs` copy and the server validates `actions` (`script.ParseSteps`) and `storageState` (`script.ParseStorageState`). `render_video` and `take_screenshots` keep their rules and the example and point to the tool; the `create_demo` prompt calls it before writing YAML. Amends 30 (the "reused in the tool description" clause) and overrides the §10.3 exclusion of a schema-only tool and the "separate validate/schema tools" alternative of 23: the tool returns text and validates nothing. See ARCHITECTURE.md §16 decision 96. | A `get_script_example(type)` tool too (YAGNI: the example stays in the `render_video` description); keep the copy in `explore_page` (a second copy, DRY); keep the schema in `render_video` for old clients (defeats the issue's goal) | User choice (issue #24). One copy of the schema, a tool list of about a tenth of the tokens, at the price of one extra call before writing YAML (the prompt makes it) and of `explore_page` learning a wrong shape from the error instead of from its input schema. |
| 97 | `cancel_render` (FR-026) cancels a queued job at once (`queued → cancelled`) and a running one through its context (browser, ffmpeg and Piper end, temp files go, BR-004 abort path); only the worker writes a running job's `cancelled`, after `Render` returns, so a render that finished first stays `succeeded`. Publishing is not cancellable: a cancel during the last few ms of moving files into `outputDir` ends as `succeeded`. `cancelled` is a new terminal status with no outputs and no error. | Store `failed` + message `cancelled` (as `interrupted`); a cancel in publish that rolls back (more code in the one place that touches `outputDir`, and a screenshots rollback cannot restore overwritten PNGs); the handler writing the status | User choice (issue #14): a real `cancelled` status, and a simple publish. |
| 98 | `wait_for_render` (FR-025) blocks until the job ends or `timeoutMs` passes (default 30000, 1–300000) and then returns the current status, not an error; no MCP notification. | An MCP notification on state change (clients support it poorly, harder to test); an error at the timeout | User choice (issue #13). |
| 99 | The `jobs.status` CHECK lists `cancelled`; SQLite cannot alter a CHECK, so `Open` rebuilds a table whose schema does not name it, in one transaction (rows, rowid order and index kept). `Start` and `Finish` only change a `queued` and a `running` row, so a cancelled job is never resurrected. `wait_for_render` polls the row every 250 ms rather than adding a waiter registry to the worker. | Drop the CHECK (needs the same rebuild); a `sync.Cond` broadcast from the worker | Smallest change that keeps old `jobs.db` files working. |
| 100 | HTTP basic auth and extra request headers are inline script fields, also inputs of `explore_page`. `httpCredentials` requires `origin` and is passed as Playwright's origin-scoped credentials; `extraHTTPHeaders` is validated in Go (token names, no control characters, reserved names incl. `cookie`) and sent by Playwright to every request of the context, third parties included (accepted and documented). No schema `pattern` or `enum` on secret fields, because the validator echoes the value; the rules live in `script` with value-free messages. A YAML syntax error keeps only its first line, so a password next to the fault is not echoed (this also fixes `storageState` cookies). The render start line does not announce auth. Amends BR-010, FR-001, FR-002, FR-004, FR-017, FR-019. | `Authorization: Basic` by hand in `extraHTTPHeaders` only; `${ENV}` references; a route filter that limits headers to one origin; an optional `origin` | User choice (issue #21): `origin` required. The smallest design: one struct and one parser, a field per layer. |
| 101 | `wait` gains two object forms, `{ text, timeout? }` and `{ idle, timeout? }` (default timeout 30000 ms, max 300000 ms): `text` matches the page's visible DOM text (`innerText`, whitespace-normalised, case-sensitive substring; no OCR, no xterm buffer, no new dependency), `idle` compares a viewport screenshot byte for byte every 200 ms (caret hidden, animations and the cursor overlay left alone, so a looping animation times out). Both are page waits: a timeout fails the step with the visible text or the snapshot (BR-004). They count toward the 900000 ms cap at their `timeout`, their worst case (amends 92). The wait loops live in `domain/executor` on an injectable clock, shared by render and `explore_page`. | `GetByText` (case-insensitive, matches hidden elements); a perceptual diff or tolerance; OCR; hiding the cursor during probes; not counting them toward the cap | User choice (issue #12). Exact and testable with a fake page and clock. |
| 102 | `explore_page` takes `text` and `screenshot` (both off by default, so a plain call is byte-identical). `text` returns `innerText` capped at 50 000 characters with its own `textTruncated`; `screenshot` returns the viewport as an `image/png` content item cut to 960 px wide by a standard-library box filter in `app/explorer`, or leaves it out above 1 MiB with `screenshotOmitted`. | `golang.org/x/image/draw` (a new module for one call); Chromium's device scale factor (changes the page); the xterm buffer | User choice (issue #23). No new dependency. |
| 103 | `audio: false` (script key, `--audio`, `render_video`'s `audio`, resolved boolean stored on the job like `subtitles`, default 1 for old rows) renders a silent video: `-an`, no `anullsrc`, no TTS, no voice or narration-coverage check, no subtitles (silently off); `languages` still select one MP4 each. A script without the key is byte-identical to before, so a video with no narrated step still has its silent audio stream (NFR-002). A screenshots script accepts `audio` either way and ignores it (the decision 90 replay rule). | Silence when no step is narrated (changes old output); `languages: []`; a CLI-only flag | User choice (issue #15). |
| 104 | `skip: true` on a `wait: <ms>` step cuts the wait from the video; the app still waits (the script clock and the 900000 ms cap are unchanged). The recorder's timeline quantises each cut to the 30 fps grid, maps every later clip offset and subtitle cue to cut-video time, and keeps the tail wait on the recording clock; the assembler drops the frames with one `select` and `setpts=N/30/TB` in the existing transcode (no second pass, no segment concat). No `speed`, no global `skipIdle`. The cut costs render time with no video time, so NFR-001's ratio can pass 2× for a script with long skips. | A second ffmpeg pass; `trim` + `concat` per segment; mapping in the assembler (a second copy of the arithmetic); a freezedetect-based skipIdle | User choice (issue #16: only `skip`). |
| 105 | `mp4_to_gif` (FR-027) is a tool on a finished MP4, not a script key: one ffmpeg run (palettegen + paletteuse in one graph, `-an -sn -loop 0`), defaults 800 px / 8 fps / 64 colors, optional `maxSizeMB` that fails with a hint and deletes the file (no auto-retry), `start`/`end` to cut a segment. Output is `<mp4 name>.gif` next to the MP4 and never overwritten. | A `gif:` script key; both; an automatic retry at lower settings; animated WebP/APNG | User choice (issue #25). It also covers MP4s rendered before it existed. |
| 106 | `contact_sheet` (FR-028) tiles frames into one JPEG, at most 12; with no `every` the interval widens to `max(5 s, duration/12)`, an explicit one over the cap is refused with the interval that fits; `timestamps` are returned. | A `preview_render` through a screenshots run; always refusing over the cap | User choice (issue #17): cheap in image tokens, defaults that work for any length. |
| 107 | Both tools run synchronously in the call (no job kind), under a fail-fast render lock (`another render is running`), encode into `.screencaster/tmp/derive/` and publish with `renderer.PublishFile` (one rename, never an overwrite); one package `app/derive` holds the rules and the flow behind an `Encoder` port that `adapters/assembler` implements; their defaults are listed in `get_options.derivatives`. | Queueing them (a job kind the table does not have); a waiting lock (holds the MCP call for a render's length); no lock | A GIF or a sheet takes seconds; a killed process leaves nothing next to the video. |

## 21. Open Questions
None.

## 22. Glossary
| Term | Definition |
|------|------------|
| Script | YAML file in `demos/` or `.screencaster/<name>/schema/` describing steps and narration for one demo. Sets `languages` (default `["en"]`) and other metadata. |
| Step | One action plus optional `narration` (keyed by language code: `en`, `pl`, etc.). Narration text is required for every selected language. |
| Job | One queued/running/completed render of a script, producing one MP4 per selected language. (Not limited to EN and PL; any language with an installed voice is rendered.) |
| Card | The start (`intro`) or end (`outro`) picture of a video, 3 s by default: built in, or the developer's own `image`. Has no narration. |
| storageState | Playwright storage state (cookies/localStorage) used to start a logged-in session. Written inline in the demo script (optional). |
| httpCredentials, extraHTTPHeaders | HTTP basic authentication for one origin, and headers sent with every request. Written inline in the demo script (optional); secrets, like `storageState`. |
| Screenshots script | A script with `type: screenshots`: the same steps, plus `screenshot` steps that each write a PNG to `<outputDir>/<name>/screenshots/`. No narration, languages, voices or cards (FR-020). |
| Piper | Local open-source neural TTS engine. Voices and languages are pluggable via `/work/voices/*.onnx` files. |
