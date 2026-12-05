# Fix take_screenshots rejecting every script (#11) — Implementation Plan

## Summary
`take_screenshots` queues a screenshots script, then the worker fails it at render time: `renderJob` (`cmd/screencaster-mcp/main.go:125`) always passes `Subtitles: &job.Subtitles` (stored `false` for a screenshots job), and `renderer.Prepare` (`internal/app/renderer/plan.go:140`) refuses any non-nil override for a screenshots script (`subtitles are not used by a screenshots script`). Separately, `script.checkType` refuses the `subtitles` key even as `false` (`subtitles is not allowed in a screenshots script`). There is no global subtitles default; the "injected" value is the worker replaying the stored resolved flag. Fix: refuse only what turns subtitles **on**; `false` becomes a no-op. Closes #11.
Base: branch `main`, SHA `b68946f`, working tree clean, no unmerged dependency.

## Success Criteria
- A `type: screenshots` script with no `subtitles` key queues and renders when the worker passes the stored `false` override (fake `Shooter`, PNGs published).
- A screenshots script with top-level `subtitles: false`, or a step with `subtitles: false`, validates and renders.
- A screenshots script with `subtitles: true`, `{}` or an object, a bare CLI `--subtitles`, or MCP/renderer override `true` is still refused with a JSON pointer, before any browser starts; no job row for the MCP case.
- The `take_screenshots` description example queues (existing test stays green).
- Video behaviour unchanged: existing `plan_test.go` subtitle table and `render_test.go` subtitle tests pass unmodified; ffmpeg argv for a script without `subtitles` identical (FR-021).
- `make lint`, `make vet`, `make test` clean (when selected).

## Scope & Constraints
- In scope: FR-020 rules, FR-021 edge case, `Prepare` and `checkType` predicates, tests, docs, decision 90.
- Out of scope: a global subtitles default or config key (none exists; `screencaster.yaml` is ignored, decision 58); a `subtitles` parameter on `take_screenshots`; SQLite schema or `jobs.subtitles` semantics; e2e (CI; see note below); release actions.
- Hard constraints: BR-002 (language override refusal for screenshots stays), BR-004/BR-006 (publish path untouched), BR-001/NFR-003 (nothing new on the render path), layering per ARCHITECTURE §3 (rules stay in `domain/script` and `app/renderer`; `adapters/` and `cmd/` pass values through).
- Backward compat: existing demo YAML and `jobs.db` rows keep working. Rows already `failed` stay failed (BR-007); re-queue.
- Trade-off: smallest predicate change over making the worker kind-aware (needs a job column or re-parse of `job.Script`, and would be wrong for video where a stored `false` must keep overriding a script `true`).

## Architecture & Design

### Root cause
| Where | What happens |
|---|---|
| `cmd/screencaster-mcp/main.go:125` | `Subtitles: &job.Subtitles`, never nil |
| `internal/app/renderer/plan.go:140` | screenshots branch: `req.Subtitles != nil` → `/subtitles` error |
| `internal/adapters/mcpserver/server.go:151,196` | `take_screenshots` passes nil (queue passes), stores `plan.Subtitles != nil` = `false` |
| `internal/domain/script/script.go:286` | `s.Subtitles != nil` refuses `subtitles: false` (`Subtitles{Off:true}` is non-nil) |
| `internal/domain/script/script.go:296` | step `NoSubtitles` (only ever `false`, schema `const`) refused |

The issue's quoted messages differ slightly from current wording; a red test (step 1) confirms the real failure stage.

### Key changes
- `internal/app/renderer/plan.go` `Prepare`: screenshots branch refuses `req.Subtitles != nil && *req.Subtitles`; update the comment and the `Request.Subtitles` doc (a `false` override is a no-op for screenshots).
- `internal/domain/script/script.go` `checkType`: top-level refuses `s.Subtitles != nil && !s.Subtitles.Off`; drop the step-level `NoSubtitles` refusal.
- `internal/domain/script/script.schema.json`: top-level `subtitles.description` gains "In a screenshots script only `false` is allowed." (schema is the single source for tool descriptions). No shape change.
- `internal/adapters/mcpserver/server.go` `screenshotsDescription`: mention subtitles (`false` accepted) next to narration, language, voice, card.
- `cmd/screencaster-mcp/main.go` `renderJob`: comment only (a screenshots job stores `false`, `Prepare` accepts it).
- `cmd/screencaster/render.go`: no change (`--subtitles=false` now works for screenshots; bare `--subtitles` refused).

### Fit with Project Docs
- **PRD**: FR-020 Rules line (~449): refused list gains "subtitles that turn the track on". FR-021 edge cases (~461) and acceptance line (~468): `false` in every form is accepted and does nothing on a screenshots script; `true`/`{}`/object, step `subtitles` other than false (schema), bare `--subtitles`, MCP `subtitles: true` stay refused. New decision 90 in the decisions log; bump version 1.3 → 1.4.
- **ARCHITECTURE**: §4 "Screenshots runs" rule 1 (~145): `Prepare` rejects a language override and a `subtitles` override that is on. §16 decision 90 (after 89) with root cause and alternatives.
- **CODE_QUALITY**: KISS/YAGNI (only predicates change), DRY (rule lives once in `checkType`, once in `Prepare`). No rule bent; no change needed.
- Not changed: `README.md`, `create_demo.md` (still correct).

### Alternatives considered
1. `renderJob` passes nil for screenshots jobs: needs the kind in the worker; wrong for video. Rejected.
2. Tri-state `jobs.subtitles` + migration: no product gain. Rejected (YAGNI).
3. Keep refusing `subtitles: false`: contradicts the user's decision. Rejected.
4. **Chosen**: relax the two refusal predicates; worker and storage untouched.

## Implementation Steps
1. [x] Red test in `internal/app/renderer/shots_test.go`: `Prepare` on `shotsScript` with `Request.Subtitles = &false` must succeed (fails today; confirms the worker-path failure).
2. [x] `internal/domain/script/script.go` `checkType`: top-level `subtitles` refused only when `s.Subtitles != nil && !s.Subtitles.Off`.
3. [x] `internal/domain/script/script.go` `checkType`: remove the step-level `NoSubtitles` refusal.
4. [x] Add fixtures `testdata/scripts/valid/screenshots-subtitles-off.yaml` (copy of `screenshots-areas.yaml` + top-level `subtitles: false`) and `testdata/scripts/valid/screenshots-step-subtitles-off.yaml` (one step with `subtitles: false`); register both in the valid table in `internal/domain/script/script_test.go` (line ~58, step counts) and the type table (~748).
5. [x] Update the `checkType` table in `script_test.go` (~788–800): "screenshots, step subtitles off" becomes valid; the "every video field" case with `Subtitles: &Subtitles{Off: true}` drops its `/subtitles` expectation; add a case `Subtitles: &Subtitles{}` that still refuses. `invalid/screenshots-subtitles.yaml` (`subtitles: true`) stays in the invalid list.
6. [x] `internal/app/renderer/plan.go` `Prepare`: refuse only `req.Subtitles != nil && *req.Subtitles`; update comment and `Request.Subtitles` doc.
7. [x] `internal/app/renderer/shots_test.go`: add `Prepare` accepts override `&false` (plan has no subtitle style); accepts script `subtitles: false`; keep `TestPrepare_screenshotsRejectASubtitlesOverride` (true) unchanged; add `Render` with fake `Shooter` and `Subtitles = &false` publishes the PNGs and writes no subtitle file; same with `Subtitles = nil` and no key.
8. [x] `internal/app/renderer/plan_test.go`: confirm the video subtitle table passes unmodified; no edit unless a gap shows.
9. [x] `internal/adapters/mcpserver/shots_test.go`: `take_screenshots` queues a script without the key (stored `Subtitles` false) and with `subtitles: false`; a script with `subtitles: true` is a tool error mentioning `/subtitles` and leaves no job row (next job position 1).
10. [x] `script.schema.json` top-level `subtitles.description` and `server.go` `screenshotsDescription` wording (see Key changes); keep the description test (`mcpserver/shots_test.go:22`) green.
11. [x] `cmd/screencaster-mcp/main.go` `renderJob`: comment only.
12. [x] `docs/PRD.md`: FR-020 rules, FR-021 edge case and acceptance line, decision 90, version 1.4. `docs/ARCHITECTURE.md` §4 rule 1 and §16 decision 90.

## Checkpoints (Todo List)
- [x] CP1 — Domain rules: steps 2–5; `go test ./internal/domain/script/...` green — checks not selected, not run (code and tests written)
- [x] CP2 — Renderer: steps 1, 6–8; `go test ./internal/app/renderer/...` green (step 1 test now passes, video table unchanged) — checks not selected, not run
- [x] CP3 — MCP tool: step 9; `go test ./internal/adapters/mcpserver/...` green — checks not selected, not run
- [x] CP4 — Descriptions and comments: steps 10–11; tool description test and script tests green — checks not selected, not run
- [x] CP5 — Docs + final light verification: step 12; `make lint`, `make vet` and `make test` clean; PRD and ARCHITECTURE updated (no e2e: that is `screencaster-e2e`) — docs done; lint/vet/test not selected, not run

## Risks & Mitigations
- Risk: video regression through `plan.Subtitles`. Mitigation: video branch of `Prepare` untouched; existing subtitle tables are the guard (step 8).
- Risk: dropping the step-level refusal affects `explore_page` (`ParseSteps` uses `checkType`). Mitigation: step `subtitles` is schema `const: false`, so only a no-op value passes; `TestParse_decodesStepSubtitles` stays green.
- Risk: `checkType` table case mixes several errors. Mitigation: step 5 changes only the `/subtitles` expectation.
- Risk: issue text differs from current messages (other build?). Mitigation: red test in step 1 pins the real failure.
- Risk: no test calls `renderJob` with a screenshots job. Mitigation: `Prepare`/`Render` tests with the exact worker input (`&false`) cover the contract.
- Failed rows already in `jobs.db` stay failed (BR-007); user re-queues.

## Test Strategy
- **Light** (lint, vet, `go test`): domain `checkType` table + `Parse` fixtures; `Prepare`/`Render` with fake `Shooter` for override `nil`/`&false`/`&true` and script `false`/`true`; MCP queue tests with stored-flag assertion; schema/description guard.
- **Heavy**: none planned. Image build and `make image-check` not needed (no Dockerfile or provider change).
- For `/screencaster-e2e`: a screenshots script with `subtitles: false` renders its PNGs through the worker path (CI's existing screenshots run covers the no-key case only through the CLI).
- Manual: none.

## Success Checklist
- [ ] All success criteria met
- [ ] `make lint`, `make vet`, `make test` clean (implementation)
- [ ] Code review approved
- [ ] PRD v1.4 and ARCHITECTURE updated
- [ ] No regressions in existing demo scripts

## Timeline & Estimates
- Implementation ~1.5 h, tests ~1 h, review/docs ~0.5 h. Total ~3 h.

## Open Questions
- [x] `subtitles: false` in a screenshots script (top level, step, override): accepted as no-op (user).
- [x] Step-level `subtitles: false`: accepted (user).
- [x] No global default exists; no `subtitles` parameter on `take_screenshots`.

## Implementation Log
- Decision: workspace: current-branch (main, b68946f)
- Decision: checks: none
- Step 1 — started
- Step 1 — done — files: internal/app/renderer/shots_test.go — added TestPrepare_screenshotsAcceptAnOffSubtitlesOverride (red until step 6; no checks selected, not run)
- Step 2 — started
- Step 2 — done — files: internal/domain/script/script.go — top-level subtitles refused only when on (`!Off`)
- Step 3 — done — files: internal/domain/script/script.go — dropped step-level NoSubtitles refusal
- Step 4 — done — files: testdata/scripts/valid/screenshots-subtitles-off.yaml, screenshots-step-subtitles-off.yaml, internal/domain/script/script_test.go — fixtures registered in valid and kind tables
- Step 5 — done — files: internal/domain/script/script_test.go — checkType table: step off valid, subtitles false valid, `{}`/object refused, every-video-field drops /subtitles
- Step 6 — started
- Step 6 — done — files: internal/app/renderer/plan.go — Prepare refuses only `*req.Subtitles == true`; Request.Subtitles doc updated
- Step 7 — done — files: internal/app/renderer/shots_test.go — Prepare accepts script `subtitles: false`; Render table (worker override false, no key, script false) publishes PNGs only; true-override test unchanged
- Step 8 — done — files: none — video branch of Prepare untouched, plan_test.go subtitle table not edited (not run: no checks selected)
- Step 9 — started
- Step 9 — done — files: internal/adapters/mcpserver/shots_test.go — job stores Subtitles=false with/without key (table); `subtitles: true` is a tool error naming /subtitles, no row left
- Step 10 — done — files: internal/domain/script/script.schema.json, internal/adapters/mcpserver/server.go — schema text and screenshotsDescription mention subtitles false
- Step 11 — done — files: cmd/screencaster-mcp/main.go — comment only
- Step 12 — started
- Step 12 — done — files: docs/PRD.md, docs/ARCHITECTURE.md — FR-020 rules, FR-021 edge case + acceptance, decision 90 (PRD v1.4, date 2026-12-05); ARCH §4 screenshots rule 1, §16 decision 90, Based-on v1.4
- Handoff — mode: current-branch — branch: main — base: b68946f — checks: none — changed: cmd/screencaster-mcp/main.go, docs/PRD.md, docs/ARCHITECTURE.md, internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/shots_test.go, internal/app/renderer/plan.go, internal/app/renderer/shots_test.go, internal/domain/script/script.go, internal/domain/script/script.schema.json, internal/domain/script/script_test.go, testdata/scripts/valid/screenshots-subtitles-off.yaml, testdata/scripts/valid/screenshots-step-subtitles-off.yaml — preexisting: specs/*.md (untracked) — checkpoints: 5/5
