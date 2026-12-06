# Render job control: wait_for_render and cancel_render — Implementation Plan

## Summary
MCP clients currently poll `get_render_status` and have no way to stop a job. This plan adds `wait_for_render(jobId, timeoutMs)` (#13), a blocking read that returns the job's current status when it ends or when the timeout passes, and `cancel_render(jobId)` (#14), which removes a queued job or stops a running one, writes no MP4 and frees the render lock for the next job. Cancellation adds one terminal status, `cancelled` (PRD §13, FR-013, state diagram). Both tools live in the MCP server only; the CLI is untouched. Closes #13, closes #14.
Base: branch `main`, SHA `e8879b5`, clean tree (`git status` clean at planning time). No unmerged branch is relied on. Sibling specs planned in the same session (`silent-video-and-skip`, `wait-and-explore`, `video-derivatives`, `http-auth`) also add FR and decision numbers: this spec writes "FR-A/FR-B" and "decisions D1–D3"; the implementer takes the next free FR number after the last one in PRD §12 and the next free decision number after the last row of PRD §20 / ARCHITECTURE §16 at implementation time (today: FR-025, decision 97), and bumps the PRD/ARCHITECTURE version by one minor step.

## Success Criteria
- `wait_for_render` on a running job returns the terminal status (`succeeded`, `failed` or `cancelled`) with the same JSON shape as `get_render_status`; a failure carries the failing step exactly as `get_render_status` does.
- `wait_for_render` with `timeoutMs` elapsed while the job is `queued` or `running` returns the current status, not an error; default 30000 ms, accepted range 1–300000 ms.
- `cancel_render` on a queued job makes it `cancelled` and it never starts; the next queued job runs. On a running job (before publish), within 5 s of the call the browser is closed, ffmpeg and Piper are killed, `.screencaster/tmp/<jobId>/` is gone, no file exists in `outputDir` for that job, the render lock is released, and the call returns `cancelled`. A cancel that lands during publish leaves the job `succeeded`.
- `cancel_render` on `succeeded` or `failed` is a tool error `job already finished: <status>`; on `cancelled` it returns `cancelled` (idempotent).
- Unknown `jobId` in either tool → tool error `job not found: <id>` (same text as `get_render_status`).
- Existing golden tests (stored JSON, `get_render_status` bytes for succeeded/failed/queued) pass unchanged; an existing `jobs.db` opens, keeps its rows and FIFO order, and gains the `cancelled` status without a manual step.
- `make lint`, `make vet`, `make test` clean (when the user selects them).

## Scope & Constraints
- In scope: status `cancelled` (store, worker, renderer abort path, MCP status output); `wait_for_render` and `cancel_render` MCP tools; a `jobs.db` status-constraint migration; docs (PRD, ARCHITECTURE, CODE_QUALITY known debt if any).
- Out of scope: MCP progress or log notifications (the user excluded them); a cancel for `explore_page` (it runs outside the queue, FR-017); cancel from the CLI (the CLI has no job); deleting job rows (BR-007 keeps them); retries after cancel; killing processes outside the job's own context (no process-group signalling); a new job kind; e2e tests and any release or push action.
- Hard constraints:
  - BR-004: a cancelled job writes no MP4 and no PNG to `outputDir`; the abort path (renderer rule 4) is the cancel path.
  - BR-006: nothing existing is overwritten or deleted by cancel; only the job's own temp dir goes.
  - BR-008: still one render at a time, FIFO; a cancelled queued job is skipped, so the FIFO order of the rest is unchanged.
  - BR-009: recovery at start is unchanged; `cancelled` is terminal, so `Recover` never touches it.
  - BR-001: cancel changes no output bytes; a render that completes before the cancel lands stays `succeeded`.
  - Stdio hygiene: the new code logs with `slog` only (stderr).
  - NFR-003: no network call added.
  - Layering (ARCHITECTURE §3): `app/jobs` does not import SQL or MCP types; `adapters/mcpserver` does not contain render logic; `domain/*` untouched.
- Trade-offs:
  - Simplicity over latency: `wait_for_render` polls one row every 250 ms instead of adding a waiter broadcast from the worker. A poll of one indexed row is cheap and the only waiter is one tool call. Cost: up to 250 ms extra latency after a job ends.
  - Correctness over a faster cancel reply: `cancel_render` returns after the worker has finished the job (lock released), bounded by 10 s. The caller then knows the queue moved on.
  - Simplicity over a cancellable publish (user decision): `publish` and `publishShots` are not changed. A cancel that lands while the files move into `outputDir` (the last few ms) is too late: `Render` returns success, the worker records `succeeded`, and `cancel_render` answers `job already finished: succeeded`.

## Architecture & Design

### High-Level Flow
```
cancel_render(id)
  loop (max 3 rounds):
    Get(id)                         -> not found: tool error
      cancelled                     -> return cancelled
      succeeded | failed            -> tool error job already finished
    CancelQueued(id)                -> true: return cancelled (worker will skip it)
    Worker.Cancel(id)               -> cancels the job ctx with cause ErrCancelled, waits <= 10 s for runOne to return
  Get(id) -> cancelled | terminal (tool error) | still running after the wait: return running, no error

worker.runOne(job)  [one goroutine, as today]
  jobCtx = WithCancelCause(rootCtx); register(job.ID, cancel, done)   // before acquiring the lock
  acquire(jobCtx)  (lock.Acquire honours ctx, so a cancel ends a lock wait)
  Start(id): UPDATE ... WHERE status='queued'   (0 rows -> ErrNotQueued -> skip)
  render(jobCtx) -> err
  cause == ErrCancelled:
     err != nil -> MarkCancelled(id): WHERE status='running'  (terminal, script blanked)
     err == nil -> Finish(succeeded)   (publish already ran; the cancel came too late)
  rootCtx ended -> return without Finish (shutdown: stays running, BR-009)  [unchanged]
  otherwise -> Finish(failed | succeeded)                       [unchanged]
  release lock (defer), close done, unregister
```

Renderer side: no change. `Render` already removes its temp dir on every return (`defer RemoveAll(runDir)`), every phase before publish returns `ctx.Err()` on cancel (TTS, cards, recording, assembly, shooting all take `ctx`; `Launcher.Launch` registers `context.AfterFunc(ctx, s.Abort)`; Piper and ffmpeg run under `exec.CommandContext`), so nothing reaches `outputDir`. Publish itself does not look at `ctx` (user decision): a cancel during publish ends as `succeeded`.

### Key Changes
- **`internal/app/jobs/jobs.go`**
  - `const Cancelled Status = "cancelled"`.
  - `var ErrCancelled = errors.New("job cancelled")`: the context cause used by `Worker.Cancel`.
  - `var ErrNotQueued = errors.New("job is not queued")`: returned by `Store.Start` when the job is no longer `queued`.
  - `Store` gains:
    - `CancelQueued(ctx context.Context, id string) (bool, error)`: `queued` → `cancelled` (true when a row changed).
    - `MarkCancelled(ctx context.Context, id string) (bool, error)`: `running` → `cancelled`.
    - `Start` now reports `ErrNotQueued`; `Finish` only applies to a `running` job (a no-op otherwise, so a finished row is never overwritten).
- **`internal/app/jobs/worker.go`**
  - `Worker` gets `mu sync.Mutex` and `active map[string]*activeJob` where `activeJob{cancel context.CancelCauseFunc, done chan struct{}}`.
  - `runOne` as in the flow above. A `Start` returning `ErrNotQueued` returns true (continue draining); the job was cancelled in the queue.
  - `func (w *Worker) Cancel(ctx context.Context, id string) error`: no entry → nil; entry → `cancel(ErrCancelled)`, then wait for `done` or `ctx.Done()`.
  - `RenderFunc` receives the job context, unchanged signature.
- **`internal/adapters/sqlite/store.go`**
  - `schema` CHECK list gains `'cancelled'`.
  - `migrateStatusCheck(db)` runs in `Open` after `addSubtitlesColumn`: if `sqlite_master.sql` for `jobs` does not contain `'cancelled'`, it runs one transaction: `CREATE TABLE jobs_new (<current columns, new CHECK>)`, `INSERT INTO jobs_new SELECT ... FROM jobs ORDER BY rowid`, `DROP TABLE jobs`, `ALTER TABLE jobs_new RENAME TO jobs`, `CREATE INDEX IF NOT EXISTS jobs_status_created ON jobs(status, created_at)`. The `ORDER BY rowid` keeps the FIFO tie-break. Any error closes the db and `Open` fails (fail closed, as the other migrations do).
  - `Start`: `... WHERE id = ? AND status = 'queued'`; 0 rows → `jobs.ErrNotQueued`.
  - `Finish`: `... WHERE id = ? AND status = 'running'`.
  - `CancelQueued` / `MarkCancelled`: set `status='cancelled'`, `finished_at`, `script = NULL` (M4: terminal jobs blank the snapshot, Decision 85); `outputs_json` and `error_json` stay NULL (see decision 97). Return rows affected > 0.
  - `Recover` unchanged (it only matches `queued` and `running`).
- **`internal/app/renderer`**: no change (see the trade-off above). A unit test pins that a `Render` whose ctx is cancelled before publish writes nothing to the fake `outputDir`.
- **`internal/adapters/mcpserver/server.go`**
  - Two tools, `wait_for_render` and `cancel_render`, next to `get_render_status`. Input and output types are small structs; `wait_for_render` returns the existing `statusOut`.
  - `wait_for_render` input: `{ "jobId": string, "timeoutMs"?: integer }`. Absent → 30000. Outside 1–300000 → tool error `timeoutMs must be between 1 and 300000: <n>`. Loop: `Store.Get`; terminal → return; else wait `min(remaining, 250 ms)` on `ctx` and timer; on timeout return the current status (no error). `Store.Get` error `ErrNotFound` → `job not found: <id>`.
  - `cancel_render` input `{ "jobId": string }`, output `{ jobId, status }`. Flow in the diagram above. The 10 s bound is a constant in `mcpserver`.
  - `get_render_status` description lists `cancelled`. The comment "eight tools" in `New` is updated.
  - `toStatusOut` unchanged: a cancelled job has no outputs and no error, so the JSON is `{jobId, status:"cancelled", script, createdAt, startedAt?, finishedAt?}`.
- **`cmd/screencaster-mcp/main.go`**: no change expected. `renderJob` already passes the `ctx` it gets; `Worker` is already passed to `mcpserver.Deps`. The CLI (`cmd/screencaster`) and `internal/app/wire` are untouched.
- **Dependencies**: none. No `go.mod` change, no Dockerfile, Makefile or pin change.

### Data model (SQLite, `jobs`)
- `status` gains `cancelled`. Schema text: `CHECK (status IN ('queued','running','cancelled','succeeded','failed'))`.
- Rows: `cancelled` rows have `started_at` set only if the job had started, `finished_at` set, `outputs_json` NULL, `error_json` NULL, `script` NULL.
- Migration as above. No column added.

### Fit with Project Docs
- **PRD**
  - Implements: #13 and #14; touches BR-004 (a cancel is an abort with no output), BR-006 (only the job's temp dir is removed), BR-008 (FIFO and one at a time, a cancelled queued job is skipped), BR-009 (`cancelled` is terminal, recovery unchanged), BR-001 (outputs unchanged), NFR-003 (no network).
  - Changed text, PRD 1.7:
    - §6 BP-001 statuses: add `queued → cancelled (cancel_render)` and `running → cancelled (cancel_render)`.
    - §11 UF-001: add the cancel and wait flows and their error states (already-finished, unknown id).
    - §12 FR-013: status list gains `cancelled` (no outputs, no error); new FR-A `wait_for_render`, new FR-B `cancel_render`, both with acceptance criteria from this plan.
    - §13 Data Model: `status` enum gains `cancelled`.
    - §19 M5 "Includes": add FR-A, FR-B.
    - §20 decisions D1 (cancel and wait semantics, with alternatives; a cancel during publish is too late), D2 (worker-owned terminal write for running jobs), D3 (status constraint migration and polling wait).
  - No rule is bent. BR-004 says "no MP4 may be written for any language" on failure; cancel is the same abort path, so it applies to cancel as well.
- **ARCHITECTURE.md** (0.7)
  - §3 module view: `mcpserver` row adds FR-A, FR-B; `jobs` row adds the cancel method.
  - §4 rule 4 and the screenshots rule 4: "the abort path" also serves cancel; rule 5: publish does not look at a cancel (it ends as succeeded).
  - §6.2 goroutine table: the MCP loop row adds `wait_for_render` (a poll of `Store.Get`) and `cancel_render`; the queue worker row adds the per-job context and the cancel registry.
  - §6.4 shutdown: unchanged. The root context still leaves a running job for recovery; a cancel is not a shutdown.
  - §10 persistence: the "worker is woken by a buffered channel ... no polling" sentence stays true for the worker; add that `wait_for_render` polls at 250 ms (decision 99). State diagram: add `queued --> cancelled` and `running --> cancelled`, both `cancel_render`, and `cancelled --> [*]`. Describe the migration and the `CancelQueued`/`MarkCancelled` writes.
  - §16: decisions D1–D3 (the same text as PRD §20).
  - §17 spikes: none.
- **CODE_QUALITY.md**
  - KISS: no new goroutine (the worker is still the only long-lived one; `wait_for_render` runs on the request goroutine); the per-job context is `context.WithCancelCause`, standard library.
  - YAGNI: no progress notifications, no cancel reason field, no cancel for explore, no process-group kill.
  - DRY: status strings live in `app/jobs` only (`Cancelled` constant); the timeout constants (30000, 300000, 250 ms, 10 s) live once in `mcpserver`.
  - Separation: the queue decides the transition (`jobs`), SQL writes the row (`sqlite`), the handler maps errors (`mcpserver`).
  - SOLID: `Store` gains two small methods, consumed by `jobs` only; fakes updated.
  - Composition: `Worker` holds a registry as a field, no embedding.
  - Safety: ctx passed everywhere, errors wrapped, temp dir removed by the existing defer, nothing written to stdout.
  - Known debt to add: `wait_for_render` polls (decision D3), to be replaced by a broadcast only if polling shows up in a profile.
- **Docs to update**: PRD (version, §6, §11, §12 FR-013 and new FR-A/FR-B, §13, §19, §20), ARCHITECTURE (version, §3, §4, §6.2, §10, §16), CODE_QUALITY (Known debt).

### Alternative Approaches Considered
- Wait by polling `Store.Get` every 250 ms (chosen): one row, no new channel, no waiter bookkeeping in the worker. Cost: up to 250 ms late.
- Wait by a per-job `done` channel or `sync.Cond` broadcast from the worker: lower latency, but a second notification path and a waiter registry in `jobs`. Rejected for a single-caller tool.
- MCP progress or log notifications: excluded by the user.
- Store cancelled as `failed` with `error_json {message:"cancelled"}` (the way `interrupted` is stored): no status change, no migration. Rejected: the user asked for a real `cancelled` state, and an error object for a request the developer made would look like a render fault in `get_render_status`.
- Rebuild the table to change the CHECK (chosen) vs drop the CHECK: dropping it needs the same rebuild on an existing file, so the rebuild is needed either way; keeping the CHECK and adding a second table is worse. The rebuild is one transaction with a test on an old-schema fixture.
- The worker writes the `cancelled` status of a running job (chosen) vs the tool handler writes it: the handler write can race a publish that already moved the MP4. Only the worker knows whether the publish finished, so only it writes the terminal status for a running job. The handler writes `cancelled` only for a queued job, through a conditional update that the worker's `Start` also guards.
- Cancel of a finished job: tool error (chosen) vs a no-op status. A no-op would hide that the MP4 exists and the caller's assumption (stop it) was wrong. Repeating a cancel on an already cancelled job is harmless, so it returns `cancelled`.
- Cancel by OS signal to the process or its group (rejected): Chromium is driven by `playwright-go`'s driver, Piper and ffmpeg run under `exec.CommandContext`, and `Launcher.Launch` already registers `context.AfterFunc(ctx, s.Abort)`. Cancelling the job context therefore reaches every child the code starts, with no PID bookkeeping.
- Cancelled jobs keep their snapshot until the row is pruned (rejected): M4 (Decision 85) blanks the snapshot at every terminal status, so cancel does the same.
- Publish checks `ctx` and rolls back moved files on cancel (rejected, user decision): more code in the one place that touches `outputDir`, and a screenshots rollback cannot restore the overwritten PNGs (decision 73). The window is a few ms; ending it as `succeeded` is honest.

## Implementation Steps

Phase A: status and store
1. [x] `internal/app/jobs/jobs.go`: add `Cancelled` status, `ErrCancelled`, `ErrNotQueued`; extend `Store` with `CancelQueued` and `MarkCancelled`; document the guards of `Start` and `Finish`. In `internal/app/jobs/worker_test.go`, add the two methods to `fakeStore` (with the same guards) so the package compiles.
2. [x] `internal/adapters/sqlite/store.go`: add `'cancelled'` to the `status` CHECK in `schema`; add `migrateStatusCheck(db)` and call it in `Open` after `addSubtitlesColumn`. It runs one transaction (create `jobs_new` with the full column list, `INSERT ... SELECT ... ORDER BY rowid`, drop, rename, recreate `jobs_status_created`), and is skipped when `sqlite_master.sql` for `jobs` already contains `'cancelled'`.
3. [x] `internal/adapters/sqlite/store.go`: `Start` adds `AND status = 'queued'` and returns `jobs.ErrNotQueued` on 0 rows; `Finish` adds `AND status = 'running'`; add `CancelQueued` (`queued` → `cancelled`) and `MarkCancelled` (`running` → `cancelled`), both setting `finished_at` and `script = NULL` and leaving `outputs_json`, `error_json` NULL.
4. [x] Unit tests in `internal/adapters/sqlite/store_test.go`: a cancelled row round-trips (`Get`: status, no outputs, no error, script nil); `CancelQueued` removes the job from FIFO and from the position count of the jobs behind it; `Start` after `CancelQueued` returns `ErrNotQueued`; `Finish` after `MarkCancelled` leaves the row cancelled; the migration test builds a `jobs.db` with the pre-change `CREATE TABLE` text (literal in the test, with a script and a subtitles column and rows in a known order), opens it with `Open`, checks the rows, their order, the index, the `cancelled` status accepted, and that a second `Open` changes nothing.
5. [x] Golden test in `internal/adapters/sqlite/golden_test.go` (only if such a file pins stored JSON for status values; add a `cancelled` row case, leave existing bytes unchanged).

Phase B: worker
6. [x] `internal/app/jobs/worker.go`: add the registry (`mu`, `active`); in `runOne` create `jobCtx, cancel := context.WithCancelCause(ctx)`, register before `acquire(jobCtx)`, unregister and close `done` in a defer; `Start` returning `ErrNotQueued` returns true; after render: `context.Cause(jobCtx) == ErrCancelled` and an error → `MarkCancelled`; cancel cause and no error → `Finish` succeeded; root ctx ended → return false without Finish (unchanged); else `Finish` as today.
7. [x] `internal/app/jobs/worker.go`: add `func (w *Worker) Cancel(ctx context.Context, id string) error` (no entry → nil; entry → call cancel with `ErrCancelled`, then wait for `done` or `ctx.Done()`).
8. [x] Tests in `internal/app/jobs/worker_test.go` (fakes, no Chromium): cancel a running job whose fake render blocks on `ctx` → status cancelled, the lock fake released, the next queued job runs; cancel a queued job while the lock is held by the test → `CancelQueued`, the render fake never called, next job runs; a render that returns success after the cancel cause → succeeded; root ctx cancel still leaves a running job running (existing test, must stay green); a job cancelled between `Next` and `Start` is skipped (fake `Start` returns `ErrNotQueued`).

Phase C: renderer guard (test only)
9. [x] `internal/app/renderer/render_test.go`: with the existing fakes, a ctx cancelled during recording (fake `Recorder` returns `ctx.Err()`) makes `Render` return `ctx.Err()`, removes the run dir and leaves the fake `outputDir` empty; same for a screenshots run (fake `Shooter`). No production change in `internal/app/renderer`.
10. [x] (Merged into step 9; kept so the numbering of later steps stays stable.)

Phase D: MCP tools
11. [x] `internal/adapters/mcpserver/server.go`: add `wait_for_render` (input `jobId`, optional `timeoutMs`; default 30000; range check; 250 ms poll of `h.Store.Get`; returns `statusOut` via `toStatusOut`; `ErrNotFound` → `job not found: <id>`).
12. [x] `internal/adapters/mcpserver/server.go`: add `cancel_render` (the flow in the diagram: up to 3 rounds of `Get`, `CancelQueued`, `Worker.Cancel` with a 10 s bound; `job already finished: <status>` for succeeded and failed; output `{jobId, status}`). Add a `cancelWait` constant beside the other constants.
13. [x] `internal/adapters/mcpserver/server.go`: register both tools in `New` with descriptions: `wait_for_render` ("blocks until the job succeeds, fails or is cancelled, or timeoutMs (default 30000, max 300000) passes; returns the status as get_render_status does; a job still queued or running at the timeout returns its current status, not an error"); `cancel_render` ("cancels a queued job or stops a running one: its browser and encoder processes end, its temp files go and no MP4 or PNG is written; a finished job is an error"). Update `get_render_status`'s description to list `cancelled` and the "eight tools" comment.
14. [x] Tests in `internal/adapters/mcpserver/server_test.go` (existing harness with the real store, worker and a fake render): wait returns on success; wait times out and returns `queued` or `running` without error; `timeoutMs` 0, 300001 → tool error; both tools → `job not found: <id>` for an unknown id; cancel a queued job → `cancelled`, then `wait_for_render` returns it at once; cancel a running job (fake render blocks on ctx) → `cancelled` and the lock is free (a `lock.TryAcquire` succeeds right after the call returns); cancel a succeeded job → `job already finished: succeeded`; cancel a cancelled job → `cancelled`.
15. [x] Golden: in `internal/adapters/mcpserver/golden_test.go` add one `cancelled` case (`{"createdAt":...,"finishedAt":...,"jobId":...,"script":...,"status":"cancelled"}`). Existing `goldenSucceeded`, `goldenFailed`, `goldenQueued` stay byte-identical.
16. [x] Concurrency regression test (stays in the suite): with the in-memory transport, start a `wait_for_render` on a blocking job, then call `cancel_render` on the same session; the cancel returns while the wait is still in flight and the wait then returns `cancelled`. Verified at planning time: go-sdk v1.8.0 runs every call except `initialize` asynchronously (`mcp/server.go`: `jsonrpc2.Async(ctx)`, issue go-sdk#26), so this test guards an SDK bump.

Phase E: wiring and docs
17. [x] Confirm by grep that `cmd/screencaster`, `internal/app/wire` and `internal/domain/*` have no change and no import of `app/jobs` or `adapters/mcpserver`; confirm `cmd/screencaster-mcp/main.go` needs no change (its `renderJob` already receives the job context through `Worker`).
18. [x] Docs: PRD next minor version (sections listed under "Fit with Project Docs"), ARCHITECTURE next minor version (§3, §4, §6.2, §10 state diagram, §16 decisions D1–D3), CODE_QUALITY "Known debt" (polling wait).

Phase F: final light checks
19. [x] Run the light checks the user selects at implementation time (`make lint`, `make vet`, `make test`); fix findings in the touched packages only.

## Checkpoints (Todo List)
- [x] CP1 — Status and store: steps 1–5; `go test ./internal/app/jobs/... ./internal/adapters/sqlite/...` green, including the old-schema migration test.
- [x] CP2 — Worker cancel path: steps 6–8; `go test ./internal/app/jobs/...` green (cancel of running and queued jobs, lock released, queue continues); `make vet` clean for `internal/app/jobs`.
- [x] CP3 — Renderer guard: steps 9–10; `go test ./internal/app/renderer/...` green, no file left in the fake `outputDir` after a cancel before publish; `git diff` shows no production change in `internal/app/renderer`.
- [x] CP4 — MCP tools: steps 11–16; `go test ./internal/adapters/mcpserver/...` green, goldens unchanged for existing statuses, concurrency test (step 16) green.
- [x] CP5 — Wiring and docs: steps 17–18; grep check passes, PRD 1.7, ARCHITECTURE 0.7 and CODE_QUALITY updated.
- [x] CP6 — Final light verification: step 19; `make lint`, `make vet` and `make test` clean (only the ones the user selected). No e2e here (see Test Strategy).

## Risks & Mitigations
- Risk: a cancel during publish leaves an MP4 in `outputDir` while the job says `cancelled` (BR-004).
  - Mitigation: only the worker writes a running job's terminal status, after `Render` returns. Publish ignores the cancel, so `Render` returns success with the files in place and the job is recorded as `succeeded` (the tool answers `job already finished: succeeded`). Status and files always agree.
- Risk: a blocked Playwright call ignores the context, so the cancel takes up to the 30 s action timeout (the "few seconds" requirement).
  - Mitigation: `Launcher.Launch` already registers `context.AfterFunc(ctx, s.Abort)`, which closes the browser and unblocks pending calls. Piper and ffmpeg run under `exec.CommandContext`. Step 8 covers the worker side with fakes; the real timing is checked by hand (Manual testing), since planning and implementation never run e2e.
- Risk: the status-constraint rebuild corrupts or reorders an existing `jobs.db`.
  - Mitigation: one transaction, `ORDER BY rowid` on the copy, the migration skipped when already applied, and the old-schema fixture test in step 4. A failed migration makes `Open` fail (no silent state change).
- Risk: a cancel races the worker's `Start` (a job cancelled after `Next` but before `Start`, or while waiting for the lock).
  - Mitigation: `CancelQueued` and `Start` are conditional on `status = 'queued'`, so exactly one wins; the worker skips a job whose `Start` returns `ErrNotQueued`; the registry is filled before `acquire`, so `Worker.Cancel` reaches a job waiting for the lock. `lock.Acquire` honours the context, so the lock wait ends at once. Tests in steps 8 and 14 cover both orders.
- Risk: the lock is not released, so the next job or a CLI render hangs.
  - Mitigation: `release()` stays in a `defer` in `runOne`, and the registry's `done` is closed after it. Step 8 and step 14 assert the lock is free after the cancel.
- Risk: a future go-sdk version serializes one session's calls, so a `cancel_render` waits behind a blocking `wait_for_render`.
  - Mitigation: v1.8.0 handles calls asynchronously (verified); step 16's test fails on a bump that changes it.

## Test Strategy
How do we verify this works? (Levels per ARCHITECTURE §13.)
- Unit tests (light):
  - `app/jobs`: cancel of a running job, a queued job, a job that succeeds just after the cancel, the skip on `ErrNotQueued`, shutdown still leaves `running`. Fakes for `Store`, `RenderFunc`, `AcquireFunc`; a fake lock records release.
  - `app/renderer`: a cancel before publish leaves the fake `outputDir` empty and no run dir (existing `RemoveAll` defer); no production change.
  - `adapters/mcpserver`: both tools (success, timeout, range, unknown id, finished, idempotent cancel), with the real SQLite store in a temp dir and a fake render.
- Integration tests (light): SQLite store with a real file: cancelled round trip, FIFO after cancel, migration of an old-schema fixture, `Start`/`Finish` guards; the MCP wiring over the in-memory transport (step 16 concurrency).
- E2E (`tests/e2e`, heavy): not planned here. For `/screencaster-e2e` (the user may run it later, a note only): "a render of a script with `wait: 120000` cancelled after 3 s ends `cancelled` within 5 s, writes no MP4 under `outputDir`, and the next queued job starts."
- Manual testing (after CP6, by the developer; not an implementation step):
  - Start the MCP server with Claude Code, render a demo with `wait: 120000` after an action, call `cancel_render` after 3 s: the call returns `cancelled` within a few seconds; `ls .screencaster/tmp` shows no job folder; `demos/output/` (or the task's `output/`) has no new file; `ps` shows no `chromium`, `piper` or `ffmpeg` left.
  - Queue two jobs, cancel the first while running: the second starts and succeeds; a CLI render started during the cancel waits for the lock and then runs.
  - Queue a third job, cancel it, then `get_render_status` shows `cancelled` with no `position`.
  - `wait_for_render` with `timeoutMs: 1000` on a running job returns `running` without error; with the default on a finished job returns at once.
  - Stop the server during a cancel; restart: the job is `failed` with `interrupted` (BR-009).
  - Open an existing `.screencaster/jobs.db` from before this change: the server starts, old rows read the same, `get_render_status` on them is unchanged.

Split of the strategy: light (lint, vet, `go test`) runs during implementation, as the user selects; heavy checks (image build, e2e) are not steps of this plan.

## Success Checklist
At launch, verify:
- [ ] All success criteria met (with evidence: the test names in steps 8, 10, 14, 16 and the manual checks above)
- [ ] `make lint`, `make vet` and `make test` clean (implementation, the checks the user selects)
- [ ] Heavy checks: not required by this plan (no Dockerfile, provider or build input changes); the user decides whether `screencaster-review` runs an image build
- [ ] Code review approved (`screencaster-review`)
- [ ] Documentation updated: PRD 1.7, ARCHITECTURE 0.7, CODE_QUALITY known debt
- [ ] No regressions: existing goldens unchanged; an existing `jobs.db` opens unchanged
- [ ] User action (not a step): commit and open the PR with `Closes #13` and `Closes #14` in the body; the release and any push are the user's

## Timeline & Estimates
- Phase A–B (status, store, worker and their tests): ~4 hours
- Phase C–D (renderer rollback, MCP tools and tests): ~4 hours
- Phase E–F (wiring, docs, light checks, manual verification by the developer): ~2 hours
- **Total**: ~10 hours (rough estimate, plus buffer)

Note: Estimates are rough. Adjust based on your velocity.

## Open Questions
None open. Decided (recorded so the implementer does not reopen them):
- Grouping: #13 and #14 in one spec (user choice).
- `wait_for_render(jobId, timeoutMs)`, no MCP notification variant; at the timeout it returns the current status, not an error; default 30000 ms, range 1–300000, out of range is a tool error, not a clamp (user choice + planning).
- New status `cancelled`, not `failed` + message (user choice). A cancelled job has no `error` object and no outputs.
- `cancel_render` on a finished job is a tool error; on a cancelled job it returns `cancelled`.
- Publish is not cancellable: a cancel that lands during publish ends as `succeeded` (user choice).
- go-sdk v1.8.0 handles calls concurrently (verified in the module source at planning time).

## Implementation Log
(Empty. screencaster-implement appends one line per step event here, so work can resume in a new session. Decisions from `AskUserQuestion` answers are also recorded here as `- Decision: <question>: <answer>`)
- Decision: workspace: current-branch (main, base e8879b5)
- Decision: checks: tests, vet (touched packages per step), lint once at the end of the spec — user said "start" after the suggestion
- Step 1 — done — files: internal/app/jobs/jobs.go — Cancelled status, Terminal(), ErrNotFound (sqlite.ErrNotFound now aliases it), ErrNotQueued, ErrCancelled, FinishedError; Store gains Get, CancelQueued, MarkCancelled
- Step 2 — done — files: internal/adapters/sqlite/store.go — CHECK names 'cancelled'; allowCancelledStatus rebuilds an old table in one transaction (schema split into schemaTable/schemaIndex)
- Step 3 — done — files: internal/adapters/sqlite/store.go — Start/Finish conditional on queued/running, CancelQueued/MarkCancelled blank the snapshot
- Step 4 — done — files: internal/adapters/sqlite/store_test.go, golden_test.go — cancel round trip, position, Start after cancel, Finish guard, Recover, old-schema migration; two existing tests now Start a job before Finish
- Step 5 — done — no stored-JSON golden needed: a cancelled row stores no outputs_json/error_json; the status golden is in the mcpserver test
- Step 6/7 — done — files: internal/app/jobs/worker.go, wait.go — per-job context registered before the lock wait, Worker.Cancel returns the stored Job (not just an error) so the tool needs no second read; WaitTerminal in wait.go (Reader interface) so mcpserver does not hold the polling loop
- Step 8 — done — files: internal/app/jobs/worker_test.go — cancel running/queued/while waiting for the lock, skip on ErrNotQueued, success after cancel stays succeeded, finished/unknown, WaitTerminal
- Step 9/10 — done — files: internal/app/renderer/shots_test.go — screenshots cancel test; the video cancel test already existed (TestRender_cancelRemovesTempDir); no production change in internal/app/renderer
- Step 11-13 — done — files: internal/adapters/mcpserver/server.go — wait_for_render, cancel_render registered; get_render_status description lists cancelled; handlers call jobs.WaitTerminal and Worker.Cancel
- Step 14-16 — done — files: internal/adapters/mcpserver/server_test.go, golden_test.go — tool list, wait/timeout/range/unknown, cancel queued/running/finished, golden for cancelled, concurrency regression test
- Step 17 — done — git shows no change in cmd/, internal/app/wire, internal/domain
- Step 18 — done — files: docs/PRD.md (1.7: FR-025, FR-026, UF-001, BP-001, §13, M5, decisions 97-99), docs/ARCHITECTURE.md (0.7), docs/CODE_QUALITY.md, README.md. Numbers taken: FR-025/026, decisions 97-99 (D1-D3 in the spec)
- Step 19 — done — go vet -tags e2e ./..., go test -race ./... and golangci-lint run ./...: all clean
- Handoff — mode: current-branch — branch: main — base: e8879b5 — checks: tests, vet, lint — changed: internal/app/jobs/jobs.go, internal/app/jobs/worker.go, internal/app/jobs/wait.go, internal/app/jobs/worker_test.go, internal/adapters/sqlite/store.go, internal/adapters/sqlite/store_test.go, internal/adapters/sqlite/golden_test.go, internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go, internal/adapters/mcpserver/golden_test.go, internal/app/renderer/shots_test.go, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, README.md — preexisting: specs/*.md untracked (the five new specs) — checkpoints: 6/6
