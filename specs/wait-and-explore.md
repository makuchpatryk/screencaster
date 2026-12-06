# Wait for text or idle, and a richer explore_page — Implementation Plan

## Summary
Closes #12 (`wait` for text or for an idle viewport) and #23 (`explore_page` returns the visible text and a downscaled PNG on request). Base: `main` at `e8879b5`, clean tree. Relies on `specs/press-keys-and-wait-limits.md` (decisions 91, 92), already in `main`: `MaxTotalWaitMs`, `waitErrors` and `pressErrors` are the code this plan extends. Nothing unmerged. Sibling specs from the same planning session (`render-job-control`, `silent-video-and-skip`, `video-derivatives`, `http-auth`) also add FR and decision numbers: this spec writes "D1" (waits) and "D2" (explore); the implementer takes the next free numbers after the last FR in PRD §12 and the last row of PRD §20 / ARCHITECTURE §16 at implementation time (today: FR-025, decision 97) and bumps the PRD/ARCHITECTURE version by one minor step.

## Success Criteria
- `wait: { text: "Done.", timeout: 120000 }` returns once `Done.` is in the page's visible text (innerText, whitespace-normalised, case-sensitive substring) and fails with the last visible text when the timeout passes first (BR-004, step index, action, target, message).
- `wait: { idle: 1500, timeout: 120000 }` returns once the viewport PNG has had no byte-identical change for 1500 ms and fails with the last ARIA snapshot on timeout. A static page with a moving cursor overlay reaches idle.
- Parse-time rejections with a JSON pointer before any browser starts: `text` blank, `idle` below 200 or above 300000, `timeout` outside 1–300000, `idle` longer than `timeout` (`/steps/<i>/wait`); the total explicit-wait cap of 900000 ms counts each text/idle wait at its `timeout`.
- `explore_page` with no new flags returns exactly the old JSON text and no image; `text: true` adds `text`; `screenshot: true` adds one `image/png` MCP content item at most 960 px wide, or omits it with `screenshotOmitted: true` above 1 MiB.
- `get_script_schema` text contains the new wait forms (derived from the embedded schema, no copy). `make lint`, `make vet`, `make test` clean when selected.

## Scope & Constraints
- **In scope:** FR-002 (wait forms and their limits), FR-005 (executor semantics), FR-008 (the page-wait timeout), FR-017 (explore flags, output shape), decision 92 amended (what counts toward the cap). Issues #12 and #23.
- **Out of scope:** OCR, xterm buffer, canvas text (documented limit, PRD 10.3 stays); a new Go dependency; `narration-specific rules for the new waits (BR-003 already applies to every step); e2e tests (only the `screencaster-e2e` skill; see the note under Test Strategy); a `text` or `idle` option on `take_screenshots`; full-page screenshots in explore; selector annotation of the failure snapshot.
- **Hard constraints:** BR-001 (no LLM, same script gives the same steps; idle is timing-dependent but only decides when the next step starts, as selector waits already do), BR-003 (a narrated wait step still runs `max(action, clip)`: the recorder is unchanged), BR-004 (a page wait fails the job; its own timeout replaces the 30 s bound, as `wait: <ms>` does), BR-010 (no URL change), FR-005/FR-008 (one executor for render and explore), decision 91/92 style validation before a browser starts, selector strictness (a text wait takes no selector, so strictness does not apply; it matches page text only), stdio hygiene (no output from the MCP binary other than frames; errors carry the evidence instead of logs).
- **Trade-offs:** Determinism of the idle outcome over speed: probes are `200 ms` apart, so an idle settle can be up to one probe late (conservative). Exact byte comparison over perceptual comparison: no tolerance, so a single changing pixel (a clock digit) keeps the page busy, which is the honest answer to "no pixel change". Smaller code over a faster downscale: a box filter in Go is slower than Chromium's own scaling but needs no new code path in the browser.

## Architecture & Design

### High-Level Flow
```
script step  wait: {text|idle, timeout}
   -> script.Parse: shape, ranges, idle <= timeout, cap sum (waitErrors)      [before any browser]
   -> executor.Run (shared by render and explore)
        text: loop every 100 ms: page.VisibleText() -> normalise -> contains?   (executor owns the loop, fake clock in tests)
        idle: loop every 200 ms: png := page.ViewportPNG(); quiet.observe(t, png); settled when since-last-change >= idle
        timeout: error = "...; last visible text|snapshot:\n" + Cut(evidence, 4000)
   -> render: recorder waits max(action, clip) as for every step (BR-003 unchanged)
   -> explore: explorer.capture adds VisibleText (text:true) and Thumbnail(ViewportPNG) (screenshot:true)
```

### Key Changes
- **`internal/domain/script/step.go`**: two action types next to `WaitFor` and `Pause`:
  - `WaitText struct{ Text string; Timeout time.Duration }`, `Name()` = `wait`, `Target()` = `Text`.
  - `WaitIdle struct{ Quiet, Timeout time.Duration }`, `Name()` = `wait`, `Target()` = `""`.
  - `decodeAction` `wait` case: string = selector (unchanged); number = `Pause` (unchanged); object = decode `{text|idle, timeout}`; an absent `timeout` becomes `DefaultPageWaitMs`. `MarshalJSON` writes the object back with `timeout` always set (round trip is tested).
- **`internal/domain/script/script.go`**: constants next to `MaxWaitMs`:
  - `DefaultPageWaitMs = 30000` (the BR-004 page bound, so a text or idle wait with no `timeout` behaves like `wait: <selector>`).
  - `MaxPageWaitMs = 300000` (the largest single page wait; equal to `MaxWaitMs` by value but a separate name, since it bounds a different thing).
  - `MinIdleMs = 200` (one probe interval: a shorter quiet time cannot be observed).
  - `waitErrors` extended: the running sum adds `Pause.D` and, for text and idle waits, their `Timeout` (worst case). Message names the sum as "explicit waits (sleeps and text/idle timeouts)". Pointer stays `/steps/<i>/wait` at the first crossing.
  - New `waitShapeErrors(s)` (called from `Parse` next to `waitErrors`): `text` with only whitespace (`strings.Fields` is empty) -> `/steps/<i>/wait` `wait text must not be blank`; `idle` > `timeout` -> `/steps/<i>/wait` `wait idle 1500 ms is longer than its timeout 1000 ms: it could never settle`.
  - `Parse` and therefore `ParseSteps` (explore_page) get all of it; no call-site changes.
- **`internal/domain/script/script.schema.json`**: `$defs/step` `wait` property becomes `oneOf` of three branches: integer `1..300000` (unchanged), `$ref selector` (unchanged), and an object with `additionalProperties: false`, `oneOf` of `required: [text]` / `required: [idle]`, properties `text` (string, `minLength` 1, `maxLength` 500), `idle` (integer, `minimum` 200, `maximum` 300000), `timeout` (integer, `minimum` 1, `maximum` 300000). Description extended to name the three forms and the limits. A drift test holds the `timeout` and `idle` maxima equal to `MaxPageWaitMs`.
- **`internal/domain/script/step.go` (decode)** and **`internal/domain/executor/executor.go`**: see below.
- **`internal/domain/executor/executor.go`**: the `Page` interface gains three methods, implemented by `adapters/browser`:
  - `VisibleText() (string, error)`: `document.body.innerText` (the one JS source, `visibleTextJS`).
  - `ViewportPNG() ([]byte, error)`: viewport-only PNG, caret hidden (`ScreenshotCaretHide`), animations left alone, no cursor change.
  - `AriaSnapshot() (string, error)`: moved up from `explorer.Session`, which then embeds `executor.Page` and drops its own copy.
  - `Executor` gains two unexported fields, `now func() time.Time` and `sleep func(context.Context, time.Duration) error`, set to `time.Now` and `sleep` by `New`, so the wait loops run on a fake clock in tests.
  - `dispatch` gains `script.WaitText` -> `e.waitText(ctx, a)` and `script.WaitIdle` -> `e.waitIdle(ctx, a)`. The `Pause` case and its comment stay.
  - `waitText`: start = `now()`; loop: `VisibleText()`; `strings.Contains(norm(text), norm(needle))` with `norm = strings.Join(strings.Fields(s), " ")`; return nil when found; when `now()-start >= Timeout` return `fmt.Errorf("timed out after %d ms waiting for text %q; visible text at the timeout:\n%s", ms, needle, Cut(text, MaxEvidence))`; otherwise `sleep(ctx, TextPoll - elapsed)`. Checks `ctx.Err()` each loop.
  - `waitIdle`: the same loop with `ViewportPNG()`, `q.observe(now()-start, png)`; settled when the returned quiet time >= `Quiet` (return nil); on timeout `fmt.Errorf("timed out after %d ms waiting for the page to be idle for %d ms (no pixel change); last page snapshot:\n%s", ...)` with `AriaSnapshot()` cut to `MaxEvidence`. Sleeps `ProbeInterval - elapsed`.
  - `const ProbeInterval = 200 * time.Millisecond`, `const TextPoll = 100 * time.Millisecond`, `const MaxEvidence = 4000` (characters, cut at a line boundary).
  - `func Cut(s string, max int) (string, bool)`: the line-boundary cut now in `explorer.truncate`; `explorer` calls it with `MaxSnapshot`. One helper, two callers.
- **`internal/domain/executor/idle.go` (new, pure)**: `type quiet struct{ sum [sha256.Size]byte; seen bool; changed time.Duration }` and `func (q *quiet) observe(at time.Duration, frame []byte) time.Duration`. It hashes the frame with `crypto/sha256`; the first frame, or a frame whose hash differs from the last, sets `changed = at`; it returns `at - changed`. Starting point: the executor calls the first observe at elapsed 0 with `changed` initialised to 0, so a page that is already idle still waits `Quiet`. Stdlib only, no I/O. Table-tested with synthetic `(at, bytes)` sequences.
- **`internal/adapters/browser/browser.go`**: implements `VisibleText` (`visibleTextJS`), `ViewportPNG` (`page.Screenshot` with `Caret: ScreenshotCaretHide`, viewport only) and keeps `AriaSnapshot`. No wait loop here: the adapter stays a thin mapping. Its `Session` is the `Page` every render and explore uses, so one implementation serves both.
- **`internal/app/explorer/explorer.go`**: `Input` gains `Text bool` and `Screenshot bool`; `Output` gains `Text string`, `TextTruncated bool`, `PNG []byte`, `ScreenshotOmitted bool`. `capture(sess, in)` reads `VisibleText` when `Text` is set, `Cut` with `MaxTextChars = 50000` (same `truncate` semantics, own flag), and, when `Screenshot` is set, `ViewportPNG` then `Thumbnail`. The snapshot path and the `Truncated` flag are unchanged. `Session` drops its `AriaSnapshot` (inherited).
- **`internal/app/explorer/shot.go` (new, pure)**: `const MaxShotWidth = 960`, `const MaxShotBytes = 1 << 20`, `func Thumbnail(src []byte) (out []byte, omitted bool, err error)`. Decodes PNG with `image/png` (stdlib), box-averages to width 960 (height `h*960/w`, the 1920x1080 case gives 960x540) into an `*image.NRGBA`, encodes PNG; if the result is over `MaxShotBytes` returns `nil, true, nil`. Pure: no Chromium, no I/O.
- **`internal/adapters/mcpserver/server.go`**: `exploreSchema` gains `text` and `screenshot` (`type: boolean`, one-sentence descriptions). `exploreIn` gains both fields; `exploreOut` gains `Text string json:"text,omitempty"`, `TextTruncated bool json:"textTruncated,omitempty"`, `ScreenshotOmitted bool json:"screenshotOmitted,omitempty"`. The handler returns a `*mcp.CallToolResult` built by hand: `Content[0]` the JSON text the SDK would have written (see Risks), then `Content[1]` an `ImageContent{Data: png, MIMEType: "image/png"}` when a PNG came back. The `failure` path is unchanged.
- **Dependencies:** none. `image/png`, `image/draw`-free box filter, `crypto/sha256`, `strings` are stdlib. Rejected `golang.org/x/image/draw` (a new module for one function).

### Fit with Project Docs
- **PRD**
  - BR-004: amended exception: a text or idle wait is a page wait bounded by its own `timeout` (default 30 s, max 300 s), like `wait: <ms>` is bounded by its value; the failure still aborts the job with the evidence.
  - BR-003: unchanged; the recorder's `max(action, clip)` already covers every step.
  - FR-002: `wait` forms and limits; FR-005: executor semantics; FR-008: the 30 s bound applies to `wait: <selector>` and page actions, and to a text or idle wait by default; FR-017: output shape and flags; decision 92 amended by decision D1 (the sum counts text/idle timeouts at their timeout).
  - BR-001: the pixel probe does not change a render's output content; it decides when the step ends, the same way the selector wait does.
  - Decisions log: new rows D1 (wait forms) and D2 (explore flags). FR-017 output shape. Next minor PRD version.
- **ARCHITECTURE.md**
  - §3 module view: `domain/executor` gains `idle.go`; `app/explorer` gains `shot.go`.
  - §7 step executor table: the `wait` row gains the text and idle forms and their timeout; "Explicit `wait: <ms>`" row unchanged.
  - §8 `explore_page`: the two flags and the output.
  - §13 testing: unit row names the quiet rule and the wait loops on a fake clock.
  - §16 decisions D1 and D2. Next minor ARCHITECTURE version.
- **CODE_QUALITY.md**
  - DRY table: "Explicit-wait limits" row extended with `DefaultPageWaitMs`, `MaxPageWaitMs`, `MinIdleMs`; "Failure shape" unchanged; a new row "Visible-text and screenshot-size rules: `executor.Cut`/`VisibleText`, `explorer.Thumbnail` (one place each)".
  - Known debt: one line on the idle probe cost in recording mode (see Risks), if not resolved by measurement.
  - KISS: the wait loops are in the executor, one implementation for both modes; no new package, no new dependency.

### Alternative Approaches Considered

**Text matching**
- A. Playwright `GetByText` / `text=` selectors: case-insensitive substring by default, matches hidden elements, needs first-match logic, and the match rules differ from the explore text. Not chosen.
- B. `innerText` in one JS source, whitespace-normalised in Go, substring, case-sensitive (chosen): the same text `explore_page` returns, so a text that appears in `text: true` output is the text a wait finds; no selector, so no strictness question; unit-testable through the fake `VisibleText`.
- C. A `MutationObserver` in the page: pushes instead of polls; more JS state to clean up between steps. Not chosen (100 ms polling is simpler and cheap).

**Idle detection**
- A. Compare viewport PNG bytes (chosen): exact, deterministic for identical pixels, no tolerance knob, no image decode on the hot path.
- B. Perceptual or tolerance-based compare: needs thresholds; a tolerance hides real change (a changed number). Not chosen.
- C. Probe JPEG: cheaper encode, but a JPEG can be byte-identical for different pixels and needs a quality constant. Not chosen; can be revisited if the probe is too heavy (Risks).
- D. Hide the cursor overlay during probes (DOM write per probe, visible as flicker in the recording). Not chosen; see the cursor note in Risks.
- E. A DOM-mutation or network-idle signal: not pixel based, which is what #12 asks for. Not chosen.

**Explore screenshot downscale**
- A. Chromium `deviceScaleFactor: 0.5` on the explore context when `screenshot` is set (no image code): changes the device pixel ratio of every action in that call, so `devicePixelRatio`-dependent pages differ from a render; the pixel test cannot run without Chromium. Not chosen.
- B. Go box-filter `Thumbnail` on the stdlib PNG codec (chosen): the page is the same as in a render; the function is pure and unit-testable with synthetic images; about 40 lines.
- C. `golang.org/x/image/draw` (`ApproxBiLinear`): better filter, but a new module for one call; the requirement says no new dependency unless unavoidable. Rejected.
- D. Explore viewport at 960 px wide: changes layout, not a downscale of the 1920 page the render sees. Rejected.

**Timeouts and the cap**
- A. Default 30000 (chosen): equal to the BR-004 page bound, so `wait: {text}` without a timeout is as strict as a selector wait.
- B. Default 120000 (the issue's example): longer jobs by default for a failing wait. Rejected; the example stays valid.
- C. Max 300000 (chosen, = `MaxWaitMs`'s value): no page wait can outlast the largest sleep the rules allow.
- D. Count text and idle waits at their `timeout` in the 900000 cap (chosen): a page wait holds the FIFO queue (BR-008) for as long as its timeout allows, exactly like a sleep; the check stays at queue time (decision 92 rejected measured time for that reason). Selector waits stay uncounted (30 s each, decision 92 unchanged for them).
- E. Do not count them: a script with 20 idle waits of 300 s each would hold the queue for 100 min. Rejected.

**Evidence on timeout**
- A. Last visible text for text waits, last ARIA snapshot for idle (chosen, as the issue asks), each cut to 4000 characters: enough to see why, small in `error_json` and in the MCP error.
- B. Snapshot with selectors (`annotate`, as explore does): one `Count` per interactive line on every failure, slow on big pages. Not chosen; the raw snapshot shows names and roles.

## Implementation Steps

1. [x] `internal/domain/script/script.schema.json`: `$defs/step` `wait` becomes `oneOf` (integer 1–300000, selector, object `{text, timeout?}` or `{idle, timeout?}` with `additionalProperties: false`; `text` string 1–500 chars, `idle` integer 200–300000, `timeout` integer 1–300000); descriptions name the three forms and the limits.
2. [x] `internal/domain/script/script.go`: constants `DefaultPageWaitMs`, `MaxPageWaitMs`, `MinIdleMs` next to `MaxWaitMs`, each with a comment pointing to decision D1.
3. [x] `internal/domain/script/step.go`: `WaitText` and `WaitIdle` types with `Name`/`Target`; `decodeAction` object branch of `wait` (missing `timeout` -> `DefaultPageWaitMs`); `MarshalJSON` writes the object back.
4. [x] `internal/domain/script/script.go`: `waitShapeErrors` (blank text, idle > timeout) and `waitErrors` extended to count text/idle `Timeout`; the error message names "sleeps and text/idle timeouts"; both called from `Parse`.
5. [x] `internal/domain/script` tests: `TestParse_eachActionShape` cases for both forms (valid, default timeout, blank text, idle 199 and 200, idle > timeout, timeout 0 and 300001); `TestParse_explicitWaitTotal` extended (a text wait with timeout 900000 alone is accepted, one more ms of sleep after it is rejected at its step); round-trip test `MarshalJSON`/`UnmarshalJSON` for both forms; schema drift test `TestSchema_pageWaitMaximaEqualMaxPageWaitMs` (`timeout` and `idle` maxima); extend the schema test that asserts `get_script_schema` text contains `"idle"`.
6. [x] `internal/domain/executor/executor.go`: `Page` gains `VisibleText`, `ViewportPNG`, `AriaSnapshot`; `Executor` gets `now` and `sleep` fields set in `New`; `ProbeInterval`, `TextPoll`, `MaxEvidence` constants; `Cut` (moved from explorer); `dispatch` cases `WaitText` and `WaitIdle` calling `waitText` and `waitIdle` as specified in Key Changes; no change to `Pause`.
7. [x] `internal/domain/executor/idle.go`: `quiet` with `observe` (sha256, first-frame and change rules), pure.
8. [x] `internal/domain/executor` tests: `executor_test.go` `fakePage` gains the three methods (scripted `texts []string`, `frames [][]byte`, `snapshot string`); fake clock for `now`/`sleep`; cases: text found on the 3rd poll; text found with a line break and two spaces (normalised); text absent -> timeout error with the visible text in the message; `TestRun_waitTextIsNotBoundedByActionTimeout` (a 120 s text wait with a fake clock still sees its own timeout, `ActionTimeout` lowered to 1 ms in the test); idle reached after a change at frame 3 (`idle` 1000 ms, probes every 200 ms); idle never reached -> timeout error with the snapshot; ctx cancelled mid-wait returns `ctx.Err()`; `idle.go` table test (identical frames, a change, change back, first frame, 0-length). Fakes in `internal/domain/recorder/recorder_test.go` and `internal/domain/shooter/shooter_test.go` gain the three methods (returning zero values) so those packages compile.
9. [x] `internal/adapters/browser/browser.go`: `VisibleText` (with `visibleTextJS`: `() => document.body ? document.body.innerText : ""`), `ViewportPNG` (`Screenshot` with `Caret: ScreenshotCaretHide`, viewport only), `AriaSnapshot` unchanged; a compile-time assertion `var _ executor.Page = (*Session)(nil)` already exists and keeps it honest. Unit test for the option mapping (`TestViewportScreenshotOptions_hideCaretOnly`) if the option builder is split out; otherwise nothing new (no Chromium in unit tests).
10. [x] `internal/app/explorer/shot.go`: `Thumbnail` (box filter to 960 px wide, PNG out, `MaxShotBytes` omit) and its tests: 1920x1080 synthetic image -> 960x540; a 2x2 checkerboard averages to grey; a width under 960 is not enlarged (returned as is, re-encoded); bad bytes -> error; a noisy image over 1 MiB -> omitted true.
11. [x] `internal/app/explorer/explorer.go`: `Input.Text`, `Input.Screenshot`; `Output.Text`, `TextTruncated`, `PNG`, `ScreenshotOmitted`; `capture` builds them; `truncate` replaced by `executor.Cut`; `Session` loses its `AriaSnapshot` line. `explorer_test.go`: its fake gains the three methods; tests: flags off leaves `Text` empty and `PNG` nil and calls neither method (fake counts calls); `text` returns the visible text and a long text sets `TextTruncated`; `screenshot` returns a PNG; an action failure still returns the page's text when `text` is set.
12. [x] `internal/adapters/mcpserver/server_test.go`: first, before any change, add a golden of the current `explore_page` text for a plain call (same style as `golden_test.go`) so the flags-off output is pinned; then the fake `fakePage` gains the three methods.
13. [x] `internal/adapters/mcpserver/server.go`: `exploreSchema` gains `text` and `screenshot` booleans; `exploreIn`/`exploreOut` fields as in Key Changes; the handler builds the `CallToolResult` with the JSON text and the optional `ImageContent`; the failure path unchanged.
14. [x] `internal/adapters/mcpserver/server_test.go`: flags-off golden equals step 12's text; `text: true` JSON has `text`, no `image`; `screenshot: true` returns two content items, the second `image/png` whose PNG config width is 960; an oversized fake PNG gives `screenshotOmitted: true` and one content item; `exploreSchema` still has no `$defs` and passes the existing "no copy of the script schema" test.
15. [x] Docs: `docs/PRD.md` (next minor version; BR-004 exceptions; FR-002 `wait` line; FR-005 `wait` line; FR-008 first paragraph; FR-017 input and output lines; decision rows D1 and D2), `docs/ARCHITECTURE.md` (next minor version; §3 file list; §7 table; §8 bullet; §13 unit row; §16 rows D1 and D2), `docs/CODE_QUALITY.md` (DRY rows as in Fit with Project Docs; known debt line on the probe if measured as heavy). Update the `docs/PRD.md` table of decisions only with rows D1 and D2.

## Checkpoints (Todo List)

- [x] CP1 — Script types, schema and validation: steps 1–5; `go test ./internal/domain/script/...` green
- [x] CP2 — Executor, pure quiet rule and fakes: steps 6–8; `go test ./internal/domain/executor/... ./internal/domain/recorder/... ./internal/domain/shooter/...` green, `make vet` clean
- [x] CP3 — Browser adapter: step 9; `go vet ./internal/adapters/browser/...` and `go test ./internal/adapters/browser/...` green, `make lint` clean for the package
- [x] CP4 — explore_page flags: steps 10–14; `go test ./internal/app/explorer/... ./internal/adapters/mcpserver/...` green (goldens unchanged)
- [x] CP5 — Docs and final verification: step 15; `make lint`, `make vet` and `make test` clean (when the user selects them); PRD, ARCHITECTURE and CODE_QUALITY updated as listed; no e2e run

## Risks & Mitigations

- **Risk:** The probe's screenshot cost in recording mode (a 1920x1080 PNG encode per probe, plus the Playwright round trip) may load the same Chromium that records, and make the video stutter or the drift gate fail during an idle wait. The cost is not measured yet; the 200 ms cadence is a target, so a slow probe makes the loop run back to back.
  - Mitigation: the manual run in Test Strategy measures it; the number goes in the Implementation Log and, if heavy, into CODE_QUALITY known debt. The video is transcoded at constant frame rate, so the picture is not lost, only its smoothness.
  - Mitigation: if the probe is too heavy, change the probe format (JPEG at quality 100 is an option, see Alternatives); the decision on exact comparison stays.
- **Risk:** Idle is never reached on a page with a blinking caret, a spinner, a ticking clock or a looping video. Caret: a focused field's caret blinks, so the probe hides it (`ScreenshotCaretHide`). Animations: they are left on, so an infinite animation keeps the page busy.
  - Mitigation: the timeout fails the job with the snapshot in the message, so the developer sees why and uses `wait: {text}` or `wait: <selector>` instead. Documented in the schema description and in ARCHITECTURE §7.
- **Risk:** The cursor overlay is drawn by an init script and moves on `mousemove`. A wait sends no mouse event, so the cursor stays where the last glide put it and the frame is static. If a future action moves the mouse during a wait, idle would be disturbed.
  - Mitigation: no overlay exclusion is built (hiding it is a DOM write per probe, a visible flicker in the video). The rule is recorded in ARCHITECTURE §7 so a future change to the cursor or to a waiting action revisits it.
- **Risk:** Text matches across a line wrap or with odd whitespace. innerText keeps line breaks.
  - Mitigation: both the page text and the needle are whitespace-normalised (`strings.Fields` join) before the substring check. The needle is case-sensitive and does not match text in iframes, shadow DOM or canvas: documented limit (#12 accepts it).
- **Risk:** The MCP SDK's typed-handler output: returning a hand-built `CallToolResult` with `Content` may change how the JSON text and the structured content are produced, so flags-off output could drift from the old bytes.
  - Mitigation: step 12 pins the current bytes before the change, and step 14 compares them after. If the SDK writes the text with a different key order, the handler writes the JSON itself with the same struct order.
- **Risk:** The 900000 ms cap now includes text and idle timeouts, so an existing-looking script with several long text waits fails at queue time where it used to pass. Only new scripts can use the new forms, so no existing script changes.
  - Mitigation: the error message names the step and the sum; the decision is recorded as D1.
- **Risk:** `Thumbnail` on a 1920x1080 PNG decodes ~2 M pixels in Go; on a slow host that is some tens of milliseconds, and an unusually noisy page could be near the 1 MiB cap.
  - Mitigation: the cap omits the image rather than failing the call (`screenshotOmitted: true`); the snapshot and text still return.
- **Risk:** The playwright-go API (the `Caret` screenshot option name, `Screenshot` returning bytes) differs from what this plan assumes in v0.6201.1.
  - Mitigation: step 9 checks the signatures against the module before writing; the `ViewportPNG` method is the only place they appear.

## Test Strategy

**Light (run in implementation, whichever the user selects: `make lint`, `make vet`, `make test`, or `go test` on the touched packages)**
- **Unit, script:** both wait forms accepted and rejected with pointers; default timeout; blank text; idle bounds and idle > timeout; the cap sum counts a text wait at its timeout and a selector wait not at all; the schema maxima equal the Go constant; the round trip.
- **Unit, executor (fake `Page`, fake clock):** text found after N polls and normalised; text timeout message carries the visible text; idle reached after a change; idle timeout message carries the snapshot; the wait does not use `ActionTimeout`; cancellation returns `ctx.Err()`; the quiet rule table; narrated waits are unaffected (recorder fake: a narrated text wait still waits for the clip, BR-003).
- **Unit, explorer (fake `Session`):** flags off call nothing extra; `text` and `textTruncated`; `screenshot` returns the thumbnail; `Thumbnail` on synthetic images (size, average, cap).
- **Unit, mcpserver (in-memory transport, fake `Explorer` browser):** golden of the flags-off text; two content items when a PNG comes back; the schema has the two booleans and no `$defs`.
- **Integration:** none new; `get_script_schema` is covered by the existing schema test extended in step 5.
- **Manual (not a plan step, only if the user asks):** one render by hand with `wait: {idle: 1500}` and a `wait: {text}`, recording the probe time per call and the sync result in the Implementation Log.

**Heavy (not part of any plan step)**
- **For `/screencaster-e2e`:** (1) a fixture page shows `Done.` after 2 s, a render with `wait: {text: "Done.", timeout: 10000}` succeeds and fails with the visible text on a 1 s timeout; (2) a static fixture page reaches `wait: {idle: 1500}` and a page with a CSS infinite animation fails with the snapshot; (3) explore with `screenshot: true` returns a 960-px-wide PNG; (4) explore with `text: true` returns the page's visible text. These need real Chromium and are written only by `screencaster-e2e` with a confirmed contract.
- CI runs the e2e suite on the PR; the plan does not make it a checkpoint.

## Success Checklist

- [ ] All success criteria met (with evidence from the light checks)
- [ ] `make lint`, `make vet` and `make test` clean (when the user selects them; implementation)
- [ ] Heavy checks: none planned; image build and `make image-check` are not affected by this change (no Dockerfile or provider change), so review runs them only if the user asks
- [ ] Code review approved (`screencaster-review`)
- [ ] PRD and ARCHITECTURE (next minor versions) and CODE_QUALITY updated (Fit with Project Docs)
- [ ] No regressions: flags-off `explore_page` golden unchanged; existing `wait` forms (`<ms>`, `<selector>`) unchanged; existing scripts in `testdata/` still parse
- [ ] User action (not Claude): commit, merge, and any release are the user's; nothing is pushed by this plan

## Timeline & Estimates
- Phase 1 (script, executor, fakes; CP1–CP2): ~3 hours
- Phase 2 (browser adapter, explore flags, mcpserver goldens; CP3–CP4): ~3 hours
- Phase 3 (docs, review, optional measurement; CP5): ~1.5 hours
- **Total**: ~7.5 hours (rough estimate, plus buffer)

## Open Questions

None open. Decided (recorded so the implementer does not reopen them):
- Grouping: #12 and #23 in one spec (user choice).
- `wait: {text}` matches DOM text only (innerText); no OCR, no xterm buffer; canvas is a documented limit (user choice).
- `wait: {idle}` polls a viewport screenshot about every 200 ms and compares bytes (sha256) (user choice).
- `explore_page`: `text: true` (innerText, capped, own `textTruncated`) and `screenshot: true` (PNG image content, about 960 px wide, size cap); both off by default (user choice).
- Text and idle waits count toward the 900000 ms cap at their `timeout`; default timeout 30000 ms, max 300000 ms (planning decision).
- Probe format stays PNG; if the manual measurement shows it is too heavy in recording mode, the switch is a follow-up with its own decision, not part of this spec.

## Implementation Log
(Empty. screencaster-implement appends one line per step event here, so work can resume in a new session. Decisions from `AskUserQuestion` answers are also recorded here as `- Decision: <question>: <answer>`)
- Decision: workspace: current-branch (main, after render-job-control and http-auth)
- Decision: checks: tests, vet (touched packages per step), lint once at the end of the spec
- Step 12 — done first — files: internal/adapters/mcpserver/golden_test.go — flags-off explore_page text pinned before any change
- Step 1-5 — done — files: internal/domain/script/script.schema.json, script.go, step.go, pagewait_test.go — wait object forms (nested if/then/else in the schema keeps the integer branch's `then.maximum`), WaitText/WaitIdle, constants, waitShapeErrors, cap counting; the cap message text is unchanged (an existing test pins it), text/idle just add to the sum
- Step 6-8 — done — files: internal/domain/executor/executor.go, idle.go, executor_test.go, pagewait_test.go; fakes in recorder/shooter/explorer tests — Page gains VisibleText, ViewportPNG, AriaSnapshot; waitText/waitIdle on an injectable clock; quiet rule; executor.Cut (moved from explorer)
- Step 9 — done — files: internal/adapters/browser/browser.go — VisibleText, ViewportPNG (caret hidden, animations left running)
- Step 10-11 — done — files: internal/app/explorer/shot.go, explorer.go + tests — Thumbnail (stdlib box filter), Text/Screenshot inputs and outputs; explorer.Session lost its own AriaSnapshot line (inherited from executor.Page)
- Step 13-14 — done — files: internal/adapters/mcpserver/server.go, server_test.go, golden_test.go — flags, hand-built result with an ImageContent (the SDK writes the JSON text only when Content is empty; sortedJSON reproduces its alphabetical keys)
- Step 15 — done — files: docs/PRD.md (1.9, decisions 101-102), docs/ARCHITECTURE.md (0.9), docs/CODE_QUALITY.md. D1/D2 became decisions 101/102
- Final — go vet -tags e2e ./..., go test -race ./..., golangci-lint run ./...: clean. Manual probe-cost measurement in recording mode not done (needs Chromium; for /screencaster-e2e or the user)
- Handoff — mode: current-branch — branch: main — base: e8879b5 — checks: tests, vet, lint — changed: internal/domain/script/{script.go,step.go,script.schema.json,pagewait_test.go}, internal/domain/executor/{executor.go,idle.go,executor_test.go,pagewait_test.go}, internal/domain/recorder/recorder_test.go, internal/domain/shooter/shooter_test.go, internal/adapters/browser/browser.go, internal/app/explorer/{explorer.go,shot.go,explorer_test.go,shot_test.go}, internal/adapters/mcpserver/{server.go,server_test.go,golden_test.go}, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md — preexisting: earlier specs' changes (same session, uncommitted), specs/*.md untracked — checkpoints: 5/5

