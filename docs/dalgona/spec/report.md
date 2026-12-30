# Consented failure reporter

The reporter files bounded failure reports to `gosuda/dalgona` through the shared GitHub client. It uses the `reporter` policy only: a 10-second timeout, a 1 MiB cap, no redirects, and no automatic retry. Nothing is filed without explicit person consent. Local logging and manual reports work without consent.

## Consent gate

Reporting is controlled by `[failure_reports]` with `enabled` and `auth`. Both keys are dalgona-only and user-home-only. `auth` accepts exactly `app` and `gh` and defaults to `app`. Invalid values MUST fail with `config: failure_reports.auth must be one of app, gh`. Model, project, or environment configuration MUST NOT enable reporting or switch authentication.

Opt-in shows the exact substituted consent text naming the product, the included fields, the excluded fields, and the selected method. Only an exact terminal `yes` line opts in. Any other text, EOF, or no terminal prints `automatic failure reporting remains off`. No `--yes` bypass exists. The native `dalgona/reporting/enable` method also opts in only with the exact typed confirmation `yes` and the SHA-256 of the consent text it showed. It follows [native protocol R15](native-protocol.md#r15-consented-reporting).

Consent persists schema-1 JSON with UTC time, the selected method, and the SHA-256 of the substituted text in `<home>/failure-reporting/consent.json`, then enables config. A write error leaves reporting off. Enabled config with true value but no consent prints `automatic failure reporting is off: consent is required`.

Changing `auth` invalidates consent for remote work. It MUST print `automatic failure reporting is off: authentication changed; run dalgona failures reporting on`. It preserves queue, receipts, caps, and latches. Fresh consent is required before the new method is used. Broad `gh` authorization MUST NOT inherit narrower App consent.

A running process that opened without consent MUST activate reporting once consent and a credential exist, without a restart. Withdrawing consent while it runs MUST stop new enqueues and remote work.

`Off` disables before more work, removes consent and the App credential, and deletes queued excerpts. It preserves local logs, dedup receipts, counters, and restriction deadlines. It prints `automatic failure reporting disabled; queued reports deleted` and `published GitHub issues are not deleted`.
The native disable operation waits for the daemon reporter to stop before deleting the queue, during which the daemon does not enable reporting.

## Authentication

App mode uses a separately registered public reporting GitHub App with Issues write only on `gosuda/dalgona`. It MUST NOT use the Daltoki installation identity. Gh mode uses only the active `github.com` credential from `gh auth token --hostname github.com --no-refresh`. It MUST NOT read `GH_TOKEN`, `GITHUB_TOKEN`, inferred API-key variables, or provider credentials. It MUST NOT run `gh auth login`, `gh auth refresh`, or any issue command.

Failure of one method MUST never select the other. A 401, 403, or 429 restriction persists across authentication changes. Configuring `gh` MUST NOT bypass an App restriction.

The release supplies the public App client id at build time through `DALGONA_REPORT_CLIENT_ID`. The build uses a generated overlay with an immutable const. No runtime environment lookup, mutable global, or init is added. An absent client id makes App reporting unavailable with exactly `failure reporting is unavailable: github app client id is missing`. Explicitly configured `gh` mode needs no App client id.

App authorization starts on reporting-on or login only, with a terminal. It resolves repository metadata and requires positive id and full name `gosuda/dalgona`. Device polling uses provider id `failure-reporting`, the device and token URLs, `offline_access` scope only, and decimal repository id on every poll. Poll display, interval floor, and one-flow-per-home rules follow the OAuth device flow. Token expiry keeps consent but pauses with `failure reporting authorization expired; run dalgona failures reporting login`.

Gh acquisition shows `using the active github.com account from gh; no login, refresh or fallback will run`. It invokes the `gh` executable directly with a five-second deadline and capped output. It strips one terminal line ending and rejects empty, embedded-control, or oversized output. It removes token-bearing variables from the child environment and redirects stdin to null. It obtains at most one token per drain run and caches it only for that run. After an HTTP restriction it launches no more subprocesses until the person clears the latch.

Production rejects testing mode, explicit test mode, and every overridden product home. An alternate home MUST NOT acquire credentials, authorize the App, or send metadata. It prints `automatic failure reporting is off for an overridden home`.

## Masking

Every report renders through the shared masked rendering of the Failure record. Reports include the product version, OS, architecture, failure class, tool name, and fingerprint. They include the masked error and stack plus a bounded masked excerpt of tool arguments and output. They exclude prompts, conversation history, and absolute paths. The public step data comes only from the capture-time allowlisted failing step, never a full local case or file blob.

## Reporter policy and bounds

The reporter constructs its client with base URL `https://api.github.com`, one repository entry for `gosuda/dalgona`, and policy `reporter`. It adapts its credential source through the user credential with expiry rejection before dispatch.

Only post-consent dalgona main-origin reportable records enqueue. The reporter MUST never enqueue `dal`, side, doctor, test, or reporter errors. It MUST NOT replay pre-consent history. Queue limits are 64 fingerprints, 1 MiB encoded, and seven days. Overflow keeps existing data, drops the record, and returns `failure reporting queue full; report kept locally`. Receipt states are `attempted`, `filed`, `found`, and `uncertain`. The reporter reserves `attempted` before creation. It MUST stop at 100000 receipts or 16 MiB with `failure reporting stopped: deduplication state is full`. Damaged state MUST stop with `failure reporting stopped: state is invalid`.

Search covers all states with `repo:gosuda/dalgona is:issue in:title "dalgona-failure:v1:<fingerprint>"`, page size 100, at most ten pages. Results MUST require the exact full title marker and repository and MUST exclude pull requests. An exact match selects the smallest issue number and stores `found`. A recurrence MAY send one `eyes` reaction per fingerprint per home, with the attempt reserved before POST. HTTP 200 or 201 completes creation. Ambiguity MUST NOT retry. Later recurrences change only local counters.

Durable daily caps per UTC day and home are three issue-create attempts, three reaction attempts, and twenty REST requests. Run caps are one create, one reaction, and ten REST requests. The reporter MUST check request limits before acquiring credentials and charge allowances only after credentials are available. Writes serialize with 60 seconds between any issue or reaction writes across restarts. A create that never reaches dispatch consumes no create or REST allowance and preserves the previous write time. Exhaustion retains work with `failure reporting paused: local limit reached`. The reporter tracks core and search buckets separately and uses the latest of reset, `Retry-After`, and a 60-second floor.

Any 401, 403, or 429 persists a stop latch with `failure reporting stopped after HTTP <status>; review access before enabling again`. No retry, refresh, source switch, new acquisition, login, restart, or authentication change bypasses it. HTTP 404, 410, or 422 stops with `failure reporting stopped after HTTP <status>; check repository access and issue policy`. Search transport and 5xx errors wait for a later run. POST transport, 5xx, or invalid responses become `uncertain` with no second attempt.

Bug bundles and active drains share the home’s stop latch across reporter reloads. Both check it before credential acquisition and request dispatch. Credential failures preserve queue pruning and earlier REST charges on disk.

Title and body follow the shared rendering: `[dalgona-failure:v1:<fingerprint>] <product> <version> <class> <tool-or-runtime>` within 240 UTF-8 bytes, and a 32768-byte body with four-space indents and escaped markup. POST sends title and body only, never labels, assignees, milestone, project, or type. Daltoki recognizes the title marker for triage routing only. The marker proves no authorship or write permission.

## Bug bundles

`dalgona/bug/bundle` implements a two-tier consented diagnostic flow.

Tier 1 always writes a local bundle under `<home>/bug-bundles/` with mode `0600`.
Before writing, the server MUST redact stored credentials, secret environment values, scanned secret patterns, email addresses, bearer tokens, URL credentials, and home paths.
A text over 32768 bytes MUST be refused with the number of bytes the note is over. Nothing is cut.
The response returns `bundlePath`, `redactedCount`, the SHA-256 `digest` of the written bytes, and the exact issue `title` and `body`.
When `submit` is `false` or omitted, the server MUST make no network call and MUST omit `issueUrl`.

Tier 2 runs only when `submit` is `true` and the request names the `bundlePath` and `digest` of a preview.
The server MUST send exactly the previewed title and body, without rebuilding, trimming, or truncating them.
It MUST refuse a missing, changed, or replaced bundle with `-32602` and send nothing. The `digest` decides, so an identical copy of the file is accepted. A submit that names no preview MUST be refused with advice to update the client.
The daemon calls `report.SubmitBugBundle`, which enforces explicit `submit` consent, valid failure-reporting consent, and home eligibility.
`report.SubmitBugBundle` MUST refuse any title or body that still matches a secret pattern.
It MUST refuse a body longer than 32768 bytes. It MUST cut a title on a character boundary at 240 bytes.
It submits to `gosuda/dalgona` through the `reporter` policy using title and body only, and returns the created issue URL in `issueUrl`.
A submit has three outcomes: sent with its link, refused with nothing sent, or unknown.
Before it contacts GitHub, the daemon MUST write a send record under `<home>/bug-bundles/`, named by `digest`, atomically and synced.
The record holds the bundle path, the report marker, the start time, and the attempt count. The daemon adds the issue link after the send.
The report marker is a random `Report ID: dalgona-report-<32 hex>` line in the previewed body.
A repeat with a recorded link MUST return that link and send nothing.
A repeat without a link MUST first look for the marker in issues updated since five minutes before the start.
The daemon MUST record and return a found issue.
The daemon MUST send once more only when the issue is definitely absent.
Absence is definite when the send is at least two minutes old and fewer than 100 issues were listed.
The daemon MUST NOT send one `digest` more than twice.
Otherwise it MUST answer `-32017` with kind `unknown_outcome` and name the marker, so the user can search.
An empty, partial, or unreadable record counts as unknown.
A refusal before GitHub is contacted removes the record and answers `-32600` or `-32602`.
A GitHub answer that leaves the outcome open keeps the record.
A send that is running MUST outlive the client connection.
The daemon MUST send only `bug-*.md` preview files, never a send record.
Control characters and bidirectional controls are removed, and line breaks become newlines, so the shown text is the sent text.
Redaction MUST also mask values assigned to password, passphrase, secret, token, key, or credential names.
