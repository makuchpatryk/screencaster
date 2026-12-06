# screencaster — Flows and file structure

How a demo gets made, step by step, **with** the MCP server (Claude Code does the authoring) and **without** it (you write the script and run the CLI), plus the variants of each and the file layout. Rules and IDs: [PRD](PRD.md), [ARCHITECTURE](ARCHITECTURE.md).

## 1. Two paths, one engine

Both paths end in the same `renderer.Render` (BR-001). The only difference is who writes the YAML script and who calls the render.

```mermaid
flowchart TD
    subgraph MCP["With MCP (Claude Code)"]
        A1[Describe the demo in chat] --> A2[create_demo interview]
        A2 --> A3[check_url + explore_page]
        A3 --> A4[Storyboard approved]
        A4 --> A5[Claude writes the YAML]
        A5 --> A6[render_video / take_screenshots]
        A6 --> A7[get_render_status poll]
    end
    subgraph CLI["Without MCP (CLI)"]
        B1[Write the YAML by hand] --> B2["screencaster render script.yaml"]
    end
    A7 --> E
    B2 --> E
    E[["renderer.Render: validate, TTS, record, assemble, publish"]] --> O[(MP4 or PNG files)]
```

| | With MCP | Without MCP (CLI) |
|---|---|---|
| Who writes the YAML | Claude, after an interview and a live look at your app | you |
| Finding selectors | `explore_page` returns real, unique selectors | by hand (DevTools, Playwright codegen) |
| Checking the app is up | `check_url` | by hand (`curl`) |
| How a render runs | queued job, one worker, poll `get_render_status` | synchronous, blocks until done |
| Job record | row in `.screencaster/jobs.db` (kept, BR-007) | none |
| Result | paths in `get_render_status` | paths on stdout, progress on stderr |
| On failure | Claude reads the failing step, fixes only it, resubmits | exit code 1 + failure report; you fix and rerun |
| Default script location | `.screencaster/<name>/schema/<name>.yaml` | anywhere, e.g. `demos/<name>.yaml` |
| Default output | `.screencaster/<name>/output/` | `output/` next to the script (`demos/output/`) |

## 2. Flow with MCP, step by step

Entry point: slash command `/mcp__screencaster__create_demo [description]` (prompt `create_demo`, FR-019), or a plain chat request ("make a demo of creating a project").

```mermaid
sequenceDiagram
    actor D as Developer
    participant C as Claude Code
    participant M as screencaster-mcp
    participant App as Target app
    participant W as Worker (Docker)

    D->>C: /create_demo "show how to create a project"
    C->>M: get_options
    M-->>C: languages, voices, audiences, existingDemos, hostAddress
    loop one question per call (AskUserQuestion)
        C->>D: topic, audience, length, app address and login, languages and voices, audio and subtitles, cards, what to show or avoid
        D-->>C: answer ("Defaults" accepts the recommended one)
    end
    C->>M: check_url(app url)
    M->>App: one guarded GET
    App-->>M: status
    M-->>C: status, final url, redirects
    C->>M: explore_page(url, storageState?, actions?)
    M->>App: fresh headless browser
    M-->>C: ARIA snapshot, selector per interactive line
    C->>D: storyboard (scenes, narration, seconds). Approve and build / Change something
    D-->>C: approve
    C->>C: write .screencaster/name/schema/name.yaml (+ helpers)
    C->>M: render_video(script)
    M-->>C: jobId, status queued (or validation errors, nothing queued)
    M->>W: worker takes the job, holds render.lock
    loop poll
        C->>M: get_render_status(jobId)
        M-->>C: queued / running / succeeded / failed
    end
    M-->>C: output paths (relative to project)
    C->>D: .screencaster/name/output/name.en.TS.mp4
```

| # | Step | Tool / file | Output |
|---|------|-------------|--------|
| 1 | Learn the environment | `get_options` | installed voices, defaults, audiences, existing demo names, `hostAddress` |
| 2 | Interview | `AskUserQuestion` | answers; skips what the description already says |
| 3 | Check the app answers | `check_url` | HTTP status, final URL, redirect count (app must listen on `0.0.0.0`) |
| 4 | Find selectors | `explore_page` | ARIA snapshot; each line ends with `-> <selector>` |
| 5 | Storyboard approval | chat | the developer approves the story, never the YAML (BR-005) |
| 6 | Write the script | `.screencaster/<name>/schema/<name>.yaml` | the demo file (section 5) |
| 7 | Queue | `render_video` | job id, or validation errors (nothing queued) |
| 8 | Wait | `get_render_status` | `queued` (position) → `running` → `succeeded` / `failed` |
| 9 | Report | chat | output paths; on `failed`, the failing step |

### 2.1 Variants with MCP

```mermaid
flowchart TD
    S([create_demo]) --> T{What do you want?}
    T -->|video| V[render_video]
    T -->|screenshots of the app| SS["script type: screenshots, take_screenshots"]
    V --> L{Languages}
    L -->|one, default en| L1[one MP4]
    L -->|en + pl, voice per language| L2[one MP4 per language, same timestamp]
    SS --> P["PNGs: output/name/screenshots/NN.png, overwritten on rerun"]
    S --> X{Extras}
    X --> X1[Login needed: storageState inline in the YAML]
    X --> X2[Mock environment: HTML or small server in helpers/, served on the Docker bridge address]
    X --> X3[Cards: none, built-in, or with a picture]
    X --> X4[Subtitles: soft mov_text track]
    X --> X5[Silent video: no narration written]
```

| Variant | What changes |
|---------|--------------|
| **Video** (default) | `render_video`; one `<name>.<lang>.<ts>.mp4` per language, never overwritten (BR-006). |
| **Screenshots** | script has `type: screenshots`, `screenshot` steps mark each capture, no narration, languages, voices or cards; queued with `take_screenshots`. |
| **Several languages** | `languages: [en, pl]` (or `render_video languages`); one voice per language from `get_options`; every narrated step needs a line in every selected language; languages render one after another. |
| **Login** | `storageState` (cookies + localStorage) inline in the YAML, also passed to `explore_page`. The YAML now holds secrets, so keep `.screencaster/` out of git. |
| **Mock environment** | Claude writes an HTML page or small server into `helpers/`, serves it only on the Docker bridge address (never `0.0.0.0`), checks it with `check_url`, renders, then stops it. |
| **Cards** | off by default. `intro` / `outro`: `true` (built-in), `{title, subtitle, durationMs}` or `{image}` (PNG/JPEG in `helpers/`). A generated picture comes from a `take_screenshots` run of an HTML page. |
| **Subtitles** | `subtitles: true` or `{font, size, color, background}`; per step `subtitles: false` hides one cue. |
| **Silent** | no `narration`, no `subtitles`; the file still has a silent audio track. |
| **Render fails** | `get_render_status` returns the failing step; Claude fixes only that step, restarts the mock if any, and calls `render_video` again. Nothing partial is published (BR-004). |
| **Re-render after a UI change** | BP-002: ask Claude to render the same script again; a new timestamped file lands next to the old one. |
| **Server restart mid-job** | `queued` / `running` jobs become `failed` with `interrupted` (BR-009). Resubmit. |

Job states:

```mermaid
stateDiagram-v2
    [*] --> queued: render_video / take_screenshots
    queued --> running: worker free, lock held
    running --> succeeded
    running --> failed: step / tts / assembly error
    queued --> failed: server restart
    running --> failed: server restart
    succeeded --> [*]
    failed --> [*]
```

## 3. Flow without MCP (CLI), step by step

Use it for CI, for re-renders of a script that already exists, or when you want full control. No Claude Code needed.

```mermaid
flowchart TD
    S0([Start]) --> I{Installed?}
    I -->|Docker| D1["curl screencaster-docker, chmod +x"]
    I -->|Native Debian/Ubuntu amd64| N1["sudo ./screencaster setup"]
    D1 --> W
    N1 --> W
    W[Start the app, listening on 0.0.0.0] --> Y["Write demos/name.yaml by hand"]
    Y --> R["screencaster render demos/name.yaml [--lang en,pl] [--subtitles]"]
    R --> V{Valid?}
    V -->|no| E1["print validation errors with JSON pointers, exit 1, nothing started"]
    E1 --> Y
    V -->|yes| RUN["lock, TTS, record, assemble"]
    RUN --> OK{Step failed?}
    OK -->|yes| E2["print failure report, exit 1, nothing published"]
    E2 --> Y
    OK -->|no| P["paths on stdout, exit 0: demos/output/name.en.TS.mp4"]
```

| # | Step | Command / file | Notes |
|---|------|----------------|-------|
| 1 | Install | `./screencaster-docker` (Docker) or `sudo ./screencaster setup` (native; `setup --check` reports what is missing) | Docker wrapper passes the seccomp profile Chromium needs |
| 2 | Start the app | your own command | listen on `0.0.0.0`; reach it from the container via the bridge IP or `host.docker.internal` |
| 3 | Write the script | `demos/<name>.yaml` | absolute `goto` URLs; selectors by hand; schema in section 5 |
| 4 | Render | `screencaster render demos/<name>.yaml` | synchronous; `--lang en,pl` overrides `languages`; `--subtitles` / `--subtitles=false` overrides `subtitles` |
| 5 | Read the result | stdout = file paths; stderr = progress per step and phase, timings | exit 0 ok, exit 1 failure |
| 6 | Fix and rerun | edit the YAML | a new timestamped file each success |

### 3.1 Variants without MCP

| Variant | How |
|---------|-----|
| **Screenshots** | script with `type: screenshots`; `screencaster render` lists the PNG paths on stdout. |
| **Two languages** | `--lang en,pl` (needs `narration` for both, and both voices installed). |
| **Subtitles on or off for one run** | `--subtitles` or `--subtitles=false`. |
| **Another render is running** | the CLI shares `.screencaster/render.lock` with the MCP worker; it fails fast with `another render is running`. |
| **Script in a task folder** | `.screencaster/<name>/schema/<name>.yaml` works too: `name` must equal the folder, output goes to `.screencaster/<name>/output/`. |
| **Hybrid** | let Claude author the script through MCP once, then re-render it from CI with the CLI (BR-001: same script, same result, no LLM at render time). |

## 4. What happens inside a render (both paths)

```mermaid
flowchart TD
    A[Parse + validate: schema, URLs, narration per language, voices, paths inside workdir] --> B{ok?}
    B -->|no| X[ValidationErrors, nothing started]
    B -->|yes| C
    subgraph L["for each language, in order"]
        C[TTS: one clip per narrated step] --> D[Cards screenshot, only when set]
        D --> E[Record in Chromium with sync marker, executor runs the steps]
        E --> F[ffmpeg: cut at marker, mix clips at offsets, add cards and subtitles]
    end
    F --> G[Publish all languages at once: name.lang.ts.mp4]
    E -.step error.-> H[Abort: delete temp dir, publish nothing]
```

A `type: screenshots` script skips TTS, cards, recording and assembly: it only runs the steps and captures PNGs.

## 5. File structure

### 5.1 Project layout

```
/work                              the mounted project
├── demos/                         scripts you write by hand (CLI path)
│   ├── <name>.yaml
│   ├── assets/*                   card pictures used by intro.image / outro.image
│   └── output/                    <name>.<lang>.<ts>.mp4, never overwritten
│       └── <name>/screenshots/    NN.png of a screenshots script, overwritten on rerun
├── voices/*                       extra Piper voices (*.onnx + *.onnx.json)
└── .screencaster/                 add to .gitignore
    ├── <name>/                    one folder per task made by create_demo (MCP path)
    │   ├── schema/<name>.yaml     the script; default outputDir is ../output
    │   ├── output/                <name>.<lang>.<ts>.mp4 and <name>/screenshots/NN.png
    │   └── helpers/*              mock pages, servers, card pictures (Claude writes them)
    ├── helpers/*                  helpers shared by several tasks (optional)
    ├── jobs.db                    SQLite job table, MCP only
    ├── render.lock                one render at a time (CLI and MCP share it)
    └── tmp/<runId>/<lang>/        clips, video, cards, out.mp4; removed after the run
```

Rules: every path in a script resolves against the script's folder and must stay inside the working directory (symlinks included). `tmp`, `helpers` and `manual` are not valid task names. A task folder is named like the script's `name`.

### 5.2 Script file (YAML)

One file describes the whole demo. Unknown fields are invalid. Paths are relative to the script's folder.

```yaml
name: invite-user                 # required, ^[a-z0-9-]{1,64}$; in a task folder it must equal the folder
type: video                       # video (default) | screenshots
languages: [en, pl]               # default [en]; overridable: --lang / render_video languages
voices:                           # optional; default per language is built in
  en: en_US-ryan-high
  pl: pl_PL-darkman-medium
meta:                             # optional, used by the built-in card and MP4 tags
  title: Invite a user
  description: Create a project and invite a teammate
  audience: release-notes         # release-notes | sales | marketing
storageState:                     # optional, login: Playwright cookies + localStorage (secret)
  cookies: []
  origins: []
outputDir: ../output              # optional; default: output (demos/) or ../output (task folder)
intro: true                       # optional, off by default: true | {title, subtitle, durationMs} | {image, durationMs}
outro: { image: ../helpers/logo.png }
subtitles: true                   # optional, soft mov_text track: true | {font, size, color, background}
steps:                            # required, 1-200 steps, exactly one action per step
  - goto: http://172.17.0.1:3000/projects        # absolute URL, no baseUrl
    narration:                    # one entry per selected language ("" keeps the step silent)
      en: Here is the project list.
      pl: Oto lista projektów.
  - click: role=button[name="New project"]
    narration: { en: Create a new project., pl: Utwórz nowy projekt. }
  - fill: { selector: 'input[name="name"]', value: My Project }
  - press: Enter
  - wait: 1000                    # ms (1-300000, total at most 15 min) or a selector to become visible
  - scroll: { y: 0 }              # or a selector scrolled into view
  - hover: text=Create
  - select: { selector: 'select[name="visibility"]', value: private }
  - click: text=Invite
    subtitles: false              # hide only this step's subtitle cue
```

Screenshots script (`type: screenshots`): same fields minus `narration`, `languages`, `voices`, cards and subtitles; mark each capture with a step:

```yaml
name: project-list
type: screenshots
steps:
  - goto: http://172.17.0.1:3000/projects
  - screenshot: true                                      # whole viewport
  - screenshot: { selector: "#table", annotate: true }    # or fullPage / clip
```

Action reference: `goto`, `click`, `hover`, `fill`, `select`, `press`, `scroll`, `wait`, `screenshot` (screenshots scripts only). Selectors are Playwright strings (CSS, `role=`, `text=`).

### 5.3 Output files

| Script | Output | Naming |
|--------|--------|--------|
| video | one MP4 per language (H.264 + AAC, optional `mov_text` subtitles) | `<name>.<lang>.<YYYYMMDDTHHMMSSZ>.mp4`, one shared timestamp, never overwritten |
| screenshots | PNGs | `<outputDir>/<name>/screenshots/NN.png`, overwritten on rerun so docs can embed stable paths |

## 6. Which path to pick

- **New demo, unknown app, want selectors found for you** → MCP, `/create_demo`.
- **Script exists, UI changed a little** → either; MCP lets Claude patch the failing step, CLI reruns as is.
- **CI / scheduled re-render, no LLM** → CLI.
- **Docs screenshots** → either; `type: screenshots`.
