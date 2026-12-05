# Host address, check_url (#20) and project-relative output paths (#22) — Implementation Plan

## Summary
Two MCP changes plus one new tool. #22: `get_render_status` returns `outputs[].path` relative to the working (project) directory, for every layout: `.screencaster/<name>/output/...` (task layout, decision 88), `demos/output/...`, and screenshot PNGs (`<outputDir>/<name>/screenshots/NN.png`). Conversion happens at the MCP presentation edge; `jobs.db` keeps absolute paths. #20: `get_options` returns `hostAddress`, detected once at startup; a new `check_url(url)` tool does one guarded GET, restricted to the host, loopback and private addresses. Closes #20 and #22.
Base: branch `main`, SHA `b68946f`; untracked sibling specs `screenshots-subtitles-fix.md` (decision 90) and `press-keys-and-wait-limits.md` (91, 92). Decision numbers here (93, 94) and the PRD minor bump assume those land first; otherwise take the next free numbers.

## Success Criteria
- `get_render_status` for a succeeded job returns relative paths: `.screencaster/<name>/output/<name>.en.<ts>.mp4` for a task script, `demos/output/<name>.en.<ts>.mp4` for `demos/x.yaml`, `demos/output/<name>/screenshots/01.png` for screenshots. Already stored absolute rows (`/work/...`) are returned relative too, with no DB change; a stored path outside the work dir (moved native project) is returned unchanged.
- `get_options.hostAddress`: `host.docker.internal` when that name resolves (Docker Desktop), else the default gateway from `/proc/net/route` (Linux bridge, e.g. `172.17.0.1`), `localhost` outside a container, `""` (with a stderr warning) when nothing is found.
- `check_url` returns `{url, finalUrl, status, statusText, redirects}` for a reachable URL (a 4xx/5xx is a result, not an error); a connection failure is a tool error naming the cause (refused, timed out, DNS, TLS) and the `0.0.0.0` listen requirement; a disallowed URL (scheme, public/link-local/`0.0.0.0` IP, name not on the list) is a tool error with no network call.
- Renderer, CLI output, `jobs.db` schema, Docker wrapper, `compose.yaml` and demo YAML unchanged.
- `make lint`, `make vet`, `make test` clean (when selected).

## Scope & Constraints
- In scope: `internal/adapters/mcpserver` (paths, `hostAddress`, `check_url`, tool text, `create_demo.md`), new `internal/domain/netpolicy`, new `internal/app/reach`, new `internal/adapters/reach`, `internal/adapters/host` (gateway + detection), `internal/app/wire`, `cmd/screencaster-mcp/main.go`, `.golangci.yml` (depguard), `README.md`, PRD/ARCHITECTURE/CODE_QUALITY, unit tests.
- Out of scope: CLI `render` output paths (stay absolute, FR-011); `hostPath` field (user: no); wrapper/compose/`make` changes, `--add-host` (decision 79); DB migration; hardening `explore_page`/render Chromium against link-local targets (follow-up for `screencaster-security`); e2e; release actions.
- Hard constraints: NFR-003 (a render makes no network call except to the target app; `check_url` is a tool call outside any render, listed as a named exception like `adapters/download`); ARCHITECTURE §3 layering (net/HTTP only in adapters, policy pure in domain); §12 stdout protocol-only (startup log via `slog` to stderr); BR-006 and BR-010 untouched.
- Trade-offs: presentation-edge conversion over storing relative paths (worker, logs and CLI need absolute); Go HTTP client over Chromium for `check_url` (user: fast, reliable status, dial-time IP checks); strict hostname list over "any name resolving to private IPs" (user: no DNS for arbitrary LLM-chosen names).

## Architecture & Design

### A. Output paths (#22)
- `internal/adapters/mcpserver/server.go`: pure `relativeOutput(workDir, abs string) string` (`filepath.Rel` + `filepath.ToSlash`; result with `..` or an error falls back to `abs`). `toStatusOut` gets `workDir` and applies it to every `outputOut.Path`. New rows always share the work-dir prefix: `renderer.within` (`plan.go:321`) builds `OutputDir` lexically under `WorkDir`, and publishing joins onto it.
- Tool descriptions (`get_render_status`, `render_video`, `take_screenshots`) say output paths are relative to the project directory.

### B. Host address (#20)
- `internal/adapters/host/gateway.go`: `DefaultGateway(io.Reader) (netip.Addr, error)` parses `/proc/net/route` (row with Destination and Mask `00000000`, Gateway hex little-endian: `010011AC` → `172.17.0.1`). `HostAddress(ctx, env)` with injected file-exists check, lookup and route reader: no `/.dockerenv` and no `/run/.containerenv` → `localhost`; `host.docker.internal` resolves within 1 s → that name; else gateway IP; else `""`.
- `cmd/screencaster-mcp/main.go`: compute once at startup, `slog.Info` the value, pass `mcpserver.Deps.HostAddress`.
- `mcpserver`: `optionsOut.HostAddress string \`json:"hostAddress"\``; `get_options`, `render_video` (`goto` rule, example) and `explore_page` descriptions point to `get_options.hostAddress` instead of naming both addresses.

### C. check_url (#20)
- **`internal/domain/netpolicy`** (pure, `net/netip`, `net/url`): `AllowAddr(netip.Addr) bool` (unmap IPv4-mapped first; allow 127.0.0.0/8, ::1, 10/8, 172.16/12, 192.168/16, fc00::/7; deny 0.0.0.0/8, 169.254/16, fe80::/10, 100.64/10, multicast, broadcast, all public). `AllowURL(u *url.URL, hostAddress string) error`: scheme http/https; host is an IP literal passing `AllowAddr`, or a name equal (case-insensitive, trailing dot stripped) to `hostAddress`, `localhost` or `host.docker.internal`; any other name refused without DNS.
- **`internal/app/reach`**: port `Prober { Probe(ctx, *url.URL) (Response, error) }`, `Response{Status int; StatusText, FinalURL string; Redirects int}`, `Checker.Check(ctx, rawURL)`: parse, `AllowURL`, then `Probe` (prober never called on refusal).
- **`internal/adapters/reach`** (only new net-facing code): `http.Client` with 5 s timeout (field), `Transport.Proxy = nil`, no cookie jar; custom `DialContext`: IP literal checked with `AllowAddr`; a name resolved once via injected `lookup`, every address must pass, dial the first validated IP (no second resolve: DNS rebinding); `CheckRedirect` max 3 hops, each through `AllowURL` (and the dialer); GET only, body not read; `FinalURL` without query/fragment; errors classified (`connection refused`, `timed out`, `DNS lookup failed`, `TLS handshake failed`, `refused by policy`).
- **`internal/app/wire/app.go`**: `Reach() reach.Checker` (like `Explorer()`).
- **`mcpserver`**: `Deps.Reach`, tool `check_url` input `{url}`, output above; connection error text: `cannot reach <url>: connection refused (the app must listen on 0.0.0.0)`.
- **`.golangci.yml`**: depguard rule: `net/http` denied everywhere except `**/internal/adapters/download/**` and `**/internal/adapters/reach/**` (desc: NFR-003, decision 94).

### Fit with Project Docs
- **PRD**: FR-013 (relative `path`, screenshots form), FR-018 (`hostAddress`, detection rule), new FR-022 `check_url` (inputs, outputs, errors, allowed ranges and names, redirect/rebinding rules), NFR-003 verification gains the `check_url` exception, BP-001/FR-019 flow uses `hostAddress` + `check_url`, decisions 93 (relative paths at presentation edge, storage absolute) and 94 (host address in Go, `check_url` as NFR-003 exception; amends 79: the wrapper part stands, Go-side gateway lookup adopted for `hostAddress` only), version bump.
- **ARCHITECTURE**: §1 NFR-003 row, §3 module view and dependency rules (`domain/netpolicy`, `app/reach`, `adapters/reach`, `adapters/host` role), §10 stored-absolute/status-relative note, §12 decision 79 bullet, §14 outbound network bullet, §16 decisions 93, 94.
- **CODE_QUALITY**: DRY rows "Host address seen by the browser" (`adapters/host`) and "Addresses a check may reach" (`domain/netpolicy`). KISS: one guarded GET, no rate limiter (YAGNI for one developer).

### Alternatives considered
- Store relative paths in `jobs.outputs_json`: migration, and worker/CLI need absolute. Rejected.
- `path` + `hostPath` via wrapper env: rejected by user.
- Wrapper sets `SCREENCASTER_HOST_ADDRESS`: users without the wrapper get nothing. Rejected by user.
- `check_url` through Chromium: no new HTTP client, but slower and weaker redirect/IP control. Rejected by user.
- Any hostname whose resolved IPs are private: DNS for arbitrary LLM-chosen names. Rejected by user.
- No `check_url`: misses the issue's acceptance. Rejected by user.

## Implementation Steps
Phase 1, output paths (#22)
1. [x] `server.go`: add `relativeOutput`; `toStatusOut(j, workDir)` applies it; update the `outputOut` comment and call site in `renderStatus`.
2. [x] `internal/adapters/mcpserver/golden_test.go`: fixture output built from the test work dir (today hard-coded `/work/output/x.mp4`, lines 17 and 32, which would not exercise the conversion); golden expects `"path":"output/x.mp4"`.
3. [x] `internal/adapters/mcpserver/shots_test.go`: screenshot fixture paths from the work dir; expect relative `.../screenshots/01.png`.
4. [x] `server_test.go`: table test for `relativeOutput`: `.screencaster/x/output/x.en.<ts>.mp4`, `demos/output/...`, screenshots path, path equal to work dir, outside path (unchanged); existing `TestGetRenderStatus_*` still green.
5. [x] Tool descriptions in `server.go`: output paths are relative to the project directory.

Phase 2, host address (#20)
6. [x] New `internal/domain/netpolicy/netpolicy.go` + `netpolicy_test.go` (table: 127.0.0.1, ::1, 10.1.2.3, 172.16.0.1, 172.31.255.255 in; 172.32.0.1, 169.254.169.254, fe80::1, 0.0.0.0, 8.8.8.8, 100.64.0.1 out; ::ffff:10.0.0.1 in; fc00::1 in; URL cases: ftp scheme, empty host, trailing-dot name, `host.docker.internal` allowed, `evil.example` refused without lookup).
7. [x] New `internal/adapters/host/gateway.go` + `gateway_test.go` (route fixtures: default row `010011AC`, non-default row first, no default row, bad hex; detection branches: not in container → `localhost`, name resolves → `host.docker.internal`, else gateway, else `""`). Update the `host.go` package comment.
8. [x] `cmd/screencaster-mcp/main.go`: detect once, log to stderr, pass `Deps.HostAddress`.
9. [x] `server.go`: `Deps.HostAddress`, `optionsOut.HostAddress`, set in `options`; `get_options`/`render_video`/`explore_page` descriptions; `TestGetOptions` asserts the field.

Phase 3, check_url (#20)
10. [x] New `internal/app/reach/reach.go` + `reach_test.go` with fake prober: relative URL, `ftp://`, `http://8.8.8.8/`, `http://evil.example/` refused and prober not called; `http://localhost:1/` passed to prober.
11. [x] New `internal/adapters/reach/reach.go` + `reach_test.go` (only `httptest` on 127.0.0.1, injected lookup): 200 → status 200; 404 → result; 302 to `http://169.254.169.254/` refused, nothing dialed; allowed name whose lookup returns `8.8.8.8` refused at dial; lookup returning 127.0.0.1 reaches the server; slow handler with 100 ms timeout → timeout error; closed port → `connection refused`; bogus `HTTP_PROXY` ignored.
12. [x] `internal/app/wire/app.go`: `Reach()`; `cmd/screencaster-mcp/main.go` passes `Deps.Reach`.
13. [x] `server.go`: register `check_url`; new `check_url_test.go`: listed in tools (update `TestServer_listsToolsAndPrompt` list, `server_test.go:185`), relative URL → tool error, fake status → output, fake connection error → tool error text; extend `TestHandlers_writeNothingToStdout` to `check_url`.
14. [x] `.golangci.yml`: depguard `net/http` rule; tree still lint-clean.

Phase 4, prompt and docs
15. [x] `internal/adapters/mcpserver/create_demo.md`: address step uses `get_options.hostAddress` and calls `check_url` before writing any `goto`; keep one example address; update the prompt marker test (`TestPrompt_createDemo`).
16. [x] `README.md` Docker section: `hostAddress` and `check_url` replace the two-address note; outputs relative to the project; wrapper commands unchanged.
17. [x] `docs/PRD.md`, `docs/ARCHITECTURE.md`, `docs/CODE_QUALITY.md` per "Fit with Project Docs"; final grep for stale `172.17.0.1 is the host` / `host.docker.internal on` text.

## Checkpoints (Todo List)
- [x] CP1 — Relative paths: steps 1–5; `go test ./internal/adapters/mcpserver/...` green — checks not selected, not run
- [x] CP2 — Host address: steps 6–9; `go test ./internal/domain/netpolicy/... ./internal/adapters/host/... ./internal/adapters/mcpserver/...` green — checks not selected, not run
- [x] CP3 — check_url core: steps 10–11; `go test ./internal/app/reach/... ./internal/adapters/reach/...` green (no internet used) — checks not selected, not run
- [x] CP4 — Wiring, tool, depguard: steps 12–14; `make lint` and `make vet` clean, mcpserver tests green — checks not selected, not run
- [x] CP5 — Docs + final light verification: steps 15–17; `make lint`, `make vet`, `make test` clean; docs updated (no e2e: that is `screencaster-e2e`) — docs done; lint/vet/test not selected, not run (gofmt -l clean over cmd, internal, tests)

## Risks & Mitigations
- Risk: SSRF via LLM-chosen URL. Mitigation: scheme limit; strict name list; IP range check at dial for every resolved address and redirect hop; no env proxy; link-local and `0.0.0.0` denied; no body/headers returned; query stripped from `finalUrl`; 5 s timeout; one request per call.
- Risk: DNS rebinding. Mitigation: resolve once, validate all, dial the validated IP; tested with injected lookup.
- Residual: port probing of private ranges (10/8, 172.16/12, 192.168/16). Accepted by the range decision; only a status or connection error leaks.
- Residual: `explore_page`/render Chromium can still reach link-local targets. Out of scope; follow-up for `screencaster-security`.
- Risk: wrong `hostAddress` with `--network host` (gateway = LAN router) or a runtime without `/.dockerenv`/`/run/.containerenv`. Mitigation: documented; `check_url` exposes the mismatch.
- Risk: host app bound to `127.0.0.1`. Mitigation: `check_url` error names the `0.0.0.0` requirement.
- Risk: old stored rows from a moved project. Mitigation: returned absolute by design (step 4 test).
- Risk: `hostAddress` name resolved only at startup. Acceptable for one MCP session.

## Test Strategy
- **Light** (lint, vet, `go test`): pure tables (`netpolicy`, `DefaultGateway`, `relativeOutput`); fakes (`app/reach` prober, `adapters/host` detection, `mcpserver` `Deps.Reach`/`HostAddress`); `adapters/reach` against `httptest` on 127.0.0.1 only; golden and existing tool tests updated; stdout guard covers `check_url`; depguard rule.
- **Heavy**: none planned (no Dockerfile or provider change).
- For `/screencaster-e2e`: in the Docker image, `get_options.hostAddress` plus `check_url` reach the fixture app served on the host, and a render's `get_render_status` path opens on the host as `<project>/<path>`.
- Manual: in Docker on Linux, `get_options` shows `172.17.0.1`; `check_url` on a host app on `0.0.0.0` returns 200, on `127.0.0.1` gives the listen hint.

## Success Checklist
- [ ] All success criteria met
- [ ] `make lint`, `make vet`, `make test` clean (implementation)
- [ ] Code review approved (include a security pass on `check_url`)
- [ ] PRD, ARCHITECTURE, CODE_QUALITY, README, `create_demo.md` updated
- [ ] No regressions in existing demo scripts

## Timeline & Estimates
- Implementation ~5 h, tests ~3 h, docs/review ~1.5 h. Total ~9.5 h.

## Open Questions
- [x] #22 path form: relative to project, field `path`, all layouts (user).
- [x] #20 detection in server, no wrapper change (user); `check_url` restricted to host (user), Go HTTP client (user), strict hostname list (user).
- [x] Defaults taken: `hostAddress` returns the name `host.docker.internal` on Docker Desktop; `""` when undetected; fc00::/7 allowed; CLI paths stay absolute; old outside rows stay absolute; Chromium SSRF hardening is a follow-up.

## Implementation Log
- Decision: workspace: current-branch (main, b68946f; specs screenshots-subtitles-fix and press-keys-and-wait-limits implemented first, uncommitted)
- Decision: checks: none
- Step 1 — started
- Step 1 — done — files: internal/adapters/mcpserver/server.go — relativeOutput, toStatusOut(j, workDir), outputOut comment, call site
- Step 2 — done — files: internal/adapters/mcpserver/golden_test.go — fixture path built from the env work dir; golden expects output/x.mp4
- Step 3 — done — files: internal/adapters/mcpserver/shots_test.go — fixtures from the work dir; expects relative screenshots paths
- Step 4 — done — files: internal/adapters/mcpserver/server_test.go — TestRelativeOutput (task, demos, screenshots, project dir, outside, name-prefix sibling, ..x name, already relative)
- Step 5 — done — files: internal/adapters/mcpserver/server.go — get_render_status, render_video, take_screenshots descriptions say paths are relative to the project
- Step 6 — started
- Step 6 — done — files: internal/domain/netpolicy/netpolicy.go, internal/domain/netpolicy/netpolicy_test.go — AllowAddr (allow-list of prefixes, unmap, zone stripped), AllowURL, ErrRefused sentinel (wrapped by every refusal); table tests per the step
- Step 7 — done — files: internal/adapters/host/gateway.go, internal/adapters/host/gateway_test.go, internal/adapters/host/host.go — DefaultGateway, Env/OSEnv, HostAddress (1 s lookup deadline); package comment updated
- Step 8 — started
- Step 8 — done — files: cmd/screencaster-mcp/main.go — host.HostAddress(ctx, host.OSEnv()) once, slog Info/Warn to stderr, Deps.HostAddress
- Step 9 — done — files: internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go — Deps.HostAddress, optionsOut.hostAddress, descriptions of get_options/render_video/explore_page point at hostAddress; TestGetOptions asserts it (test env uses 172.17.0.1)
- Step 10 — started
- Step 10 — done — files: internal/app/reach/reach.go, internal/app/reach/reach_test.go — Prober port, Response, Checker{Prober, HostAddress}.Check; relative/ftp URL gets the explore_page wording (`url must be an absolute http or https URL`), policy refusals wrap netpolicy.ErrRefused. Deviation: Checker carries HostAddress (spec's `Reach()` in wire becomes `Reach(hostAddress)`)
- Step 11 — started
- Step 11 — done — files: internal/adapters/reach/reach.go, internal/adapters/reach/reach_test.go — Client{HostAddress, Timeout, Lookup, Dial} implements app/reach.Prober: no proxy, no keep-alive, no jar, dialChecked (resolve once, every address through AllowAddr, dial only those, trying each in order), CheckRedirect (max 3, AllowURL per hop), AllowURL again on the first URL, classified errors without the URL; tests on 127.0.0.1 httptest with injected Lookup/Dial (200, 404, redirect + query stripped, >3 redirects, redirect to 169.254.169.254 dials nothing, allowed name -> 8.8.8.8 refused, mixed addresses refused, resolved once, timeout, refused, DNS, TLS, HTTP_PROXY ignored). Deviation: tries each validated address in order instead of only the first (localhost = ::1 and 127.0.0.1)
- Step 12 — started
- Step 12 — done — files: internal/app/wire/app.go, cmd/screencaster-mcp/main.go, internal/app/reach/reach.go, internal/app/reach/reach_test.go — wire.Reach(hostAddress) (deviation from spec's `Reach()`: the checker and the client need the host address), main passes Deps.Reach; added reach.UnreachableError so the MCP layer tells a connection failure (listen hint) from a policy refusal
- Step 13 — started
- Step 13 — done — files: internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go, internal/adapters/mcpserver/check_url_test.go — check_url tool (input {url}, output {url, finalUrl, status, statusText, redirects}); error `cannot reach <url>: <cause> (the app must listen on 0.0.0.0)`; tools list test, stdout guard (valid and relative URL), env prober fake
- Step 14 — started
- Step 14 — done — files: .golangci.yml — depguard `http-only-in-download-and-reach` (net/http). Deviation: also exempts adapters/browser (http.DetectContentType, no request) and tests/e2e (httptest fixture app), which the spec's list would have made fail lint
- Step 15 — started
- Step 15 — done — files: internal/adapters/mcpserver/create_demo.md, internal/adapters/mcpserver/server_test.go — step 1 names hostAddress, address question uses it (one example address), step 3 calls check_url first, mock check uses check_url; TestPrompt_createDemo markers updated (step 3 marker, hostAddress, check_url); prompt 5515 bytes (< 7168)
- Step 16 — done — files: README.md — Docker bullet names hostAddress/check_url; MCP section says status paths are relative to the project
- Step 17 — done — files: docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md — PRD v1.6: BP-001, FR-013 (relative path), FR-018 (hostAddress), FR-019 (instructions 1 and 3), new FR-022, NFR-003 exception, M5, decisions 93 and 94; ARCH v0.6: §1, §3 (module view, dependency rules), §10 paths, §12, §14, §16 decisions 93 and 94; CODE_QUALITY: module table rows, hard rules, determinism, two DRY rows, YAGNI line. README keeps both example addresses (CLI users need them) and adds hostAddress/check_url. Stale-text grep: no `172.17.0.1 is the host` left outside the README bullet
- Checks run after implementation (user asked, dev image rebuilt for Go 1.26.11): make lint 0 issues, make vet clean, make test -race green. One fix: adapters/reach classify treats `http: server gave HTTP response to HTTPS client` as a TLS failure (Go 1.26 returns that, not a tls: error)
- Handoff — mode: current-branch — branch: main — base: b68946f — checks: none — changed: .golangci.yml, README.md, cmd/screencaster-mcp/main.go, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, internal/adapters/host/host.go, internal/adapters/host/gateway.go, internal/adapters/host/gateway_test.go, internal/adapters/mcpserver/create_demo.md, internal/adapters/mcpserver/server.go, internal/adapters/mcpserver/server_test.go, internal/adapters/mcpserver/golden_test.go, internal/adapters/mcpserver/shots_test.go, internal/adapters/mcpserver/check_url_test.go, internal/adapters/reach/reach.go, internal/adapters/reach/reach_test.go, internal/app/reach/reach.go, internal/app/reach/reach_test.go, internal/app/wire/app.go, internal/domain/netpolicy/netpolicy.go, internal/domain/netpolicy/netpolicy_test.go — preexisting: the two other specs' changes (same session, uncommitted), specs/*.md untracked — checkpoints: 5/5
