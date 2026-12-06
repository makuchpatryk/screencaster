# Video derivatives: GIF and contact sheet — Implementation Plan

## Summary

Two new MCP tools work on an MP4 that is already rendered: `mp4_to_gif` (GitHub #25) makes a palette-based GIF of it, and `contact_sheet` (GitHub #17) tiles frames sampled every N seconds into one small JPEG with their timestamps. An agent uses the contact sheet to check the layout and the flow of a render in image tokens instead of watching the video. Neither changes the render pipeline or the script schema. Both are synchronous tool calls, not queued jobs, and both take the render lock without waiting, so one ffmpeg runs at a time (BR-008). The base is `main` at `e8879b5` (clean working tree, no unmerged branch). Sibling specs from the same planning session (`render-job-control`, `silent-video-and-skip`, `video-derivatives`, `http-auth`) also add FR and decision numbers: this spec writes "FR-A/FR-B" and "D1–D3"; the implementer takes the next free numbers after the last FR in PRD §12 and the last row of PRD §20 / ARCHITECTURE §16 at implementation time (today: FR-025, decision 97) and bumps the PRD/ARCHITECTURE version by one minor step. Closes #25, closes #17. Both tools land in one new use-case package, `internal/app/derive`, behind one `Encoder` port that `adapters/assembler` implements.

## Success Criteria

- `mp4_to_gif` on a rendered demo (for example `output/demo.en.<ts>.mp4`) writes `demo.en.<ts>.gif` next to it. `ffprobe` reports a GIF with no audio or subtitle stream, and `-loop 0` is set. Defaults are 800 px wide, 8 fps, 64 colors (FR-A).
- `contact_sheet` on a 40 s MP4 with defaults (`every` 5, 480 px per frame, 4 columns) writes `<mp4 name>.sheet.jpg` with 8 frames in 2 rows, returns `timestamps` `[0, 5, …, 35]`, and the JPEG is 4 × 480 px wide; on the 116 s demo from #25 with defaults the interval widens to 9.7 s and the sheet has 12 frames (FR-B).
- Each tool refuses without writing anything when: the output exists (BR-006); the GIF is over `maxSizeMB` (the produced file is deleted); the video is outside the working directory (same error as `render_video`); the frame count is over 12; or a render holds the lock (`another render is running`). A failure never leaves a partial file in the project folder.
- Both ffmpeg argv lists are pinned by golden tests in `internal/adapters/assembler/derive_test.go`, in the style of `TestBuildArgs_golden`. `get_options` lists the GIF and contact-sheet defaults, read from the same constants the tools use.
- `make lint`, `make vet` and `make test` are clean. `tools/list` shows 10 tools.

## Scope & Constraints

- **In scope:**
  - MCP tool `mp4_to_gif` (FR-A): `video`, `width`, `fps`, `colors`, `maxSizeMB`, `start`, `end`.
  - MCP tool `contact_sheet` (FR-B): `video`, `every`, `width`, `cols`.
  - New use-case package `internal/app/derive` with the `Encoder` port and the shared validation, naming, timeout and lock code.
  - ffmpeg and ffprobe wrappers in `internal/adapters/assembler/derive.go`; `Assemble`'s ffprobe call moves into a shared helper.
  - Export of `renderer.PublishFile` so the publish rule (no overwrite, rename into place) exists once.
  - `get_options` gains a `derivatives` object with the defaults.
  - Docs: PRD (FR-A, FR-B, §10.1, decisions D1–D3), ARCHITECTURE (§3, §6.2, §6.3, §11, §16), CODE_QUALITY (YAGNI formats bullet, DRY table), README (MCP section).
- **Out of scope:**
  - Animated WebP and APNG (the GIF is the only animated format).
  - A `script` key or any change to `script.schema.json`, `render_video` or the render pipeline.
  - Per-language logic, intro/outro special-casing: the tools take any MP4.
  - A CLI command for these tools (MCP only; the CLI can call them later without a change to the package).
  - Queueing these tools as jobs, or a `get_render_status` kind for them.
  - Audio in the GIF; subtitle streams; burning captions into the sheet.
  - Several sheets per call, or a sheet that spans more than the 12-frame cap.
- **Hard constraints:**
  - BR-001: the same input MP4 and parameters give the same bytes (no timestamps, random names or wall-clock in the file; the palette is deterministic).
  - BR-006: no existing file is opened for writing or overwritten; a cut GIF at a new range needs the old GIF removed first (the name has no range in it).
  - BR-008: one ffmpeg at a time, shared with renders through the render lock.
  - NFR-003: local ffmpeg only, no network.
  - Stdio hygiene: every ffmpeg and ffprobe run captures stdout and stderr (`run` in `adapters/assembler`); `-nostdin` on every call.
  - Depguard: `app/derive` imports no adapter, no `os/exec`; only `adapters/assembler` runs ffmpeg (`exec-only-in-wrappers`).
  - Path rule: `video` goes through `renderer.PathInside` (symlinks resolved, M3, decision 84), the same check as `render_video`'s script path.
- **Trade-offs:**
  - Synchronous and fail-fast over queued: a GIF or sheet of a short demo takes seconds, and a queue adds a job row, a status field and a worker wait for no gain. The price is that a long encode holds one MCP call open.
  - Fail-fast lock over a waiting lock: the tool call must not block for a whole render (minutes) while holding the MCP connection; the agent retries.
  - Defaults that always work over a fixed default interval (user decision): with no `every`, the interval is `max(5 s, duration/12)` rounded up to 0.1 s, so any length fits the 12-frame cap; the returned `timestamps` show the interval used. An explicit `every` is never changed: over the cap it is refused, naming the `every` that fits.
  - Encode into `.screencaster/tmp/derive/` and rename into place, over writing next to the MP4 directly: a killed process leaves nothing in the project folder, because `RemoveStaleTemp` empties `tmp/` at the next MCP start.

## Architecture & Design

### High-Level Flow

```
MCP client ── mp4_to_gif / contact_sheet ──► adapters/mcpserver/derive.go   (decode, call, map errors; no ffmpeg)
                                                  │
                                                  ▼
                                    app/derive.Service
                                      1. validate numbers (pure: ranges, start<end, cols*width<=4096)
                                      2. renderer.PathInside(files, WorkDir, "video", p)  + .mp4 suffix + regular file
                                      3. Lock() ─ lock.TryAcquire(render.lock) ─ ErrHeld → ErrBusy ("another render is running")
                                      4. Enc.Duration(video)          (ffprobe)
                                      5. validate against duration (pure: end<=dur, frames<=12)
                                      6. Lstat(out) exists → "output already exists: <rel>"
                                      7. Enc.GIF / Enc.Sheet → .screencaster/tmp/derive/<name>
                                      8. size check (GIF only) → remove tmp, error
                                      9. renderer.PublishFile(tmp, out)  (Lstat + Rename; EXDEV copy)
                                     10. unlock (defer), tmp removed on every error path
                                                  │
                                                  ▼
                              adapters/assembler.FFmpeg  (Duration / GIF / Sheet; run() captures output)
                                                  │
                                              wire.Derive maps the port field by field
```

### Key Changes

- **`internal/adapters/assembler/assembler.go`**: extract `probeSeconds(ctx, probe, path) (float64, error)` from the ffprobe block of `Assemble`. `Assemble` and the new `FFmpeg.Duration(ctx, video string) (time.Duration, error)` both call it (DRY; `Assemble`'s behaviour and its tests stay the same).
- **`internal/adapters/assembler/derive.go`** (new): the two ffmpeg wrappers, each split into a pure argv builder for the golden test:
  - `type GIFInput struct { Video, Out string; Start, Length time.Duration; Width, FPS, Colors int }`. `Length` 0 means to the end.
  - `func (f FFmpeg) GIF(ctx context.Context, in GIFInput) error` runs `buildGIFArgs(in)`.
  - `type SheetInput struct { Video, Out string; Every time.Duration; Width, Cols, Rows int }`.
  - `func (f FFmpeg) Sheet(ctx context.Context, in SheetInput) error` runs `buildSheetArgs(in)`.
  - Both return `*Error` with the stderr tail on failure, as `Assemble` does, and `ctx.Err()` on cancel.
- **`internal/app/derive/derive.go`** (new; one package for both tools, see Alternatives):
  - Port: `type Encoder interface { Duration(ctx, video string) (time.Duration, error); GIF(ctx, GIFRequest) error; Sheet(ctx, SheetRequest) error }`. Its request types repeat the wrapper's fields on purpose; `wire` maps them (ARCHITECTURE §3, the same pattern as `renderer`).
  - `var ErrBusy = errors.New("another render is running")`, returned by the `Locker` port when the lock is held.
  - `type Locker func() (release func(), err error)`, a closure over `lock.TryAcquire` supplied by `wire`.
  - `type Service struct { WorkDir, TmpDir string; Files renderer.Files; Enc Encoder; Lock Locker }`. `TmpDir` is `.screencaster/tmp/derive`.
  - `type GIFRequest struct { Video string; Width, FPS, Colors *int; MaxSizeMB *float64; Start, End *float64 }`; `Result { Path string; Bytes int64 }` with `Path` absolute.
  - `type SheetRequest struct { Video string; Every *float64; Width, Cols *int }`; `SheetResult { Path string; Frames int; Timestamps []float64 }`.
  - `func (s Service) GIF(ctx, req GIFRequest) (Result, error)` and `func (s Service) Sheet(ctx, req SheetRequest) (SheetResult, error)`. Both run steps 1–10 above, with one `encodeTimeout = 5 * time.Minute` (`context.WithTimeout`) around the encode and probe.
  - Pure helpers (unit-tested with no fakes): `checkGIF(req, dur) (gifOpts, error)`, `checkSheet(req, dur) (sheetOpts, error)`, `sampleTimes(dur, every) []float64` (`0, every, 2·every, …` below `dur`), `gifName(video)` (stem + `.gif`), `sheetName(video)` (base + `.sheet.jpg`).
  - Defaults, exported for `get_options` (one source of truth, DRY):
    - GIF: `DefaultGIF = {Width: 800, FPS: 8, Colors: 64}`.
    - Contact sheet: `DefaultSheet = {Every: 5, Width: 480, Cols: 4}`; `Every` is the minimum default interval: `defaultEvery(dur) = max(5 s, ceil(dur/12 to 0.1 s))` (pure helper, unit-tested), used only when the request has no `every`.
    - Caps: `MaxFrames = 12`, `MaxSheetWidth = 4096`.
  - Ranges: GIF width 16–1920, fps 1–30, colors 2–256, `maxSizeMB` > 0, `start` ≥ 0, `end` > `start`, `end` ≤ duration, `start` < duration. Sheet: `every` 0.5–600 s, width 160–960, cols 1–6, `cols*width` ≤ 4096, frames = `ceil(dur/every)` ≤ 12.
  - Error wording follows the existing messages, for example `width must be between 16 and 1920: 5`, `end must be after start: 3`, `video must be an .mp4 file: x.gif`, `contact sheet would have 14 frames, over the 12 cap: raise every to at least 4.2 s`.
- **`internal/app/renderer/publish.go`**: add the exported `PublishFile(files Files, src, dst string) error` that does the existing `Lstat` check (`output already exists: <dst>`) and then `move`. The existing `publish` keeps its check-all-first loop and calls `move` as before. No other change to the render path.
- **`internal/app/wire/derive.go`** (new): `func Derive(files renderer.Files, state string) derive.Service` builds `Service{WorkDir: filepath.Dir(state), TmpDir: state/tmp/derive, Files, Enc: derivePort{ffmpeg: assembler.FFmpeg{Bin: ffmpegBin, Probe: ffprobeBin}}, Lock: ...}`. The `Lock` closure calls `lock.TryAcquire(state/render.lock)` and maps `lock.ErrHeld` to `derive.ErrBusy`, like `assemblerPort` maps `ErrNoMarker`. `derivePort` maps the request fields field by field. `derive_test.go` checks the field mapping and the `ErrHeld` → `ErrBusy` mapping; it runs `derivePort` over fake ffmpeg and ffprobe scripts, as `assembler_test.go` does.
- **`internal/adapters/mcpserver/derive.go`** (new): input structs with `jsonschema` descriptions; `mp4ToGIF` and `contactSheet` handlers that call the service and map its result to output structs (`path` through `relativeOutput`, as `get_render_status` does). No ffmpeg, no lock, no path logic here. Descriptions in `server.go`'s `New`, next to the others.
- **`internal/adapters/mcpserver/server.go`**:
  - `Deps` gets `Derive derive.Service`.
  - `New` registers `mp4_to_gif` and `contact_sheet` and changes the comment "eight tools" to "ten tools".
  - `optionsOut` gets `Derivatives derivativesOut` with `gif` (`width`, `fps`, `colors`, `maxSizeMB: null`) and `contactSheet` (`every`, `width`, `cols`, `maxFrames`), filled from `derive.DefaultGIF`, `derive.DefaultSheet`, `derive.MaxFrames`.
- **`cmd/screencaster-mcp/main.go`**: pass `Derive: wire.Derive(osfs.FS{}, state)` into `mcpserver.Deps`. The temp folder is cleaned by the existing `sqlite.RemoveStaleTemp` call at start (`tmp/` is removed except under a held lock), so a killed encode leaves nothing behind.
- **Dependencies**: none new. ffmpeg and ffprobe are already in the image (`pins.env` untouched). No `go.mod` change.

**Tool descriptions (draft, final wording at implementation):**

- `mp4_to_gif`: "Make an animated GIF of a rendered MP4 (no audio, subtitles dropped). `video` is the MP4's path relative to the project directory. Defaults: width 800 px, 8 fps, 64 colors; `start` and `end` in seconds cut a segment. `maxSizeMB` fails the call, and deletes the GIF, when the result is bigger: lower `fps`, `width` or `colors` and try again. The GIF is written next to the MP4 as `<name>.gif`; an existing file is never overwritten. Returns the path relative to the project directory and the size in bytes."
- `contact_sheet`: "Tile frames of a rendered MP4 into one small JPEG to check its layout and flow. `video` is the MP4's path relative to the project directory. One frame every `every` seconds (default: 5, widened to duration/12 for videos over 60 s so the sheet fits), each `width` px wide (default 480), `cols` per row (default 4); at most 12 frames, so `every` must be at least duration/12. Written next to the MP4 as `<name>.sheet.jpg`; an existing file is never overwritten. Returns the path relative to the project directory, the frame count and the timestamp in seconds of each frame."

**Tool inputs:**

- `mp4_to_gif`: `{ video: string, width?: int, fps?: int, colors?: int, maxSizeMB?: number, start?: number, end?: number }`.
- `contact_sheet`: `{ video: string, every?: number, width?: int, cols?: int }`.

**Tool outputs:**

- `mp4_to_gif`: `{ path: string, bytes: int }`.
- `contact_sheet`: `{ path: string, frames: int, timestamps: number[] }`.

**ffmpeg argv (the golden targets):**

GIF, with no cut (`Start` and `Length` zero):

```
ffmpeg -hide_banner -nostdin -loglevel error -y -i <video> \
  -filter_complex "[0:v]fps=8,scale=800:-1:flags=lanczos,split[s0][s1];[s0]palettegen=max_colors=64:stats_mode=diff[p];[s1][p]paletteuse=dither=none:diff_mode=rectangle" \
  -an -sn -loop 0 <out>
```

With a cut, `-ss <start> -t <length>` go before `-i`. The `[0:v]` label is added to the spec's filter string, which has no input label, because `-filter_complex` needs one. The filter is one ffmpeg process: `split` feeds `palettegen`, which feeds `paletteuse`, so the palette sees the whole clip before any frame is encoded. The spec's "two-pass" is that palette idea, not two runs.

Contact sheet:

```
ffmpeg -hide_banner -nostdin -loglevel error -y -i <video> \
  -vf "fps=1/<every>,scale=<width>:-2,tile=<cols>x<rows>" \
  -frames:v 1 -f image2 -c:v mjpeg -q:v 3 <out>
```

`<rows>` = `ceil(frames / cols)`. `<out>` is the temp name, `<dir>/<name>.sheet.jpg` inside `TmpDir`. The JPEG extension is kept so the file reads as a JPEG if someone opens it from `tmp/`.

**Flow of one call (both tools share it).** The steps are in the diagram above. The order matters: validation that needs no I/O runs first (cheap errors without a lock); the path check and lock come next; duration (ffprobe) comes after the lock, because ffprobe is also a process; the exists check comes last, just before the encode, so a late error never follows a file that was already created.

### Fit with Project Docs

- **PRD**:
  - Implements BR-001 (deterministic outputs), BR-006 (no overwrite; the stable name rule), BR-008 (lock, one ffmpeg at a time), NFR-003 (local ffmpeg only).
  - New FR-A `mp4_to_gif` and FR-B `contact_sheet`. Each has Input, Output, Edge cases and Acceptance criteria in the house format.
  - Decisions log D1 (synchronous derivatives under the render lock, fail-fast), D2 (contact sheet: one JPEG, 12-frame cap; a missing `every` widens to `max(5 s, duration/12)`, an explicit one over the cap is refused; timestamps from the sample times), D3 (one `app/derive` package with an `Encoder` port; defaults exported for `get_options`).
  - §10.1 MVP: one bullet for the two tools (they are in scope, not post-MVP). §10.3 is not changed; animated WebP and APNG stay out and are named in FR-A's description.
  - FR-016 acceptance criteria name four tools as examples. Leave them unchanged (not a complete list).
  - No rule is bent.
- **ARCHITECTURE.md**:
  - §3 module view: add `derive/` under `app/` (FR-A, FR-B); add `derive.go` to `adapters/assembler` and the two tool numbers to the `mcpserver` row.
  - §3 dependency rules: list `Encoder`, `Locker` among the ports of `app/derive`.
  - §6.2: add `mp4_to_gif` and `contact_sheet` to the MCP server goroutine's row: they run on the request goroutine, not through the queue.
  - §6.3: add that the derivative tools take the render lock without waiting, like the CLI, and fail with `another render is running`.
  - §11 file layout: `.screencaster/tmp/derive/` holds an in-progress derivative.
  - §16: decisions D1–D3 with the same content as the PRD log.
- **CODE_QUALITY.md**:
  - KISS: one package for two tools, no queue, no new dependency. The wrapper does one ffmpeg call per tool.
  - YAGNI: the "PNG screenshots are the one format in" bullet gets one sentence: GIF (`mp4_to_gif`) and JPEG (`contact_sheet`) are the derivative formats (decisions D1, D2); still no WebP, APNG, other sizes or several sheets per call.
  - DRY: the table gets two rows. (1) Derivative argv and naming: `adapters/assembler/derive.go` and `app/derive` (`gifName`, `sheetName`). (2) Publish rule: `renderer.PublishFile`, used by renders and derivatives. The path check is `renderer.PathInside`, reused, not copied. The ffprobe call is `probeSeconds`, used by `Assemble` and `Duration`.
  - Separation: `mcpserver` maps only; `app/derive` decides; `assembler` runs processes.
  - SOLID / test seams: `Encoder`, `Locker` and `renderer.Files` are seams for unit tests with fakes. No seam for `derive` itself.
  - Composition: `Service` holds its collaborators as fields.
- **Docs to update**: PRD (§10.1, §12 FR-A/FR-B, §20 decisions D1–D3), ARCHITECTURE (§3, §6.2, §6.3, §11, §16), CODE_QUALITY (YAGNI, DRY table), README (MCP section: one paragraph listing the two tools and the derivative naming).

### Alternative Approaches Considered

**A. Where the code lives**

- Option A: one package `internal/app/derive` with both tools, the port, the pure rules, the lock and the publish (chosen). Pros: one place for shared code (lock, path check, naming, timeout, tmp dir); the rules are testable with no fakes. Cons: the package holds a few pure rules beside I/O; `app` is not a pure rules package.
- Option B: a domain package (`internal/domain/derive`) for the ranges, timestamps and naming, plus `app/derive` for orchestration. Pros: matches `domain/card` and `domain/subtitle`. Cons: two packages for about 80 lines, with the rules having no caller outside the use case (YAGNI). Rejected.
- Option C: put both tools in `app/renderer`. Pros: the publish helpers are already there. Cons: the spec says the render pipeline does not change; the renderer's ports are for renders; the file grows the render's concern. Rejected.

**B. Queue or synchronous**

- Option A: synchronous tool call (chosen). Pros: the agent gets the path and the error in one call; no job row, no status shape change. Cons: a long encode holds the MCP call; the client's own timeout applies.
- Option B: queued like `render_video`, polled with `get_render_status`. Pros: no client timeout issue; uses the FIFO. Cons: a new job kind (the jobs table has no kind column; decision 75 avoided one) or a second status shape; the derivative waits behind a render for minutes. Rejected for a few seconds of work.

**C. Lock: fail fast or wait**

- Option A: `TryAcquire`, fail with `another render is running` (chosen). Pros: never blocks the call for a render's length; matches the CLI (ARCHITECTURE §6.3). Cons: the agent retries.
- Option B: a blocking `Acquire` with the call's context, like the worker. Pros: no retry for the agent. Cons: a tool call can wait minutes while holding the connection. Rejected.
- Option C: no lock. Pros: simplest. Cons: an ffmpeg running next to a render slows NFR-001's render time, and BR-008 says one render at a time. Rejected.

**D. Contact sheet over the frame cap**

- Option A: always refuse over the cap, naming the `every` that fits. Pros: the sheet never samples another interval than the default. Cons: defaults fail for every video over 60 s (the 116 s demo of #25). Rejected (user decision).
- Option B: widen only the default: no `every` → `max(5 s, duration/12)`; an explicit `every` over the cap is refused with the one that fits (chosen, user decision). Pros: defaults work for any length; an explicit request is never changed; `timestamps` show the interval used. Cons: the default interval depends on the duration.
- Option C: widen an explicit `every` too. Rejected: an agent checking timing would get another interval than it asked for.
- Option C: raise the cap (for example 24). Pros: fewer refusals. Cons: image tokens grow; the cap exists for the agent's budget. Rejected for now; the constant is one line if it is wrong in practice.

**E. Contact sheet composition**

- Option A: ffmpeg `fps` + `scale` + `tile` in one run (chosen). Pros: one process, uses the existing wrapper, no image library. Cons: partial last row and frame count must be checked (Risks).
- Option B: extract each frame to a file, then compose in Go with `image/jpeg`. Pros: exact control of the partial row. Cons: more code, more temp files, a second image path. Rejected (KISS).

**F. Temp location**

- Option A: `.screencaster/tmp/derive/`, then rename into place (chosen). Pros: a killed process is cleaned at next start by the existing `RemoveStaleTemp`; the rename is atomic in one folder. Cons: a rename across mounts falls back to the copy path in `PublishFile` (already handled).
- Option B: encode straight to the final name, delete on failure. Pros: no rename. Cons: a SIGKILL leaves a partial file that blocks the name (BR-006). Rejected.

**G. Output name**

- Option A: `<stem>.gif` and `<name>.sheet.jpg`, fixed names, refuse on existence (chosen, as the spec says). Pros: stable, follows BR-006. Cons: a second GIF of another range needs the first removed.
- Option B: a range or a suffix in the name. Pros: no collision. Cons: a naming rule of its own; the spec names the file. Rejected for now (see Open Questions).

## Implementation Steps

1. [x] `internal/adapters/assembler/assembler.go`: extract `probeSeconds(ctx, probe, path) (float64, error)` from the ffprobe block of `Assemble`; add `func (f FFmpeg) Duration(ctx context.Context, video string) (time.Duration, error)` that calls it; `Assemble` keeps its result and error wording
2. [x] `internal/adapters/assembler/derive.go`: `GIFInput`, `SheetInput`, `buildGIFArgs`, `buildSheetArgs` (pure), and `FFmpeg.GIF` / `FFmpeg.Sheet` that call `run` (stdout and stderr captured, `-nostdin`)
3. [x] `internal/adapters/assembler/derive_test.go`: golden tests for `buildGIFArgs` (no cut; cut with start and length; `width`/`fps`/`colors` set), `buildSheetArgs` (1 row; 3 rows; `every` fractional), `Duration` with a fake ffprobe, and `GIF`/`Sheet` failure with a fake ffmpeg returning `*Error`
4. [x] `internal/app/renderer/publish.go`: export `PublishFile(files Files, src, dst string) error` (Lstat check with `output already exists: <dst>`, then `move`); `publish` keeps its loop and calls `move` as before
5. [x] `internal/app/derive/derive.go`: package doc; `Encoder`, `Locker`, `ErrBusy`, `Service`, request/result types, `Defaults` (`DefaultGIF`, `DefaultSheet`), `MaxFrames`, `MaxSheetWidth`
6. [x] `internal/app/derive/rules.go`: pure `checkGIF`, `checkSheet`, `defaultEvery`, `sampleTimes`, `gifName`, `sheetName`, with the ranges and error wording from Architecture
7. [x] `internal/app/derive/derive.go`: `Service.GIF` and `Service.Sheet` run the ten-step flow (validation, `renderer.PathInside` for `video`, `.mp4` suffix and regular-file check, `Lock`, `Enc.Duration`, duration checks, exists check, encode into `TmpDir`, maxSizeMB check, `renderer.PublishFile`), with `encodeTimeout` and a deferred removal of the temp file on every error path
8. [x] `internal/app/derive/derive_test.go`: a fake `Encoder` and a small fake `renderer.Files` (embedding the interface, overriding only the methods used); cases: out-of-tree path refused with the `renderer` message, non-mp4 refused, `Locker` held returns `ErrBusy`, existing output refused without an encode, over `maxSizeMB` removes the temp file and the output, encode failure removes the temp file, 13 frames refused, `end` past duration refused, `start` equal to `end` refused
9. [x] `internal/app/wire/derive.go`: `Derive(files renderer.Files, state string) derive.Service`, `derivePort` (field mapping to `assembler`), the `Lock` closure mapping `lock.ErrHeld` to `derive.ErrBusy`; `derive_test.go` checks the field mapping and the `ErrHeld` → `ErrBusy` mapping over fake ffmpeg and ffprobe scripts, as `assembler_test.go` does
10. [x] `internal/adapters/mcpserver/derive.go`: input and output structs, `mp4ToGIF` and `contactSheet` handlers mapping service results (path through `relativeOutput`)
11. [x] `internal/adapters/mcpserver/server.go`: add `Deps.Derive`; register `mp4_to_gif` and `contact_sheet` with the descriptions above; change the "eight tools" comment to "ten tools"; add `derivatives` to `optionsOut`, filled from `derive.Defaults`
12. [x] `internal/adapters/mcpserver/derive_test.go`: in-memory transport tests in the style of `server_test.go`: both tools listed with their input schemas; a call returns the relative path; a refused call returns a tool error with the message; `get_options.derivatives` equals the defaults; update the `get_options` golden if one exists
13. [x] `cmd/screencaster-mcp/main.go`: pass `Derive: wire.Derive(osfs.FS{}, state)` into `mcpserver.Deps`
14. [x] `README.md`: one paragraph in "Claude Code (MCP)" naming `mp4_to_gif` and `contact_sheet` and where their files go
15. [x] `docs/PRD.md`: FR-A and FR-B in §12 (after FR-024); §10.1 bullet; decisions D1–D3 in §20
16. [x] `docs/ARCHITECTURE.md`: §3 module view and dependency rules, §6.2, §6.3, §11, decisions D1–D3 in §16
17. [x] `docs/CODE_QUALITY.md`: YAGNI formats bullet; two DRY table rows

## Checkpoints (Todo List)

- [x] CP1 — Assembler: steps 1–3; `go test ./internal/adapters/assembler/...` green (golden argv for both tools, `Duration` and failure paths), `make vet` clean
- [x] CP2 — Use case: steps 4–8; `go test ./internal/app/derive/... ./internal/app/renderer/...` green (rules, flow, fakes; render tests unchanged)
- [x] CP3 — Wiring and tools: steps 9–13; `go test ./internal/app/wire/... ./internal/adapters/mcpserver/... ./cmd/...` green (tool list, derivatives in `get_options`, mapping); `make vet` clean
- [x] CP4 — Docs and final light verification: steps 14–17; `make lint`, `make vet` and `make test` clean; PRD, ARCHITECTURE, CODE_QUALITY and README sections updated (no e2e: that is `screencaster-e2e`; no image build: that is `screencaster-review`)

## Risks & Mitigations

- Risk: the contact sheet's frame count does not match `ceil(dur/every)`, so the last row is wrong or a cell is blank. `fps=1/N` picks frames by nearest timestamp, and a duration that ffprobe rounds can differ by one sample. `tile` fills the missing cells with black.
  - Mitigation: the Go side computes `frames` and `rows` from the same `sampleTimes` the response returns, and the golden test pins the argv. Manual check on three durations (exact multiple of `every`, one second over, one second under) in the dev image: count the cells in the JPEG against the returned `frames`.
  - Mitigation: if the blank-cell case shows up, pass `-vf` with `select='eq(n\,…)'`, which samples exact frame indices, instead of `fps`. This changes the argv and the golden test only.
- Risk: the GIF's palette filter in `-vf` form does not parse (labels inside a single chain), or the palette is worse than expected.
  - Mitigation: use `-filter_complex` with the `[0:v]` label (as in the Architecture). Manual check that `ffprobe` reads the GIF and that the frame count equals `fps × length`.
- Risk: a long or large clip produces a GIF of many MB or runs past the client's tool timeout.
  - Mitigation: `maxSizeMB` refuses with a hint (no auto-retry). `encodeTimeout` (5 min) kills ffmpeg, and the temp file is removed. The client timeout is not known; the description tells the agent to cut a segment with `start`/`end` for long clips.
- Risk: a crash or kill during an encode leaves a partial file that blocks the output name (BR-006), or a partial in the project folder.
  - Mitigation: encode only into `.screencaster/tmp/derive/`; publish is one rename into the project folder, so the output name appears only when complete. `RemoveStaleTemp` clears `tmp/` at the next MCP start (only when no render or derivative holds the lock).
- Risk: a derivative runs during a render, or a render waits behind one, and the two fight for CPU or the lock.
  - Mitigation: `TryAcquire` makes the derivative refuse at once, so no two ffmpeg runs of this server overlap. A render waiting behind a GIF waits at most one encode (5 min cap). A CLI render holds the same file lock.
- Risk: the path check lets a symlinked MP4 point outside the project, or the output is written beside a link.
  - Mitigation: `renderer.PathInside` resolves symlinks for the target (M3), as `render_video` does; the output name uses the path the caller gave, which is inside. A test covers a symlink to an outside file.

## Test Strategy

How do we verify this works? (Levels per `ARCHITECTURE §13`.)

- Unit tests (light):
  - `assembler/derive_test.go`: golden argv for `buildGIFArgs` and `buildSheetArgs`, the same style as `TestBuildArgs_golden`. Fake ffprobe for `Duration`; fake ffmpeg for the failure paths (`*Error`, stderr tail, cancel).
  - `app/derive/rules_test.go`: every range edge (16, 1920, 1921; fps 0, 30, 31; colors 1, 2, 256, 257; `maxSizeMB` 0 and negative; `start` < 0; `end` ≤ `start`; `end` > duration; `every` 0 and 601; cols 0 and 7; `cols*width` 4096 and 4128; 12 and 13 frames), `defaultEvery` (40 s → 5 s, 60 s → 5 s, 61 s → 5.1 s, 116 s → 9.7 s, never more than 12 samples), an explicit `every` over the cap refused while a missing one widens, `sampleTimes` (exact multiple, fraction, one frame), names (`demo.en.x.mp4` → `demo.en.x.gif`, `demo.en.x.mp4` → `demo.en.x.mp4.sheet.jpg`).
  - `app/derive/derive_test.go`: the flow with a fake `Encoder` and a fake `Files`: each refusal in the Success Criteria writes nothing; the temp file is removed on encode failure, size refusal and publish failure; `ErrBusy` when the lock is held; a successful call publishes once.
  - `wire/derive_test.go`: field mapping and the `ErrHeld` → `ErrBusy` mapping.
  - `mcpserver/derive_test.go`: in-memory transport, `tools/list` has ten tools with the input schema properties; a refusal is a tool error with the message; the success output has relative `path`; `get_options.derivatives` equals the defaults.
- Integration tests (light): the lock with a real `flock` (`lock_test.go` already covers `TryAcquire`); a real ffmpeg is not run in `go test`.
- E2E (`tests/e2e`, real Chromium, Piper, ffmpeg), heavy: not a plan item. See the note below.
- Manual testing (dev image, by the developer or during review):
  - Render `testdata` demo once; run `mp4_to_gif` with defaults and with `start`/`end`; `ffprobe` the GIF (`stream=codec_name`: gif only, no audio) and open it in a browser.
  - Run `contact_sheet` on a 40 s MP4 and on a 41 s MP4 with `every` 5; open the JPEG and check the number of cells and the last row.
  - Hold the render lock (start a CLI render) and call `mp4_to_gif`: the error says `another render is running`, and no file appears.
  - Kill `screencaster-mcp` during a long GIF: restart it and check that `.screencaster/tmp/derive/` is empty and no `.gif` is left.

**For `/screencaster-e2e`:** one test per tool, on the existing fixture render: `mp4_to_gif` gives a GIF whose `ffprobe` duration matches the cut, and `contact_sheet` gives a JPEG of `cols*width` wide with the returned timestamps count. The skill decides the exact contract.

Split: **light** (lint, vet, `go test`: steps 1–17, the user picks the checks at run time). **Heavy** (Docker image build and `make image-check`: only if the user asks `screencaster-review` for them; not needed here since no Dockerfile or pin changes; e2e: the `screencaster-e2e` skill only).

## Success Checklist

At launch, verify:

- [ ] All success criteria met (with evidence)
- [ ] `make lint`, `make vet` and `make test` clean (implementation)
- [ ] Heavy checks: not required (no Dockerfile, pin or provider change); e2e is not a plan item
- [ ] Code review approved (`screencaster-review`)
- [ ] Documentation updated (PRD FR-A/FR-B, §10.1, §20; ARCHITECTURE §3, §6.2, §6.3, §11, §16; CODE_QUALITY YAGNI and DRY; README MCP section)
- [ ] No regressions in existing demo scripts or in `get_render_status`, `get_options` (beyond the new `derivatives` key), `render_video` and `take_screenshots`

## Timeline & Estimates

- Phase 1 (implementation, steps 1–13): ~5 hours
- Phase 2 (testing, steps 3, 8, 9, 12): ~2 hours
- Phase 3 (review + polish, docs steps 14–17, manual checks): ~2 hours
- **Total**: ~9 hours (rough estimate, plus buffer)

Note: Estimates are rough. Adjust based on your velocity.

## Open Questions

None open. Decided (recorded so the implementer does not reopen them):
- Grouping: #25 and #17 in one spec (user choice).
- #25 shape: only the `mp4_to_gif` tool; no script key, no render pipeline change (user choice).
- GIF defaults 800 px / 8 fps / 64 colors; optional `maxSizeMB` fails with a hint and deletes the file, no auto-retry; `start`/`end` cut a segment (user choice).
- GIF output next to the MP4 as `<mp4 stem>.gif`, refused when it exists (BR-006); a second range from the same MP4 needs the old GIF removed first (user choice).
- #17 shape: `contact_sheet(video, every, width, cols)` on a finished MP4, not a `preview_render` (user choice).
- Missing `every` widens to `max(5 s, duration/12)`; an explicit `every` over the 12-frame cap is refused (user choice).
- MCP only, no CLI command; synchronous calls under a fail-fast render lock; `encodeTimeout` 5 min (planning decision; raise the constant if a real clip needs more).
## Implementation Log
(Empty. screencaster-implement appends one line per step event here, so work can resume in a new session. Decisions from `AskUserQuestion` answers are also recorded here as `- Decision: <question>: <answer>`)
- Decision: workspace: current-branch (main, after the four earlier specs)
- Decision: checks: tests, vet (touched packages per step), lint once at the end of the spec
- Step 1-3 — done — files: internal/adapters/assembler/{assembler.go,derive.go,derive_test.go} — probeSeconds shared with Assemble; Duration, GIF, Sheet; goldens; a gated test with real ffmpeg on a generated clip (gif stream only, loop extension, segment length, sheet sizes) ran green. Deviation from the spec's argv: the sheet filter is fps=10/<tenths>,select='lt(n,<frames>)',scale,tile, because `fps=1/9.7` is not a valid rate and an extra end frame must not land in a spare cell; SheetInput carries Frames
- Step 4 — done — files: internal/app/renderer/{publish.go,publish_test.go} — PublishFile (exists check + move, cross-device through .part)
- Step 5-8 — done — files: internal/app/derive/{derive.go,rules.go,rules_test.go,derive_test.go} — Service, Encoder/Locker/ErrBusy, defaults, pure rules (defaultEvery = max(5 s, duration/12 to a tenth)), the shared flow; the tests use an in-memory renderer.Files (depguard keeps app tests off the osfs adapter)
- Step 9 — done — files: internal/app/wire/{app.go,adapters.go,derive_test.go} — Derive(files, workDir, state), derivePort, lock.TryAcquire mapped to ErrBusy; Derive takes workDir as well as state
- Step 10-13 — done — files: internal/adapters/mcpserver/{derive.go,server.go,derive_test.go,server_test.go}, cmd/screencaster-mcp/main.go — tools registered (twelve now), get_options.derivatives
- Step 14-17 — done — files: README.md, docs/PRD.md (1.11, FR-027, FR-028, §10.1, §10.3, decisions 105-107), docs/ARCHITECTURE.md (0.11), docs/CODE_QUALITY.md. FR-A/FR-B became FR-027/FR-028, D1-D3 decisions 105-107
- Final — go vet -tags e2e ./..., go test -race ./..., golangci-lint run ./...: clean
- Handoff — mode: current-branch — branch: main — base: e8879b5 — checks: tests, vet, lint — changed: internal/adapters/assembler/{assembler.go,derive.go,derive_test.go}, internal/app/renderer/{publish.go,publish_test.go}, internal/app/derive/*, internal/app/wire/{app.go,adapters.go,derive_test.go}, internal/adapters/mcpserver/{derive.go,server.go,derive_test.go,server_test.go}, cmd/screencaster-mcp/main.go, README.md, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md — preexisting: earlier specs' changes (same session, uncommitted), specs/*.md untracked — checkpoints: 4/4

