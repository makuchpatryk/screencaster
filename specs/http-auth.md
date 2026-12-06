# HTTP credentials and headers in a script — Implementation Plan

## Summary
Pages behind HTTP basic auth or a token header can only be recorded today by putting `http://user:pass@host/` in the URL, which leaks the password into the script, logs and video metadata, and `storageState` covers cookies and localStorage only. This adds two optional top-level script fields, `httpCredentials` and `extraHTTPHeaders`, mapped to Playwright's context options of the same names, for video renders, screenshots runs and `explore_page`. It amends BR-010 (authentication now also comes from these two fields). Base: `main` at `e8879b5`, clean working tree; no unmerged branch is relied on. Sibling specs from the same planning session (`render-job-control`, `silent-video-and-skip`, `video-derivatives`, `http-auth`) also add FR and decision numbers: this spec writes "D1"; the implementer takes the next free numbers after the last FR in PRD §12 and the last row of PRD §20 / ARCHITECTURE §16 at implementation time (today: FR-025, decision 97) and bumps the PRD/ARCHITECTURE version by one minor step. Closes #21.

## Success Criteria
- A script with `httpCredentials` (and origin) renders a page behind a 401 basic-auth challenge without any credentials in a `goto` URL (FR-004 context options, FR-005 unchanged).
- A script with `extraHTTPHeaders` sends those headers on the app's requests (context option, verified by the e2e note below, not a plan step).
- The canary test: for a fake run whose script carries a password and a header value, no string produced by `renderer` (Log lines, Progress calls, `Failure` messages, validation errors, the returned error) contains either value, in success, step-failure, TTS-failure, cancel and validation paths.
- Scripts without the two fields behave exactly as before: same parse result, same browser context options, same log lines, same golden bytes (backward compatibility, FR-002).
- Every rule violation for the two fields is a validation error at a JSON pointer, reported with the other script errors, and its message contains no secret value.

## Scope & Constraints
- In scope:
  - FR-001 field list, FR-002 schema and validation, FR-004 context options, FR-017 `explore_page` input, FR-019 prompt wording on secrets, FR-013 unchanged (`script` stays the path).
  - Both `renderer` paths (video and screenshots) and `explore_page`, through the same parser.
  - BR-010 amended (see Fit with Project Docs).
- Out of scope (PRD §10.3 and the request): login steps, masking of the video itself, per-step headers, proxy authentication, a route filter that limits headers to one origin, env-var references for secrets, a log line announcing that auth is in use.
- Hard constraints:
  - BR-001: no LLM call, no new network call during a render; the credentials are only used by Chromium.
  - BR-004: unchanged; a 401 that the credentials do not satisfy is a step failure, not a retry.
  - BR-010 (amended): auth only from the three inline secret fields; no login steps.
  - NFR-003: no HTTP client added; Playwright does the request.
  - BR-006/BR-007: nothing about outputs changes.
  - Schema backward compatibility: both fields optional, `additionalProperties: false` stays.
  - `jobs.script` snapshot: NULLed at terminal status (Decision 85) already covers the new fields, because they live in the same YAML bytes (see Risks).
  - Security audit M3/M4 precedent: secrets are not stored, logged or echoed; the working-directory and file-mode rules are untouched.
  - depguard: `playwright-go` stays in `adapters/browser`; the new domain type imports nothing.
- Trade-offs:
  - Smallest surface: one new domain struct, one parser, one field per layer; no new package, no new tool.
  - `origin` is required for `httpCredentials` (user decision; a deviation from the issue's literal `{username, password}` shape). Reason: there is no `baseUrl` (Decision 78), so nothing else scopes the password, and without `origin` Playwright answers a 401 from any origin.
  - Extra headers are sent to every origin the context requests (Playwright's behaviour). We accept and document it rather than add a route filter (YAGNI).

## Architecture & Design

### High-Level Flow
```
script YAML (httpCredentials, extraHTTPHeaders)
  -> script.Parse: schema + Go rules (no value in any message)      [domain/script]
  -> renderer.Prepare / Render: plan.Script.HTTPAuth()              [app/renderer]
       -> RecordRequest.HTTP / ShootRequest.HTTP (one field each)
  -> wire maps HTTP onto recorder.Input / shooter.Input / browser.Options  [app/wire]
  -> browser.open(): BrowserNewContextOptions{HttpCredentials, ExtraHttpHeaders}  [adapters/browser]
explore_page input: httpCredentials / extraHTTPHeaders (loose objects)
  -> mcpserver -> script.ParseAuth (placeholder script, same rules) -> explorer.Input.HTTP -> browser
```

Nothing in this flow writes, logs or returns a value; only Chromium receives it.

### Key Changes

- **`internal/domain/script/script.go`**
  - New types:
    ```go
    type HTTPCredentials struct {
        Username string `json:"username"`
        Password string `json:"password"`
        Origin   string `json:"origin"` // scheme://host[:port], Playwright's origin option
    }
    // HTTPAuth is what the browser context gets from the script. Nil when neither field is set.
    type HTTPAuth struct {
        Credentials *HTTPCredentials
        Headers     map[string]string
    }
    func (s Script) HTTPAuth() *HTTPAuth // nil when both fields are absent
    ```
  - `Script` gains `HTTPCredentials *HTTPCredentials \`json:"httpCredentials"\`` and `ExtraHTTPHeaders map[string]string \`json:"extraHTTPHeaders"\``.
  - Constants: `MaxHeaders = 16` (held equal to the schema's `maxProperties` by a test, like `MaxWaitMs`).
  - `Parse` gains `authErrors(s)` next to `gotoErrors`, `checkType`, `pressErrors`, `waitErrors`. Rules listed in the Schema and validation rules table below.
  - `ParseStorageState` is replaced by `ParseAuth(storageState, httpCredentials, extraHTTPHeaders json.RawMessage) (*StorageState, *HTTPAuth, error)`: the same placeholder-script technique (`name` + one `goto`), so the schema, the Go rules and the messages are shared (DRY, Decision 96). Its only callers are `mcpserver.explorePage`.
- **`internal/domain/script/script.schema.json`**
  - Top-level `httpCredentials` (`$ref` `#/$defs/httpCredentials`) and `extraHTTPHeaders` (`$ref` `#/$defs/httpHeaders`), each with a `description` that says "holds secrets: keep the script out of git".
  - `$defs/httpCredentials`: `type: object`, `additionalProperties: false`, `required: [username, password, origin]`; each string `minLength: 1`, `maxLength: 256`.
  - `$defs/httpHeaders`: `type: object`, `minProperties: 1`, `maxProperties: 16`, `additionalProperties: {type: string, minLength: 1, maxLength: 4096}`.
  - **No `pattern`, `enum` or `propertyNames` on any secret value or header name.** santhosh-tekuri/jsonschema puts the instance value into some error messages (pattern and enum failures), so a secret would be echoed by the schema error. The token and CR/LF rules therefore live in Go (below), where messages can omit the value. (Verify once when implementing: write a canary test with a pattern-failing value and read the error text.)
- **Schema and validation rules** (Go, `authErrors`; every message names the pointer and the rule, never the value; a header is named by its index when its name is the problem):

  | Field | Rule | Pointer |
  |---|---|---|
  | `httpCredentials.username` | non-empty (schema), no `:` (RFC 7617), no control characters | `/httpCredentials/username` |
  | `httpCredentials.password` | non-empty (schema), no control characters | `/httpCredentials/password` |
  | `httpCredentials.origin` | absolute `http`/`https` origin: scheme and host, optional port, no path, query, fragment or userinfo (`user:pass@` is refused, so a secret cannot ride in the origin) | `/httpCredentials/origin` |
  | `extraHTTPHeaders` names | RFC 7230 token characters only; no duplicates (case-insensitive); not reserved | `/extraHTTPHeaders` (`header #<i> ...`) |
  | reserved names | `host`, `content-length`, `transfer-encoding`, `connection`, `keep-alive`, `upgrade`, `te`, `trailer`, `proxy-authorization`, `proxy-connection`, `cookie` (cookies belong in `storageState`, which is domain-scoped; a `Cookie` header would reach every origin) | `/extraHTTPHeaders` (`header #<i> is reserved`) |
  | header values | no control characters (CR, LF, NUL and the rest of 0x00-0x1F except HTAB, and 0x7F); no leading or trailing space or tab | `/extraHTTPHeaders` (`header #<i> value ...`) |

  Decided (not open): username and password are both required and non-empty, because an empty value is almost always an unset variable, and token-style auth goes in `extraHTTPHeaders`. `Authorization` is allowed in `extraHTTPHeaders` (the token use case).
- **`internal/app/renderer`**
  - `RecordRequest` and `ShootRequest` gain `HTTP *script.HTTPAuth`; `renderLanguage` and `renderShots` set it from `plan.Script.HTTPAuth()`. Next to the existing `StorageState` pass-through; nothing else changes.
  - `reporter.logf` call sites, `Progress` and the start line are unchanged. The start line does not name the auth (see Decision below).
- **`internal/domain/recorder`**, **`internal/domain/shooter`**, **`internal/app/explorer`**
  - `recorder.Input`, `recorder.LaunchOptions`, `shooter.Input`, `shooter.LaunchOptions`, `explorer.Input`, `explorer.LaunchOptions` each gain `HTTP *script.HTTPAuth`, passed straight through the same way `StorageState` is. No logic in these packages.
- **`internal/adapters/browser/browser.go`**
  - `Options` gains `HTTP *script.HTTPAuth`.
  - A pure function `contextAuth(a *script.HTTPAuth) (*playwright.HttpCredentials, map[string]string)` builds the two options; `open()` sets `opts.HttpCredentials` and `opts.ExtraHttpHeaders` from it. Nil input gives nil and nil, so the context is built exactly as before.
  - The pure function is unit-tested without Chromium. Field names verified against playwright-go v0.6201.1: `playwright.HttpCredentials{Username, Password, Origin *string}`, `BrowserNewContextOptions.HttpCredentials` and `.ExtraHttpHeaders`.
- **`internal/app/wire/app.go`, `adapters.go`**
  - `recordInput`, `shootInput`, `launchRecording`, `launchShots`, `launchExploration` map the new field. Mapping only.
- **`internal/adapters/mcpserver/server.go`**
  - `exploreIn` gains `HTTPCredentials json.RawMessage` and `ExtraHTTPHeaders json.RawMessage` (`omitempty`), parsed by `script.ParseAuth`.
  - `exploreSchema` gains the two properties as loose `type: object` (no `$defs`; the existing test `TestExploreSchema_hasNoCopyOfTheScriptSchema` keeps passing).
  - `renderDescription`, `screenshotsDescription` and the `explore_page` description: the rule "authentication comes from the script's optional `storageState`" becomes "from the optional `storageState`, `httpCredentials` and `extraHTTPHeaders`". Golden files for `tools/list` are refreshed if they pin the text.
- **`internal/adapters/mcpserver/create_demo.md`** and **`spec_template.md`**
  - Never write the values of `httpCredentials` or `extraHTTPHeaders` (any header value, password, username) into the plan, the chat summaries or the logs. Say only whether a login or extra header is needed. Interview step 3 asks "login needed" and, when yes, which kind (cookie/localStorage, HTTP basic auth, or header) and the origin.
  - The file is 6403 bytes; the limit is 7168 (`server_test.go:797`). Keep additions short.
- **`internal/adapters/sqlite`**: no code change. Existing `TestFinish_blanksScriptSnapshot` and `TestRecover_blanksScriptSnapshot` get a fixture whose YAML carries both fields, so the NULLing of the whole snapshot is pinned for them too.
- **Docs**: see Fit with Project Docs.

### Fit with Project Docs

- **PRD**
  - **BR-010 (amended).** Current text: "Authentication must come only from the Playwright storage state in the script's optional inline `storageState`." New text: "Authentication must come only from the script's optional inline secrets: `storageState` (cookies and localStorage), `httpCredentials` (HTTP basic authentication for one origin) and `extraHTTPHeaders` (headers sent with each request). Scripts must not contain login steps. Retargeting a demo at another environment means editing its `goto` URLs." (The `baseUrl` sentence is already stale since Decision 78; fixing it is in scope because the rule is being rewritten.) Exception unchanged: an absolute `goto` is used as-is.
  - **FR-001** field list: add `httpCredentials` and `extraHTTPHeaders` with "holds secrets, keep the script out of git".
  - **FR-002**: `httpCredentials` and `extraHTTPHeaders` in the Inputs list; the rule table above as the edge cases; acceptance criteria: a canary value never appears in a validation message.
  - **FR-004**: the context options list gains `httpCredentials` (origin-scoped) and `extraHTTPHeaders`; "omitted: no extra auth".
  - **FR-017**: input `{ url, storageState?, httpCredentials?, extraHTTPHeaders?, actions? }`; same shape and rules, checked by `script.ParseAuth`.
  - **FR-019**: the prompt rule that secrets are never written into `specs/<name>.md` gets the two new fields.
  - **§14 Auth & Access Control**: "Target-app auth is storageState only (BR-010)" becomes "Target-app auth comes from the three inline secret fields (BR-010)".
  - **§13**: the `script` column note gets "(which holds `storageState`, `httpCredentials` and `extraHTTPHeaders` values)".
  - **§22 Glossary**: `storageState` entry gets a sibling entry for `httpCredentials`/`extraHTTPHeaders`.
  - **§20 Decisions Log**: row D1 (below).
- **ARCHITECTURE.md**
  - §8 `explore_page`: "with the caller's `storageState`" gets the two new inputs.
  - §10 "Script snapshot": one sentence that the snapshot holds every secret field of the script, cleared at terminal status (no change in behaviour).
  - §14 Security notes: a paragraph on `httpCredentials` (origin-scoped, sent only on a challenge of that origin, to be confirmed against Playwright) and `extraHTTPHeaders` (sent on every request of the context, including third parties; accepted risk, see Risks).
  - §16: decision D1 row.
  - §3 module view and dependency rules: no change (no new package, no new import).
- **CODE_QUALITY.md**
  - DRY table: a row "Secret-bearing script fields (`storageState`, `httpCredentials`, `extraHTTPHeaders`) → `script.ParseAuth` and `script.Parse`'s `authErrors`; one parser for the script and `explore_page`".
  - Known debt: a line on the third-party header exposure if the route filter is rejected (accepted risk), and, only if the YAML excerpt check (Risks 2) finds a leak that is not fixed in code, the leftover.
  - No rule is bent: KISS (one struct, one parser, one field per layer), YAGNI (no route filter, no env expansion), DRY (one rule set for script and explore), SoC (validation in `domain`, options in `adapters/browser`, nothing in `main`), Demeter (`HTTPAuth` passed whole).
- **README**: a note that a demo with `storageState`, `httpCredentials` or `extraHTTPHeaders` holds secrets and must stay out of git (the README has no such note today; this adds it), plus the `origin` requirement and a warning that extra headers go to every host the app loads.

**Decision D1 (PRD §20 and ARCHITECTURE §16):** HTTP basic auth and extra request headers are inline script fields. `httpCredentials` requires `origin` and is passed as Playwright's origin-scoped credentials; `extraHTTPHeaders` is validated in Go (token names, no control characters, reserved names incl. `cookie`) and sent by Playwright to every request of the context, accepted and documented. Secrets never reach a validation message, log line, progress line, failure or stored output; the job snapshot is cleared at terminal status as before. Amends BR-010, FR-001, FR-002, FR-004, FR-017. Alternatives in this plan.

### Alternative Approaches Considered

- **A. Two inline script fields, origin-scoped basic auth, validated in Go (chosen).** Pros: matches the requested shape, one mechanism per use case, no new package, follows the `storageState` precedent (Decision 61). Cons: secrets sit in the YAML; `extraHTTPHeaders` leak to third parties (accepted).
- **B. Only `extraHTTPHeaders` with an `Authorization: Basic <base64>` header.** Pros: one field, no new Playwright option. Cons: the user must base64 the password by hand (no safer than plaintext in the file); the header goes to every origin, not one; no 401 challenge handling. Rejected: it removes the origin scoping that the request asks us to consider.
- **C. Environment references (`password: ${APP_PASSWORD}`) resolved at render time.** Pros: secrets stay out of the YAML and out of `jobs.script`. Cons: a new expansion step and a container env contract (the MCP server and the CLI would both need the variable); the job's snapshot would then need the resolved value or the env at run time. Rejected for this change (YAGNI); a sensible follow-up, noted here.
- **D. Optional `origin` (default: any origin that challenges).** Pros: literal `{username, password}` shape plus one optional field. Cons: a page the app serves that embeds an iframe or a link to an attacker host that answers 401 gets the password. Rejected (user decision: `origin` required).
- **E. Route-level filter that sends `extraHTTPHeaders` only to the origin of the script.** Pros: no third-party exposure. Cons: an interception handler on every request (latency inside a timed recording, BR-003 risk), a second code path to test, and Playwright's own `route` semantics for redirects to handle. Rejected for the smallest design; the risk is documented instead.
- **F. Schema `pattern` for names and values, as the other fields use.** Pros: one place, no Go. Cons: the validator echoes the failing value into its message, so a token pasted into the wrong field appears in an error. Rejected; Go rules with safe messages.

## Implementation Steps

1. [x] `internal/domain/script/script.go`: add the `HTTPCredentials` and `HTTPAuth` types, the `Script.HTTPCredentials` and `Script.ExtraHTTPHeaders` fields with their JSON tags, `Script.HTTPAuth()` (nil when both absent), and `MaxHeaders = 16`.
2. [x] `internal/domain/script/script.schema.json`: add the two top-level properties and `$defs/httpCredentials` and `$defs/httpHeaders` exactly as in Key Changes (no `pattern`, `enum` or `propertyNames` on secret fields; `maxProperties` equals `MaxHeaders`).
3. [x] `internal/domain/script/script.go`: `authErrors(s)` implementing the rule table (origin parse via `net/url` with userinfo refused; token check per RFC 7230 tchar; reserved list incl. `cookie`; case-insensitive duplicates; control characters; username without `:`). Called from `Parse` after `checkType`. Every message names the pointer and the rule, never a value; header problems name `#<index>`.
4. [x] `internal/domain/script/script.go`: replace `ParseStorageState` with `ParseAuth(storageState, httpCredentials, extraHTTPHeaders json.RawMessage) (*StorageState, *HTTPAuth, error)` using the placeholder script; update its one caller in `mcpserver.explorePage` (step 12).
5. [x] YAML excerpt fix in `internal/domain/script/script.go` `Parse`: keep only the first line of the goccy error after `invalid YAML: ` (the `[line:col] message` part). Verified at planning time: goccy/go-yaml v1.19.2 `YAMLToJSON` errors quote the source lines around the fault, so a password on a nearby line is echoed today (`[3:13] mapping value is not allowed in this context` followed by `>  3 |   password: s3cr3tPW`); the existing `storageState` cookie values leak the same way. Test: a broken YAML whose neighbouring line holds a canary password gives an error with the line and column and without the canary.
6. [x] Unit tests in `internal/domain/script`: table tests, one rule per case, names state the rule (for example `TestAuth_passwordMustBeNonEmpty`); a canary test that runs every failing sample (every rule, bad origin with userinfo, bad header name, reserved name, CR/LF value, too many headers, empty username) and asserts the canary value is absent from `err.Error()`; a schema drift test `MaxHeaders` equals `$defs/httpHeaders.maxProperties`; backward compatibility: a script without the fields parses to the same `Script` as before and `HTTPAuth()` is nil; `ParseAuth` accepts a valid pair and reports the same messages with `/httpCredentials/...` pointers.
7. [x] `internal/domain/recorder/recorder.go` and `internal/domain/shooter/shooter.go`: add `HTTP *script.HTTPAuth` to `Input` and `LaunchOptions` and pass it to `Launch`. Unit test with the existing fakes: the value reaches the fake session's launch options; nil stays nil.
8. [x] `internal/app/renderer/render.go` and `plan.go` (or wherever `RecordRequest`/`ShootRequest` are built): `HTTP *script.HTTPAuth` on `RecordRequest` and `ShootRequest`, set from `plan.Script.HTTPAuth()` in `renderLanguage` and `renderShots`. Unit tests: the fake recorder and shooter receive the auth; a script without fields sends nil.
9. [x] `internal/app/renderer`: the canary test (see Test Strategy). Runs `Render` with a fake `Recorder`, `Shooter`, `Synthesizer` and a capturing `Log` and `Progress`, for video and screenshots scripts, and asserts no captured line, progress target, returned error, or `Failure` (`Message`, `Target`, `Action`) contains either canary. Paths: success, step failure, TTS failure, cancelled context, `Prepare` validation failure with a bad header, and YAML excerpt failure. Also asserts the start line is byte-identical with and without the fields.
10. [x] `internal/app/explorer/explorer.go`: `Input` and `LaunchOptions` gain `HTTP *script.HTTPAuth`; `Explore` passes it to `Launch`. Unit test with the existing fake Session/Launch (value reaches the launch options; no change in the result).
11. [x] `internal/adapters/browser/browser.go`: `Options.HTTP *script.HTTPAuth`; pure `contextAuth` mapping to `playwright.HttpCredentials{Username, Password, Origin}` and `ExtraHttpHeaders`; `open()` sets them on `BrowserNewContextOptions`. Unit test of `contextAuth` (nil gives nil, origin is set, headers copied, no mutation of the input map). No Chromium launch in unit tests.
12. [x] `internal/app/wire/app.go` and `adapters.go`: map `HTTP` in `recordInput`, `shootInput`, `launchRecording`, `launchShots`, `launchExploration`. Unit test of the two mapping functions (`recordInput`, `shootInput`) keeping the field.
13. [x] `internal/adapters/mcpserver/server.go`: `exploreIn` gets `HTTPCredentials` and `ExtraHTTPHeaders` (`json.RawMessage`, `omitempty`); `explorePage` calls `script.ParseAuth` and passes `HTTP` to `explorer.Input`; `exploreSchema` gains the two loose object properties; the three descriptions mention the new fields. Update tests: `TestExploreSchema_hasNoCopyOfTheScriptSchema` still passes; new `TestExplorePage_httpAuth` (credentials reach the explorer, a bad header is a tool error without the value); refresh `golden_test.go` files if they pin tool text.
14. [x] `internal/adapters/mcpserver/create_demo.md` and `spec_template.md`: the no-secret sentence names the two new fields and the values; interview asks login kind and origin; keep the file under 7168 bytes (`server_test.go:797`). Marker test (existing prompt test) extended to require the words `httpCredentials` and `extraHTTPHeaders` in the no-secret instruction.
15. [x] `internal/adapters/sqlite/store_test.go`: fixture YAML with both fields in `TestFinish_blanksScriptSnapshot` and `TestRecover_blanksScriptSnapshot` (assertion unchanged: the snapshot is NULL after terminal status). No production code change.
16. [x] Docs: PRD (BR-010, FR-001, FR-002, FR-004, FR-017, FR-019, §13 note, §14, §20 row D1, §22 glossary), ARCHITECTURE (§8, §10, §14, §16 row D1), CODE_QUALITY (DRY row, Known debt line), README (secrets note, origin requirement, third-party header warning).
17. [x] Final light verification: `make lint`, `make vet`, `make test` (run only what the user selects at implement time); confirm the canary test and the backward-compatibility test pass; `git diff --stat` shows no file outside the list above.

## Checkpoints (Todo List)

- [x] CP1 — Script rules: steps 1–6; `go test ./internal/domain/script/...` green (rule table, canary over every rule, schema drift, backward compatibility). Step 5 decision logged.
- [x] CP2 — Layers: steps 7–12; `go test ./internal/domain/recorder/... ./internal/domain/shooter/... ./internal/app/renderer/... ./internal/app/explorer/... ./internal/adapters/browser/... ./internal/app/wire/...` green, including the canary test of step 9 and `contextAuth` tests; `make vet` clean.
- [x] CP3 — MCP surface: steps 13–15; `go test ./internal/adapters/mcpserver/... ./internal/adapters/sqlite/...` green (explore input, descriptions, golden text, prompt size and marker, snapshot NULL with the new fields).
- [x] CP4 — Docs + final light verification: steps 16–17; `make lint`, `make vet`, `make test` clean (as selected by the user); PRD, ARCHITECTURE, CODE_QUALITY and README sections listed in "Fit with Project Docs" updated.

## Risks & Mitigations

- **Risk 1: a secret is echoed by a validation message.** The schema validator puts instance values into pattern and enum messages; a token pasted into a header name or value would appear in the error returned to the MCP client.
  - Mitigation: no `pattern`, `enum` or `propertyNames` on the secret fields; all token and control-character rules in Go with value-free messages; the canary test runs every rule.
  - Mitigation: if the library echoes on some other path, the Go rule still runs first only when schema passes, so the schema must stay free of value-level checks (review point).
- **Risk 2: YAML syntax errors echo the source line (verified, pre-existing).** `script.Parse` returns `invalid YAML: ` + the goccy error, which quotes the source lines around the fault (checked against goccy v1.19.2 at planning time). This already leaks `storageState` cookie values.
  - Mitigation: step 5 keeps only the first line of the error (line, column, message) and pins it with a canary test; the fix covers existing scripts too.
- **Risk 3: `extraHTTPHeaders` reach third parties.** Playwright applies context extra headers to every request, including cross-origin subresources, frames, analytics, CDNs and redirects to other hosts, so a token header goes to them.
  - Mitigation: accepted and documented (README, ARCHITECTURE §14, Decision D1); the reserved `cookie` name keeps the cookie channel in domain-scoped `storageState`; the prompt asks for a header only when the app itself needs one.
  - Mitigation: alternative E (route filter) is recorded as the follow-up if the developer's apps load sensitive third-party content.
- **Risk 4: basic-auth password sent to another origin.** Without an origin, Playwright answers any challenge.
  - Mitigation: `origin` is required and validated (scheme, host, port, no userinfo, no path); an origin that does not match the address in `goto` exactly fails closed with a 401 step error. Confirm against Playwright v0.6201.1 whether `origin` sends credentials preemptively or only on a challenge (the plan works either way).
- **Risk 5: secrets pass through the chat and the MCP tool input.** Claude Code's transcript and the model see the values, as they already do for `storageState`.
  - Mitigation: the prompt forbids writing values into the plan, summaries or logs; the developer may write the values into the YAML by hand instead; nothing in the server echoes them.
- **Risk 6: the job snapshot is plain text while queued or running.** `jobs.script` holds the YAML, so `httpCredentials` and `extraHTTPHeaders` sit in `jobs.db` until the job is terminal.
  - Mitigation: the existing `.screencaster` 0700 and `jobs.db` 0600 modes (Decision 85) and the NULLing at `Finish` and `Recover` cover the new fields with no code change; the residual window is the same as `storageState`'s and is recorded in ARCHITECTURE §14.
- **Risk 7: Playwright API names.** Verified at planning time in playwright-go v0.6201.1 (`generated-structs.go`): `HttpCredentials{Username, Password string; Origin *string}` and `BrowserNewContextOptions.ExtraHttpHeaders map[string]string`. `Origin` is a pointer.
  - Mitigation: `contextAuth` sets `Origin: playwright.String(origin)`; its unit test pins it.

## Test Strategy

Light checks only (lint, vet, `go test`), run during implementation as selected by the user.

- **Unit, domain/script (CP1):** table tests per rule (valid and invalid pairs, pointers, messages), the canary test over every failing sample (no canary value in `err.Error()`), `MaxHeaders` drift against the schema, backward compatibility of `Parse` for a script without the fields, `ParseAuth` for the explorer shape, the YAML excerpt test.
- **Unit, renderer (CP2):** canary test end to end for both script types and for every failure path; assertion that the start line and `Progress` targets are identical with and without the fields; fake recorder and shooter receive the auth.
- **Unit, layers (CP2):** pass-through tests for recorder, shooter and explorer with the existing fakes; `contextAuth` (nil, origin, headers, no mutation); wire mapping functions keep the field.
- **Unit, MCP (CP3):** `explore_page` input carries the two fields to the explorer; a bad header is a tool error without its value; `exploreSchema` has no `$defs`; the descriptions name the fields; the prompt stays under 7168 bytes and carries the no-secret rule.
- **Unit, sqlite (CP3):** existing finish and recover tests with a fixture carrying the new fields.
- **Integration:** none new.
- **Manual testing:** none planned as a step.
- **For `/screencaster-e2e`:** one test: a fixture app behind basic auth (401 with `WWW-Authenticate` unless the right origin's credentials are sent) and a script with `httpCredentials` and a `goto` without credentials in its URL renders successfully, and the job's `error_json`/`get_render_status` output and the stderr of the render never contain the password. Written by the user's skill, not by this plan.

## Success Checklist

At launch, verify:
- [ ] All success criteria met (with evidence: the canary test output and the backward-compatibility test)
- [ ] `make lint`, `make vet` and `make test` clean (implementation, as selected)
- [ ] Heavy checks: not part of this plan. Image build and `make image-check` only if the Dockerfile or a provider changes (none does); e2e is CI's job on the PR and the `screencaster-e2e` skill's job
- [ ] Code review approved (`screencaster-review`)
- [ ] Documentation updated (PRD BR-010, FR-001, FR-002, FR-004, FR-017, FR-019, §13, §14, §20 row D1, §22; ARCHITECTURE §8, §10, §14, §16; CODE_QUALITY DRY and Known debt; README secrets note)
- [ ] No regressions in existing demo scripts (scripts without the fields unchanged)
- [ ] User action (not a plan step): decide whether to publish a release that includes this; Claude does not run `release`, push tags or push to `main`

## Timeline & Estimates

- Phase 1 (implementation, steps 1–14): ~5 hours
- Phase 2 (testing, steps 6, 9, 11 and the test list above): ~2 hours
- Phase 3 (review + polish, docs, steps 15–17): ~1.5 hours
- **Total**: ~8.5 hours (rough estimate, plus buffer)

Note: Estimates are rough. Adjust based on your velocity.

## Open Questions

None open. Decided (recorded so the implementer does not reopen them):
- Both `httpCredentials` and `extraHTTPHeaders`, top-level, amending BR-010 (user choice).
- `explore_page` gets the same two optional inputs, same shape and rules (user choice).
- `origin` is required for `httpCredentials` (user choice).
- Username and password non-empty; token-style auth goes in `extraHTTPHeaders` (planning decision).
- Reserved header names as listed (incl. `cookie`, `proxy-authorization`); `Authorization` allowed (planning decision).
- Limits: 16 headers, token names, values up to 4096 characters, username/password/origin up to 256 characters (planning decision).
- The render start line does not announce auth (planning decision).
- The YAML-excerpt leak is fixed here for every script (verified at planning time).

## Implementation Log
(Empty. screencaster-implement appends one line per step event here, so work can resume in a new session. Decisions from `AskUserQuestion` answers are also recorded here as `- Decision: <question>: <answer>`)
- Decision: workspace: current-branch (main, after render-job-control)
- Decision: checks: tests, vet (touched packages per step), lint once at the end of the spec
- Step 1-4 — done — files: internal/domain/script/auth.go (new), script.go, script.schema.json — HTTPCredentials/HTTPAuth, authErrors, ParseAuth (ParseStorageState removed), schema $defs without pattern/enum; schemaErrors maps min/maxProperties to the one-action message only under /steps/
- Step 5 — done — files: internal/domain/script/script.go — firstLine() keeps only line 1 of a goccy error; verified goccy v1.19.2 quotes neighbouring source lines
- Step 6 — done — files: internal/domain/script/auth_test.go, script_test.go — rule table with canary, ParseAuth, schema drift, backward compatibility
- Step 7-8 — done — files: recorder.go, shooter.go, renderer/render.go and tests — HTTP pass-through, wire mapping tests updated
- Step 9 — done — files: internal/app/renderer/auth_test.go — canary over success, step/tts/assembly failure, validation, yaml error, cancel, screenshots, start line
- Step 10-12 — done — files: explorer.go, browser.go (contextAuth), wire/app.go, adapters.go + tests
- Step 13-14 — done — files: mcpserver/server.go, create_demo.md, spec_template.md, server_test.go — explore inputs, descriptions, prompt (6692 bytes, limit 7168)
- Step 15 — done — files: internal/adapters/sqlite/store_test.go — terminal snapshot blanking with the new fields
- Step 16 — done — files: docs/PRD.md (1.8, decision 100), docs/ARCHITECTURE.md (0.8), docs/CODE_QUALITY.md, README.md. D1 became decision 100
- Step 17 — done — go vet -tags e2e ./..., go test -race ./..., golangci-lint run ./...: clean
- Handoff — mode: current-branch — branch: main — base: e8879b5 — checks: tests, vet, lint — changed: internal/domain/script/auth.go, auth_test.go, script.go, script.schema.json, script_test.go, internal/domain/recorder/recorder.go, recorder_test.go, internal/domain/shooter/shooter.go, shooter_test.go, internal/app/renderer/render.go, render_test.go, auth_test.go, internal/app/explorer/explorer.go, explorer_test.go, internal/app/wire/app.go, adapters.go, adapters_test.go, internal/adapters/browser/browser.go, browser_test.go, internal/adapters/mcpserver/server.go, server_test.go, create_demo.md, spec_template.md, internal/adapters/sqlite/store_test.go, docs/PRD.md, docs/ARCHITECTURE.md, docs/CODE_QUALITY.md, README.md — preexisting: render-job-control changes (same session, uncommitted), specs/*.md untracked — checkpoints: 4/4

