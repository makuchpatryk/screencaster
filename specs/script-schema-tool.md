# Script schema on demand (issue #24) — Implementation Plan

## Summary
`render_video` and `take_screenshots` carry the full script JSON Schema in their descriptions, and `explore_page` copies all of `$defs` into its input schema, so every session that lists the tools pays several thousand tokens for it. Move the schema into one new tool, `get_script_schema`, that returns the embedded `script.schema.json` as text on demand; the tool descriptions keep only their rules and the example. This is the first item of the issue #24 triage order (issue #4 done). Base: branch `main` at `c4b51ea`. Local uncommitted work in the main checkout: the issue #4 doc edits (`README.md` MCP section, `docs/PRD.md` FR-016 and M5 line, `docs/ARCHITECTURE.md` §11 bullet). This plan also edits `docs/PRD.md` and `docs/ARCHITECTURE.md`; a worktree cannot see the uncommitted edits, so commit #4 first or implement on the current branch. GitHub issue: #24.

## Success Criteria
- `get_script_schema` returns exactly `script.SchemaJSON()` (byte-equal) and takes no input.
- The `render_video` description has no JSON Schema text (no `"$defs"`, no `"$schema"`), keeps the three rules and the example script, and points to `get_script_schema`.
- The `take_screenshots` description has no schema text and points to `get_script_schema`.
- `explore_page` input schema has no `$defs`; `actions` is an array of objects; a flat (pre-decision-70) step still fails, now at server validation with the same error text as a script step.
- `create_demo` prompt tells Claude to call `get_script_schema` before writing YAML.
- Measured by hand (no test, see Test Strategy): `render_video` description ≤ ~2000 characters (≈500 tokens, ~4 characters per token), recorded in the Implementation Log with the measured number. Baseline: ~14.3 KB today (schema 12.5 KB + example 1 KB + text).
- `make lint`, `make vet`, `make test` clean.

## Scope & Constraints
- In scope: `internal/adapters/mcpserver/server.go` (new tool, descriptions, `exploreSchema`), `internal/adapters/mcpserver/create_demo.md` (step 5 and the reference to the schema), tests in `internal/adapters/mcpserver/server_test.go`, docs: `docs/PRD.md` (FR-012 tool description, FR-017 explore_page input, FR-019 step 5, §10/decision list, new FR-024, new decision 96, line 95 reference), `docs/ARCHITECTURE.md` (MCP tool surface, new decision 96), `docs/CODE_QUALITY.md` (lines 47, 79, 81: the drift guards and the "same text feeds" row), `README.md` only if it names the schema location.
- Out of scope: `get_script_example(type)` (user decision: not in this change); a change to `script.schema.json` or its validation; `demos/*.yaml` or any script format change; `take_screenshots` input or behaviour; `get_options`, `check_url`, `create_plan`; `specs/*.md` (history, left as is); release, tags, image builds; e2e.
- Hard constraints: CODE_QUALITY DRY (one source for the schema: the embedded file in `domain/script`); no new stdout on the MCP server; no schema text in any tool description; the example script stays validated by a test (`TestExampleYAML_isValid`); MCP tool names and existing inputs unchanged.
- Trade-offs (user decisions, recorded): one schema tool, no example tool; schema text returned raw (no key summary) so the source of truth is the file; `explore_page` loses the typed copy of step and storageState schemas in exchange for one source, relying on server-side validation; token budget checked by hand, not by a test; the description keeps its example (about 250 tokens).

## Architecture & Design

### High-Level Flow
```
create_demo prompt (step 5): call get_script_schema, then write .screencaster/<name>/schema/<name>.yaml
get_script_schema  ──> script.SchemaJSON()  (embedded script.schema.json, one copy)
render_video       ──> description: rules + example; input validated by script.Parse (unchanged)
take_screenshots   ──> description: rules + example; points to get_script_schema
explore_page       ──> input schema: url, storageState (loose object), actions (array of object)
                       validated by script.ParseSteps / script.Parse (unchanged path)
```

### Key Changes
- **`internal/adapters/mcpserver/server.go`**
  - `mcp.AddTool(s, &mcp.Tool{Name: "get_script_schema", Description: "..."}, h.scriptSchema)` with a handler that returns `script.SchemaJSON()` as one `TextContent`. Input: none (an `struct{}` input, so the SDK emits an empty object schema). Description (one or two lines): the JSON Schema of the YAML script format; read it before writing a script.
  - `renderDescription()`: remove `string(script.SchemaJSON())`; keep the intro, the three rules, and `string(script.ExampleYAML())`; add one line `Script format: JSON Schema from get_script_schema.`
  - `screenshotsDescription()`: replace `The full script schema is in render_video's description.` with `The script format (JSON Schema) is in get_script_schema.`
  - `exploreSchema` / `mustExploreSchema()`: drop the `$defs` copy. `actions` becomes `{"type":"array","items":{"type":"object"},"description":"script steps to replay before the snapshot, in the script's step form (narration is ignored); the form is in get_script_schema"}`. `storageState` becomes `{"type":"object","description":"Playwright storage state ... same shape as the script's storageState; omit for a logged-out session"}`. The `url` property and `additionalProperties: false` stay.
  - `New()` doc comment: "seven tools" → "eight tools".
- **Server-side validation of `explore_page` input** (what the removed `$ref`s used to enforce on the client):
  - `actions` keep going through `script.ParseSteps` (already the case). Confirm in the implementation that a flat step is still rejected there with the same error as a script step (decision 70).
  - `storageState` is no longer checked by the SDK against a schema. Add a check in `explorePage` before use: wrap the value in a placeholder script (as `ParseSteps` does) and run it through the same `script.Parse` so cookie and origin rules (the schema's own checks, e.g. "Cookie needs a URL, or both Domain and Path") apply. Add a small helper in `internal/domain/script` (for example `ParseStorageState(raw) (*StorageState, error)`) rather than copying rules into `mcpserver`.
- **`internal/adapters/mcpserver/create_demo.md`**: step 5 "following the script format in the `render_video` tool description" → "after calling `get_script_schema`, follow its JSON Schema".
- **`internal/domain/script`**: no change to `script.schema.json`, `SchemaJSON()`, `ExampleYAML()`, `ExampleScreenshotsYAML()`; only the helper above if needed for `storageState`.
- **Dependencies**: none.

### Fit with Project Docs
- **PRD**:
  - FR-012 (`render_video`) line 358: tool description contains the example and the rules and points to `get_script_schema`; drop "the full JSON Schema".
  - FR-017 (`explore_page`): input schema has no `$defs`; `actions` and `storageState` are loose in the schema and validated by the server.
  - FR-019 (`create_demo`) step 5: call `get_script_schema` first.
  - PRD line 95 (`render_video` tool description reference) → `get_script_schema`.
  - New FR-024: `get_script_schema` (input: none; output: the schema text; error: none; acceptance: byte-equal to the embedded file).
  - New decision 96 (see below); decision 30 ("Same schema reused in MCP tool description") is amended, not removed.
  - Milestone M5 list: add FR-024.
- **ARCHITECTURE.md**: MCP tool list / tool surface (wherever the tool names are listed; the MCP server loop row at line 192 is unchanged). Add decision 96 to §16 table.
- **CODE_QUALITY.md**:
  - Line 47 ("Same text feeds validation and the `render_video` tool description") → "validation and the `get_script_schema` tool".
  - Line 79 ("tool description from the embedded schema") → "`get_script_schema` returns the embedded schema; no copy in any description".
  - Line 81: the drift guard "example script in the tool description validates and passes the `explore_page` input schema" → "example script validates; `explore_page` actions go through `ParseSteps`".
- **Decision 96** (PRD §decisions and ARCHITECTURE §16): "The script's JSON Schema is returned by `get_script_schema` only; no tool description or input schema carries a copy. `explore_page` input schema drops the `$defs` copy and validates steps and storageState on the server. Amends 30 (its "reused in MCP tool description" clause)." Alternatives: a `get_script_example` tool too (rejected: YAGNI, the example stays in the description); keep the copy in `explore_page` (rejected: a second copy, DRY); keep the schema in `render_video` for old clients (rejected: the issue's goal).

### Alternative Approaches Considered
- Option A (chosen): one tool `get_script_schema` returns raw schema; descriptions keep rules and example. Pros: smallest change, one copy, source of truth is the file. Cons: the model needs one extra call before writing YAML (mitigated by the prompt step).
- Option B: `get_script_schema` plus `get_script_example(type)`. Pros: model gets a working example per type with no extra call. Cons: second tool, examples to keep in sync with the schema, more tests. Rejected by the user (out of scope).
- Option C: keep the schema in descriptions, shorten only the text. Pros: no new tool. Cons: schema is ~12.5 KB, cannot fit 500 tokens; fails the issue. Rejected.

## Implementation Steps
1. [x] Add `get_script_schema` in `internal/adapters/mcpserver/server.go`: no-input tool returning `script.SchemaJSON()` as text; register it in `New()`; update the "eight tools" comment.
2. [x] `renderDescription()` in `server.go`: remove the schema text, keep rules and example, add the one-line pointer to `get_script_schema`.
3. [x] `screenshotsDescription()` in `server.go`: point to `get_script_schema` instead of render_video's description.
4. [x] `script` package: add `ParseStorageState(raw json.RawMessage) (*StorageState, error)` (or equivalent) that validates through the same placeholder-script path as `ParseSteps`. Unit tests in `internal/domain/script/script_test.go`: a valid storageState passes; a cookie without URL or Domain+Path fails with the schema's error.
5. [x] `exploreSchema` in `server.go`: remove `$defs`; `actions` and `storageState` as loose schemas (see Key Changes); `explorePage` calls `ParseStorageState` when `storageState` is set.
6. [x] `create_demo.md` step 5 in `internal/adapters/mcpserver/create_demo.md`: call `get_script_schema` first; keep the rest of the step.
7. [x] Tests in `internal/adapters/mcpserver/server_test.go`:
   - update the test at ~line 200–217: the render description must not contain `"$defs"`, must contain the three rules and the example's `name:` line; keep the check that the description is under a fixed bound of characters (2000) as a guard, if it is a plain constant. (User chose a hand check for the budget; a size guard is optional and must be dropped if the user says so during review.)
   - the tool-list test (~line 207): add `get_script_schema`;
   - new test: `get_script_schema` returns bytes equal to `script.SchemaJSON()`;
   - `TestExploreSchema_acceptsTheScriptStepForm` (~line 833): rewrite. Assert: the schema has no `$defs`; every step of `ExampleYAML()` passes `script.ParseSteps`; a flat step fails `ParseSteps` (decision 70); an invalid `storageState` fails `explorePage`'s validation with the error text.
8. [x] Docs: PRD (FR-012, FR-017, FR-019, line 95, M5 list, new FR-024, decision 96 in the decisions table); ARCHITECTURE (tool surface, §16 decision 96); CODE_QUALITY (lines 47, 79, 81).
9. [x] Hand budget check: measure the length of the new `render_video` description (for example in a test log or a `go test -run` print, then removed) and record the number in the Implementation Log; if above ~2000 characters, shorten the rules text and repeat.

## Checkpoints (Todo List)
- [x] CP1 — Tool and descriptions: steps 1–3; `go test ./internal/adapters/mcpserver/...` green (golden tests unchanged). — go test not run (not selected)
- [x] CP2 — Explore input and storageState validation: steps 4–5; `go test ./internal/domain/script/... ./internal/adapters/mcpserver/...` green; `make vet` clean. — go test and vet not run (not selected)
- [x] CP3 — Prompt and tests: steps 6–7; `go test ./internal/adapters/mcpserver/...` green. — go test not run (not selected)
- [x] CP4 — Docs and final verification: steps 8–9; `make lint`, `make vet`, `make test` clean; description length recorded in the Implementation Log; PRD, ARCHITECTURE, CODE_QUALITY updated per "Fit with Project Docs". — lint, vet, test not run (not selected); description length 1886 chars

## Risks & Mitigations
- Risk: a client writes YAML without calling `get_script_schema` and gets validation errors from `render_video`.
  - Mitigation: `create_demo` step 5 requires the call; the validation error already names the failing path (`/steps/<i>/…`).
  - Mitigation: if errors repeat, add the hint "see get_script_schema" to the validation error text (separate change, not in this plan).
- Risk: `explore_page` loses client-side hints for steps and storageState, so a model can send a wrong shape and only learn it from the error.
  - Mitigation: server validates with the same parser and schema (`ParseSteps`, `ParseStorageState`); the error text is the same as for a script.
- Risk: `storageState` validated by a new path drifts from the script's rules.
  - Mitigation: `ParseStorageState` goes through the same `script.Parse` path as the script, not a copied rule set; unit tests cover the cookie rule.
- Risk: the description grows back past the budget (no test guards it, by user choice).
  - Mitigation: the Implementation Log records the measured length; the review checks it when descriptions change.
- Risk: the new tool changes the tool count that other docs state ("seven tools").
  - Mitigation: grep for "seven" and for the tool list in PRD/ARCHITECTURE during step 8.

## Test Strategy
- Light (implementation runs, whichever the user selects): `go test ./internal/domain/script/... ./internal/adapters/mcpserver/...`, `make lint`, `make vet`, `make test`.
  - Unit: `ParseStorageState` (valid, cookie without URL or Domain+Path, origin shape); `exploreSchema` has no `$defs`; `ParseSteps` accepts every example step and rejects a flat step.
  - MCP wiring (existing in-memory transport tests): `get_script_schema` returns the embedded bytes; `render_video` and `take_screenshots` descriptions contain no `"$defs"` and keep the example and rules; tool list has eight names; the golden status test is unchanged.
- Heavy: none in this plan. Image build and `make image-check` are for `screencaster-review` only if the user selects them; the Dockerfile is not touched.
- E2E: none planned. For `/screencaster-e2e` (later, optional): "explore_page on a page with a login-protected storageState returns the snapshot" would cover the new `storageState` path end to end; not part of this plan.
- Manual: in a Claude Code session with the new server, `tools/list` shows `get_script_schema`; the `create_demo` flow calls it before writing YAML.

## Success Checklist
- [ ] All success criteria met, with evidence in the checkpoints and the Implementation Log (description length number).
- [ ] `make lint`, `make vet` and `make test` clean.
- [ ] Code review approved (`screencaster-review`, run by the user's choice of checks).
- [ ] PRD (FR-012, FR-017, FR-019, FR-024, decision 96), ARCHITECTURE (tool surface, §16 decision 96) and CODE_QUALITY (lines 47, 79, 81) updated.
- [ ] No regressions in existing demo scripts (no change to `script.schema.json` or `demos/`).
- [ ] User action (not Claude): commit, merge, and close issue #24 with `Closes #24` in the PR body.

## Timeline & Estimates
- Phase 1 (implementation): ~2 hours (steps 1–7)
- Phase 2 (testing): ~30 minutes (light checks)
- Phase 3 (review + docs): ~1 hour (steps 8–9, review)
- **Total**: ~3.5 hours (rough estimate)

## Open Questions
- [ ] None blocking. The `ParseStorageState` helper name and where it lives (`domain/script`) are implementation details for step 4.

## Implementation Log
- Decision: examples in render_video description: keep (about 250 tokens, within budget).
- Decision: get_script_example(type): not in scope (only get_script_schema).
- Decision: schema text returned raw, no key summary.
- Decision: explore_page input: actions as array of objects, validated server-side via ParseSteps; storageState validated server-side.
- Decision: token budget checked by hand, not by a test.
- Decision: Track B (independent Haiku draft) not run.
- Decision: workspace: current-branch (main at c4b51ea; pre-existing uncommitted: README.md, docs/ARCHITECTURE.md, docs/PRD.md issue #4 edits, left in place)
- Decision: checks: none (no check selected)
- Decision: PRD §10.3 "schema/validation-only MCP tool" exclusion and decision 23's rejected alternative conflict with this plan; user chose to amend PRD §10.3 and CODE_QUALITY line 32 and record the override in decision 96.
- Step 1 — started
- Step 1 — done — files: internal/adapters/mcpserver/server.go — added get_script_schema (plain func, Out any so no output schema), registered, comment now eight tools
- Step 2 — started
- Step 2 — done — files: internal/adapters/mcpserver/server.go — schema text removed, pointer line added
- Step 3 — started
- Step 3 — done — files: internal/adapters/mcpserver/server.go — points to get_script_schema
- Step 4 — started
- Step 4 — done — files: internal/domain/script/script.go, internal/domain/script/script_test.go — ParseStorageState via placeholder script (one goto on explore.invalid), 2 tests; stale comments on StorageState/SchemaJSON fixed
- Step 5 — started
- Step 5 — done — files: internal/adapters/mcpserver/server.go — exploreSchema is a static JSON literal without $defs (mustExploreSchema removed); exploreIn.StorageState is json.RawMessage, checked by script.ParseStorageState before use; flat step still rejected by ParseSteps (oldStepForm hint, decision 70, existing test)
- Step 6 — started
- Step 6 — done — files: internal/adapters/mcpserver/create_demo.md — step 5 calls get_script_schema first (size under the 7168 guard)
- Step 7 — started
- Step 7 — done — files: internal/adapters/mcpserver/server_test.go, internal/adapters/mcpserver/shots_test.go, internal/domain/script/script_test.go — tool list has get_script_schema; render description: pointer present, no $defs/$schema; new byte-equal test; explore tests: no $defs/$ref, example steps pass ParseSteps, flat step and bad storageState are tool errors with no launch; shots test expects get_script_schema; no size-guard test (hand check, step 9). Test file no longer imports google/jsonschema-go: go.mod still lists it as direct, `go mod tidy` would mark it indirect (not run, not in plan) — follow-up for the user
- Step 8 — started
- Step 8 — done — files: docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md — PRD: §10.3 reworded, line 95, FR-012, FR-017, FR-019 step 5, new FR-024, M5 list, decision 30 amended, new decision 96; ARCHITECTURE: MCP loop row, decision 96; CODE_QUALITY: line 32, DRY rows (script format, step format), derive-don't-copy, drift guards. README names no schema location: unchanged. No "seven tools" text elsewhere.
- Step 9 — done — render_video description measured by hand (rules text 853 + example 1033): about 1886 characters, under the ~2000 budget (baseline ~14.3 KB)
- Handoff — mode: current-branch — branch: main — base: c4b51ea — checks: none — changed: internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go, internal/adapters/mcpserver/shots_test.go, internal/adapters/mcpserver/create_demo.md, internal/domain/script/script.go, internal/domain/script/script_test.go, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, specs/script-schema-tool.md — preexisting: README.md (issue #4 edit), the issue #4 hunks in docs/PRD.md and docs/ARCHITECTURE.md — checkpoints: 4/4 (no check run: code never compiled or tested)
