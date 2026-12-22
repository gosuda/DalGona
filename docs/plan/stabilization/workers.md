# Preserve worker edits and command outcomes

Distinguish absent input from deliberate deletion. Preserve exact workspace bytes and settle each result once, including when publication or output fails.

**Proposed behavior** · [Stabilization tracker](https://github.com/gosuda/DalGona/issues/311) · 9 issues · 21 acceptance checks

## Separate execution from delivery

Use one decision for input admission, one for the resulting workspace and one for publication. An error at the final step must never replay a successful command.

| Boundary | Independent observation | Required outcome |
| --- | --- | --- |
| Rewrite or recipe admission | Raw argument presence and whether the caller named a file | Reject ambiguous input before repair or built-in selection. Keep deliberate empty replacement valid. |
| Worker snapshot | Parent index membership, live worktree bytes and parent HEAD | Include staged ignored paths with live bytes. Preserve the parent index and HEAD. |
| Patch transfer | Byte comparison at worker, staging tree and final destination | Local whitespace configuration cannot silently alter content. Conflicts still stop application. |
| Runner shutdown | Per-call reply, process state and next output offset | Settle a decoded reply once and continue bounded output collection until exit or deadline. |
| Remote branch creation | Expected absence and the remote result at write time | Accept an identical publication. Reject a different competing head even if it could fast-forward. |
| Receipt lookup or CLI output | Durable execution result and separate delivery result | Report uncertain delivery. Reconcile existing evidence before retrying any side effect. |

Check snapshot membership before diagnosing patch fidelity. Test the publication race independently from receipt lookup. An early absence check followed by an ordinary push leaves a window for a competing writer.

## Acceptance checks

### [#288](https://github.com/gosuda/DalGona/issues/288) Reject a missing rewrite replacement before planning a deletion

Exercise both raw planning and admission through argument repair. Only an explicit empty replacement requests a deletion.

Require an explicitly supplied string before template expansion. Preserve intentional `replace: ""`. Enforce rewrite’s unknown-field rule before the generic repair step can remove evidence of a typo.

- [ ] Send raw JSON to Plan and through agent admission. Match a Go comment with `(comment) @c` and target `c`. Missing, null and misspelled replacement fields must produce no plan or write.
- [ ] Provide a valid replacement plus an unexpected key. Reject it on both paths.
- [ ] Use explicit empty text and verify only the comment is removed. A nonempty replacement must still work.

Review [rewrite/rewrite.go](../../../internal/dal/tool/rewrite/rewrite.go) · [tool/repair.go](../../../internal/dal/tool/repair.go).

### [#295](https://github.com/gosuda/DalGona/issues/295) Reject empty recipe files before resolving built-in names

Distinguish a named built-in from an explicit path before invoking the compiler. Reject an empty file with a path-specific error before constructing the workflow. Keep named built-ins and nonempty custom files working.

- [ ] Create empty boost.star, teamwork.star and swarm.star fixtures in a temporary repository. Assert a nonzero exit and zero worker calls for each explicit path.
- [ ] Run each bare built-in name with a fake worker. Then run a nonempty same-named file and verify only its custom nodes execute.
- [ ] Check parity between dal and dalgona for missing, empty and valid files.

Review [dal/run.go](../../../cmd/dal/run.go) · [scripthost/compile.go](../../../internal/dal/scripthost/compile.go).

### [#290](https://github.com/gosuda/DalGona/issues/290) Include newly staged ignored files in worker snapshots

Force-stage a new ignored file, change it again without staging and leave a second ignored file untracked.

Preserve the real index’s tracked membership when constructing the isolated snapshot, then overlay current workspace contents. Leave ordinary ignored files out. Do not change the real index or parent HEAD.

- [ ] Extend the existing fixture with the staged but uncommitted file. The worker must read the latest worktree bytes. The real index must still contain the earlier staged bytes.
- [ ] Verify the ordinary ignored file remains absent. Cover a staged deletion, a later edit and a failed snapshot with no parent-index changes.

Review [scripthost/worktree.go](../../../internal/dal/scripthost/worktree.go).

### [#289](https://github.com/gosuda/DalGona/issues/289) Preserve exact worker patch bytes under local Git whitespace settings

Set a byte-preserving whitespace policy explicitly on staging, preflight and final application. For these operations, `--whitespace=nowarn` prevents Git from correcting the patch. Retain the existing conflict check.

- [ ] Commit a baseline in a temporary repository. Use a detached worker to add two trailing spaces. Run ApplyPatchesAtomic under local fix, error and default settings. Compare bytes and real index before and after.
- [ ] Repeat with two disjoint worker edits. A real conflict must still leave the parent untouched.

Review [scripthost/worktree.go](../../../internal/dal/scripthost/worktree.go).

### [#291](https://github.com/gosuda/DalGona/issues/291) Deliver a decoded runner reply even when EOF follows immediately

Give a registered call one authoritative completion. Preserve the buffered success or typed remote error. Let shutdown settle only unanswered IDs. Keep caller cancellation prompt and do not automatically repeat a mutation.

- [ ] Use a controlled transport. Hold the write return until the read loop has delivered one reply and observed EOF. Repeat with a success and a typed remote error. Always return the decoded result.
- [ ] Leave another ID unanswered and require a close error for it. Cover cancellation during shutdown, an empty pending map and no blocked readers.

Review [runner/remote.go](../../../internal/dal/runner/remote.go).

### [#292](https://github.com/gosuda/DalGona/issues/292) Advance foreground output while waiting for an interrupted process to exit

Carry the same bounded output state through both waits. Consume each newly observed page once and advance the offset. Preserve the original interruption cause, the grace deadlines and the explicit no-exit error. Stop polling on deadline even if output continues.

- [ ] Use a fake pager and controlled time to return two full live pages followed by a distinctive short tail. Check advancing offsets and exact byte counts.
- [ ] Repeat with exit during TERM, exit after KILL, no exit and a read failure. The caller must receive the right cause and the most recent observed output without duplicates.

Review [exec/exec.go](../../../internal/dal/tool/exec/exec.go).

### [#293](https://github.com/gosuda/DalGona/issues/293) Reject concurrent creation of a Daltoki fix branch at publication time

Create a competing branch at an ancestor of the proposed commit. A diverged branch alone cannot exercise this case.

Make the expected ref state a condition of the remote write. For a new branch require atomic create-if-absent. Treat an identical already-published commit as settled. Reject another head as `stale_revision`. Keep the no-force-push rule and the write latch.

- [ ] Use a temporary bare remote with a barrier after the missing-ref observation. Create the branch at A, resume publication of B and assert the head stays at A with no PR creation.
- [ ] Exercise a missing branch with no competitor, an identical retry, and an existing head that moved to a different ancestor of B. No history rewrite is permitted.

Review [daltoki/worktree.go](../../../internal/dalgona/daltoki/worktree.go).

### [#294](https://github.com/gosuda/DalGona/issues/294) Settle Daltoki drafts after a receipt lookup fails during publication

Admit a publication, then fail the second receipt lookup before sending the external request.

On a failed post-admission lookup, durably record uncertainty and the cause under a cleanup context. Surface settlement failures. Preserve the rule that an unknown outcome cannot trigger an automatic resend. Reconcile a confirmed existing receipt once.

- [ ] Fail the comments or pull-request lookup after admission. Assert zero publication requests, a durable actionable state and no repeated send during the next worker pass.
- [ ] Restart with a matching receipt. Confirm exactly one posted record. Without a match, require an explicit decision before another attempt.
- [ ] Cancel during lookup and inject a store error. Keep both causes observable.

Review [daltoki/draft.go](../../../internal/dalgona/daltoki/draft.go).

### [#296](https://github.com/gosuda/DalGona/issues/296) Return a failure status when dal cannot deliver a completed recipe result

Propagate a short write or output error as a nonzero command status. Explain on stderr that execution completed but result delivery failed. Do not repeat the workflow. Preserve the existing newline convention.

- [ ] Pass an erroring writer and a partial writer to the command harness. Exercise final text with and without a trailing newline. Assert one worker execution and nonzero status.
- [ ] Verify a normal writer receives the exact expected bytes and an empty result performs no output write.

Review [dal/run.go](../../../cmd/dal/run.go).

## Verify the changes

Run the Git cases in temporary worktrees with a local bare remote. Compare raw file bytes and the original index before and after each run. Count worker invocations separately from output writes.

Run these commands from the repository root after adding the cases. Confirm that each selected test actually ran.

```sh
go test -count=1 ./internal/dal/tool/rewrite ./internal/dal/agent
go test -count=1 ./cmd/dal ./cmd/dalgona ./internal/dal/scripthost
go test -race -count=1 ./internal/dal/runner ./internal/dal/tool/exec
go test -count=1 ./internal/dalgona/daltoki -run 'Push|Draft|Publish|Reconcile'
```
