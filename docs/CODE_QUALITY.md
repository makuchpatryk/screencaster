# Code quality

The rules screencaster is written and reviewed against. A checklist for authors and reviewers, not a scoring system. When two rules pull in different directions, pick the simpler code and say why in the PR.

Precedence: **KISS and YAGNI first** (internal tool, one developer, ≤ 10 videos/month, PRD §9), then the rest. What the product does: [PRD](./PRD.md). How it is structured: [ARCHITECTURE.md](./ARCHITECTURE.md).

| Rule | One line |
|---|---|
| [KISS](#kiss) | Simplest thing that works |
| [YAGNI](#yagni) | Build only what the PRD asks for |
| [DRY](#dry) | One source of truth per piece of knowledge |
| [Separation of concerns](#separation-of-concerns) | Rules, tool wrappers, orchestration and entry points live apart |
| [SOLID](#solid) | Small units with seams where tests need them |
| [Law of Demeter](#law-of-demeter) | Pass flat values, don't reach through structs |
| [Composition over inheritance](#composition-over-inheritance) | Hold collaborators as fields, don't embed to inherit |

## KISS

Prefer the boring solution. Add a dependency or abstraction only when the plain version has become a problem.

- Standard library and OS first: `flock` for the render lock, `os.Rename` to publish, `go:embed` for the schema, `encoding/binary` for the WAV header, `os/exec` for Piper and ffmpeg. The TTS provider is a static `switch` in `wire.TTS`, no registry or plugin loading. `screencaster setup` is the same: a fixed list of five pieces and `apt-get`, no installer script, package manager abstraction or distro detection beyond "apt is on PATH" (decision 77).
- Short, single-purpose functions with early returns. Handle the error, then continue on the happy path.
- Plain structs and slices. No ORM, DI container, plugin system or job framework. `database/sql` with a few queries is enough (ARCHITECTURE §10).
- **Deviation:** `cobra` for the CLI (Decision 53, user choice). It is the only framework allowed; std `flag` would have been enough for one command.
- One long-lived goroutine in the MCP server: the queue worker (ARCHITECTURE §6.2). Everything else is a plain call.

## YAGNI

Build for the PRD, not for what might come.

- Delete code with no caller: unused functions, struct fields, config keys, schema properties.
- Keep PRD §10.3 out: login steps, masking, other formats, cloud TTS, web UI, auto-deletion, CI-triggered renders, a validation-only tool (`get_script_schema` only returns the schema text, decision 96). PNG screenshots are the one image format of a render (decision 72): no JPEG, other sizes, device scale or several annotations per shot. The derivative tools add a GIF (`mp4_to_gif`) and a JPEG (`contact_sheet`) of a finished MP4 (decisions 105, 106); still no animated WebP or APNG, no GIF script key, no several sheets per call.
- Keep PRD §10.2 out: slides between steps, overlays in videos, multi-tenancy (the start and end cards are in, decision 63; overlays are in for screenshots only, decision 74, with fixed colours and placement and no styling options). No hooks "for later" beyond what ARCHITECTURE §15 already names.
- No second TTS engine (the `tts.Engine` seam is ready for one), browser, storage backend or output format. Only languages are open-ended (BR-002).
- `Recorder`, `Shooter`, `Synthesizer`, `Assembler`, `Cards` and `Files` (in `app/renderer`), `Store` (in `app/jobs`) and `Page`/`Session` (in `domain/executor`/`domain/recorder`/`domain/shooter`) exist as test seams, not for swapping Chromium, ffmpeg, SQLite or the disk. No interface without a test seam. **Deviation:** `tts.Engine` is also a deliberate swap seam for the TTS engine (Decision 65, user choice); it is two methods, with a static switch to pick the adapter.
- `setup` supports linux amd64 only and edits no shell profile or config file; no arm64 Piper, macOS, Windows or package-manager packaging (decision 77).
- `check_url` is one guarded GET: no rate limiter, no retries, no cache, no allow-list config (one developer, decision 94).
- No retries, backoff or configurable timeouts. BR-004: one 30 s timeout, then abort. (`setup` has one fixed download timeout and no retry either: a failed piece is fixed by rerunning.)
- No scale design. One worker, one SQLite file, one render at a time (BR-008).

## DRY

Each piece of knowledge has one authoritative place. Two blocks that merely look alike are not duplication.

| Knowledge | Lives in |
|---|---|
| Script format (fields, enums, limits) | `internal/domain/script/script.schema.json`, embedded in `domain/script`. Same text feeds validation and the `get_script_schema` tool |
| Step format (one action key per step and its shape) | `$defs/step` in the schema; `explore_page` takes loose `actions` and checks them with `script.ParseSteps`, so its input schema holds no copy (decision 96) |
| Cross-field script rules (narration per selected language; `screenshot` steps and the video-only fields tied to `type`) | `domain/script`: `Validate`, and `checkType` run by `Parse` so `explore_page` actions are covered too |
| Language selection, override > script > `["en"]` (BR-002) | one function, called by CLI, MCP validation and worker |
| Voice resolution rules (BR-011) | `domain/voices`, over a provider's `Catalog` |
| Built-in voices per language and Piper naming (`.onnx`, language from the name) | `adapters/tts/piper` (`Defaults`) |
| Which TTS provider runs, and its binary and voice paths | `wire.TTS` selects (unset means piper at the install dir); the provider's `providers/<name>/Dockerfile` ENV lines hold the image's paths |
| Native install dir and its layout (`piper/`, `piper/voices/`, `playwright-driver/`, `ms-playwright/`, `setup.json`) | `wire.InstallDir` (the dir) and `app/setup` (`PiperBin`, `VoicesDir`, `DriverDir`, `BrowsersDir`); `setup` writes and render reads through the same functions |
| Piper release and voice pins (version, revision, sha256) | `app/setup/pins.env` (embedded; no pin value is in Go). `LoadPins` layers `--pins-file` files and `SCREENCASTER_*` variables over it; `providers/piper/Dockerfile` ARGs repeat the file (known debt), `pins_test.go` keeps them equal |
| Playwright pins (Node.js, playwright-core, Chromium, headless shell, Playwright's ffmpeg: version/revision + sha256) | `app/setup/pins.env` (same file and layering as Piper's); the root `Dockerfile`'s `playwright` stage ARGs repeat the file (known debt, bumps together), `pins_test.go` keeps them equal; the playwright-go version pin also matches `go.mod`'s require, guarded |
| Docker seccomp profile for the Chromium sandbox | `scripts/seccomp-chromium.json` (the one file); `scripts/screencaster-docker.sh` embeds the same bytes via a heredoc (known debt: a byte copy, not a reference, because the wrapper ships alone), `docker_script_test.go` keeps them byte-equal |
| Step semantics (FR-005) | `domain/executor` (one type switch), shared by render and `explore_page`; a `goto` URL goes through unchanged |
| The URL rule: `goto` and explore's `url` are absolute http(s) (BR-010) | `script.AbsoluteHTTP`, used by `Parse` and the `explore_page` handler |
| Failure shape `{step, lang, action, target, message}` | `domain/failure` (no JSON tags), used by CLI output and MCP tool errors; its stored JSON is a record in `adapters/sqlite`, its tool JSON an output type in `adapters/mcpserver`, both pinned by golden tests |
| Output filename and timestamp format (FR-010) | one function in `app/renderer` |
| PNG names (`NN.png`, width by shot count) | `shooter.ShotName`; `renderer.shotFile` only recognizes them to remove stale ones |
| Annotation drawing (box, arrow, label, dim) | `overlay.js` in `adapters/browser`; the markers' colour and placement live nowhere else |
| Card text and the closing line per language | `domain/card` (`HTML`, `Outro`); the intro/outro text defaults come from `renderer.Prepare`; no card unless set (`renderer.resolveCard`) |
| Subtitle language tag (ISO 639-1 → 639-2/T) | `domain/subtitle.Lang`, over `golang.org/x/text/language` (not a second hand-written table; `adapters/tts/piper.Defaults` already derives a language from the voice name, so a second table would be a second source of the same knowledge) |
| ASS document and style | `domain/subtitle.ASS`, used by nothing else |
| Path base of a demo (output folder, card images) and the per-task layout default | `renderer.Prepare`: the demo's folder, then the inside-the-work-dir check; `renderer.taskOf` is the one place that knows `.screencaster/<task>/schema` |
| Render log wording | `app/renderer` (`Request.Log`); callers only choose where the lines go |
| 30 s timeout, 25 cursor steps, 60 ms/char, 1920×1080, 30 fps | named constants in the owning package |
| Host address seen by the browser (`get_options.hostAddress`) | `adapters/host.HostAddress`, found once in `cmd/screencaster-mcp` and passed down; no other code names `172.17.0.1` or `host.docker.internal` as the host (the prompt and docs give one example) |
| Addresses a check may reach | `domain/netpolicy` (`AllowAddr`, `AllowURL`); the dialer and every redirect hop in `adapters/reach` call it, nothing re-lists ranges |
| Valid `press` key names and the hint aliases | `domain/script/keys.go` (`playwrightKeys`, `keyAliases`); the schema describes them but cannot check them |
| Explicit-wait limits (one wait, per-script total, page waits) | `script.MaxWaitMs`, `script.MaxTotalWaitMs`, `script.DefaultPageWaitMs`, `script.MaxPageWaitMs`, `script.MinIdleMs`; the schema `maximum`s are held equal to them by tests |
| Where a long text is cut at a line (snapshot, visible text, timeout evidence) | `executor.Cut`, called by `explorer` and the page waits |
| The page's visible text and viewport probe | `adapters/browser` (`visibleTextJS`, `viewportShotOptions`); explore and `wait` share them through `executor.Page` |
| Secret-bearing script fields (`storageState`, `httpCredentials`, `extraHTTPHeaders`) and their rules | `domain/script` (`Parse`, `authErrors`, `ParseAuth`): one parser for the script and `explore_page`; the schema has no value-level check on them, so no message echoes a value |
| Audio on/off (override > script > on) | `renderer.resolveAudio`, one function; the job stores the resolved value |
| The frame grid and the cut arithmetic (which frames a skip drops, where later narration moves) | `domain/recorder` (`FrameRate`, `timeline`, `Cut`); the assembler turns the cuts into a filter and recomputes nothing; a test in `wire` keeps `assembler.FPS` equal to `recorder.FrameRate` |
| GIF and contact-sheet ffmpeg lines, their names and ranges | `adapters/assembler/derive.go` (the argv), `app/derive` (`gifName` rule, ranges, `defaultEvery`, the constants `get_options` lists); the publish rule is `renderer.PublishFile`, the path check `renderer.PathInside`, the ffprobe read `probeSeconds` |
| Job statuses and transitions | typed constants in `app/jobs` (`Status.Terminal` says which end a job). Nothing else compares status strings |
| Audience values | `script.Audiences`; a test keeps it equal to the schema enum |
| Task name rule, the reserved task names and the in-work-dir path check | `script.NamePattern` / `ValidName` (a test keeps the pattern equal to the schema's `name.pattern`), `renderer.IsReservedTask` (also used by `Prepare`), `renderer.PathInside` (also under `ScriptPath`); `create_plan` calls all three and repeats none |
| How the real tools are wired (ffmpeg, recorder, cards, file system) | `wire.NewDeps`, called by both mains |

- Derive, don't copy: `get_script_schema` returns the embedded schema, no copy in any description or input schema, `get_options` voices from the directory scan, job `position` from a SQL count.
- Extract on the third occurrence, and only if the copies change for the same reason.
- Guard drift with tests: the example script in the tool description validates, and `explore_page` actions and storageState go through `ParseSteps` and `ParseStorageState`, built-in voice names (`piper.Defaults`) match the files baked into the image, every built-in voice language has a closing line.
- The recorder and explorer both launch Chromium but differ in recording and visuals. Don't merge them. The executor's `Mode{Visuals}` is the one deliberate shared flag (ARCHITECTURE §7).

## Separation of concerns

Layout: ARCHITECTURE §3.

| Package | Job | Must not |
|---|---|---|
| `domain/script` | parse and validate input into typed values | start processes or touch the browser |
| `domain/voices`, `domain/failure` | pure resolution and error types | do I/O, know a provider's file formats or carry JSON tags |
| `domain/card` | build the card page and closing line from text | do I/O, start a process or pick the language to render |
| `domain/subtitle` | build the ASS document and map a language to its ISO 639-2/T tag | do I/O, start a process or pick the language to render |
| `domain/executor` | run one step | decide timing between steps or know about narration |
| `domain/recorder` | run one language's steps, record offsets (BR-003) | publish files, pick output names or launch a browser itself |
| `domain/shooter` | run a screenshots script's steps, name the PNGs, capture at `screenshot` steps | publish files or launch a browser itself |
| `app/renderer` | orchestrate the pipeline (video and screenshots), publish outputs | contain tool flags or SQL, or import a tool package |
| `app/explorer` | explore one page | enqueue, record video or take the render lock |
| `app/reach` | `check_url`: refuse by policy, then ask the `Prober` | open a socket or import `net/http` |
| `domain/netpolicy` | which addresses and URLs a check may reach | resolve a name or open a socket |
| `adapters/reach` | the one guarded GET (no proxy, dial-time and redirect checks) | decide what is allowed (that is `netpolicy`) |
| `app/jobs` | job shape, statuses, the single worker | open SQLite or import MCP SDK types |
| `app/setup` | check and install the native tools through ports; the pins | import a tool package, or be called by `render` |
| `app/wire` | composition root: pick the TTS provider, map ports onto adapters | contain rules or render logic |
| `adapters/tts/piper`, `adapters/assembler`, `adapters/browser` | wrap one external tool each (`adapters/tts/wav` reads a clip's length) | know about jobs, language policy or the queue |
| `adapters/sqlite` | the jobs table and its stored JSON | import MCP SDK types or decide job transitions |
| `adapters/mcpserver` | MCP tools and prompt, map errors to tool errors | contain render logic or SQL |
| `adapters/download`, `adapters/apt`, `adapters/host` | sha256-checked HTTP fetch and tar.gz/zip extract; `apt-get install ffmpeg`; root, architecture and PATH lookups, and the host address (`HostAddress`) | know the pins, the install layout or what `setup` is for |
| `adapters/apparmor` | write and load the Chromium userns AppArmor profile (setup only) | know the pins, the install layout or what `setup` is for |
| `adapters/lock`, `adapters/osfs` | flock wrapper; the real file system | know why they are used |
| `cmd/screencaster` | parse args, print progress, map result to exit code | contain render logic or wire tools |
| `cmd/screencaster-mcp` | open the store, start the worker and the server | contain render logic or wire tools |

Hard rules (ARCHITECTURE §3, enforced by depguard):
- `domain` imports nothing from `app`, `adapters` or `cmd`; `app` (except `app/wire`) imports no adapter.
- Only `adapters/tts/piper`, `adapters/assembler`, `adapters/browser`, `adapters/apt`, `adapters/apparmor` and `adapters/host` call `os/exec`; only `adapters/browser` calls playwright-go (launch, sandboxed, and `InstallDeps` — no `playwright.Install`, security audit H2); only `adapters/download` (used by `setup`) and `adapters/reach` (`check_url`) make HTTP calls; only `adapters/sqlite` opens SQLite; only `adapters/mcpserver` and `cmd/screencaster-mcp` use the MCP SDK.
- `cmd/screencaster` imports neither the MCP server nor the job store.
- Domain rules (validation, language and voice resolution) live in `domain`, never in `main` or a handler.
- Paths (`outputDir`, card images) come from the demo script via `renderer.Plan` (the `explore_page` handler gets them from its input) and are passed down. No package reads env vars or the working directory itself; `main` passes `os.Getenv` and the working directory to `wire.TTS` and `wire.InstallDir`. **Deviation:** `wire.launcher` reads `PLAYWRIGHT_DRIVER_PATH` and `PLAYWRIGHT_BROWSERS_PATH` and sets the latter, because the driver process reads it from this process's environment and both mains and the explorer launch browsers (decision 77).
- `screencaster-mcp` never writes to stdout except protocol frames. Logs go to stderr (ARCHITECTURE §12).

## SOLID

Applied to packages, functions and small structs.

**Single responsibility.** A TTS adapter turns text into a WAV plus duration. `assembler` turns recording and clips into an MP4. `executor` runs a step. `recorder` decides when the next step starts. If a unit needs "and" to describe it, split it.

**Open/closed.** Extend by data or table entry, not by editing working code.
- New language = voice file in `/work/voices`, no code (FR-018).
- New TTS provider = one adapter package, one `wire.TTS` case, one image layer (ARCHITECTURE §15).
- New step action = schema property under `$defs/step`, one action type in `domain/script`, one case in the executor's type switch. **Exception:** `screenshot` is handled by `domain/shooter`, not the executor, because a capture needs an output path and a counter and the executor runs one step without files (decision 75); validation keeps it out of the executor.
- New failure kind = a constructor for the shared `Failure`, not a new path through CLI and MCP.

**Liskov substitution.** Fakes of `Recorder`, `Synthesizer`, `Assembler`, `Cards` and `Session` return the same error types, respect `ctx` cancellation and leave no files behind, like the real ones. The executor behaves identically in both modes except visuals, so an explore selector works in a render (FR-017 AC3).

**Interface segregation.** Interfaces are small and declared by the consumer (`renderer` declares the 1–3 methods it needs). Functions take what they use: `voices.Resolve(langs, scriptVoices, catalog)` takes maps and a catalog, not the whole `Script`.

**Dependency inversion.** `renderer` depends on interfaces, unit tests pass fakes. Time and run IDs are injected so tests get deterministic filenames. Wrappers take binary and voice paths as constructor arguments; the TTS provider comes from `wire.TTS(os.Getenv, ...)` with `getenv` injected. Wire by hand in `app/wire`, the one composition root.

## Law of Demeter

- Validation produces a `Plan` (languages, voice per language, steps, paths). The pipeline uses it, not the script file and the voice directory again.
- Pass exactly what a function needs: `Synthesize(ctx, voice, text, outPath)`, not the step and the plan.
- Let a function answer the question: `queue.Position(id)`, not the caller counting rows.
- No chains like `job.Result.Outputs[0].Meta.Path`. Add an accessor or flatten the type.
- Callers never parse Piper or ffmpeg output. A TTS adapter returns a duration, `assembler` returns a path. Tool stderr appears only inside a `Failure` message.
- A short flat field path on a plain data struct (`plan.Voices[lang]`) is fine.

## Composition over inheritance

Go has no inheritance. The rule is about not rebuilding it.

- Hold collaborators as named fields: `renderer.Deps{TTS, Rec, Asm}`.
- `Render` calls small functions (`Prepare`, `renderLanguage`, `publish`). CLI and MCP both call the same `renderer.Render` (ARCHITECTURE §4).
- Don't embed a struct just to inherit its methods. Embedding is fine for plumbing like `sync.Mutex` in a private struct, never for domain types or across packages.
- No "base" type customised through overridden hooks.
- No long boolean-flag lists making one function impersonate several.

## Working agreements

- **Context.** Anything that blocks or spawns a process takes `ctx` first. Cancellation must close the browser and delete temp files (FR-008).
- **Errors.** Return, don't panic. Wrap with `%w`. Step, TTS and assembly failures become `failure.Failure` before leaving `app`. Use `errors.Is/As`, never match message text. Messages the PRD specifies (`outputDir must stay inside the working directory: ../out`, `job not found: <id>`, `tts failed at step <n> (<lang>): …`) are reproduced exactly.
- **Fail early.** Validate script, narration, voices and storageState before starting a browser or Piper (FR-002, BR-011).
- **Cleanup.** Temp files go under `.screencaster/tmp/<runId>/` and are removed with `defer` on success and abort. Write to `outputDir` only in the final publish step. Never open an existing output for writing (BR-006).
- **Subprocesses.** `exec.CommandContext`, stdout and stderr captured, never inherited. Keep the last lines of stderr for error messages.
- **Determinism.** No LLM calls, nothing random in anything that affects output, no HTTP client on the render path (BR-001, NFR-003); the HTTP clients, `adapters/download` (only `setup`) and `adapters/reach` (only the `check_url` tool, never a render), are the two named exceptions.
- **API surface.** Everything lives under `internal/`, so nothing is importable from outside the module. Inside it, keep exported names few and documented.
- **Comments.** Explain why, not what. Non-obvious choices (t0 after the sync marker, forced 30 fps) get one comment pointing to the ARCHITECTURE section or decision number.
- **Tests.** Table-driven, one behaviour per case, names state the rule (`TestLanguages_overrideBeatsScript`). Reference the BR/FR when a test enforces one.

## Enforcement

CI is as specified in PRD §18. `make lint`, `make vet` and `make test` run the same checks locally in the dev image.

| Check | Guards |
|---|---|
| `golangci-lint` (with a `depguard` rule for the import boundaries above) | unused code, error handling, boundary rules |
| `go test ./...` in the one module | domain and use-case rules (resolution, validation, timing math), queue order and recovery, schema accepts the example script and rejects invalid samples |
| `make e2e` in the dev image (CI `e2e` job and local, Decision 68) | ffprobe (h264, 1920×1080, 30 fps, aac), drift, NFR-001 ratio, explore selector reused in a render, screenshot sizes and annotation pixels |
| `make image` + `make image-check` (CI `image` job) | base and provider image build, built-in voices (names from `piper.Defaults`, checked by `providers/piper/image-check.sh`) present |
| `make e2e-runtime` (local) | the image's own binary, Chromium, Piper and ffmpeg render a video and take screenshots |

Everything not in this table is a review point.

## Review checklist

1. **KISS**: simpler way? Does the standard library or OS already do it?
2. **YAGNI**: does every line serve a current PRD requirement?
3. **DRY**: is any knowledge now in two places?
4. **Separation**: right package? Did a rule leak into `main`, a handler or a wrapper?
5. **SOLID**: one reason to change? Small interface? Testable without Chromium, Piper or ffmpeg?
6. **Demeter**: reaching through structs?
7. **Composition**: embedding to inherit?
8. **Safety**: `ctx` passed, errors wrapped, temp files cleaned on every path, nothing on stdout in the MCP binary, no existing output touched.
9. **Proof**: tests for the logic, lint clean, e2e green if the pipeline changed.

## Known debt

- The default Piper pins (version, sha256, voices revision and four voice sha256 values) live in `app/setup/pins.env` and in the `ARG`s of `providers/piper/Dockerfile`. `pins_test.go` fails when they differ, so bump both together. (A native user can override every pin with `--pins-file` or the environment without a rebuild.) Fix: have the Dockerfile build stage read `pins.env` (its build context is only `providers/piper` today). Fix: have the Dockerfile fetch through the Go pins, or generate one from the other.
- `PLAYWRIGHT_GO_VERSION` (now a global ARG before the first `FROM`, read by the `playwright` stage) repeats the playwright-go version in the root `go.mod`; `pins_test.go`'s `TestPins_playwrightGoVersionMatchesGoMod` now guards it (previously an unguarded comment). Bump both together.
- The playwright-go module path is `github.com/mxschmitt/playwright-go`, the one its `go.mod` declares (Decision 66). Re-check on every bump that it has not moved to `playwright-community`.
- golangci-lint is pinned to v2.12.0 in two places: `Dockerfile` and `.github/workflows/ci.yml`. It builds fine on the current Go 1.26.10; bump both together if a future golangci-lint release needs it.
- Action SHAs (`ci.yml`, `release.yml`) and base-image digests (both Dockerfiles) are pinned snapshots (security audit M6), not auto-updating refs: nothing re-resolves them. Bump periodically by hand, or add Dependabot/Renovate (explicitly out of this plan's scope).
- The manual Playwright install (Decision 82) tracks Playwright's own on-disk layout (driver dir shape, `browsers.json`, the `coreBundle.js` patch, marker files) by hand in both `app/setup/setup.go` and the Dockerfile's `playwright` stage; a Playwright release that changes any of these needs both updated together, with no guard test beyond the pin-equality ones.
- Chromium's apt system dependencies (`install-deps`) and ffmpeg's apt package are unpinned: whatever the distro's mirror serves at install/build time. Pinning them has no equivalent of Playwright's or Piper's fixed-URL + sha256 pins to check against (explicitly out of this plan's scope).
- Sync marker drift (Decision 80, ARCHITECTURE §17.1): narration is placed `narrationLag` = 70 ms after its step starts. The value was taken from 6 earlier renders (11–134 ms), not from a 20-run calibration; 5 renders then gave −13 to 80 ms, and the 20-of-20 run was not done. The 80 ms maximum leaves 20 ms to `maxDrift` (±100 ms, FR-007), so a slower CI machine can still flake. `goto` (waits for the load) is not measured or covered by the gate. Calibrate over 20 runs, then confirm the CI `e2e` job; the bound stays ±100 ms.
- The CI `e2e` job has no Docker layer cache: buildx's cache needs a driver that cannot see the locally built `screencaster-dev-base`. Every run builds both images. Add a registry-backed cache if the minutes hurt.
- `synthesizeAll` has pool machinery (semaphore, lowest-failure tracking) that `ttsWorkers = 1` never uses (Decision 71). It is a KISS/YAGNI cost kept for a longer script that may show the 1.3× speedup; delete it if none does.
- `playwrightKeys` follows the pinned Playwright driver's US keyboard layout (Decision 91); refresh it together with the playwright-core pin in `pins.env`. One character is always accepted here, though the driver only knows US-layout characters, so such a letter fails at press time.
- `wait_for_render` polls the job row every 250 ms (decision 99). Replace it with a broadcast from the worker only if the polling shows up in a profile.
- `explore_page` may overlap a render (Decision 44). If timing jitters, add one shared browser semaphore at the launch point.
- `modernc.org/sqlite` is pinned to v1.50.0 in `go.mod`. Go moved to 1.26.10 in this work (and to 1.26.11 for GO-2026-6859) (security audit H1), so v1.60+ now builds too, but bumping it was explicitly out of this plan's scope; it remains a straightforward follow-up.
- The `>> nth=<i>` suffix from `explore_page` assumes the matches appear in the snapshot in DOM order. It holds for ordinary pages; a page that reorders elements visually only is not covered.
- A screenshots run needs a TTS provider configured: `cmd/screencaster` calls `wire.TTS` when a render starts and `screencaster-mcp` at startup, though screenshots never synthesize. Both images always set one. Splitting `NewDeps` so a screenshots-only run needs none was left out as scope creep.
- Publishing screenshots overwrites by design (decision 73), so a move that fails part-way leaves a folder with a mix of new and old shots; the error names the file that failed. Rerunning fixes it.
- An MCP job snapshots only its YAML (`jobs.script`). Card images and anything else the demo points at are read again when the job runs, so editing them while a job waits does change that job.
