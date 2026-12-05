# Validate press keys (#18) and raise wait limit (#19) — Implementation Plan

## Summary
Two queue-time validation changes in `internal/domain/script`, so the CLI, `render_video`, `take_screenshots` and `explore_page` all get them through `script.Parse`. #18: `press` keys are checked against a static list of Playwright key names, with a hint on a near miss (`Down` → `ArrowDown`); nothing is auto-corrected. #19: one `wait: <ms>` may be up to 300000 ms (was 30000), and the sum of explicit `wait: <ms>` per script is capped at 900000 ms (15 min). Closes #18 and #19.
Base: branch `main`, SHA `b68946f`, tree clean except `specs/screenshots-subtitles-fix.md` (untracked, separate task). Decision numbers below (91, 92) and the PRD/ARCHITECTURE version bump assume that spec (decision 90, PRD 1.4) is implemented first; if not, take the next free numbers and bump the minor version once.

## Success Criteria
- `press: Down` and `press: {key: Down, selector: "#q"}` fail `script.Parse` with one error at `/steps/<i>/press` whose message contains `ArrowDown`; same through `renderer.Prepare`, `render_video` (no job row), `explore_page` actions and the CLI.
- `Control+a`, `a`, `Enter`, `Control+Shift+ArrowLeft`, `ControlOrMeta+a` accepted; every name in the static list accepted; `press: enter` rejected with hint `Enter`; aliases never applied.
- `wait: 120000` and `wait: 300000` accepted; `wait: 300001` rejected at `/steps/<i>/wait`.
- Explicit waits summing to more than 900000 ms rejected at queue time with one error at the step where the running sum first crosses the cap; exactly 900000 accepted; `wait: "<selector>"` not counted.
- Schema `maximum` equals the Go constant (drift test); schema text names both limits, so the tool descriptions tell Claude.
- Executor test: a `Pause` longer than a lowered `ActionTimeout` still completes (documents the BR-004 exemption).
- `make lint`, `make vet`, `make test` clean (when selected).

## Scope & Constraints
- In scope: key-name validation (new `keys.go`), explicit-wait limits, constants, schema text and `maximum`, tests and fixtures, docs.
- Out of scope: auto-correcting aliases; a `{ms}` object form for `wait`; any Playwright call or dependency in `domain`; changing `wait: <selector>` (stays 30 s); a hard runtime timeout for the whole job; CLI/MCP output changes (e.g. printing total wait); e2e; release actions.
- Hard constraints: BR-001 (static, pure checks), BR-004 (30 s bound applies to page actions and `wait: <selector>`, a declared sleep is bounded by its own value and the caps; amended in docs), BR-003 (narrated wait unchanged), BR-008 (a long wait holds the FIFO queue longer; documented), NFR-001 (sleeps add equally to render and video time, ratio unaffected; reasoning only), layering per ARCHITECTURE §3 (`keys.go` uses stdlib + `domain/failure` only).
- Backward compat: existing scripts stay valid (`all-actions.yaml` has `wait: 30000`, `Enter`, `Tab`; `demos/cli-demo/demo.yaml` waits total 46 s; e2e scripts use only `Enter`, `Tab`).
- Total-time wording: the 900000 ms cap bounds explicit sleeps only. Page actions add up to 30 s each. Code and docs call it the "explicit-wait cap" and give total time as a formula (explicit waits + page actions + TTS/assembly), never "total script time".
- Trade-off: exact Playwright names plus a hint over convenience aliases (user choice): a script says what it means.

## Architecture & Design

### Key changes
- **`internal/domain/script/keys.go` (new)**: `playwrightKeys` (static list for the pinned Playwright), `keyAliases` (`Down`→`ArrowDown`, `Up`→`ArrowUp`, `Left`→`ArrowLeft`, `Right`→`ArrowRight`, `Esc`→`Escape`, `Return`→`Enter`, `Del`→`Delete`, `Ins`→`Insert`, `PgUp`→`PageUp`, `PgDn`→`PageDown`, `Ctrl`→`Control`, `Cmd`/`Command`→`Meta`, `Option`→`Alt`), a key check (one rune is always valid; otherwise split on `+`, every part must be in the list, empty part invalid; hint = alias target, else case-insensitive list match, else none), and `pressErrors(s Script)`: one error per bad `Press` at `/steps/<i>/press` (same pointer for string and object form). Messages: `unknown key "Down": did you mean "ArrowDown"?` or `unknown key "Foo": Playwright key names are case-sensitive, e.g. Enter, ArrowDown, Control+a`.
- **`internal/domain/script/script.go`**: constants next to `DefaultCardMs`: `MaxWaitMs = 300000`, `MaxTotalWaitMs = 900000`. `waitErrors(s Script)` sums `Pause` durations in order (not `WaitFor`), one error at `/steps/<i>/wait` at the first crossing: `explicit waits add up to <sum> ms, over the 900000 ms limit per script (15 min): shorten or remove waits`. `Parse` appends `pressErrors` and `waitErrors` after `gotoErrors` and `checkType`. Applies to screenshots scripts and to `explore_page` actions (same `Parse` path).
- **`script.schema.json`**: `wait.then.maximum` 300000; `wait` description: integer 1–300000, sum per script at most 900000, or a selector (30 s limit); `$defs.key` description: Playwright key name (case-sensitive), `Mod+Key` combo such as `Control+a`, or one character, with a short example list; checked in Go, no `enum` or `pattern` (no hint possible).
- **`internal/domain/executor/executor.go`**: comment on `case script.Pause` (sleep is bounded by its own value, not `ActionTimeout`; decision 92). No behaviour change.
- No change in `step.go`, `browser.go`, `plan.go`, `mcpserver/server.go`, `cmd/`.

### Fit with Project Docs
- **PRD**: FR-002 (wait range, cap, key rule), FR-005 (`wait` sleeps its value), FR-008 and BR-004 (30 s bound applies to page actions and `wait: <selector>`, not a declared sleep), decisions 91 (key names) and 92 (wait limits), version bump.
- **ARCHITECTURE**: §4 rule 1 (keys and wait total validated before any work), §7 timeout table (explicit `wait` has its own cap), §16 decisions 91 and 92, version bump.
- **CODE_QUALITY**: DRY table rows for key names/aliases (`domain/script/keys.go`) and wait limits (constants; schema `maximum` held equal by a test); known debt: key list follows the pinned Playwright and is refreshed with the pin bump. KISS/YAGNI: static slice and map, no port, no generated file.

### Alternatives considered
- Schema `enum` of key names: no hint, bloats the tool description. Rejected as the primary check.
- Playwright dry run at queue time: needs a browser; moves the failure, does not remove it. Rejected.
- Auto-correct aliases: rejected by user (hides mistakes, changes the contract).
- Validate only in MCP `enqueue`: CLI and `explore_page` would still fail mid-run. Rejected by user.
- Raise single limit only, no total cap: many 300 s waits make an unbounded job for the FIFO queue. Rejected by user.
- Total counted as measured render time or including selector waits: not known at queue time. Rejected.
- Hard runtime job timeout: larger change (worker, cleanup). Out of scope.

## Implementation Steps
Phase A, press keys (#18)
1. [x] Build the key list from the **pinned** Playwright driver (version in `internal/app/setup/pins.env`; read `usKeyboardLayout.js` and the `Keyboard.press` parsing in its `playwright-core`; a copy found in other local projects is not the pin). Record the combo grammar (modifier positions, `ControlOrMeta`, `+` handling, lone modifier) in a comment in `keys.go`.
2. [x] Create `internal/domain/script/keys.go` with `playwrightKeys`, `keyAliases` and the key check.
3. [x] Implement `pressErrors` in `keys.go` and call it from `Parse` in `script.go`.
4. [x] Update `script.schema.json` `$defs.key` description.
5. [x] Fixtures `testdata/scripts/invalid/press-unknown-key.yaml` (`press: Down`) and `testdata/scripts/valid/press-combo.yaml` (`Control+a`, `a`, `Enter`); register in `TestParse_invalidSamples` and `TestParse_validSamples` (`script_test.go`).
6. [x] `script_test.go` `TestParse_eachActionShape`: `Down` (pointer `/steps/0/press`, message contains `ArrowDown`), `enter` (hint `Enter`), `Esc` (hint `Escape`), `Ctrl+a` (hint `Control+a`), `Control+a` valid, object form `{key: Down, selector: "#q"}` error.
7. [x] `keys_test.go`: every list name valid; every alias rejected with its mapped hint; single runes valid; lone `+` valid; `Control+` invalid; combo cases settled in step 1.
8. [x] `ParseSteps` test: `{"press":"Down"}` returns the hint error at `/steps/0/press` (explore_page path).

Phase B, waits (#19)
9. [x] `script.go`: add `MaxWaitMs`, `MaxTotalWaitMs` with comments (FR-002, BR-004, decision 92); `waitErrors` wired into `Parse`.
10. [x] `script.schema.json`: `wait.then.maximum` 300000 and the `wait` description.
11. [x] `script_test.go`: change the `wait: 30001` case (~line 386) to `300001`; add `120000` and `300000` valid; 3×`300000` valid (exactly 900000); 4×`240000` one error at `/steps/3/wait` with the total; 4×`wait: "#x"` valid; a screenshots script obeys the same total.
12. [x] Drift test: `SchemaJSON()` `wait.then.maximum` equals `MaxWaitMs`; `MaxTotalWaitMs >= MaxWaitMs`.
13. [x] Fixtures `testdata/scripts/valid/wait-long.yaml` and `testdata/scripts/invalid/wait-total-over-cap.yaml`; register them.
14. [x] `internal/domain/executor/executor_test.go`: set `ActionTimeout` to 10 ms (restore with `defer`), run `Pause{D: 50ms}`, expect no error; add the comment on `case script.Pause` in `executor.go`.
15. [x] Check `mcpserver/server_test.go` (~line 760, example validated against the schema embedded in the `render_video` description) still passes after the schema text change.

Phase C, docs
16. [x] `docs/PRD.md`: FR-002, FR-005, FR-008, BR-004, decisions 91 and 92, version bump.
17. [x] `docs/ARCHITECTURE.md`: §4 rule 1, §7 timeout table, §16 decisions 91 and 92, version bump.
18. [x] `docs/CODE_QUALITY.md`: DRY rows and the known-debt note.

## Checkpoints (Todo List)
- [x] CP1 — Press keys: steps 1–8; `go test ./internal/domain/script/...` green, `make vet` clean — checks not selected, not run
- [x] CP2 — Waits: steps 9–13; `go test ./internal/domain/script/...` green (drift test included) — checks not selected, not run
- [x] CP3 — Executor and tool description: steps 14–15; `go test ./internal/domain/executor/... ./internal/adapters/mcpserver/...` green — checks not selected, not run
- [x] CP4 — Docs: steps 16–18; PRD, ARCHITECTURE and CODE_QUALITY updated (grep `900000`, `300000`, `ArrowDown` matches code and docs)
- [x] CP5 — Final light verification: `make lint`, `make vet`, `make test` clean (no e2e: that is `screencaster-e2e`); `-tags e2e` files still compile under `make vet` — not run: no checks selected

## Risks & Mitigations
- Risk: key list incomplete → a script that worked is now rejected. Mitigation: build from the pinned driver (step 1), test every listed name, any single character stays valid; repo scripts use only `Enter`/`Tab`.
- Risk: Playwright version drift on a pin bump. Mitigation: debt note ties the list refresh to the pin bump.
- Risk: combo grammar (`Control++`, lone modifier, `ControlOrMeta`) differs from a plain split. Mitigation: settle from the driver source in step 1 and pin it by tests.
- Risk: "every action 30 s" read as covering `wait: 120000`. Mitigation: docs, schema text and the executor test state and pin the exemption.
- Risk: a 15 min script blocks the FIFO queue (BR-008) and records a long static WebM. Mitigation: the cap is the bound; documented, queue unchanged.
- Risk: schema `maximum` and `MaxWaitMs` drift. Mitigation: drift test (step 12).
- Risk: cap also applies to `explore_page` actions. Mitigation: harmless and consistent (same `Parse` path).
- Risk: wrong alias hint misleads. Mitigation: short fixed map, one test per entry.

## Test Strategy
- **Light** (lint, vet, `go test`): table tests for key validity, hints, pointers, object form, `ParseSteps` path; wait bounds (0, 1, 300000, 300001), cap at/under/over, selector waits not counted, first-crossing pointer, screenshots scripts; drift test; fixtures in the existing valid/invalid tables; executor sleep exemption test.
- **Heavy**: none planned (no Dockerfile, provider or pin change; image build and `make image-check` not needed).
- For `/screencaster-e2e`: none needed; existing CI e2e scripts stay valid.
- Manual: none.

## Success Checklist
- [ ] All success criteria met
- [ ] `make lint`, `make vet`, `make test` clean (implementation)
- [ ] Code review approved
- [ ] PRD, ARCHITECTURE, CODE_QUALITY updated
- [ ] No regressions in existing demo scripts

## Timeline & Estimates
- Implementation ~3 h (key list from the pinned driver is the long part), tests ~2 h, docs/review ~1 h. Total ~6 h.

## Open Questions
- [x] Single `wait` max 300000; `wait: <ms>` form only; total cap on sum of explicit waits, 900000 ms (user: 300000 and sum cap chosen; 900000 value proposed, adjust if wanted).
- [x] Keys validated in `script.Parse`; exact Playwright names, hint only (user).
- [x] Defaults taken: total-error pointer at the first crossing step; press pointer `/steps/<i>/press` for both forms; cap applies to screenshots scripts and `explore_page`; decisions 91/92; no README change.
- [x] Combo grammar details (`Control++`, lone modifier): settled from the pinned driver in step 1 (valid; see keys.go).

## Implementation Log
- Decision: workspace: current-branch (main, b68946f; spec screenshots-subtitles-fix implemented first, uncommitted)
- Decision: checks: none
- Step 1 — started
- Step 1 — done — files: internal/domain/script/keys.go (comment) — pinned playwright-core 1.62.1 tarball fetched from the registry, sha256 verified against pins.env, read from lib/coreBundle.js (usKeyboardLayout + Keyboard.press). Grammar: split on `+` only after a non-empty token; every token is a key (so `Shift` alone, `+`, `Control++` valid; `Control+`, `++` invalid); ControlOrMeta resolves per platform; names case-sensitive. Deviation note: driver accepts only US-layout characters, spec keeps "one rune always valid" (documented in keys.go)
- Step 2 — done — files: internal/domain/script/keys.go — playwrightKeys, keyAliases, splitKey, keyHint, keyProblem
- Step 3 — done — files: internal/domain/script/keys.go, internal/domain/script/script.go — pressErrors wired into Parse after gotoErrors/checkType
- Step 4 — done — files: internal/domain/script/script.schema.json — $defs.key description
- Step 5 — started
- Step 5 — done — files: testdata/scripts/invalid/press-unknown-key.yaml, testdata/scripts/valid/press-combo.yaml, internal/domain/script/script_test.go — registered in valid, invalid and one-root-cause tables
- Step 6 — done — files: internal/domain/script/script_test.go — eachActionShape press cases (Down, object form, enter, Esc, Ctrl+a, Control+a); new TestParse_pressKeyHints asserts the hint messages
- Step 7 — done — files: internal/domain/script/keys_test.go — every name, every alias hint, combo grammar from the driver, hint fixes every bad token, splitKey
- Step 8 — done — files: internal/domain/script/script_test.go — ParseSteps press cases (unknown key error at /steps/0/press, ArrowDown valid)
- Step 9 — started
- Step 9 — done — files: internal/domain/script/script.go — MaxWaitMs, MaxTotalWaitMs with comment; waitErrors (first crossing, one error) wired into Parse
- Step 10 — done — files: internal/domain/script/script.schema.json — wait maximum 300000 and description (both limits)
- Step 11 — done — files: internal/domain/script/script_test.go — 30001 now valid, 120000/300000 valid, 300001 invalid; TestParse_explicitWaitTotal (exact cap, 4x240000 at /steps/3/wait, selector waits uncounted, screenshots script)
- Step 12 — done — files: internal/domain/script/script_test.go — TestSchema_waitMaximumEqualsMaxWaitMs
- Step 13 — done — files: testdata/scripts/valid/wait-long.yaml, testdata/scripts/invalid/wait-total-over-cap.yaml, internal/domain/script/script_test.go — registered
- Step 14 — done — files: internal/domain/executor/executor_test.go, internal/domain/executor/executor.go — TestRun_waitMsIsNotBoundedByActionTimeout, comment on case script.Pause
- Step 15 — done — files: none — mcpserver example (wait: 1000) still valid; embedded schema text change does not touch the example test (not run: no checks selected)
- Step 16 — started
- Step 16 — done — files: docs/PRD.md — BR-004 rule + exception, FR-002 press/wait lines, FR-005, FR-008, decisions 91 and 92, v1.5
- Step 17 — done — files: docs/ARCHITECTURE.md — §4 rule 1, §7 timeout table row, §16 decisions 91 and 92, v0.5 (Based on PRD v1.5)
- Step 18 — done — files: docs/CODE_QUALITY.md — two DRY rows, known-debt note (list follows the pin; one-character leniency)
- Handoff — mode: current-branch — branch: main — base: b68946f — checks: none — changed: docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, internal/domain/script/keys.go, internal/domain/script/keys_test.go, internal/domain/script/script.go, internal/domain/script/script.schema.json, internal/domain/script/script_test.go, internal/domain/executor/executor.go, internal/domain/executor/executor_test.go, testdata/scripts/invalid/press-unknown-key.yaml, testdata/scripts/invalid/wait-total-over-cap.yaml, testdata/scripts/valid/press-combo.yaml, testdata/scripts/valid/wait-long.yaml — preexisting: screenshots-subtitles-fix changes (same session, uncommitted), specs/*.md untracked — checkpoints: 5/5
