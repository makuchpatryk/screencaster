# Demo plan file (`create_plan` + `specs/<name>.md`) — Implementation Plan

## Summary
Today `create_demo` interviews the developer and shows the storyboard only in chat, so the plan is lost when the session ends and the developer cannot edit it by hand. A new MCP tool `create_plan` creates an empty plan template at `.screencaster/<name>/specs/<name>.md` (next to `schema/`, `output/`, `helpers/`, decision 88). The `create_demo` prompt calls it early, Claude fills the file after the interview and `explore_page`, the developer approves with `AskUserQuestion` as today, Claude re-reads the file and sets `Status: approved`. Only then does it write the YAML and render. New decision 95 (amends 89) and new FR-023. Base: branch `main` at `af70e2d`, clean tree, no unmerged branch relied on. GitHub issue: #31.

## Success Criteria
- `create_plan {name: "invite-user"}` creates `.screencaster/invite-user/specs/invite-user.md` from the embedded template (heading with the name, a `Status: draft` line, every section heading with `TODO`), and returns `{path: ".screencaster/invite-user/specs/invite-user.md", status: "draft"}` (MCP test).
- `create_plan` refuses with a tool error and writes nothing when the name breaks `^[a-z0-9-]{1,64}$`, is `tmp`/`helpers`/`manual`, when `.screencaster/<name>/` already exists (any content; the message names the path, and names `specs/<name>.md` when it exists so the prompt can continue from it), or when `.screencaster/<name>` would resolve outside the working directory through a symlink (table test).
- The `create_demo` prompt: calls `create_plan` right after the topic question; fills `specs/<name>.md` (Read before Edit, every section, no `TODO` left, never secrets); asks `Approve and build` / `Change something`; re-reads the file after approval and sets `Status: approved`; writes no YAML and calls no `render_video` / `take_screenshots` unless the file says `Status: approved` (marker tests); the prompt stays under 7168 bytes.
- `render_video`, `take_screenshots`, `get_options.existingDemos` and `demos/*.yaml` behave exactly as before (existing tests unchanged and green).
- PRD (FR-019, FR-023, BP-004, UF-004, §19 milestone list, decision 95), ARCHITECTURE (§3, §11, decision 95), CODE_QUALITY (DRY row) and README say the same thing; `make lint`, `make vet`, `make test` clean.

## Scope & Constraints
- **In scope:** new MCP tool `create_plan` (FR-023); `create_demo` prompt flow (FR-019, BP-004, UF-004); embedded plan template; name rule exported once (`domain/script`, `renderer`); a generic in-workdir path check exported from `renderer`; docs.
- **Out of scope:** any gate in `render_video` or `take_screenshots` (user decision: enforcement is prompt-only); parsing `specs/<name>.md` contents in Go; an approve tool; a machine-readable plan; a delete/reset tool; listing plan-only folders in `existingDemos`; changes to the script schema, `demos/`, the worker, SQLite or `cmd/`; e2e; image builds; release, tags, pushes.
- **Hard constraints:**
  - BR-006: never overwrite — `specs/<name>.md` is created with `Files.CreateExcl`; an existing task folder is refused before anything is written.
  - No secrets in `specs/<name>.md`: no `storageState`, cookies, localStorage, tokens; only "login needed: yes/no" (template comment + prompt rule).
  - `.screencaster/` stays `0700` (decision 85): the tool creates `.screencaster/<name>/` with `0o700` and never chmods the parent.
  - MCP stdout carries only protocol frames (ARCHITECTURE §12): the handler logs nothing to stdout; covered by `TestHandlers_writeNothingToStdout`.
  - Path stays inside the working directory, symlinks resolved (security audit M3), via the same `within` logic `render_video` uses.
  - Offline, no new Go module, no Dockerfile or `Makefile` change.
  - Backward compatible: existing demos and task folders keep working; only new demos made through `create_demo` get a plan.
- **Trade-offs:**
  - Prompt-only gate: a model that ignores the prompt can still render a draft; accepted by the user to keep `render_video` and manual scripts untouched.
  - Template-only server: Go knows the template, not the filled content; a renamed heading or a leftover `TODO` is not caught in code. Cheaper and avoids a second schema.
  - "Folder exists → refuse" is the simplest collision rule; the cost is that a plan cannot be added to an old task folder (pick a new name).

## Architecture & Design

### High-Level Flow
```
/create_demo [description]
  1. get_options
  2. interview Q1: topic and goal → propose title + task name <name>
       (regex, not tmp/helpers/manual, not in existingDemos)
  3. create_plan {name} → .screencaster/<name>/specs/<name>.md  (Status: draft, TODO sections)
       error "task folder exists" + specs/<name>.md named → Read it, continue from it
       error "task folder exists" without specs/<name>.md → propose another name
  4. rest of interview (audience … show/avoid), as today
  5. check_url, explore_page (real selectors)
  6. Read specs/<name>.md, fill every section once (keep headings + Status line, no TODO, no secrets)
     show it in chat → AskUserQuestion: Approve and build | Change something
       change → ask what, Edit specs/<name>.md, show, ask again
  7. Read specs/<name>.md again (manual edits count, the file wins), set "Status: approved"
  8. only if Status: approved → write schema/<name>.yaml (+ helpers, mocks) from the file
  9. render_video → get_render_status → report paths   (screenshots: same gate)
```

### Key Changes
- **`internal/domain/script/name.go`** (new): `const NamePattern = `^[a-z0-9-]{1,64}$``, `func ValidName(name string) bool` (compiled once). `name_test.go`: table cases plus a guard test that `NamePattern` equals the `name.pattern` in the embedded `script.schema.json` (`SchemaJSON()`), so the rule has one source with a drift check (CODE_QUALITY DRY).
- **`internal/app/renderer/plan.go`**:
  - `func IsReservedTask(name string) bool { return slices.Contains(reservedTaskNames, name) }`; `Prepare` calls it (no behaviour change).
  - `func PathInside(files Files, workDir, field, p string) (string, error)` — wraps `within` with `outsideWorkDir(field, p)`; `ScriptPath` becomes `return PathInside(files, workDir, "script", p)` (same message as today, existing tests unchanged).
- **`internal/adapters/mcpserver/spec_template.md`** (new, `go:embed` next to `create_demo.md`). Exact content (`{{name}}` replaced at creation):
  ```markdown
  # {{name}} — demo plan

  Status: draft

  <!-- Filled in by Claude after the interview, in the developer's language. Never write cookies, localStorage, tokens or a storageState here: say only whether a login is needed. Status becomes "approved" only after the developer approves this plan. -->

  ## Title
  TODO

  ## Audience
  TODO: release-notes, sales or marketing

  ## Length
  TODO: seconds (about 150 spoken words per minute)

  ## App
  TODO: address (http://<hostAddress>:<port>/...); login needed: yes or no

  ## Languages and voices
  TODO: language codes and the voice for each

  ## Audio and subtitles
  TODO: narration yes or no; subtitles on or off

  ## Start and end cards
  TODO: none, the built-in card, or a card with a picture (which one)

  ## Helpers
  TODO: mock environment yes or no; for this task only or shared

  ## Show and avoid
  TODO

  ## Scenes
  1. TODO
     - On screen: TODO
     - Narration: TODO
     - Seconds: TODO
  ```
- **`internal/adapters/mcpserver/plan.go`** (new; logic lives with `create_demo`, user decision):
  ```go
  //go:embed spec_template.md
  var specTemplate string

  // The plan sits in specs/ inside the task folder, named like the schema: specs/<name>.md.
  const specDir = "specs"

  type planIn struct {
      Name string `json:"name" jsonschema:"task name: lowercase letters, digits and hyphens; the demo's folder and name"`
  }
  type planOut struct {
      Path   string `json:"path"`   // relative to the project directory, slash-separated
      Status string `json:"status"` // always "draft"
  }

  func (h handlers) createPlan(_ context.Context, _ *mcp.CallToolRequest, in planIn) (*mcp.CallToolResult, planOut, error)
  ```
  Order inside `createPlan` (all writes through `h.Files`, never `os` directly):
  1. `!script.ValidName(in.Name)` → error `name must match ^[a-z0-9-]{1,64}$: <name>`; `renderer.IsReservedTask` → `task folder name is reserved: <name>` (same wording as `Prepare`'s `/name` errors).
  2. `dir, err := renderer.PathInside(h.Files, h.WorkDir, "name", filepath.Join(stateDir, in.Name))` (symlink escape refused).
  3. `h.Files.Lstat(dir)` succeeds → error `task folder already exists: .screencaster/<name>/`; if `<dir>/specs/<name>.md` exists, append `; its plan is .screencaster/<name>/specs/<name>.md: read it and continue from it`. Any other Lstat error than not-exist → returned.
  4. `h.Files.MkdirAll(filepath.Join(dir, specDir), 0o700)` (creates the task folder and `specs/`); `w, err := h.Files.CreateExcl(filepath.Join(dir, specDir, in.Name+".md"))`; write `strings.ReplaceAll(specTemplate, "{{name}}", in.Name)`; close; on write/close error remove the partial file (BR-004 spirit).
  5. Return `planOut{Path: filepath.ToSlash(<rel>), Status: "draft"}`.
- **`internal/adapters/mcpserver/server.go`**: register next to `get_options`:
  `mcp.AddTool(s, &mcp.Tool{Name: "create_plan", Description: ...}, h.createPlan)`. Description: "Create the plan of a new demo before its storyboard: `.screencaster/<name>/specs/<name>.md`, an empty template with `Status: draft` and TODO sections, in the demo's task folder. `name` is the task name (lowercase letters, digits, hyphens; not tmp, helpers or manual; not in `existingDemos`). Fails without writing when the task folder already exists; the error names its specs/<name>.md if there is one, to read and continue. Fill the file with your file tools; never write secrets into it. The server never reads it back." Package comment adds FR-023; `New`'s comment "six tools" → "seven tools".
- **`internal/adapters/mcpserver/create_demo.md`**: rework steps 2, 4, 5 per the flow. New sentences (marker-tested): "Right after the topic, propose a task name ... and call `create_plan` with it"; "Read `.screencaster/<name>/specs/<name>.md` and fill every section ... leave no TODO"; "Never write cookies, localStorage, tokens or a storageState into specs/<name>.md"; "After `Approve and build`, read specs/<name>.md again (the developer may have edited it; the file wins) and change its line to `Status: approved`"; "Write no YAML and call neither `render_video` nor `take_screenshots` unless specs/<name>.md says `Status: approved`". Kept: one question per call, interview order, "Defaults", the `AskUserQuestion` fallback, "Never show the YAML for approval", all of step 5's layout, mock, card and picture rules. The storyboard shown in chat is the content of the file. Size < 7168 bytes (today 5349).
- **Script schema / CLI flags / SQLite:** none.
- **Dependencies:** none (stdlib `regexp`, `embed` only).

### Fit with Project Docs
- **PRD:** new FR-023 (`create_plan`: input, output, errors, no overwrite, template headings, no secrets); FR-019 instructions and acceptance criteria follow the new flow; BP-004 steps 3–4 and UF-004 mention the plan file; BR-005 unchanged in substance (approval before the first render, YAML never shown for approval; the storyboard now lives in `specs/<name>.md`); BR-006 kept (CreateExcl, folder-exists refusal); decision 95 amends 89. §19 M-list adds FR-023 next to FR-022.
- **ARCHITECTURE.md:** `adapters/mcpserver` already owns "MCP tools and prompt"; it gets a file write, which adapters may do, and reuses `renderer.PathInside`/`IsReservedTask` and `script.ValidName` (adapters → app → domain, allowed by §3 dependency rules; no new depguard rule). §11 file layout: `.screencaster/<task>/specs/<name>.md`. Decision 95 (rejected: gate in `render_video`; full storyboard as tool input; approve tool; plan in a separate `app` package).
- **CODE_QUALITY.md:** KISS (one tool, one template, no parser); YAGNI (no approve/delete tool, no status check in Go); DRY: name pattern once in `domain/script` with a guard test against the schema, reserved names once in `renderer`, in-workdir check once in `renderer.within`; Separation: `mcpserver` maps errors to tool errors and writes one file, no render logic or SQL (row unchanged). Bent slightly: `mcpserver` gains a tiny bit of file-creation logic instead of an `app` package — user decision, keeps it next to `create_demo`.
- **Docs to update:** PRD §6 BP-004, §11 UF-004, §12 FR-019 + new FR-023, §19 milestone includes, §20 decision 95; ARCHITECTURE §3 module line for `mcpserver` (add FR-023), §11 layout, §16 decision 95; CODE_QUALITY DRY table row "Task name rule"; README prompt line (one sentence on `specs/<name>.md` and the approval).

### Alternative Approaches Considered
- **Gate in `render_video` (refuse a task-folder script without `Status: approved`):** hard guarantee, but couples render to a Markdown file and breaks existing task folders. Rejected by the user (prompt-only).
- **`create_plan` takes the whole storyboard as structured input:** server validates structure, but needs a second schema and a big JSON call. Rejected: the user chose an empty template Claude fills.
- **Separate `app/spec` package (Track B):** cleaner layering, but duplicates the symlink check and the `.screencaster` constant. Rejected by the user in favour of living next to `create_demo`.
- **Logic inside `renderer` (Track A):** reuses unexported helpers directly, but gives the renderer a non-render job. Rejected by the user.
- **Refuse only when `specs/<name>.md` or `schema/<name>.yaml` exists:** allows a folder with only helpers; two checks. Rejected for the single "folder exists" rule.
- **Approve tool that flips `Status`:** a second tool for one line. Rejected (YAGNI).

## Implementation Steps
1. [x] `internal/domain/script/name.go`: add `NamePattern` and `ValidName`; `name_test.go`: valid/invalid table (`invite-user`, `a`, 64 chars ok; `Bad_Name`, empty, 65 chars, `a/b`, `..` refused) and a guard test that `NamePattern` equals `name.pattern` in `SchemaJSON()`.
2. [x] `internal/app/renderer/plan.go`: add `IsReservedTask` and `PathInside`; `Prepare` uses `IsReservedTask`, `ScriptPath` delegates to `PathInside`; add `plan_test.go` cases for `IsReservedTask` and for `PathInside` (inside ok, `../x` refused with the field in the message, symlink to outside refused). Existing tests pass unchanged.
3. [x] `internal/adapters/mcpserver/spec_template.md`: add the template from Key Changes verbatim.
4. [x] `internal/adapters/mcpserver/plan.go`: `specTemplate` embed, `planIn`/`planOut`, `createPlan` in the order from Key Changes (name, path check, folder exists, MkdirAll 0700, CreateExcl, write, cleanup on failure, relative slash path).
5. [x] `internal/adapters/mcpserver/server.go`: register `create_plan` with the description from Key Changes; package comment adds FR-023; "six tools" → "seven tools".
6. [x] `internal/adapters/mcpserver/plan_test.go` (new): happy path (file content = template with name, `Status: draft`, every heading; dir mode `0700`; output path and status); table of refusals with no file written (bad name, reserved, existing folder without spec, existing folder with spec — message names `specs/<name>.md`, existing bytes unchanged; `.screencaster/<name>` symlink to outside).
7. [x] `internal/adapters/mcpserver/server_test.go`: `TestServer_listsToolsAndPrompt` expects `create_plan` in the sorted list; `TestHandlers_writeNothingToStdout` calls `create_plan` once (success) and once (refusal).
8. [x] `internal/adapters/mcpserver/create_demo.md`: rework steps 2, 4, 5 per Key Changes; keep every existing rule; check `wc -c` < 7168.
9. [x] `internal/adapters/mcpserver/server_test.go` `TestPrompt_createDemo`: markers for `create_plan` right after the topic, Read-then-fill, no TODO, no secrets, re-read after approval, `Status: approved` gate on YAML/`render_video`/`take_screenshots`; `create_plan` appears before `explore_page` and before `render_video` in the text; existing interview-order, fallback and no-YAML-approval markers kept.
10. [x] `docs/PRD.md`: new FR-023 with acceptance criteria (create, folder exists, spec named, bad/reserved name, symlink, no secrets in template); FR-019 instructions and acceptance criteria; BP-004 steps 3–4; UF-004; §19 milestone includes FR-023; decision 95 (amends 89).
11. [x] `docs/ARCHITECTURE.md`: §3 `mcpserver` line adds FR-023; §11 layout adds `.screencaster/<task>/specs/<name>.md` (created by `create_plan`, filled by Claude, never read by the server); §16 decision 95.
12. [x] `docs/CODE_QUALITY.md`: DRY row "Task name rule" (`script.NamePattern` + guard test, `renderer.IsReservedTask`, `renderer.PathInside`).
13. [x] `README.md`: one sentence after the `create_demo` line: the plan is saved to `.screencaster/<name>/specs/<name>.md` and approved before the first render.

## Checkpoints (Todo List)
- [x] CP1 — Shared rules: steps 1–2; `go test ./internal/domain/script/... ./internal/app/renderer/...` green — code and tests written; tests not run (not selected)
- [x] CP2 — Tool: steps 3–7; `go test ./internal/adapters/mcpserver/...` green (seven tools, create and refusal paths, stdout silent), `make vet` clean — code and tests written; tests and vet not run (not selected)
- [x] CP3 — Prompt: steps 8–9; `TestPrompt_createDemo` green, `create_demo.md` < 7168 bytes — 6406 bytes (wc -c); test not run (not selected)
- [x] CP4 — Docs + final light verification: steps 10–13; PRD FR-023 and decision 95, ARCHITECTURE §3/§11/§16, CODE_QUALITY DRY row, README updated; `make lint`, `make vet`, `make test` clean (no e2e: that is `screencaster-e2e`) — docs done; lint, vet, test not run (not selected)

### Risks & Mitigations
- Risk: the model renders a draft plan anyway (prompt-only gate).
  - Mitigation: one explicit gate sentence naming both queue tools, marker-tested; the file is the record a reviewer can check.
  - Mitigation: if it proves weak in practice, a follow-up can add the `render_video` gate (rejected now, listed in decision 95).
- Risk: secrets in `specs/<name>.md` (developer pastes storage state, Claude copies it).
  - Mitigation: template comment + prompt rule; the folder sits in `0700` `.screencaster/`; the YAML keeps `storageState`, the plan only says yes/no.
- Risk: path escape via a symlinked `.screencaster` or `.screencaster/<name>`.
  - Mitigation: name regex blocks `/` and `..`; `renderer.PathInside` resolves symlinks (same code as `render_video`, M3); test with a symlink to outside.
- Risk: partial or overwritten plan.
  - Mitigation: folder-exists refusal before any write, `CreateExcl`, remove the file on a write/close error.
- Risk: name collision with `demos/<name>.yaml` or a plan-only folder that `existingDemos` does not list.
  - Mitigation: prompt still checks `existingDemos`; the tool refuses any existing task folder, so a plan-only folder is caught by `create_plan`'s error.
- Risk: file ownership — the MCP server writes `specs/<name>.md` from the container, Claude edits it on the host.
  - Mitigation: the container runs as the caller's uid/gid (`--user $(id -u):$(id -g)` in `scripts/screencaster-docker.sh`), same as rendered outputs today; verify manually once.

## Test Strategy
- **Light (during implementation, whichever the user selects):**
  - Unit: `script.ValidName` table + schema guard; `renderer.IsReservedTask`, `renderer.PathInside` (incl. symlink); `createPlan` through the in-memory MCP transport with `osfs.FS` and `t.TempDir()` (create, refusals, no write on refusal, mode `0700`, existing bytes unchanged).
  - Integration: MCP wiring — tool listed, stdout silent, prompt markers and order.
  - `make lint`, `make vet`, `make test`.
- **Heavy:** none needed (no Dockerfile, provider or build input changes); review may still run the image build / `make image-check` if selected.
- **For `/screencaster-e2e`:** none — the flow is a model instruction; the tool is fully covered by MCP-level tests.
- **Manual:** run `/mcp__screencaster__create_demo` through the Docker MCP; confirm `create_plan` runs after the first question, `specs/<name>.md` appears in `.screencaster/<name>/` and is editable by the host user, a manual edit before approval reaches the YAML, and nothing renders while the file says `Status: draft`.

## Success Checklist
- [ ] All success criteria met (with evidence)
- [ ] `make lint`, `make vet` and `make test` clean (implementation)
- [ ] Heavy checks: not required (no Dockerfile, provider or build input change); e2e is not a plan item (CI runs it on the PR)
- [ ] Code review approved
- [ ] PRD, ARCHITECTURE, CODE_QUALITY and README updated and consistent
- [ ] No regressions in existing demo scripts (`demos/*.yaml`, existing task folders render as before)

## Timeline & Estimates
- Phase 1 (implementation: rules, tool, prompt): ~2.5 h
- Phase 2 (tests): ~1 h
- Phase 3 (docs, review + polish): ~1.5 h
- **Total**: ~5 h (rough estimate, plus buffer)

## Open Questions
(none — all decided while planning; see below)

## Decisions recorded while planning
- `specs/<name>.md` is the storyboard saved to a file; approval via `AskUserQuestion` as today, the file re-read before building (file wins) — user decision.
- New MCP tool `create_plan` creates an empty template; Claude fills it — user decision.
- Enforcement only in the `create_demo` prompt; no gate in `render_video` — user decision.
- `Status: draft|approved` line in the file — user decision.
- Markdown, fixed sections, written in the developer's language; no secrets — user decision.
- Only new demos via `create_demo`; existing demos and `render_video` untouched — user decision.
- Logic lives in `internal/adapters/mcpserver`, next to `create_demo` (not `renderer`, not a new `app/spec`) — user decision (Track A vs B).
- Refuse when `.screencaster/<name>/` exists at all — user decision (Track A vs B).
- Tool output is `{path, status}`, not the template text (Claude must Read before Edit anyway) — verified, Track B.
- Template includes `Helpers` and `Show and avoid` sections and a scene list (not a table) — Track B, matches the interview questions.

## Implementation Log
- Decision: workspace: current-branch (main @ af70e2d; pre-existing: specs/demo-plan-file.md untracked)
- Decision: checks: none (no check selected in the prompt)
- Decision: checks (later, user request): lint, vet, tests — run after the steps
- Check vet — PASS (`go vet -tags e2e ./...`, dev image)
- Check lint — PASS (`make lint`, 0 issues, dev image)
- Check tests — first run FAIL: TestPrompt_createDemo, stale step-4 marker (server_test.go:688); fixed the marker to "4. Write the storyboard into the plan"; reran mcpserver, renderer, script packages with -race: PASS (all other packages passed in the first run)
- Step 1 — started
- Step 1 — done — files: internal/domain/script/name.go, internal/domain/script/name_test.go — NamePattern, ValidName, table + schema guard test (not run: no checks selected)
- Step 2 — started
- Step 2 — done — files: internal/app/renderer/plan.go, plan_test.go, symlink_test.go — IsReservedTask, PathInside; Prepare/ScriptPath delegate; symlink case of PathInside sits in symlink_test.go (real FS), not plan_test.go (not run: no checks selected)
- Step 3 — started
- Step 3 — done — files: internal/adapters/mcpserver/spec_template.md — template verbatim
- Step 4 — started
- Step 4 — done — files: internal/adapters/mcpserver/plan.go — createPlan in spec order; only the partial file is removed on a write error (task folder kept, as planned) (not run: no checks selected)
- Step 5 — started
- Step 5 — done — files: internal/adapters/mcpserver/server.go — create_plan registered after get_options, comment FR-023, seven tools
- Step 6 — started
- Step 6 — done — files: internal/adapters/mcpserver/plan_test.go — happy path (content, 0700), 11-case refusal table with no-write checks, refused names leave no folder, second call names first plan (not run: no checks selected)
- Step 7 — started
- Step 7 — done — files: internal/adapters/mcpserver/server_test.go — create_plan in the tool list; stdout test calls it once ok, once refused
- Step 8 — started
- Step 8 — done — files: internal/adapters/mcpserver/create_demo.md — create_plan call in step 2 (after topic), step 4 fills/approves the file, gate sentence naming both queue tools, step 5 uses the task name from step 2; 6406 bytes (< 7168)
- Step 9 — started
- Step 9 — done — files: internal/adapters/mcpserver/server_test.go — TestPrompt_createDemo: plan/gate markers and create_plan → explore_page → Status: approved → step 5 → step 6 order; old markers kept (not run: no checks selected)
- Step 10 — started
- Step 10 — done — files: docs/PRD.md — BP-004 steps 3-4 + exceptions, BR-005, UF-004, FR-019 (steps 2, 4, 5 + AC), new FR-023, §19 M5 includes FR-023, decision 95
- Step 11 — started
- Step 11 — done — files: docs/ARCHITECTURE.md — §3 mcpserver line (FR-023), §11 layout + create_plan note, §16 decision 95
- Step 12 — started
- Step 12 — done — files: docs/CODE_QUALITY.md — DRY row "Task name rule, reserved names, in-work-dir check"
- Step 13 — started
- Step 13 — done — files: README.md — one sentence on the plan file and approval
- Handoff — mode: current-branch — branch: main — base: af70e2d — checks: none — changed: internal/domain/script/name.go, internal/domain/script/name_test.go, internal/app/renderer/plan.go, internal/app/renderer/plan_test.go, internal/app/renderer/symlink_test.go, internal/adapters/mcpserver/spec_template.md, internal/adapters/mcpserver/plan.go, internal/adapters/mcpserver/plan_test.go, internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go, internal/adapters/mcpserver/create_demo.md, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, README.md, specs/demo-plan-file.md — preexisting: specs/demo-plan-file.md was untracked before — checkpoints: 4/4
