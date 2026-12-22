# Protect journal replay and file undo

Keep the last verified journal event through repair. Require an undo confirmation to identify the exact previewed turn before any file changes.

**Proposed behavior** · [Stabilization tracker](https://github.com/gosuda/DalGona/issues/311) · 9 issues · 25 acceptance checks

## Order recovery before mutation

A repaired thread needs one verified continuation. An undo needs one owner and one exact target. Keep these decisions separate. A valid journal does not establish that the working files still match the recorded edit.

1. Repair and publish the verified history. Compare replay, visible status and the next append after two independent opens.
2. Establish reservation ownership. Bind confirmation to the preview turn under that reservation. Migrate the protocol and all clients together.
3. Check every path, including missing files, content identity, permissions and the outcome of each contributing edit. Stop the entire operation on uncertainty.
4. Reconcile installation errors against current disk state. Preserve the caller's error even if cleanup succeeds.

| Observation | Required decision |
| --- | --- |
| A missing line shifts later records | Resume by verified sequence and predecessor. Physical position alone cannot discard the next valid event. |
| A verified local append outruns mirror publication | Keep the publication error visible. Expose the verified head without hiding damage or regressing a later peer head. |
| The preview is stale or a path has a gap | Release the matching reservation with no file changes. Require another preview. |
| A write reports failure after installing content | Check the failing path as well as prior paths. Compensate only a verified installation. |
| The failing path now contains an unrelated edit | Preserve that edit. Identify the unresolved path for the caller. |

Use an independent byte comparison and a runner mutation log. Checking only the final error can miss a transient write or an incomplete rollback.

## Acceptance checks

### [#271](https://github.com/gosuda/DalGona/issues/271) Keep committed events after repairing a missing journal line

Start with events 1 through 4 and a mirror ending at 3. Remove the second physical line. Event 4 now occupies line 3.

Resume from the verified record sequence and hash chain. Keep the original bytes of each valid continuation. Preserve ambiguous data and mark the thread damaged and read-only if a unique continuation cannot be established.

- [ ] Remove line 2 with the mirror one event behind. Reopen twice, replay 1 through 4 exactly once and append at 5.
- [ ] Repeat with a duplicated line and an invalid continuation. Never silently shorten a healthy history. Check damage survives reopen where recovery is ambiguous.
- [ ] Keep the existing in-place corruption and torn-tail cases passing.

Review [journal/repair.go](../../../internal/dal/journal/repair.go).

### [#277](https://github.com/gosuda/DalGona/issues/277) Isolate an oversized journal record to its own thread

Distinguish an overlong record from a filesystem read error. Preserve the size limit. Recover from verified mirror rows where possible and keep unresolved damage local to the affected thread. Do not load an unbounded record into memory.

- [ ] Open two threads. Replace the middle line in one with maxLine + 1 bytes, keeping a matching mirrored prefix. The other thread must remain writable.
- [ ] With complete verified mirror coverage, replay every original event. With missing coverage, preserve the verified prefix and enforce read-only status across reopen.
- [ ] Inject a real read error and verify it remains visible without a destructive rewrite.

Review [journal/replay.go](../../../internal/dal/journal/replay.go).

### [#278](https://github.com/gosuda/DalGona/issues/278) Keep shared journal status consistent after mirror publication fails

Exercise a shared writer whose JSONL append succeeds while the mirror remains one event behind.

Report the locally verified unpublished head when it is newer. Preserve damage information and any later head established by a peer. Keep reporting the mirror write error and catch up on the next append.

- [ ] With a shared writer holding the thread lock, append 1 and fail mirror publication for 2. Restore the mirror handle and compare Status, Sessions and Replay before another write.
- [ ] Append 3. A second store must see 1, 2 and 3 exactly once. Also cover a later peer head and a damaged thread.

Review [journal/journal.go](../../../internal/dal/journal/journal.go).

### [#276](https://github.com/gosuda/DalGona/issues/276) Release an undo reservation if its caller leaves before the reply

Pause after the owner receives the request and before the caller learns whether it acquired the reservation.

Give each admitted undo exactly one owner. Once dispatched, settle the admission result even if the caller has left. Release only an acquired reservation owned by that request, before returning its cancellation. Keep dry runs read-only.

- [ ] Use an actor barrier after receiving the callback but before returning the result. Cancel the caller, unblock the actor, then assert zero writes and a successful subsequent submit and undo.
- [ ] Cancel a second requester while an undo already owns the thread. The second caller must never release the first reservation.
- [ ] Exercise thread shutdown during admission under the race detector. No cleanup goroutine may wait indefinitely.

Review [agent/thread.go](../../../internal/dal/agent/thread.go).

### [#272](https://github.com/gosuda/DalGona/issues/272) Bind file undo to the turn the user previewed

Preview T1 on client A. Complete T2 on client B in the same thread. Confirm the old preview from A.

The preview already returns `turnId`. Require that identity on apply. Compare the thread and expected turn under the undo reservation, then run the existing file checks. A stale preview must return a refreshable error before any mutation. Update the RPC schema and terminal, web and native callers together.

- [ ] Drive two clients through the T1/T2 sequence. Confirm the stale preview and assert zero writes and zero removals on both paths.
- [ ] Refresh and confirm T2. Only b.txt changes. External edits after a fresh preview must still trigger drift detection.
- [ ] Check that a missing identity cannot silently select the latest turn on apply.

Review [panels/UndoFilesPanel.svelte](../../../web/src/lib/components/panels/UndoFilesPanel.svelte) · [agent/undo_files.go](../../../internal/dal/agent/undo_files.go) · [rpcserver/ledger_topology.go](../../../internal/dal/rpcserver/ledger_topology.go).

### [#274](https://github.com/gosuda/DalGona/issues/274) Refuse file undo when the edit history has gaps or uncertain outcomes

Build a continuous chain of file identities before collapsing paths. Use recorded installation outcomes and verified file states for failed calls. Reject the entire operation on discontinuity or ambiguity. A confirmed no-op or full rollback contributes no change.

- [ ] Exercise A to B, external B to C, then C to D alongside a clean second file. Both preview and apply must refuse without touching either file.
- [ ] Mix one normal edit with a complete installation followed by sync failure. Include both verified changes or explicitly block undo. Never report a successful subset.
- [ ] Cover partial and unknown outcomes, continuous A to B to D, and create then delete. Check absence as an explicit state.

Review [patch/writer.go](../../../internal/dal/tool/patch/writer.go) · [agent/undo_files.go](../../../internal/dal/agent/undo_files.go).

### [#275](https://github.com/gosuda/DalGona/issues/275) Verify every saved pre-image before restoring an interrupted edit

Validate the stored bytes against the blob reference and the reconstructed file against the recorded pre-edit digest. Check all targets before the first mutation. Distinguish a new file from a missing required reference. Report the affected path without including file contents.

- [ ] Use two files still at the post-edit state and a third divergent file. Damage only the second stored pre-image without changing its length. Restart recovery and assert no writes, removals or successful settlement.
- [ ] Verify a valid placeholder round trip, a missing required blob, a mismatched restored digest and a genuine creation without a pre-image.

Review [agent/recover.go](../../../internal/dal/agent/recover.go).

### [#297](https://github.com/gosuda/DalGona/issues/297) Preserve file modes when restoring deleted files

Record the original permission bits for supported files. Restore them when recreating the file. Keep existing journals readable and make missing metadata explicit in the preview. Propagate unexpected metadata errors before writes. Preserve the current mode for ordinary content-only edits.

- [ ] On Unix, delete a 0755 script, reopen and undo. Assert both original bytes and 0755. Repeat with 0600 and with a legacy record.
- [ ] Fail Stat for the second of two present files. Both preview and apply must leave both paths intact.
- [ ] Check restart recovery of a missing executable with a verified pre-image.

Review [agent/undo_files.go](../../../internal/dal/agent/undo_files.go).

### [#273](https://github.com/gosuda/DalGona/issues/273) Reconcile the failing file when undo reports a late write error

Under a bounded cleanup context, inspect the current path after a failed mutation. Compensate a verified installation, leave unrelated changes alone and report unresolved paths. Invalidate any uncertain snapshot. Return the original error together with any rollback error.

- [ ] Extend the runner fixture to delegate the second write successfully and then return a one-shot sync error. Both files must regain their pre-undo bytes and modes, and the caller must receive the error.
- [ ] Keep the existing failure-before-write case. Also inject a concurrent replacement and a second rollback failure. Do not overwrite the replacement or hide its path.
- [ ] Cover a remove that succeeds before its caller sees an error.

Review [agent/undo_files.go](../../../internal/dal/agent/undo_files.go).

## Verify the changes

Run the journal and undo cases under the race detector. Record both the application result and the independently observed bytes. Reopen the store before treating recovery as successful.

Run these commands from the repository root after adding the cases. Confirm that each selected test actually ran.

```sh
go test -race -count=1 ./internal/dal/journal ./internal/dal/agent
go test -count=1 ./internal/dal/rpcserver ./internal/dal/tui ./internal/dal/tool/patch
```
