# Create-demo interview and storyboard — Implementation Plan

## Summary
`/mcp__screencaster__create_demo` today asks once, in one message, about languages, voices, audience, title, app address and login, then renders without any plan. Renders take minutes, cannot be cancelled, and a wrong guess costs a full render. The prompt becomes an interview, one question at a time, that also covers length, audio, intro/outro, images and what the video must show, then a plain-language storyboard the developer approves before the first render. This amends BR-005 and decision 42 (new decision 89). The prompt is embedded in the MCP server (`go:embed`), so the interview reaches every user of the MCP. Base: branch `main` at `93029a7` plus the uncommitted work of `specs/task-folder-layout.md` (decision 88): `create_demo.md` already holds the `.screencaster/<name>/{schema,output,helpers}` layout and the mock rules, and this plan builds on them (rebased onto it; was `a0d88d3`, decision 82). No GitHub issue yet.

## Success Criteria
- `prompts/get create_demo` returns text that tells Claude Code to: call `get_options`; ask one question per call (`AskUserQuestion`, 2-4 options, recommended first) in this order, skipping what the description already answers: topic and goal, audience, length, app address and login, languages and voices, audio and subtitles, intro/outro, images, what to show and avoid (unit test with one marker per step).
- The prompt requires a storyboard (title, audience, length, languages, audio, cards, numbered scenes with on-screen action, narration line and seconds) and one approval question (`Approve and build` / `Change something`) before the first `render_video`. After approval it renders with no further gate and does not show the YAML for approval (unit test markers).
- Options the tool cannot do yet are handled in the prompt text: audio off = no `narration` and no subtitles (the file keeps a silent audio track until issue #15); images offer three choices: developer's file, none, generated (see Architecture).
- If the client has no `AskUserQuestion`, the prompt says to ask the same questions one per message (marker test).
- PRD (BR-005, BP-004, UF-004, FR-019 and its acceptance criteria, decision 89), ARCHITECTURE (decision 89) and README say the same thing. `make lint`, `make vet` and `make test` are clean.

## Scope & Constraints
- **In scope:** `internal/adapters/mcpserver/create_demo.md`; `TestPrompt_createDemo` in `server_test.go`; PRD and ARCHITECTURE text listed above; one README sentence.
- **Out of scope:** any new tool, parameter or script key; an audio-off flag (#15); skipping idle time (#16); a built-in image generator; `get_options` changes; the `take_screenshots` fix (#11); Go code outside tests; e2e; release, tags, image builds.
- **Hard constraints:**
  - The prompt keeps the `{{description}}` placeholder and the `noDescription` behaviour (`server.go`).
  - Nothing but protocol frames on stdout (ARCHITECTURE §12): the prompt is static text, no change there.
  - BR-005 stays true for the output: a rendered MP4 is final. Only a pre-render plan approval is added; the YAML is still never shown for approval.
  - Prompt size stays small: target under 7 KB (it is injected into context on every use).
- **Trade-offs:** 5-9 short questions and one approval instead of one batch and an immediate render. Chosen because a wrong render is slow and not cancellable. Questions the description already answers are skipped, so a detailed request stays short.

## Architecture & Design

### High-Level Flow
```
/create_demo [description]
  1. get_options
  2. interview: topic → audience → length → address/login → languages/voices
                → audio/subtitles → intro/outro → images → show/avoid   (one question per call)
  3. explore_page (real selectors, as today)
  4. storyboard in chat → AskUserQuestion: Approve and build | Change something
       Change → ask what, update, show again
  5. write .screencaster/<name>/schema/<name>.yaml (not shown for approval)
  6. render_video → poll get_render_status → report paths
```

### Key Changes
- **`internal/adapters/mcpserver/create_demo.md`**: rewritten around the flow above. Keeps today's rules (the per-task layout, helpers per task or shared and the mock rules from decision 88, `goto` absolute URLs, no `baseUrl`, `storageState`, cards opt-in per decision 81, `name` not in `existingDemos` and not `tmp`/`helpers`/`manual`, narration for every selected language, `take_screenshots` for screenshot requests, empty description asks for the topic first). New text:
  - interview order and the "skip what is answered, never guess" rule;
  - length guidance: about 150 spoken words per minute; with narration, scene count and line length are sized to the chosen length;
  - audio: yes → languages, voices, and subtitles on or off (`subtitles: true`, FR-021); no → omit `narration` and `subtitles`;
  - intro/outro: none (recommended, the default), built-in card, or card with the developer's image or generated image;
  - images: (a) developer's PNG/JPEG, copied to `.screencaster/<name>/helpers/` and used as `../helpers/<file>`, (b) none, (c) generated: Claude writes a self-contained HTML page into `helpers/`, serves it only on the Docker bridge address (never on all interfaces), captures it with `take_screenshots` using a screenshots script `.screencaster/<name>/helpers/image.yaml` (`name: image`; it is outside `schema/`, so the task-folder rule does not apply and its PNG lands in `helpers/output/image/screenshots/01.png`), copies the PNG to `helpers/<file>.png`, stops the server and uses it as `intro.image`/`outro.image`; if the capture fails, say so and offer the built-in card;
  - the helper question (per task or shared) stays in the interview, asked only when a mock environment is needed;
  - storyboard format and the approval question;
  - fallback when `AskUserQuestion` is not available.
- **`internal/adapters/mcpserver/server_test.go`**: `TestPrompt_createDemo` markers updated to the new numbered instructions; extra assertions for the interview order, the storyboard gate and the fallback sentence. `TestPrompt_createDemoMentionsScreenshots` (`shots_test.go`) stays valid.
- **Docs:**
  - PRD BR-005: "A rendered MP4 is final. A storyboard approval happens before the first render; the script (YAML) is never submitted for approval. The developer reviews the video by watching it."
  - PRD BP-004, UF-004 and FR-019 (description and acceptance criteria) follow the new flow; decision log gets 89, noting it amends 42 (guided flow asks once, no YAML approval) and BR-005's "no approval step exists".
  - ARCHITECTURE decisions log gets 89 (interview and storyboard gate live in the embedded prompt, no server code).
  - README: after the prompt line, one sentence about the interview and the plan approval.

### Fit with Project Docs
- **PRD:** FR-019, BP-004, UF-004, BR-005 and decision 42 are touched; BR-005 is bent on purpose (reason: slow, non-cancellable renders). BR-002, BR-011 unchanged.
- **ARCHITECTURE.md:** `mcpserver` already owns "MCP tools and prompt" (§ module table). No new package, no dependency, no pipeline change.
- **CODE_QUALITY.md:** KISS (text and tests only), YAGNI (no new tool or flag; gaps recorded as issues #15, #16), DRY (the prompt points at the `render_video` description for the script format, it does not copy the schema).
- **Docs to update:** PRD §5 (BR-005), §6 (BP-004), §11 (UF-004), §12 (FR-019), §20 decisions; ARCHITECTURE decisions; README.

### Alternative Approaches Considered
- **A. Client-side skill in the user's `~/.claude/skills`:** works for one person only and is not shipped with the MCP. Rejected.
- **B. Skill shipped in the repo or a plugin:** needs a second install path next to the MCP config. Possible later; the prompt already ships with the server.
- **C. Extend the embedded prompt (chosen):** one source of truth, reaches every MCP user, tested by the existing prompt test.
- **Approval of the YAML instead of a storyboard:** rejected. The developer reviews what happens on screen, not selectors and step syntax.

## Implementation Steps
1. [x] Rewrite `internal/adapters/mcpserver/create_demo.md` with the interview, the storyboard gate, the image options, the audio rule, the `AskUserQuestion` fallback and today's script rules; keep `{{description}}`; stay under 7 KB.
2. [x] Update `TestPrompt_createDemo` in `server_test.go`: new instruction markers, interview-order markers, storyboard-gate marker, fallback marker; keep the description and `noDescription` checks.
3. [x] PRD: amend BR-005, BP-004 steps 3-4 and its exceptions, UF-004, FR-019 description and acceptance criteria; add decision 89 (amends 42).
4. [x] ARCHITECTURE: add decision 89.
5. [x] README: add one sentence about the interview and plan approval after the prompt line.
6. [x] Check that no doc or test still says "asks once, in a single message" or "no approval" for the guided flow (`grep -rn "single message\|asks once\|BR-005" docs internal README.md`).
7. [x] Fix R1: retitle BR-005 in `docs/PRD.md` so the heading matches the storyboard-approval rule

## Checkpoints (Todo List)
- [x] CP1 — Prompt and test: steps 1-2; `go test ./internal/adapters/mcpserver/...` green — prompt (5349 bytes, < 7168) and test written; `go test` not run (no checks selected)
- [x] CP2 — Docs: steps 3-5; PRD, ARCHITECTURE and README agree, decision 89 present in both logs — PRD, ARCHITECTURE, README updated; decision 89 in both logs
- [x] CP3 — Final light verification: step 6; `make lint`, `make vet` and `make test` clean (no e2e: that is `screencaster-e2e`) — grep for old phrases clean (only decision 42 history and the test's negative check remain); `make lint`, `make vet`, `make test` not run (no checks selected)
- [x] CP4 — Review fixes: step 7; `make lint`, `make vet` and `make test` green (selected checks)

### Risks & Mitigations
- Risk: the client has no `AskUserQuestion` (other MCP hosts).
  - Mitigation: the prompt says to ask the same questions one per message; marker test.
- Risk: more questions annoy users who know what they want.
  - Mitigation: skip anything the description answers; "defaults" accepts the recommended answer for all remaining questions; interview capped at the listed questions.
- Risk: a longer prompt costs context on each use.
  - Mitigation: size cap (7 KB), no schema copy, references to the `render_video` description.
- Risk: the literal-marker test breaks on every wording change.
  - Mitigation: markers are short, stable phrases per step; one table in the test.
- Risk: generated-image path depends on `take_screenshots` (issue #11, subtitles validation) and on a host web server.
  - Mitigation: the prompt falls back to the built-in card; the server binds only to the Docker bridge address and is stopped after the capture.
- Risk: audio off still leaves a silent audio track (#15).
  - Mitigation: the prompt does not promise a file without audio; spec and README mention #15 as the follow-up.

## Test Strategy
- **Light:** unit test of the prompt text (markers for each interview step, the storyboard gate, the fallback, `{{description}}`, `noDescription`); `make lint`, `make vet`, `make test`.
- **Heavy:** none. Image build and `make image-check` are not needed: only an embedded text file and tests change (review may still run them if selected).
- **For `/screencaster-e2e`:** none.
- **Manual:** run `/mcp__screencaster__create_demo` once with a description and once without; confirm one question per call, the storyboard, and that nothing renders before approval.

## Success Checklist
- [ ] All success criteria met (with evidence)
- [ ] `make lint`, `make vet` and `make test` clean
- [ ] Code review approved
- [ ] PRD, ARCHITECTURE and README updated and consistent
- [ ] Existing demo scripts unaffected (no schema or tool change)

## Timeline & Estimates
- Implementation: ~1.5 h (prompt text, test, docs)
- Testing: ~0.5 h
- Review + polish: ~1 h
- **Total**: ~3 h

## Decisions recorded while planning
- Storyboard approval before the first render, YAML never shown (user decision; amends BR-005 and decision 42).
- Interview: one question per call with `AskUserQuestion` (user decision; replaces "asks once, in a single message").
- Images: three choices, developer's file, none, generated (user decision).
- Audio: asked; "no" means no narration and no subtitles; silent track stays until #15 (user decision).
- Delivery: spec first via `screencaster-planning`; the Haiku second draft was skipped by the user's choice.
- The personal skill `~/.claude/skills/screencaster-demo` is removed after this ships (user decision).

## Implementation Log
- Decision: spec rebased onto task-folder-layout (decision 88): decision number 89, paths `.screencaster/<name>/{schema,output,helpers}`, subtitles key from FR-021, generated picture captured via `helpers/image.yaml`
- Decision: workspace: current-branch (main at 93029a7; uncommitted work of task-folder-layout present and relied on)
- Decision: checks: none (no automated checks selected; code is not compiled or tested by this run)
- Step 1 — started
- Step 1 — done — files: internal/adapters/mcpserver/create_demo.md — interview (one question per call), storyboard gate, audio/subtitles, cards and pictures (own or generated via helpers/image.yaml), fallback without AskUserQuestion; steps now 1-7 (the separate 'empty description' and 'do not ask to approve the YAML' steps are folded into 2 and 4)
- Step 2 — started
- Step 2 — done — files: internal/adapters/mcpserver/server_test.go — instruction markers 1-7 renamed, interview-order check, storyboard/fallback/no-YAML-approval markers, old 'asks once' phrases rejected. Not run (no checks selected)
- Step 3 — started
- Step 3 — done — files: docs/PRD.md — BR-005, BP-004 steps 3-4 and exceptions, UF-004, FR-019 (instructions 1-7 re-cut, new AC), decision 89. Decision 42 row left as history; 89 says it amends it
- Step 4 — started
- Step 4 — done — files: docs/ARCHITECTURE.md — decision 89
- Step 5 — done — files: README.md — one sentence on the interview and the storyboard approval, after the layout sentence of the prompt line
- Step 6 — started
- Step 6 — done — files: none — grep for `single message|asks once|Ask the developer once|no approval` leaves decision 42 (history, amended by 89) and the test's negative check
- Decision: checks (fix round): lint, vet, tests
- Decision: workspace (fix round): current-branch (from the log)
- Step 7 — started
- Step 7 — done — files: docs/PRD.md — BR-005 heading is now "No review gate on the output". Checks pending

## Review
Reviewed 2026-12-05 — checks run: lint (first run hit a tooling error while three checks shared the go cache; re-run: 0 issues, also 0 on a clean HEAD copy), vet (pass), test (pass)
R1. [x] [WARNING] BR-005 is still titled "No review gate" while its rule now describes a storyboard approval — docs/PRD.md:55 — retitle (for example "No review gate on the output")
R2. [ ] [SUGGESTION] The generated-picture steps reuse `helpers/image.yaml` and `helpers/output/image/screenshots/01.png` for every picture, so an intro and an outro picture in one task overwrite each other unless copied in between — internal/adapters/mcpserver/create_demo.md:26 — name the script per picture (`image-intro.yaml` with `name: image-intro`) and update the marker in `server_test.go`
- Step 7 — checks — make lint, make vet, make test: PASS (run after the fix)
- Handoff — mode: current-branch — branch: main — base: 93029a7 (+ uncommitted task-folder-layout work) — checks: lint, vet, tests — changed: README.md, docs/ARCHITECTURE.md, docs/PRD.md, internal/adapters/mcpserver/create_demo.md, internal/adapters/mcpserver/server_test.go, specs/create-demo-interview.md — preexisting: task-folder-layout changes — checkpoints: 4/4 (fix round R1)
