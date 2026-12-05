# Per-task folder layout `.screencaster/<name>/{schema,output,helpers}` — Implementation Plan

## Summary
`create_demo` writes a demo to `demos/<name>.yaml`, its videos to `demos/output/` and card pictures to `demos/assets/`. A mock environment the demo needs (an HTML page that looks like a terminal, a tiny mock server) has no defined home. New layout for every task made by `create_demo`: `.screencaster/<name>/schema/<name>.yaml`, `.screencaster/<name>/output/`, `.screencaster/<name>/helpers/` (mocks and card pictures). A script in such a `schema/` folder defaults `outputDir` to `../output`; every other script keeps `output` next to it, so existing `demos/` keep working with no migration. Helpers are plain files: Claude writes and runs them, screencaster never does. Amends decision 62 (new decision 88). Base: branch `main` at `93029a7` (planned at `a0d88d3`; main then gained security hardening #9 and subtitles #10, checked: no conflict, see Rebase notes). Local uncommitted work: untracked `specs/create-demo-interview.md` (also rewrites `create_demo.md` and claims decision 88); a worktree cannot see it and this plan does not depend on it. GitHub issue: #26.

## Success Criteria
- `prompts/get create_demo` names `.screencaster/<name>/schema/<name>.yaml`, `.screencaster/<name>/output/` and `.screencaster/<name>/helpers/`, asks "per task or shared" when a helper is needed (default per task, shared = `.screencaster/helpers/`), and tells Claude to start a mock on the Docker bridge address only, then stop it. Marker test covers each.
- `Prepare` with a script at `<work>/.screencaster/x/schema/x.yaml` and no `outputDir` gives `OutputDir = <work>/.screencaster/x/output`; `demos/x.yaml` still gives `<work>/demos/output` (existing `plan_test.go` cases pass unchanged).
- In the task layout, `name` that differs from the folder, and folder `tmp`, `helpers` or `manual`, fail validation at `/name` before any browser or TTS work (`render_video` refuses with no job row; CLI exits 1).
- `get_options.existingDemos` also lists valid names from `.screencaster/*/schema/*.yaml`.
- `intro.image: ../helpers/logo.png` from a task script resolves and passes; `../../../x.png` is still rejected.
- `make lint`, `make vet`, `make test` clean. PRD, ARCHITECTURE, CODE_QUALITY and README agree.

## Scope & Constraints
- **In scope:** `internal/app/renderer/plan.go` (layout-aware default, task checks); `internal/adapters/mcpserver/server.go` (`existingDemos`); `create_demo.md`; unit tests; PRD (FR-001, FR-002, FR-018, FR-019, FR-020, BP-004, §13 files, decision 88); ARCHITECTURE (§11, decision 88); CODE_QUALITY DRY row; README.
- **Out of scope:** any new script key or step; screencaster starting helpers; a migration of `demos/`; `.gitignore` change (`.screencaster/` is already ignored in full: user choice); a fourth `assets/` folder; renaming screenshot output (`<outputDir>/<name>/screenshots/` stays, so a task's PNGs land in `.screencaster/<name>/output/<name>/screenshots/`); e2e; release, tags, image builds; editing `specs/create-demo-interview.md`.
- **Hard constraints:** BR-001 (no helper start inside a render, the mock runs before `render_video`); BR-004 (a down mock fails the step, nothing published); BR-006 (output publish path unchanged); BR-010 (YAML stays one self-contained file, helpers are referenced by relative path like card images); Decision 62 (every path resolves against the demo's folder and stays inside the working dir); nothing new on MCP stdout; `demos/` scripts unchanged.
- **Trade-offs:** a layout-aware default (about 10 lines in Go) instead of making the prompt write `outputDir: ../output` each time: the prompt can forget, Go cannot. The default depends on where the file sits, so copying a script out of `schema/` changes its output folder; an explicit `outputDir` is always honoured.

## Architecture & Design

### High-Level Flow
```
create_demo → get_options (existingDemos: demos/*.yaml + .screencaster/*/schema/*.yaml)
  → interview as today, plus: mock needed? helpers per task (default) or shared
  → explore_page
  → Claude writes mock into .screencaster/<name>/helpers/ (or .screencaster/helpers/)
  → Claude starts the mock on the Docker bridge address (never 0.0.0.0)
  → write .screencaster/<name>/schema/<name>.yaml   (images: ../helpers/<file>)
  → render_video → Prepare: demoDir = .screencaster/<name>/schema → default outputDir ../output
  → poll get_render_status → stop the mock → report paths (.screencaster/<name>/output/)
```

### Key Changes
- **`internal/app/renderer/plan.go`**
  - New `taskOf(workDir, demoDir string) (task string, ok bool)`: ok when `demoDir == <workDir>/.screencaster/<task>/schema` (`filepath.Base(demoDir) == "schema"` and `filepath.Dir(filepath.Dir(demoDir)) == filepath.Join(workDir, ".screencaster")`). Anchored on the work dir, so a stray `.screencaster` elsewhere does not count; `schema/sub/x.yaml` is not a task.
  - Default (the `within(files, req.WorkDir, resolve(demoDir, cmp.Or(s.OutputDir, defaultOutputDir)))` line in `Prepare`): `../output` when `taskOf` is ok, else `defaultOutputDir` (`"output"`). The `within` check (now symlink-aware, decision 84; `within(files, workDir, p)`) and the `/outputDir` message stay as on `main`; `taskOf` is lexical on purpose, and `../output` from `schema/` passes both the lexical and the symlink check.
  - When `taskOf` is ok: folder in `{tmp, helpers, manual}` → `ValidationError{Pointer: "/name", Message: "task folder name is reserved: <folder>"}`; `s.Name != task` → `ValidationError{Pointer: "/name", Message: "name must equal its task folder: <folder>"}`. Both are added to `errs` with the other validation errors (runs for video and screenshots scripts). Reason for the reserved list: `RemoveStaleTemp` empties every entry of `.screencaster/tmp/` at MCP start, `helpers` is the shared folder, `manual` already exists in `.screencaster/`.
  - `internal/domain/script` untouched: this is about paths, so it stays in `app`.
- **`internal/adapters/mcpserver/server.go`:** `existingDemos` globs `demos/*.yaml` and `.screencaster/*/schema/*.yaml`, same parse-skip-sort-compact. `render_video`/`take_screenshots` already accept any path inside the working dir (`renderer.ScriptPath`), so no change there.
- **`internal/adapters/mcpserver/create_demo.md`:** step 4 and step 8 rewritten for the layout (paths, `../helpers/<file>` for `intro.image`/`outro.image`, shared helpers as `../../helpers/<file>`, a developer-supplied picture is copied into `helpers/`); new helper rules: ask per task or shared only when a mock is needed, default per task; write the mock under the helpers folder; serve only on the Docker bridge address; check it answers before `render_video`; stop it after the render, also after a failure; reserved names `tmp`, `helpers`, `manual` are not valid task names. Everything else stays (absolute `goto`, inline `storageState`, cards opt-in, `name` not in `existingDemos`, narration per language). Size stays under 7 KB (3.2 KB today).
- **Data model / MCP tools / CLI flags / dependencies:** none. No script schema change, no new tool, no `go.mod`, Dockerfile or Makefile change.

### Fit with Project Docs
- **PRD:** FR-001 (default `outputDir`: add the `schema/` rule and an acceptance criterion; keep the `demos/` one), FR-002 (`name` equals task folder in the layout), FR-018 (`existingDemos` sources), FR-019 step 4 (path and helpers), FR-020 and BP-004/§13 files (paths), decisions log row 88 (amends 62: default depends on the folder; helpers are files only). BR-001, BR-004, BR-006, BR-010 unchanged.
- **ARCHITECTURE.md:** §11 file layout (both layouts, `helpers/`), decisions row 88 (lives in `app/renderer`, no domain or adapter dependency change). Rules in §4 unchanged.
- **CODE_QUALITY.md:** KISS (one helper function, no new key), YAGNI (no helper runner, no `task:` key, no fourth folder), DRY row "Path base of a demo": add `renderer.taskOf` as the one place that knows the layout. No known debt added.
- **README:** CLI examples keep `demos/my-demo.yaml` (any path in the working dir works); `.mcp.json` note: `<project>` = the folder that holds `.screencaster/` and `demos/`; one sentence on the task layout.
- **Docs to update:** the list above; `specs/create-demo-interview.md` later needs the new paths and decision 89 (note only, user's follow-up).

### Alternative Approaches Considered
- **A `task:` key in the YAML:** a schema field and a second source of truth for a path the folder already states. Rejected (YAGNI).
- **Prompt writes `outputDir: ../output`, Go unchanged:** zero Go, but depends on the LLM every time. Rejected by the user (default in Go).
- **New default for all scripts (`<work>/.screencaster/<name>/output`):** breaks old demos' output location. Rejected by the user (old keep working).
- **Screencaster starts helpers (`helpers:` in the script):** process management, new failure path, large schema change. Rejected by the user (files only).
- **Layout rules only in the prompt:** leaves the `tmp` deletion hazard. Rejected; Go checks it.

## Implementation Steps
1. [x] `internal/app/renderer/plan.go`: add `taskOf(workDir, demoDir)`; in `Prepare` use `../output` as the default `outputDir` for a task script, `output` otherwise.
2. [x] `internal/app/renderer/plan.go`: for a task script, add the `/name` errors (reserved folder `tmp`/`helpers`/`manual`, `name` ≠ folder) to `errs` in `Prepare`.
3. [x] `internal/app/renderer/plan_test.go` (use the existing `Files` fakes in `filestest_test.go`, which already implement `Lstat`/`EvalSymlinks`): tests for task default `../output` (work dir set, script at `.screencaster/x/schema/x.yaml`), `demos/` default unchanged, explicit `outputDir` honoured in a task, `schema/sub/x.yaml` and a `.screencaster` outside the work dir are not tasks, reserved folders, name ≠ folder, `../helpers/logo.png` card image resolves, `../../../x.png` rejected; screenshots script in a task gets the same default.
4. [x] `internal/adapters/mcpserver/server.go`: extend `existingDemos` with the `.screencaster/*/schema/*.yaml` glob; extend `TestGetOptions` in `server_test.go` (task script listed, invalid file skipped, `demos/` names kept).
5. [x] `internal/adapters/mcpserver/create_demo.md`: rewrite steps 4 and 8 and add the helper rules (see Key Changes); check size under 7168 bytes.
6. [x] `internal/adapters/mcpserver/server_test.go`: update `TestPrompt_createDemo` markers (replace the `4. Write \`demos/<name>.yaml\`` marker; add markers for the three folders, the per task/shared question, `../helpers/`, bridge address only, reserved names); keep `TestPrompt_createDemoMentionsScreenshots` markers.
7. [x] `docs/PRD.md`: FR-001, FR-002, FR-018, FR-019, FR-020, BP-004, §13 files, decisions row 88.
8. [x] `docs/ARCHITECTURE.md`: §11 layout and bullets, decisions row 88. Also remove the stray `>>>>>>> e92bff6 ...` line and the duplicate `| 82 | Subtitles ...` row below row 87 (identical to row 87; leftover of the #10 merge on `main`).
9. [x] `docs/CODE_QUALITY.md`: DRY row "Path base of a demo".
10. [x] `README.md`: `.mcp.json` note and one sentence on the task layout.
11. [x] Consistency grep (`grep -rn "demos/assets\|demos/output\|demos/<name>" docs README.md internal`): only legacy-layout mentions remain; decision 88 appears once per log.
12. [x] Fix R1: server-level test that `render_video` refuses a task script with the wrong `name` or a reserved folder and leaves no job row (`internal/adapters/mcpserver/server_test.go`)

## Checkpoints (Todo List)
- [x] CP1 — Renderer: steps 1-3; `go test ./internal/app/renderer/...` green (old `demos/` cases unchanged) — files and tests written; `go test` not run (no checks selected)
- [x] CP2 — MCP server: step 4; `go test ./internal/adapters/mcpserver/...` green for `TestGetOptions` — test written; `go test` not run (no checks selected)
- [x] CP3 — Prompt: steps 5-6; prompt marker tests green, `wc -c create_demo.md` < 7168 — markers written, `create_demo.md` is 4127 bytes (< 7168); tests not run (no checks selected)
- [x] CP4 — Docs: steps 7-10; PRD, ARCHITECTURE, CODE_QUALITY, README updated, decision 88 in both logs — PRD, ARCHITECTURE, CODE_QUALITY, README updated; decision 88 once in each log
- [x] CP5 — Final light verification: step 11; `make lint`, `make vet` and `make test` clean (no e2e: that is `screencaster-e2e`) — consistency grep done (only legacy-layout mentions left); `make lint`, `make vet`, `make test` not run (no checks selected)
- [x] CP6 — Review fixes: step 12; `make lint`, `make vet` and `make test` green (selected checks)

### Risks & Mitigations
- Risk: task named `tmp` lives in `.screencaster/tmp/`, which `RemoveStaleTemp` empties at MCP start and the renderer uses for run dirs.
  - Mitigation: Go rejects folder `tmp` (and `helpers`, `manual`) before render; the prompt lists the reserved names; unit test.
- Risk: the default depends on file location; a script copied out of `schema/` writes elsewhere, a symlinked folder is not followed (`within` is textual).
  - Mitigation: explicit `outputDir` always wins; tests for both; documented in FR-001.
- Risk: mock still running after a failed render, or not up when the render starts (BR-004 abort).
  - Mitigation: prompt says check the port before `render_video` and stop the mock on every path; no Go code involved.
- Risk: two layouts coexist, and `specs/create-demo-interview.md` edits the same `create_demo.md` with old paths (merge conflict, decision 88 clash).
  - Mitigation: this plan goes first; the interview spec is rebased onto the new paths with decision 89 (user's follow-up, not done here).
- Risk: LLM-written helper binds `0.0.0.0` and exposes the mock.
  - Mitigation: prompt rule (bridge address only); screencaster does not run helpers.

## Test Strategy
- **Light (during implementation):** unit tests in `renderer/plan_test.go` (default outputDir both ways, tasks checks, image paths), `mcpserver/server_test.go` (`existingDemos`, prompt markers); `make lint`, `make vet`, `make test`. Fakes as in the existing plan tests (`Files` fake).
- **Integration:** existing `mcpserver` and `sqlite` tests (queue, `RemoveStaleTemp`) stay green; no new seam.
- **Heavy:** none planned. Image build and `make image-check` are not needed (no Dockerfile or provider change); review may run them if selected. No e2e steps.
- **For `/screencaster-e2e`:** `screencaster render .screencaster/x/schema/x.yaml` with no `outputDir` publishes the MP4 in `.screencaster/x/output/`.
- **Manual:** run `/mcp__screencaster__create_demo` for a CLI-style demo that needs a mock terminal page; confirm files land in `.screencaster/<name>/{schema,helpers,output}` and the mock is stopped at the end.

## Success Checklist
- [ ] All success criteria met (with evidence)
- [ ] `make lint`, `make vet` and `make test` clean (implementation)
- [ ] Code review approved
- [ ] PRD, ARCHITECTURE, CODE_QUALITY and README updated and consistent
- [ ] Existing `demos/` scripts render unchanged (default `demos/output`)
- [x] User action: rebase `specs/create-demo-interview.md` onto the new paths with decision 89 (done by the interview spec's implementation)

## Timeline & Estimates
- Implementation: ~2 h (Go change and tests ~1 h, prompt ~0.5 h, docs ~0.5 h)
- Testing: ~0.5 h
- Review + polish: ~1 h
- **Total**: ~3.5 h

## Open Questions
- [ ] None blocking. Defaults taken: screenshots of a task land in `.screencaster/<name>/output/<name>/screenshots/` (name twice, FR-020 stays generic); the shared `.screencaster/helpers/` is not reported by `get_options` (YAGNI).

## Rebase notes (main moved from `a0d88d3` to `93029a7`)
- Checked after security hardening (#9) and subtitles (#10): no step conflicts. `create_demo.md` and `existingDemos` are unchanged on `main`.
- Changed under the plan: `within` is now `within(files, workDir, p)` and follows symlinks (decision 84); `Request`/`Plan` gained `Subtitles` (unrelated); decisions 82-87 are taken in PRD and ARCHITECTURE, so this change is decision 88 and the interview spec follows with 89; `.screencaster/` is now created `0700` (the task folders and videos inside are owner-only, fine for the developer); ARCHITECTURE has a stray merge marker and a duplicate row 82 (step 8 cleans it).
- `existingDemos` reads files with `os.ReadFile` (no symlink check) like the `demos/*.yaml` glob it extends; parity kept, only the name is returned.

## Implementation Log
(Empty. screencaster-implement appends one line per step event here, so work can resume in a new session.)
- Decision: scope: prompt plus layout-aware default outputDir in Go
- Decision: helpers: per task by default, prompt asks per task or shared (`.screencaster/helpers/`)
- Decision: existing demos keep working, no migration
- Decision: `.screencaster/` stays fully git-ignored
- Decision: helpers are files only; card pictures go to the task's `helpers/`
- Decision: `name` equals the task folder, enforced in Go as `/name` error
- Decision: this spec first with decision 88 (82-87 taken by main since planning); `create-demo-interview.md` follows with decision 89
- Decision: workspace: current-branch (main at 93029a7; preexisting untracked: specs/create-demo-interview.md)
- Decision: checks: none (no automated checks selected; code is not compiled or tested by this run)
- Step 1 — started
- Step 1 — done — files: internal/app/renderer/plan.go — added taskOf and task default outputDir ../output (no checks selected, not compiled)
- Step 2 — started
- Step 2 — done — files: internal/app/renderer/plan.go — /name errors for reserved task folders and name != folder (case switch, one error)
- Step 3 — started
- Step 3 — done — files: internal/app/renderer/plan_test.go — 7 tests (task default both script types, explicit outputDir, non-task paths, /name checks, helpers images, outside image). Deviation: the outside-image case uses four '..' (../../../../logo.png) because schema/ is 3 levels below the work dir; three '..' stays inside. Not run (no checks selected)
- Step 4 — started
- Step 4 — done — files: internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go — existingDemos globs .screencaster/*/schema/*.yaml too (stateDir const); new TestGetOptions subtest. Not run (no checks selected)
- Step 5 — started
- Step 5 — done — files: internal/adapters/mcpserver/create_demo.md — new layout, helper question in step 2, mock rules in step 4/5, screenshots path; step numbering 1-8 kept
- Step 6 — started
- Step 6 — done — files: internal/adapters/mcpserver/server_test.go — TestPrompt_createDemo marker 4 replaced, markers for layout, helpers question, bridge address, mock stop, reserved names, no old paths, size < 7168. Not run (no checks selected)
- Step 7 — started
- Step 7 — done — files: docs/PRD.md — BP-001, BP-004, FR-001 (+2 ACs), FR-002 name rule, FR-018, FR-019 step 2 and 4, §13 files, glossary, decision 88. FR-020 and the demos/ user-flow examples (UF, BP-002) left: still valid
- Step 8 — started
- Step 8 — done — files: docs/ARCHITECTURE.md — §11 tree and bullet, decision 88; removed the stray merge marker and duplicate row 82 (identical to 87)
- Step 9 — started
- Step 9 — done — files: docs/CODE_QUALITY.md — DRY row names renderer.taskOf
- Step 10 — started
- Step 10 — done — files: README.md — .mcp.json project-folder wording, one sentence on the task layout
- Step 11 — started
- Step 11 — done — files: none — grep for demos/assets, demos/output, demos/<name> leaves only legacy-layout mentions (ARCHITECTURE tree, PRD FR-001); decision 88 once in PRD and ARCHITECTURE
- e2e test skipped (screencaster-e2e): `screencaster render .screencaster/x/schema/x.yaml` with no outputDir publishes in `.screencaster/x/output/`
- Decision: checks (fix round): lint, vet, tests
- Decision: workspace (fix round): current-branch (from the log)
- Step 12 — started
- Step 12 — done — files: internal/adapters/mcpserver/server_test.go — TestRenderVideo_taskFolderChecksAreToolErrorsAndNoRow: wrong name and reserved folder are tool errors, then the first valid job is queued at position 1 (no row left). Checks pending

## Review
Reviewed 2026-12-05 — checks run: lint (first run hit a tooling error while three checks shared the go cache; re-run: 0 issues, also 0 on a clean HEAD copy), vet (pass), test (pass)
R1. [x] [WARNING] No server-level test that `render_video` refuses a task script with the wrong `name` (or a reserved folder) and creates no job row (success criterion 3) — internal/adapters/mcpserver/server_test.go — add a `TestRenderVideo_*` case writing `.screencaster/x/schema/x.yaml` with `name: other`, expect a tool error `/name: name must equal its task folder: x` and no row
R2. [ ] [SUGGESTION] `.screencaster` is now a string constant in four places — internal/app/renderer/plan.go:33, internal/adapters/mcpserver/server.go:36, cmd/screencaster-mcp/main.go:37, internal/app/renderer/render.go:209 — one exported constant in `app/renderer` (mcpserver may import it), or leave and note it in CODE_QUALITY DRY
R3. [ ] [SUGGESTION] `existingDemos` globs `.screencaster/*/schema/*.yaml` and reads with `os.ReadFile`, so a symlinked file or folder pointing outside the working dir is parsed and its `name` returned (same exposure as the `demos/*.yaml` glob; decision 84 is about renders) — internal/adapters/mcpserver/server.go:381 — skip entries whose `Lstat` is a symlink, or note it as known debt
R4. [ ] [NITPICK] Spec text says `../../../x.png` is still rejected; from `schema/` that path stays inside the work dir, the test uses four `..` — specs/task-folder-layout.md:11 — change to `../../../../x.png`
- Step 12 — checks — make lint, make vet, make test: PASS (run after the fix)
- Handoff — mode: current-branch — branch: main — base: 93029a7 (+ uncommitted work) — checks: lint, vet, tests — changed: README.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, docs/PRD.md, internal/adapters/mcpserver/create_demo.md, internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go, internal/app/renderer/plan.go, internal/app/renderer/plan_test.go, specs/task-folder-layout.md — preexisting: specs/create-demo-interview.md — checkpoints: 6/6 (fix round R1)
