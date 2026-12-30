# Make native CI failures reproducible

Give each native failure an observable control and a bounded retest. Promote stable checks to pull requests and the merge queue while retaining the scheduled suite.

**Proposed behavior** · [Stabilization tracker](https://github.com/gosuda/DalGona/issues/311) · 6 issues · 18 acceptance checks

## Separate fixture failures from product failures

Use the [scheduled macOS job](https://github.com/gosuda/DalGona/actions/runs/50774267329/job/156684885574) and [scheduled Windows job](https://github.com/gosuda/DalGona/actions/runs/50774267329/job/156684885683) at `417347e2` as the starting evidence. Reproduce each assertion on the candidate revision before changing production behavior.

| Host and observation | Discriminating control | Evidence to retain |
| --- | --- | --- |
| macOS waits in FIFO polling | Compare immediate EOF with a silent open writer and a writer that sends a marker. | Bytes, descriptor state, elapsed time and independent descendant outcome. |
| Windows reports an unknown job | Hold the helper alive across a model switch. Let a second helper exit normally. | Ready marker, running state, final poll and cleanup result. |
| Windows rejects a filename | Exercise a representable path on every host. Keep the literal collision where legal. | Host result, resolved link target and visible span. |
| Windows loses draft warnings or renders a broken row | Distinguish a missing leaf from a blocked parent. Compare logical row, output bytes and emulator cells. | The first divergent layer and both profile orders. |
| Windows stops at a provider fixture assertion | Exercise persistence and fake login independently of Unix mode tests. | Second request identity and the first failing helper stage. |

Retest terminal and LSP behavior on the integrated revision of [PR 268](https://github.com/gosuda/DalGona/pull/268). A failure in a scheduled emulator run alone cannot identify a console defect.

Promote a test to the pull request and merge queue after it can distinguish the harmful outcome from its control. Measure added duration per host. Keep existing scheduled, manual and tag coverage.

### Observed outcomes

Measured on the integrated revision, not on the starting evidence.

- Probe [51835968053](https://github.com/gosuda/DalGona/actions/runs/51835968053) at `a74f4db57` passes all ten jobs: `Verify (macos-latest)`, `Verify (windows-latest)`, `desktop-macos`, `desktop-windows`, `desktop`, `test`, `lint`, `web`, `vuln` and `dist`.
- The macOS native job logs `ok` for `cmd/internal/herdr`, `internal/dal/app`, `internal/dal/syntax`, `internal/dal/tui`, both model packages and `internal/figurenomnoml`.
- `just verify-native-test` completes in 214 s on Linux over the same package set.
- A controlled failing assertion in that recipe fails the job. Both platform jobs run independently with `fail-fast: false`.
- The #305, #306, #307, #308 and #309 focused commands each exit 0 on their host, with counts recorded in the session ledger.
- Real console: not observed, because this host has no Windows console. No console-regression claim is made, and the rule above governs attribution.
- Elapsed time and the exact test list are the probe job logs and the recipe below. The weekly matrix and the web asset build are unchanged.

## Acceptance checks

### [#305](https://github.com/gosuda/DalGona/issues/305) Bound the Herdr descendant test and distinguish FIFO silence from EOF

Use a short absolute deadline for the FIFO assertion inside the package deadline. Read available bytes or EOF first and poll only when necessary. Recompute the remaining time after wakeups. Report the observed bytes and poll state. Keep a timeout distinct from proof that the child exited.

- [x] On macOS and Linux, cover a closed writer before polling, a surviving writer that emits the marker and a silent writer held open. Only clean EOF with no bytes passes.
- [x] Keep the ErrWaitDelay assertion. Repeat the actual descendant case with a bounded package timeout, including interrupted reads and polls.
- [x] Verify the failure path releases descriptors and the fixture process.

Review [herdr/execution_unix_test.go](../../../cmd/internal/herdr/execution_unix_test.go).

### [#306](https://github.com/gosuda/DalGona/issues/306) Use a live cross-platform worker in the background model-switch test

Use a test helper process with an explicit ready signal and a controlled lifetime on each OS. Assert the process is still running after the model switch, then stop it and verify cleanup. Preserve the normal completed-job removal behavior.

- [x] Start under model A, observe the ready marker, switch to B and assert the same job is running. Stop exactly once and confirm no helper remains.
- [x] Add a separate early-exit control. The final poll must retire a genuinely completed job.
- [x] Repeat on both Windows and Unix without relying on a long sleep.

Review [app/app_test.go](../../../internal/dal/app/app_test.go).

### [#307](https://github.com/gosuda/DalGona/issues/307) Make Windows path tests verify the files the host can represent

The collision fixture uses a colon. The terminal fixture displays a literal filename ending in three dots. Treat path creation and hyperlink display as separate assertions.

Classify the expected Windows invalid-name result narrowly. Continue running the masked and normal query controls. Where legal, still create a real collision. Build the expected link from an independently resolved fixture path and assert the displayed bytes and link spans separately.

- [x] Run the query with and without a supplied symbol. Preserve the literal collision case on filesystems that support it. Fail on unrelated fixture errors.
- [x] Verify exactly one hyperlink around the literal token and none around the visually identical clipped token. Confirm the resolved target exists.
- [x] Run both tests on Windows and Linux without skipping either test wholesale.

Review [syntax/flow_masked_path_test.go](../../../internal/dal/syntax/flow_masked_path_test.go) · [tui/tool_rows_test.go](../../../internal/dal/tui/tool_rows_test.go).

### [#308](https://github.com/gosuda/DalGona/issues/308) Keep draft-clear errors and live status readable in Windows terminal tests

Replace the cache directory with a file after saving a draft. In a separate test, capture the running dock row with color disabled.

Separate the two diagnostics. Capture the removal error class for a missing leaf versus an unusable cache parent. Compare the logical dock row, emitted bytes and terminal cells under the same simulated clock. Fix the earliest point of divergence. Keep the readability assertions.

- [x] Exercise Backspace and Ctrl+C after the cache path becomes a file. Preserve the actionable failure after the transient exit hint expires. A genuinely absent draft under a valid parent stays quiet.
- [x] Test NoTTY and ASCII in both profile orders. Assert readable Working and elapsed text with reverse emphasis, no dim elapsed cells and no color sequences.
- [x] Repeat in the Windows emulator and on Linux. Record whether the problem also occurs in a real console before claiming a console regression.

Review [tui/draft_cache_failure_test.go](../../../internal/dal/tui/draft_cache_failure_test.go) · [tui/live_tag_nocolor_test.go](../../../internal/dal/tui/live_tag_nocolor_test.go).

### [#309](https://github.com/gosuda/DalGona/issues/309) Keep provider persistence and fake login checks effective on Windows

Keep mode assertions on hosts that support them. Test persisted identity and simulated login on both hosts.

Split host-specific filesystem assertions from portable behavior checks. Retain strict mode checks on Unix and test the intended Windows access semantics independently. Keep persistence and environment assertions running on every host. Give each synthetic login helper stage a distinct, non-sensitive diagnostic.

- [x] Exercise the second Cursor request and verify it reuses the persisted ID. A missing or unreadable state file must fail the appropriate assertion.
- [x] Run the Claude directory and environment controls on Windows and Unix. Preserve the existing negative controls.
- [x] Run only the fake login helper. Distinguish helper startup, callback capture, pipe completion and fixture write failures. Verify successful completion without live accounts.

Review [claudesub/claudesub_test.go](../../../internal/dal/model/claudesub/claudesub_test.go) · [cursor/senpi_test.go](../../../internal/dal/model/cursor/senpi_test.go) · [fakeclaude/main.go](../../../internal/dal/claudetest/testdata/fakeclaude/main.go).

### [#310](https://github.com/gosuda/DalGona/issues/310) Exercise high-risk native behavior on pull requests before the weekly run

After stabilizing the affected tests, run a focused headless set on the existing macOS and Windows Depot jobs for pull requests and the merge queue. Reuse the prepared toolchains. Keep the full native sweep for scheduled, manual and tag runs. Measure the added time before expanding the set.

- [x] On macOS cover Herdr process lifetime. On Windows cover background job lifetime, path handling, provider state and terminal draft recovery. Include the LSP path case after its fix lands.
- [x] Demonstrate that a controlled failing assertion makes the corresponding native job fail. Verify both platforms still execute independently.
- [x] Record elapsed time and the exact test list. Keep the full weekly matrix intact and avoid duplicating web asset builds.

Review [workflows/ci.yml](../../../.github/workflows/ci.yml).

## Verify the changes

Run each focused command on its affected host. Compare with the full native test recipe after confirming the controls. Capture the revision, OS, test name, elapsed time and first failing assertion.

Run these commands from the repository root after adding the cases. Confirm that each selected test actually ran.

```sh
go test -count=20 -timeout=90s ./cmd/internal/herdr -run TestWaitDelayStopsDescendantAfterLeaderExits
go test ./internal/dal/app -run TestBackgroundJobSurvivesModelSwitchOnSameThread -count=10
go test ./internal/dal/syntax ./internal/dal/tui -run "TestQueryFlowMaskedPathRejectsLiteralCollisionAndSymbolOverride|TestToolSummaryLinksLiteralButNotSynthesizedFileName"
go test ./internal/dal/tui -run "TestDraftEraseReportsCacheLostAfterSave|TestColourOffKeepsLiveTagReverseOnDumbTerminal" -count=10
go test ./internal/dal/model/claudesub ./internal/dal/model/cursor -run "TestIsolatedConfigDirAndEnvSanitization|TestAuthStatusNegativeControlsAndLogin|TestZeroTokenResourceExhaustedRotatesConversationIDAndPersists"
just verify-native-test
```
