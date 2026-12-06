# Silent video and skip (issues #15, #16) — Implementation Plan

## Summary
Two small, independent features in one spec. #15 adds a script key `audio: false` (default on) with a render-time override exactly like `subtitles` (CLI `--audio` / `--audio=false`, MCP `render_video` `audio?: boolean`). With audio off the MP4 has one video stream and no audio stream, TTS never starts, and narration, subtitles and clip-length waits are ignored. #16 adds `skip: true` on a `wait: <ms>` step: the app really waits (script clock unchanged), but those frames are cut from the video, and every later narration clip and subtitle cue moves earlier by the cut. Why now: both are asked for in issues #15 and #16; they extend the FR-021 / decision 81 patterns and need no new tool, package or dependency. Base: branch `main`, short SHA `e8879b5`, clean tree. No unmerged branch or uncommitted work is relied on. Sibling specs from the same planning session (`render-job-control`, `wait-and-explore`, `video-derivatives`, `http-auth`) also add decisions: this spec writes "D1/D2"; the implementer takes the next free decision numbers after the last row of PRD §20 / ARCHITECTURE §16 at implementation time (today: 97, 98) and bumps the PRD/ARCHITECTURE version by one minor step. If `wait-and-explore` lands first, `skip: true` stays valid only beside `wait: <ms>` (not beside its new object forms); keep the schema branch that way. Closes #15, closes #16.

## Success Criteria
- A script with `audio: false` (or `--audio=false`, or `audio: false` in `render_video`) produces an ffmpeg argv with `-an`, no `anullsrc`, no audio map and no `-c:a`; the fake Synthesizer is called zero times; no narration-coverage or voice error is raised for it (FR-001, FR-002, BR-011 do not apply).
- A script without `audio` produces byte-identical ffmpeg argv and identical step offsets: the existing `TestBuildArgs_golden` and `internal/domain/recorder` tests pass unmodified.
- A `skip: true` wait adds no frames: the cut removes exactly the 30 fps frames of its quantised interval. A table test on the pure timeline and a generated-clip ffmpeg test show 30 fewer frames for a 1 s cut.
- After a skip, every later narration offset and subtitle cue is shifted by the quantised skipped duration (worked example in Architecture: clip B at 4070 ms, video 6070 ms). Measured against FR-007 (±100 ms) by the user's `screencaster-e2e` run, not in this plan.
- `audio: true|false` on a screenshots script and `skip` on a screenshots script behave as decided below; `make lint`, `make vet` and `go test` of every touched package are clean.

## Scope & Constraints
- **In scope:** FR-001/FR-002 (top-level `audio`; step `skip`), FR-005 and FR-007 (skip semantics; the step still waits), FR-009 (audio-off branch of the assembler; the frame cut), FR-011/FR-012 (`--audio`, `audio?`), FR-019 (the `create_demo` prompt writes `audio: false` for a silent demo), BR-002 note (narration coverage not required when audio is off), PRD §13 jobs table (`audio` column), ARCHITECTURE §4, §5, §10, §16, CODE_QUALITY DRY and separation rows.
- **Out of scope (PRD §10.3 and the request):** `speed`, a global `skipIdle`, freezedetect-based idle detection, skip on `wait: <selector>`, `skip` together with `narration` or `subtitles` on the same step, per-language audio (silent for some languages only), multi-track audio, subtitles while audio is off, a second ffmpeg pass, relaxing NFR-001, any change to the cards.
- **Hard constraints:**
  - BR-001: the cut and the offset mapping are pure functions of the validated script and the recorded timestamps; no clock or randomness enters the argv beyond those values.
  - BR-003 and FR-007: a narrated step still waits for `max(action end, start + clip)`; the cut changes only where the video's frames come from, never the step order.
  - BR-004 and FR-008: a skip wait is exempt from the 30 s action timeout (its own value, at most 300000 ms, and the 900000 ms per-script cap bound it, decision 92).
  - FR-007 ±100 ms drift: post-skip narration is placed on the same frame grid as the picture.
  - Decision 50: output stays constant 30 fps (`select` followed by `setpts=N/30/TB`).
  - Decision 69: the sync marker and t0 are unchanged; skip intervals are t0-relative, see "Skip and the cards and sync marker".
  - NFR-001: skip time is real wall time and counts toward job time (see Risks).
  - Schema backward compatibility: no existing key changes meaning; a script without the new keys is unchanged.
  - The sound/silence pipeline: audio-on scripts keep today's behaviour, including the silent `anullsrc` source for a script with no narrated step (NFR-002 requires an aac stream there).
- **Trade-offs:** frame-quantised cuts (a cut lands on the 30 fps grid, so each cut is exact to one frame, about 33 ms at most) over exact millisecond cuts, because constant frame rate is a hard rule; `skip` marks a step rather than adding an action type, so the executor stays unchanged; a silent demo keeps one MP4 per selected language (its cards still carry the per-language closing line), which costs render time but keeps BR-002 unchanged.

## Architecture & Design

### High-Level Flow
```
script YAML
  audio: false ──► renderer.Prepare: Plan.Audio = false
                    skips voices.Resolve, script.Validate (narration), subtitles
                    renderLanguage: no synthesizeAll, RecordRequest.Clips empty
                    assembler.Input.NoAudio ──► ffmpeg ... -an   (one video stream)

  - wait: 20000
    skip: true         recorder (domain, the one clock):
                         a = start − t0, b = now − t0 (recording time, measured)
                         Cut = quantise(a, b) to the 30 fps grid: ceil(a·30) .. ceil(b·30)
                         timeline.add(Cut)
                         every later offset = timeline.toOutput(recording offset)
                       renderer: Recording{Offsets (output time), Cuts} ──► AssembleRequest.Cuts
                       assembler: main branch  fps=30, select=not(between(n,ka,kb-1)+...), setpts=N/30/TB
                       subtitle cues use the same mapped offsets (no change in subtitleCues)
```

Worked example (unit-test numbers, marker hold excluded, instant actions): narrated `click` A (clip 4000 ms), `wait: 20000` + `skip: true`, narrated `click` B (clip 2000 ms).
- A: start 0, offset 70 ms (`narrationLag`), recorder waits to 4000 ms.
- Skip: a = 4000 ms, b = 24000 ms. Frames 120..719 are cut (600 frames = 20000 ms). Cut = [4000, 24000) ms in output terms, both on the grid.
- B: start 24000 ms (recording), offset 24070 ms recording, mapped 4070 ms output. Clip B placed at 4070 ms, lasts to 6070 ms.
- Tail: recording-time `narrationEnd` is 26070 ms; the recorder waits to it (recording clock), so the recording is 26070 ms and the output is 26070 − 20000 = 6070 ms, equal to the last clip's end.

### Key Changes

**`internal/domain/script`**
- `script.go`: `Script.Audio *bool` (`json:"audio"`) and `func (s Script) AudioOn() bool { return s.Audio == nil || *s.Audio }`, beside `Kind()`. A pointer, so an omitted key and `true` are the same (on) and `false` is off. No `Unmarshal` tricks needed.
- `step.go`: `Step.Skip bool` next to `NoSubtitles`. `Step.UnmarshalJSON` treats key `skip` as a second non-action key (same branch shape as `subtitles`; the schema only admits `true`). `MarshalJSON` writes `skip: true`. Action decoding is unchanged: `skip` only ever sits beside `wait: <ms>` (Pause).
- `script.schema.json`: top-level `audio` `{ "type": "boolean" }` with a description; step property `skip` `{ "const": true }`; the step object's count rule gets a new outermost branch: `if required [skip] then { required [wait], wait integer, minProperties 2, maxProperties 2 } else <existing if/then/else unchanged>`. Outcome: `wait` + `skip` is the only skip shape; `narration`, `subtitles`, a selector wait, a second action or `skip: false` fail schema validation. The existing nested rule stays as the `else`, so every existing message and pointer is unchanged.
- `script.go` `checkType`: a `skip` step in a screenshots script is refused at `/steps/<i>/skip` ("skip is not used by a screenshots script"), like `screenshot` in a video. Audio is not refused there (see the decisions below).
- `script.go` `waitErrors`: no code change. Skip waits are `Pause` actions, so they count toward the 900000 ms cap; a test pins it.
- `ParseSteps` (explore_page) accepts `skip` and the executor runs the wait; the explorer ignores the flag, as it ignores `narration`.

**`internal/domain/recorder`** (the timeline lives here because it already owns the offsets, BR-003)
- `recorder.go`: `const FrameRate = 30` (moved from `assembler.FPS`, which becomes `FPS = recorder.FrameRate`). `Output` gains `Cuts []Cut`; `Offsets` now means output time (the same meaning as before when there are no cuts).
- new `timeline.go`:
  ```go
  // Cut is one removed stretch of the recording, in recording time, on the
  // FrameRate grid: frames whose index n satisfies Start <= n/FrameRate < End
  // are dropped. Both ends are multiples of 1/FrameRate.
  type Cut struct{ Start, End time.Duration }

  // quantise returns the cut that drops exactly the frames whose time lies in
  // [from, to): Start = ceil(from·FrameRate)/FrameRate, End likewise for to.
  func quantise(from, to time.Duration) Cut

  // timeline holds the cuts in recording order and maps recording time to
  // output time.
  type timeline struct{ cuts []Cut }
  func (t *timeline) add(c Cut)
  // toOutput: subtract the length of every cut before rec; a time inside a
  // cut maps to that cut's output start (never negative).
  func (t *timeline) toOutput(rec time.Duration) time.Duration
  ```
  `toOutput` walks the cuts in order: removed = 0; for each cut, if rec < c.Start stop; if rec < c.End return c.Start − removed; else removed += c.End − c.Start. Return rec − removed.
- `Record` loop: after `ex.Run` for a step with `Skip`, add `quantise(start−t0, r.Now()−t0)` (both measured, recording clock). `offsets[i] = tl.toOutput(max(start−t0, 0) + narrationLag)` for narrated steps (the same expression as today, mapped). `narrationEnd` and the tail wait stay in recording time: they are compared with `r.Now().Sub(t0)`, so mapping them would wait the wrong amount. A comment says so.
- `waitForClip` is unchanged: a skip step has no clip, so it returns at once after its sleep.

**`internal/app/renderer`**
- `Request.Audio *bool`. `Plan.Audio bool`. `resolveAudio(override, scriptAudio *bool) bool`: the override wins, else the script's value, else true. One function, used once (BR-002 pattern, like `resolveSubtitles`).
- `Prepare`: with audio off, `voices.Resolve` and `script.Validate` (the narration-coverage rule) are not called; `Plan.Voices` is nil; `Plan.Languages` is still resolved (BR-002 precedence). `resolveSubtitles` is called with the audio gate: off whenever audio is off. Screenshots scripts accept `audio` of either value, with no check.
- `Card`/intro/outro/`resolveCard`: unchanged.
- `render.go`:
  - `Recording` gains `Cuts []Cut`; `AssembleRequest` gains `Cuts []Cut` and `NoAudio bool`. `Cut` is a renderer mirror of `recorder.Cut` (the ports repeat shapes on purpose, ARCHITECTURE §3).
  - `renderLanguage`: when `!plan.Audio`, `synthesizeAll` is not called, the log line says `narration: off (audio false)`, `RecordRequest.Clips` is nil, `AssembleRequest.NoAudio = true`, no clips, no subtitle cues. `Cuts` come from the recording in both cases.
  - `render start` log: `audio=off` replaces `voices=` when audio is off.
- Recorder port: `RecordRequest` is unchanged; the skip flag rides on `Steps` (`Step.Skip`) as the executor already receives them.

**`internal/app/wire`** (`adapters.go`)
- Map `recorder.Output.Cuts` to `renderer.Recording.Cuts` and `renderer.AssembleRequest.Cuts`/`NoAudio` to `assembler.Input` field by field (`assembleInput`, the existing pattern).

**`internal/adapters/assembler`**
- `type Cut struct{ Start, End time.Duration }`; `Input.Cuts []Cut`; `Input.NoAudio bool`. `FPS = recorder.FrameRate`.
- `buildArgs`, cuts: when `len(in.Cuts) > 0`, the main video branch becomes
  `[0:v]fps=30,select='not(between(n\,A1\,B1-1)+between(n\,A2\,B2-1))',setpts=N/30/TB,scale=1920:1080,format=yuv420p,setsar=1[main]` with `A = Start·30`, `B = End·30` as integers. Only `[main]` is affected; the intro and outro stills are untouched; with cuts and no card the single-branch graph gets the same `select`/`setpts` before `scale`. The exact escaping ffmpeg 5.1 needs for commas inside `select` is pinned by a golden test.
- `buildArgs`, audio off (`NoAudio`): no `anullsrc`, no clip inputs (none are passed), no `-map [a]`, no `-shortest`, no `-c:a`/`-b:a`; `-an` is added before `-movflags`. Subs are ignored (the renderer never sets them with audio off). With `NoAudio` false, nothing changes, including the silent-source path for a script with no narrated step.

**`internal/app/jobs` and `internal/adapters/sqlite`**
- `NewJob.Audio bool`, `Job.Audio bool` (the resolved value, like `Subtitles`).
- `sqlite/store.go`: column `audio INTEGER NOT NULL DEFAULT 1`, added by `addAudioColumn` at open, same shape as `addSubtitlesColumn`. The default is 1, not 0 as for subtitles: every row written before this feature had narration, so `1` is the truthful value. Add to `columns`, the `INSERT` and the row scan.

**`internal/adapters/mcpserver`**
- `renderIn.Audio *bool` (`json:"audio,omitempty"`, jsonschema text: overrides the script's audio on/off; false makes a silent video). `enqueue` takes `audio *bool`, passes it as `renderer.Request.Audio`, stores `plan.Audio` as `NewJob.Audio`. `takeScreenshots` passes nil. `renderDescription` gains one line for `audio`.
- `create_demo.md` (embedded prompt): step 2's audio question says to write `audio: false` for a silent demo. The prompt has a 7168-byte limit (FR-019): the sentence must fit, and the prompt test checks the size.

**`cmd/screencaster-mcp/main.go`**: `renderJob` passes `Audio: &job.Audio`, like `Subtitles`.

**`cmd/screencaster/render.go`**: `var audio bool`; `--audio` with `NoOptDefVal = "true"`; `Changed`-gated pointer, identical to `--subtitles`.

**Skip and the cards and sync marker**
- The marker is removed at t0 and t0 is the start of the first step, so every skip starts at recording time ≥ 2 s (MarkerHold), after the marker; the marker scan of the first 4 s never sees a cut frame.
- The assembler still cuts with `-ss <marker end>` first, so video time 0 is t0 and the skip intervals (t0-relative) apply directly to the cut stream.
- The intro is in front of the recording and the outro behind it; neither is cut. The intro's length is still the `lead` added to every offset and cue (the mapping works on the recording part only, so `toOutput` values are added to `lead`, as before).
- The recorder's own offsets are the only timing source, so the cue times (`subtitleCues`) need no change: they read the mapped offsets.

**Skip validation rules (decided)**
- Only `wait: <ms>` (integer, 1 to 300000, the existing bound) can be a skip; `wait: <selector>` is refused by the schema.
- A skip step has exactly two keys, `wait` and `skip`. `narration` or `subtitles` on the same step is refused by the schema (decision: the cut frames have no picture to narrate, so we refuse rather than silently drop the text).
- `skip` is `true` only; `skip: false` is refused by the schema (`const`).
- Counts toward the 900000 ms cap, because the app still runs and wall time still passes (`waitErrors` unchanged).
- A skip as the last step cuts the tail; no special case. A skip as the first step cuts after the marker; no special case.
- Refused in a screenshots script (`/steps/<i>/skip`).

**Audio decisions (decided)**
- Screenshots scripts accept `audio: true` and `audio: false` (both no-ops). Refusing `true` would repeat the decision 90 bug: a `take_screenshots` job stores the resolved value (`true` by default) and replays it as the override, so refusing `true` would fail every screenshots job. Accepting both needs no worker change and no check.
- Audio off keeps `languages`: one MP4 per selected language (BR-002 and output naming unchanged); each language's closing card line still follows the language.
- `subtitles: true` with audio off is silently off (no track), with one log line. An error would make the `audio` key break an otherwise valid script.

### Fit with Project Docs
- **PRD**
  - FR-001 and FR-002 gain the top-level `audio` key and the step `skip` key with their rules; FR-005 gains the `wait` + `skip` semantics; FR-007 gains: a skip step waits, its frames are cut, later offsets shift by the cut.
  - FR-009 gains: audio off → no audio stream (`-an`), and the frame cut. AC: "Given `audio: false`, when rendered, then `ffprobe` reports one video stream and no audio stream." AC: "Given `wait: 20000` + `skip: true` followed by a narrated step, when rendered, then that narration starts 20 s (±100 ms) earlier than its wait-inclusive time and the video is 20 s shorter."
  - FR-011 and FR-012 gain `--audio` / `--audio=false` and `audio?: boolean`.
  - FR-019 gains "audio (silent or narrated)" with `audio: false` written for silent demos.
  - BR-002 gains a note: narration coverage applies only when audio is on.
  - PRD §13 jobs table gains `audio` (BOOLEAN, default true, resolved per FR-021's pattern but default 1).
  - PRD §20 decisions D1 (audio key and override) and D2 (skip as a step flag, frame-quantised cut in the assembler, offsets mapped in the recorder).
  - Rules broken: none. BR-004's 30 s bound is already exempt for a declared sleep (decision 92); skip is one more declared sleep.
- **ARCHITECTURE.md**
  - §3 module view: `domain/recorder/timeline.go` (cut and offset mapping, FR-007, FR-009).
  - §4 pipeline: rule 3 notes that with audio off TTS is skipped; the sequence note says cuts come from the recorder and the assembler's single transcode applies them.
  - §5 timing model: new paragraph on the skip cut (quantised to the 30 fps grid, offsets mapped on the recorder's own clock, cards and marker unaffected, worked example).
  - §10 jobs table: `audio` column and its migration (default 1).
  - §16 decisions D1 and D2 (the two designs above).
  - §13 testing: the timeline table tests and the generated-clip cut test.
- **CODE_QUALITY.md**
  - DRY table: "Audio on/off resolution: `renderer.resolveAudio`, one function (override > script > on)"; "Frame grid and the cut arithmetic: `domain/recorder` (`FrameRate`, `timeline`), the assembler reads them, does not recompute".
  - Separation table: `domain/recorder` owns the timeline (no I/O); `adapters/assembler` only renders the frame list it is given.
  - No known-debt entry is added, except a note: cuts are exact to one frame (≤ 33 ms) at each end.
- **KISS and YAGNI:** one `select` in the existing single transcode; no second pass; no new action type; no per-language or multi-track audio; no skip for selectors, speed or idle detection; one job column.
- **Composition:** the cut is a field list (`Cuts`) on the recording and the assembler input, not a new struct hierarchy.

### Alternative Approaches Considered
Audio off:
- **A. Script key `audio` plus render-time override, resolved boolean stored on the job (chosen):** mirrors `subtitles` (FR-021) line by line; one column; replays correctly.
- **B. `languages: []` means silent:** rejected. Empty means "no selection" in BR-002 and would need its own rule; it also hides the intent.
- **C. CLI-only `--no-audio` flag:** rejected. The issue asks for a script key and an MCP parameter too, and the subtitles precedent is the same pair.
- **D. Silence by feeding `anullsrc` and `-shortest`:** rejected. That is today's no-narration path, which yields a silent AAC stream; the spec requires no audio stream at all.

Skip:
- **A. Cut in the existing single transcode with `select` on the recorder's quantised cuts, offsets mapped in `domain/recorder` (chosen):** one filter, no extra encode, CFR kept by `setpts=N/30/TB`; the mapping sits next to the offsets it maps.
- **B. Second ffmpeg pass that trims the finished MP4 or the WebM:** rejected. A second re-encode adds render time against NFR-001 for nothing.
- **C. `trim` plus `concat` per kept segment:** rejected. N segments make the graph and the fps alignment harder to test than one `select`.
- **D. Map offsets in the assembler:** rejected. `subtitleCues` would need the same mapping, which is a second copy of the arithmetic (CODE_QUALITY DRY). Mapping once, in the recorder, serves narration and subtitles.
- **E. Millisecond-exact cut:** rejected. Constant 30 fps (Decision 50) forces frame boundaries; the quantisation error is at most one frame per cut and never accumulates, because the mapping and the cut use the same quantised values.
- **F. Skip as an action wrapper (`Skip{Pause}`) in the executor:** rejected. The executor would then know about timing, which CODE_QUALITY forbids. A step flag (like `NoSubtitles`) keeps the executor unchanged.
- **G. Pausing the Playwright recording:** not supported by `recordVideo`; rejected by the platform.

## Implementation Steps
1. [x] `internal/domain/script/script.go`: add `Script.Audio *bool` (`json:"audio"`) and `AudioOn()`; add top-level `audio` (boolean, with description) to `script.schema.json`. Tests in `script_test.go`: omitted and `true` are on, `false` is off, `"no"` is a schema error.
2. [x] `internal/domain/script/step.go` and `script.schema.json`: `Step.Skip`, `skip` key decode and encode (`MarshalJSON` writes `skip: true`), schema `skip` const true and the outermost `if skip then (required wait, wait integer, minProperties 2, maxProperties 2) else <existing rule>`.
3. [x] `internal/domain/script/script.go` `checkType`: refuse a `skip` step in a screenshots script at `/steps/<i>/skip`.
4. [x] Samples in `internal/domain/script/testdata/scripts/`: `valid/skip-wait.yaml`, `valid/audio-false.yaml`, `invalid/skip-selector-wait.yaml`, `invalid/skip-with-narration.yaml`, `invalid/skip-false.yaml`, `invalid/skip-screenshots.yaml`; `script_test.go` table cases for each, plus: `waitErrors` counts skip waits (a script whose skip waits add to 900001 ms fails at the crossing step); `ParseSteps` accepts a skip step; the existing one-root-cause and oneAction tests are unchanged and pass.
5. [x] `internal/domain/recorder/recorder.go`: `const FrameRate = 30`; `internal/adapters/assembler/assembler.go`: `FPS = recorder.FrameRate` (no behaviour change; existing goldens pass).
6. [x] `internal/domain/recorder/timeline.go`: `Cut`, `quantise`, `timeline.add`, `timeline.toOutput` (pure, no I/O). `timeline_test.go` table tests: no cut is the identity; one cut shifts later times and clamps times inside the cut to its output start; two cuts accumulate; `quantise(4000ms, 24000ms)` is `[4000, 24000)` and `quantise(4010ms, 24010ms)` is `[4033ms, 24033ms)`; a time exactly at `End` is not inside the cut; output never goes below 0; `toOutput` is non-decreasing over a sweep of times (property test).
7. [x] `internal/domain/recorder/recorder.go` `Record`: add `Output.Cuts`; compute `Offsets` through the timeline; keep `narrationEnd` and the tail wait in recording time (comment why); record a cut after each `Skip` step's run. `recorder_test.go` (existing fake clock): all existing tests pass unchanged; new cases: the worked example (offset 70 ms, B at 4070 ms, cut [4000,24000), recording 26070 ms); a skip as the first step; a skip as the last step; two skips; a skip followed by no narration (tail unchanged); a narrated step right before a skip (its clip offset is unmapped, the next clip's offset is mapped, the documented ≤ 70 ms overlap is pinned).
8. [x] `internal/app/renderer/render.go` and `plan.go`: `Recording.Cuts`, `AssembleRequest.Cuts`, `AssembleRequest.NoAudio`, renderer `Cut` mirror; `render.go` passes cuts through in both branches. `render_test.go` fakes: cuts reach the assembler request.
9. [x] `internal/adapters/assembler/assembler.go`: `Input.Cuts`, `Cut`; `buildArgs` adds the `select` and `setpts` before `scale` on the main branch when cuts exist. `assembler_test.go`: a golden for one cut and one for two cuts (exact string, escaped commas); the existing `TestBuildArgs_golden` passes unmodified.
10. [x] `internal/adapters/assembler/assembler_test.go`: ffmpeg-gated test (skipped when ffmpeg is absent, like `TestMarkerEnd_generatedClip`) on a generated 6 s test pattern WebM at 30 fps with one cut 2 s to 3 s: the output has 150 video frames, i.e. 30 fewer than the input, and ffprobe duration is 5 s within one frame. Generated input only: no Chromium, no Piper, no fixture app.
11. [x] `internal/app/renderer/plan.go`: `Request.Audio`, `Plan.Audio`, `resolveAudio`; with audio off `Prepare` skips `voices.Resolve` and `script.Validate`, and `resolveSubtitles` returns nil. `plan_test.go`: override beats script both ways; omitted is on; audio off with a missing narration language and an unknown voice gives no error; audio off with `subtitles: true` gives `Plan.Subtitles == nil`; screenshots accept `audio` of either value with no error.
12. [x] `internal/app/renderer/render.go`: audio-off branch in `renderLanguage` (no `synthesizeAll`, no clips, `NoAudio`, no cues, log line); `render start` log says `audio=off`. `render_test.go`: with a counting fake Synthesizer, zero calls with audio off and zero calls with audio on and no narrated step; the assembler request has `NoAudio` and no clips; audio on is unchanged (existing tests pass).
13. [x] `internal/adapters/assembler/assembler.go`: `Input.NoAudio` branch (no `anullsrc`, no audio map, no `-shortest`, no `-c:a`, `-an` added). `assembler_test.go`: a golden with `NoAudio` contains `-an` and none of `anullsrc`, `-map [a]`, `-c:a`; the audio-on no-clip golden is unchanged.
14. [x] `internal/app/wire/adapters.go`: map `Recording.Cuts` (recorder adapter output), `AssembleRequest.Cuts` and `NoAudio` onto the assembler input. `adapters_test.go`: field mapping round trip.
15. [x] `internal/app/jobs/jobs.go`, `internal/adapters/sqlite/store.go`: `NewJob.Audio`, `Job.Audio`; column `audio INTEGER NOT NULL DEFAULT 1` with `addAudioColumn`; add to `columns`, `INSERT` and the scan. `store_test.go`: round trip true and false; a `jobs.db` created before the column reads existing rows as `true`.
16. [x] `internal/adapters/mcpserver/server.go`: `renderIn.Audio`, `enqueue` takes and stores the resolved value, `takeScreenshots` passes nil, `renderDescription` mentions `audio`. `create_demo.md`: one sentence telling Claude to write `audio: false` for a silent demo, keeping the prompt under 7168 bytes. `server_test.go` and the prompt test: the audio parameter reaches the stored job; the prompt is under the limit and mentions `audio: false`.
17. [x] `cmd/screencaster-mcp/main.go`: `renderJob` passes `Audio: &job.Audio`.
18. [x] `cmd/screencaster/render.go`: `--audio` with `NoOptDefVal = "true"`, `Changed`-gated pointer, same shape as `--subtitles`. `render_test.go`: bare `--audio` gives `&true`, `--audio=false` gives `&false`, absent gives nil.
19. [x] Schema descriptions: `audio` and `skip` texts in `script.schema.json` read well in `get_script_schema`; `example.yaml` is unchanged.
20. [x] Docs: `docs/PRD.md` (FR-001, FR-002, FR-005, FR-007, FR-009, FR-011, FR-012, FR-019, BR-002 note, §13, decisions D1 and D2, the acceptance criteria listed under Fit with Project Docs), `docs/ARCHITECTURE.md` (§3, §4, §5, §10, §13, §16 decisions D1 and D2), `docs/CODE_QUALITY.md` (DRY and separation rows).
21. [x] Final light verification: `make lint`, `make vet` and `go test` of every touched package, in the dev image (`go test ./internal/domain/... ./internal/app/... ./internal/adapters/... ./cmd/...`). No e2e, no image build.

## Checkpoints (Todo List)
- [x] CP1 — Script and schema: steps 1–4; `go test ./internal/domain/script/...` green; existing validation messages and pointers unchanged.
- [x] CP2 — Timeline math: steps 5–7; `go test ./internal/domain/recorder/...` green, existing recorder tests unmodified, `make vet` clean for the package.
- [x] CP3 — Renderer, assembler and wiring: steps 8–14; `go test ./internal/app/renderer/... ./internal/adapters/assembler/... ./internal/app/wire/...` green; `TestBuildArgs_golden` and the audio-on goldens byte-identical.
- [x] CP4 — Jobs, MCP and CLI: steps 15–18; `go test ./internal/app/jobs/... ./internal/adapters/sqlite/... ./internal/adapters/mcpserver/... ./cmd/...` green; the prompt size test green.
- [x] CP5 — Docs and final light verification: steps 19–21; `make lint`, `make vet` and `make test` clean; the three docs agree on the audio key, the skip rules and decisions D1–D2.

### Risks & Mitigations
- **Riskiest: the #16 offsets.** Every later consumer (clip offsets, subtitle cues, the tail wait, the assembler's frame list) must use one timeline. Mistakes: mapping `narrationEnd` (the tail wait would use the wrong clock), mapping the assembler's frames and the offsets with different rounding, or a cue that reads the unmapped offset.
  - Mitigation: one `timeline` value produces both the mapped offsets and the cut list (single source). Unit tests: the timeline table and sweep; the fake-clock worked example (B at 4070 ms, recording 26070 ms, output 6070 ms); a golden that the `select` is generated from the same `Cut` values; the ffmpeg-gated frame-count test. `subtitleCues` needs no change and is covered by the existing subtitle tests, which must pass.
  - Mitigation: if the unit tests are not enough, the user's `screencaster-e2e` run measures ±100 ms drift after a skip, same bound as FR-007.
- **Frame grid and `-ss` alignment.** `select` counts frames after `fps=30`, starting at the `-ss` point. If `-ss` lands up to one frame late, each cut is off by at most one frame, and the offsets use the same grid.
  - Mitigation: the ffmpeg-gated test pins the frame count; the golden pins the exact filter string; if a VFR input breaks `n`, switch to `trim` plus `setpts` per segment (alternative C) without changing the `Cut` type.
- **Audio off falling into the silent-source branch.** The no-narration path adds `anullsrc` and `-shortest`, which produces an AAC stream.
  - Mitigation: `NoAudio` is a separate branch that emits `-an`; a golden asserts no `anullsrc` and no `-c:a`; the audio-on no-clip golden stays as it is.
- **Schema count rule.** Adding a branch to the step's count rule could move an existing error message or pointer.
  - Mitigation: the skip branch is outermost and the old rule is the `else`; `TestParse_oneRootCausePerBrokenStep` and the oneAction tests must pass unmodified.
- **Migration default.** Copying `addSubtitlesColumn` verbatim gives `DEFAULT 0`, which would record old jobs as silent.
  - Mitigation: `DEFAULT 1`, pinned by a store test on a pre-migration database.
- **Screenshots job replay.** A `take_screenshots` job stores `audio = true` and replays it.
  - Mitigation: screenshots accept both values (decision above), tested in `plan_test.go` and `server_test.go`.
- **NFR-001 ratio.** A skip of N ms adds N ms of job time and no video, so a script with long skips can exceed 2× its video length.
  - Mitigation: accepted and documented (decision D2 and PRD §9 note); the 900000 ms cap bounds it; no code change.
- **A clip that runs into a cut.** A narrated step's clip is placed `narrationLag` (70 ms) after its start, but the next step starts at `start + clip`, so the last ≤ 70 ms of the clip before a skip step falls inside the skipped window. The audio is not cut, so after the cut that tail overlaps the start of the first post-skip clip by up to 70 ms.
  - Mitigation: accepted (inaudible against the 70 ms lag that already exists, decision 80) and documented in ARCHITECTURE §5; a recorder test pins the numbers. No extra wait is added before a skip step.
- **"TTS not started" acceptance of #15.** With audio on and no narrated step, `synthesizeAll` already calls the engine zero times (it skips steps without text); `screencaster-mcp` still builds the provider at startup (CODE_QUALITY known debt). The acceptance is met per render, not per process.
  - Mitigation: a renderer test with a counting fake Synthesizer covers both cases (audio off; audio on and no narration); the known-debt line stays as it is.
- **Silent demos with several languages** render the browser once per language, which costs time.
  - Mitigation: documented as a trade-off; forcing `en` would change BR-002 (rejected).

## Test Strategy
**Light** (lint, vet, `go test`; run during implementation, whichever checks the user selects):
- Unit: schema and rules for `audio` and `skip` (`script_test.go`); `timeline` table and sweep tests (`timeline_test.go`); recorder fake-clock cases (`recorder_test.go`); `Prepare` and `renderLanguage` with the existing fakes, counting Synthesizer calls (`plan_test.go`, `render_test.go`); assembler goldens for the `select` filter and `NoAudio` (`assembler_test.go`); sqlite column and migration (`store_test.go`); MCP parameter and prompt size (`server_test.go`); CLI flag (`render_test.go`).
- Integration: the sqlite store with a pre-migration database; no MCP-level integration beyond the existing in-memory transport tests.
- ffmpeg-gated (go test, skipped without ffmpeg, like `TestMarkerEnd_generatedClip`): one generated-clip test that cuts a 6 s WebM and checks the frame count and duration. This runs real ffmpeg on generated input only; it is not an e2e test (no Chromium, no Piper, no fixture app) and it is not in `tests/e2e`.

**Heavy** (not part of this plan):
- Docker image build and `make image-check`: not needed, since no Dockerfile or pin changes; `screencaster-review` may run them if the user selects it.
- E2E: not a plan item. The `screencaster-e2e` skill writes it, CI runs the suite on the PR.

**For `/screencaster-e2e`** (behaviours only, for the user to run later):
- Render the fixture with `audio: false`: `ffprobe` reports one video stream and no audio stream; `--audio` overrides it.
- Render a fixture with `wait: 20000` + `skip: true` between two narrated steps: the video is 20 s shorter, the second narration sits within ±100 ms of its picture, and `subtitles: true` cues shift by the same amount.
- Existing drift and duration tests run unchanged on scripts without the new keys.

**Manual testing:** none required by the plan.

### Success Checklist
- [ ] All Success Criteria met, with evidence (test names and the generated-clip test output).
- [ ] `make lint`, `make vet` and `go test` of touched packages clean (implementation, light checks selected by the user).
- [ ] Heavy checks: none required by this change; review may still run them.
- [ ] Code review approved (`screencaster-review`).
- [ ] PRD, ARCHITECTURE and CODE_QUALITY sections listed under "Fit with Project Docs" updated and consistent (audio key, skip rules, decisions D1 and D2).
- [ ] No regression: audio-on and no-skip goldens byte-identical; existing demo scripts unchanged.
- [ ] Release or push: user action only (not a step of this plan).

## Timeline & Estimates
- Part A (#15 silent video, steps 1, 3, 11–18 partly): ~1 day.
- Part B (#16 skip, steps 2, 4–10): ~1.5 days, mostly the timeline tests and the assembler golden.
- Docs and verification (steps 19–21): ~0.5 day.
- **Total:** ~3 days, plus review. Rough estimate.

## Open Questions
None open. Decided (recorded so the implementer does not reopen them):
- Grouping: #15 and #16 in one spec (user choice).
- `audio: false` script key plus render-time override (`--audio`, MCP `audio?`), resolved boolean stored on the job; a script without the key is byte-identical to today; no automatic silence when no step is narrated (user choice).
- #16 scope: only `skip: true` beside `wait: <ms>`; no `speed`, no global `skipIdle`, no freezedetect (user choice).
- A silent demo keeps one MP4 per selected language (BR-002 unchanged).
- Screenshots scripts accept `audio: true` and `audio: false` as no-ops (decision 90 replay rule); `skip` in a screenshots script is refused.
- `subtitles: true` with audio off is silently off with one log line, not an error.
- A skip step has exactly `wait` and `skip`; first or last position needs no special case; it counts toward the 900000 ms cap.
- The `create_demo` prompt gains only the `audio: false` sentence (no `skip` advice, YAGNI).

## Implementation Log
(Empty. screencaster-implement appends one line per step event here, so work can resume in a new session. Decisions from `AskUserQuestion` answers are also recorded here as `- Decision: <question>: <answer>`)
- Decision: workspace: current-branch (main, after the three earlier specs)
- Decision: checks: tests, vet (touched packages per step), lint once at the end of the spec
- Step 1-4 — done — files: internal/domain/script/{script.go,step.go,script.schema.json,skip_test.go}, testdata/scripts/{valid,invalid}/ (8 samples) — Script.Audio/AudioOn, Step.Skip, schema skip branch outermost; a skip step with narration gets its own message (skipShape) instead of the one-action text; screenshots refuse skip at /steps/<i>/skip
- Step 5-7 — done — files: internal/domain/recorder/{timeline.go,timeline_test.go,recorder.go}, internal/domain/executor/executor.go — FrameRate, Cut, quantise, timeline; Output.Cuts; the executor got UseClock so a skip sleep runs on the recorder's injected clock (without it the fake-clock tests could not time a wait). Finding: the spec's risk "clip overlaps the next clip by up to 70 ms" is wrong: the clip before a skip ends 70 ms after the cut, exactly where the next clip starts; the docs say so
- Step 8-10 — done — files: internal/app/renderer/{render.go,plan.go,audio_test.go,render_test.go}, internal/adapters/assembler/{assembler.go,assembler_test.go} — Cuts/NoAudio through the ports, cutFilter, goldens, and an ffmpeg-gated test (real generated clip: exactly 30 fewer frames, 30 fps) that ran green in the dev image
- Step 11-12 — done — files: internal/app/renderer/{plan.go,render.go} — resolveAudio; audio off skips voices, coverage, TTS and subtitles; `audio=off` in the start line; counting-synthesizer tests for audio off and for audio on with no narration
- Step 13-14 — done — files: internal/adapters/assembler/assembler.go, internal/app/wire/adapters.go — NoAudio branch (-an); wire maps Cuts and NoAudio; recording() helper and a guard that recorder.FrameRate equals assembler.FPS
- Step 15 — done — files: internal/app/jobs/jobs.go, internal/adapters/sqlite/store.go — Audio on NewJob/Job; column audio DEFAULT 1; the two addXColumn functions became one addColumn helper (three call sites now)
- Step 16-18 — done — files: internal/adapters/mcpserver/{server.go,create_demo.md,server_test.go}, cmd/screencaster-mcp/main.go, cmd/screencaster/{render.go,render_test.go} — audio override in render_video and the CLI, replayed by the worker; prompt tells Claude to write audio: false
- Step 19 — done — schema descriptions for audio and skip read in get_script_schema; example.yaml unchanged
- Step 20 — done — files: docs/PRD.md (1.10, decisions 103-104), docs/ARCHITECTURE.md (0.10, §5 skip and silent video), docs/CODE_QUALITY.md, README.md. D1/D2 became decisions 103/104
- Step 21 — done — go vet -tags e2e ./..., go test -race ./..., golangci-lint run ./...: clean
- Handoff — mode: current-branch — branch: main — base: e8879b5 — checks: tests, vet, lint — changed: internal/domain/script/{script.go,step.go,script.schema.json,skip_test.go}, testdata/scripts/*, internal/domain/recorder/{timeline.go,timeline_test.go,recorder.go}, internal/domain/executor/executor.go, internal/app/renderer/{render.go,plan.go,audio_test.go,render_test.go}, internal/adapters/assembler/{assembler.go,assembler_test.go}, internal/app/wire/{adapters.go,adapters_test.go}, internal/app/jobs/jobs.go, internal/adapters/sqlite/{store.go,store_test.go}, internal/adapters/mcpserver/{server.go,create_demo.md,server_test.go}, cmd/screencaster-mcp/main.go, cmd/screencaster/{render.go,render_test.go}, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, README.md — preexisting: earlier specs' changes (same session, uncommitted), specs/*.md untracked — checkpoints: 5/5

