# Recovery

The agent core recovers a thread after a halt, Ctrl-C, SIGKILL, or host reboot. The journal is the authority. Recovery MUST read only the journal, the blob store, the runner, and the workspace files.

## When recovery runs

- dalgona MUST call `Host.Recover` at daemon start. It MUST recover every thread that has an open turn.
- dal MUST recover a thread when `Host.Resume` opens it.
- `Host.Recover` MUST NOT resume advisor child threads. The advisor runtime MUST resume them with `Host.ResumeWith` and the advisor tools and prompt.
- A damaged thread MUST open read-only up to its last good sequence. Recovery MUST NOT write to it.
- Recovery MUST NOT quarantine a mirror because another process holds its lock or access fails with a permission error.
- Once `Host.Close` starts closing, `Host.Start`, `Host.Resume`, and `Host.ResumeWith` MUST fail fast with `ErrClosed`.
- `Thread.Close` MUST cancel and drain active workers before stopping the thread actor loop so terminal events commit without deadlock.

## Folded state

The host MUST replay the journal through the event fold before it acts. Grants, read snapshots, runner bindings, advisor notes, and completed turns MUST fold over the full journal. Model context MUST use only the active path.

Read snapshots MUST be restored from their blobs in epoch and revision order. A snapshot that cannot be restored MUST be logged. It MUST NOT stop recovery. The exception is a snapshot whose masked bytes contain a secret placeholder that cannot be unmasked. That snapshot MUST abort the open with an error. That snapshot MUST NOT populate the snapshot store with placeholder text.

## Rules

Recovery MUST walk the tool calls of the last `assistant.message` of the open turn, in call order. Each call MUST match exactly one row.

|State at crash|Recovery|
|---|---|
|Turn open, no call pending|Rebuild the request from the folded active path and call the model again. Recovery discards streamed text that was not journaled.|
|Call with `tool.completed`, other than the next row|No action.|
|`tool.completed` of an edit call, no `tool.judged`|No action. Recovery MUST NOT call the decision model and MUST NOT journal `tool.judged`.|
|`approval.requested` without `approval.resolved`|Decide again. `auto`: static rules, then the [decider](approvals.md). `ask`: ask the clients again. If the sandbox is unavailable and the journal holds no `sandbox.chosen`, recovery asks the sandbox question first. With no subscribed client, that question declines the call as [the sandbox spec](sandbox.md) states. For every other call with no subscribed client, decline with `declined: no client could approve this call`. Recovery MUST reuse the existing request id.|
|`approval.resolved` with `decline` or `cancel`, no `tool.completed`|Journal `tool.completed` with `ok=false`, `recovered=none`, and the decline reason as output.|
|`approval.resolved` with `accept` or `accept_session`, no `tool.started`|Journal `tool.completed` with `ok=false`, `recovered=skipped`, output `skipped: the host restarted before this call ran`. The call MUST NOT run. A thread grant from `accept_session` stays in force because the fold records it at `approval.resolved`.|
|Assistant call with no approval and no `tool.started`|Same as the previous row: `recovered=skipped`, output `skipped: the host restarted before this call ran`.|
|`tool.started` for `ask`|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the host restarted before the user answered`. The question MUST NOT be asked again.|
|`tool.started` for `ratchet` with action `approve`|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the host restarted before the user answered`. The approval MUST NOT be asked again.|
|`tool.started`, class `read`|Run the call again. Journal `recovered=replayed`.|
|`tool.started`, class `edit`, no `files`|Plan and apply the edit again. Journal `recovered=replayed`.|
|`tool.started`, class `edit`, every file sha equals `post_sha`|Journal `ok=true`, `recovered=replayed`, output `the edit was applied before the host restarted`.|
|`tool.started`, class `edit`, every file sha equals `pre_sha`|Plan and apply the edit again. Journal `recovered=replayed`.|
|`tool.started`, class `edit`, any other mix|First [verify every pre-image](#pre-image-verification). Restore each file whose sha equals `post_sha` using its verified original bytes and the [restored mode](#file-modes). Remove the file when `pre_sha` is empty. Journal `ok=false`, `recovered=interrupted`, output `interrupted: files changed during recovery: <paths>`. `<paths>` lists every file whose sha differed from `pre_sha`, joined with `, `.|
|`tool.started`, class `exec`, exit recorded|Complete with the recorded output, projected from the tail, and the exit code. Recovery MUST query the latest `tool.process_bound` identifier when present, or `call_id` otherwise. Journal `recovered=replayed`.|
|`tool.started`, class `exec`, process alive|Wait through the exec tool using the latest `tool.process_bound` identifier when present, or `call_id` otherwise. `runner.Start` with the same process id MUST be a no-op. Journal `recovered=replayed`.|
|`tool.started`, class `exec`, process gone without exit|Complete with the output read so far and the line `interrupted: the host restarted while this command ran; it may have partly run`. Journal `ok=false`, `recovered=interrupted`.|
|`tool.started`, class `exec`, no run record|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the host restarted while this command ran; it may have partly run`. The command MUST NOT run again.|
|`tool.started`, class `agent` (`task`)|Find the subagent through the call's `child.spawned`. If the subagent thread exists, resume it and wait for its final `turn.completed`. If only `child.spawned` exists, create the subagent with that id. If no `child.spawned` exists, nothing ran, so spawn it. A subagent with no user message gets the task prompt. Complete the call from the subagent's last successful `yield` (`{"data":…}` or `{"error":…}`), or after one `Call yield now: data on success, error on failure.` follow-up with `subagent ended without yield; last message: <first 2000 characters>`. If the follow-up turn failed, complete the call with `{"error":"child turn failed: <model>: <error>"}` instead. `<model>` is the model the journal records for that turn. Omit `<model>: ` when the journal records none. Prefix a yielded error the same way with its turn's model. A second subagent MUST NOT be spawned for the same call. Journal `recovered=replayed`.|
|`tool.started`, class `script` (`eval` or a plugin tool)|First apply this table to every in-flight call `<call_id>/<n>` of the run, so an interrupted nested call completes with `recovered=interrupted`. Then call the tool again with the same call id. The engine re-executes the pinned source with the pinned seed and replays recorded effects. An interrupted effect ends the run with status `indeterminate`. A run that already has `script.completed` returns its recorded outcome, and the engine does not run the source again. Recovery reuses an unresolved approval of a nested call and does not request it again. Journal `recovered=replayed`.|
|`tool.started`, class `remote`|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the tool may have partly run`. The call MUST NOT run again.|
|`tool.started` for a tool that the thread no longer has|Same as class `remote`.|

The `task` row MUST restore `child.spawned.tools` before child execution.
The host MUST intersect that ceiling with currently available tools.
A missing legacy ceiling MUST fail closed with `agent: child tool ceiling unavailable`.
Legacy records without `tools` remain readable.
Each executing child MUST hold one root-owned slot until its turn ends or it stops.
Recovery MUST share an existing child's slot and MUST NOT charge another start.
An idle child MUST release its slot when the `task` call ends.
If the child remains busy on interrupt or timeout, the host MUST evict the slot once the child becomes idle.
Child turn waiters MUST observe `Thread.Done` and `Status.Closing`, unsubscribe on exit, and stop resubscribing once closing.

A background index build writes no journal event. A crash during a build leaves one generation directory, which the next publish removes.

Sha values MUST be SHA-256 of the file bytes, as lowercase hex. An absent file MUST have the empty sha.

An edit that recovery runs, replays, or completes MUST NOT be judged.

A call with `hashline.invocation_started` and no `tool.completed` MUST NOT match the `tool.started` edit rows. Recovery MUST NOT run it again and MUST NOT change its files. Recovery reads its invocation records, as [C16](hashline/hashline-common-v1.md#c16-invocation-identity-and-replay) states:

- With `hashline.invocation_settled`, recovery MUST journal the settled `ok`, output, spill, and metadata with `recovered=replayed`. The `hashline` object MUST carry `replayed=true`.
- Without it, recovery MUST journal `ok=false` and `recovered=interrupted`. The `hashline` object MUST carry status `indeterminate`, commit state `unknown`, reason `commit_unknown`, and the current state of each started file.

A `hashline-light` or `hashline-enhanced` call in the row `approval.requested` without `approval.resolved` comes from an earlier open, so its evidence expired. Recovery MUST NOT decide it again or run it. Recovery MUST journal `approval.resolved` with `decline` and the existing request id, then `tool.completed` with `ok=false` and reason `reference_expired`.

Recovery MUST NOT run the [turn review](edit-review.md).

A Cursor in-band call is journaled only after its `assistant.message`. A crash before that message repeats the model request, and the in-band call MAY run again.

After the calls are complete, recovery MUST continue the turn loop. The next model request MUST carry a result for every call.

A recovered turn MUST take its reasoning effort in this order: the `effort` field, a declared keyword `max`, the thread effort, then config `reasoning`. A stored effort of a top-level thread that the model's declared levels do not contain MUST be omitted from the request. The host MUST log `reasoning effort <x> is not supported by <model>; sent without effort`. A thread that is not top-level MUST follow the nearest-lower rule of [providers](providers.md).

The model, approval, and sandbox of a turn step MUST come from the last `user.message` on the active path that sets each field. A field that no such message sets MUST come from `session.created`. Thread-scoped preset and role overrides MUST fold from `thread.preset_set` and `thread.role_set` on the active path. Thread-scoped directory grants from `sandbox.root_granted` MUST fold over the full journal so they survive a restart. A fork copies the active path, so the fork MUST keep these values. A turn step MUST rebuild the tool set when its model differs from the model of the current tool set. The rebuilt tool set makes the edit style follow the model.

Recovery MUST start at most one worker per thread. A second resume of a thread that is already open MUST return the open thread and MUST NOT start another recovery.

## Pre-image verification

Before the first write or removal of a mixed edit, recovery MUST verify every file with a non-empty `pre_sha`. A file with an empty `pre_sha` is a creation and needs no pre-image.

Recovery and file undo MUST check the stored bytes against the byte count and SHA-256 in each required `pre_blob` reference. They MUST then resolve every masked placeholder and verify that the reconstructed bytes have SHA-256 `pre_sha`. Recovery and undo MUST NOT write unresolved placeholders. A missing reference, failed check, or unresolved placeholder MUST stop the entire operation before any write or removal.

If any file fails, recovery MUST NOT write or remove any file of the call. Recovery MUST NOT journal a successful completion for the call. The turn MUST end with status `failed` and an error that names the file.

## File modes

Each change of an existing file MUST record `pre_mode`, the twelve permission bits before the change.
The [event format](events.md) preserves zero and all three special bits. Recovery MUST accept four-digit octal strings, older integer modes, and records that omit `pre_mode`. It MUST NOT rewrite those records.

Undo and recovery MUST restore set-user-ID, set-group-ID, and sticky together with the other permission bits.
A write that cannot keep one of those three bits MUST fail and MUST leave the target as it was.

Recovery MUST give a present file the permission bits that it has now.
Recovery MUST give an absent file its `pre_mode`.
Recovery MUST use `0644` for an absent file whose record has no `pre_mode`.

## End of a turn

The host MUST journal the decision to end a turn before it settles a call or writes `turn.completed`. This applies to an interrupt, a cancelled approval and a thread close. It also applies to a failed turn and an abandoned turn. A turn that completes has no decision record.

The decision is a `turn.effort` record with these extra fields:

|Field|Value|
|-|-|
|`ending_status`|`interrupted` or `failed`|
|`ending_error`|The error of the turn, when it has one|
|`ending_operation`|The `turn/interrupt` mutation, when the turn received one|

The record repeats the effort values of the turn. A turn without an effort pick gives a record without `effort`. An older build ignores the extra fields, continues the turn and does not mark the thread as damaged. It reads a missing `effort` as a resolved empty effort.

When the open turn holds a decision, recovery MUST finish the turn with that status and error. It MUST check this before external turn resumption, provider setup and the [attempt limit](#crash-loop). It MUST NOT request a model, run a tool or script, resume an external plan or write a file. A started call without a completion MUST complete as `interrupted`, so its outcome stays unknown.

After the host decides that a turn completes, a later interrupt MUST NOT add a decision record.

A child thread whose first turn is open MUST end as `interrupted` when the parent turn that spawned it holds a decision. A later turn of the child is not covered and continues.

### A decision that cannot be written

When the journal rejects the decision, `Thread.InterruptTurn` MUST return the journal error. The host MUST warn every subscriber with the reason once for the turn and MUST still stop the work of the turn. While the turn cannot be closed, the host MUST refuse a new turn with the journal error. A parent that waits for such a child MUST take that error as the child result.

The host MUST write the end again on a prompt, a steer, an external turn, an interrupt and a thread close. Reads MUST NOT write it, and the host has no timed retry. Other actions that need an idle thread are refused until one of these writes succeeds.

The first of these actions after the journal works again succeeds without a restart. This holds when the failed write stored no bytes. A write that stored part of a record can leave the thread damaged, also after a restart.

A restart before that finds no decision. Recovery then continues the turn under the [rules](#rules), as after a crash. It can run the interrupted call again and request the model.

### Journals without a decision

Earlier builds wrote no decision record. For an open turn without one, recovery looks for a settlement in these records:

- a `tool.completed` with `recovered` of `interrupted` or `skipped`, and output `interrupted: <reason>` or `skipped: <reason>`
- an `approval.resolved` with decision `cancel` and that reason

Recovery MUST read only the records after the last `assistant.message`, `tool.started` or `turn.recovery` of the turn.

The reasons `the turn was interrupted` and `cancelled by user` end the turn as `interrupted`. The reason `the turn failed` ends it as `failed` with `agent: the turn failed before the host restarted`. That error does not name a file. Recovery MUST journal this decision before it settles the remaining calls.

Every other case is unclear, and recovery MUST continue the turn. One example is a `turn.recovery` after the settlement. Another is a completion with `recovered` of `none`. Recovery can then request the model again for a turn that the user had stopped.

## Crash loop

- A boot is one open of a thread whose turn is open. `Host.Recover`, `Host.Resume`, `thread/resume`, and a child open each count as a boot.
- The host MUST journal `turn.recovery` before it starts recovery on boots 1 to 3. `attempt` is the boot number.
- `turn.recovery` is advisory. It names no call, and the call table ignores it.
- On boot 4 the host MUST NOT journal a fourth `turn.recovery` and MUST NOT start recovery.
- On boot 4 the host MUST complete unfinished calls as `skipped` or `interrupted`. It MUST then journal `turn.completed` with status `failed` and error `recovery gave up after 3 attempts`.
- On boot 4 the host MUST NOT call the model and MUST NOT replay a call. The thread opens idle and accepts a new turn.
- Progress between boots MUST NOT reset the count. A new turn starts its own count.
- The open MUST NOT return before these records are durable.
- A failed append of these records MUST fail the open with the append error. Recovery MUST NOT start.
- The host MUST log `agent: recovery halted after 3 attempts` with the thread and turn when boot 4 closes the turn.

## Failure behavior

- A journal append failure during recovery MUST end the turn with status `failed` and the error text.
- An interrupt during recovery MUST end the turn with status `interrupted`. Unfinished calls MUST complete as `skipped` or `interrupted` before `turn.completed`.
- Cancellation waits on supervision and judge steps MUST preserve host closure, timeout, and user interrupt attribution.
- Recovery MUST NOT drop or rewrite a committed event.

## Image input

- Recovery MUST read each image of a turn from its blob.
- Recovery MUST NOT open the path of an image.
- A blob MUST match its SHA-256, its byte count, and its image type before the server sends it.
- A failed blob check MUST fail the turn with `agent: image blob <sha> does not match its journal record`.

## Undo files

- `Thread.PreviewUndoFiles(ctx)` and `Thread.UndoFiles(ctx, turnID)` MUST inspect only the last completed turn on the active path.
- An apply MUST compare the exact previewed `turnId` with that turn under the undo reservation.
- A missing or blank `turnId` on apply MUST give `-32602` and MUST NOT select a turn or change any file.
- An apply whose `turnId` is not the latest completed turn MUST refuse with `stale_revision` and leave every file untouched.
- An apply with a `turnId` MUST also refuse with `stale_revision` when no completed turn remains on the active path.
- A dry run MUST NOT require `turnId` and MUST preview the latest completed turn.
- `Thread.UndoFiles` MUST refuse when any `exec` class tool started in that turn.
- `Thread.UndoFiles` MUST restore the changes of every edit call that completed successfully in that turn.
- Undo MUST skip a failed edit with `commit_state` `none` or `restored` unless the recorded path states contradict that outcome.
- An uncertain outcome for any failed edit with journaled files MUST make undo refuse the whole turn.
- This includes contradictory, missing, `partial` and `unknown` outcomes. A `complete` outcome alone does not prove that every path reached its recorded result.
- For a failed `complete` edit, undo MUST verify and include every change or refuse the whole turn.
- An empty `pre_sha` or `post_sha` MUST mean that the file is absent.
- For one path, the `pre_sha` of each change MUST equal the `post_sha` of the change before it.
- A break in that chain MUST make `Thread.UndoFiles` refuse the whole turn as drifted.
- A path that the turn created and then deleted MUST still be absent, and the result MUST NOT list it.
- A file that the turn deleted or renamed away MUST get the `pre_mode` of the change that first removed it.
- Every other restored file MUST keep the permission bits that it has now.
- `Thread.UndoFiles` MUST refuse the whole turn when it cannot read the permission bits of a present file.
- The result MUST give `mode` for each restored file as four octal digits, `unknown`, or two modes.
- When undo will change the mode of a present file, `mode` MUST give both, as `0600 -> 0755`.
- `restoredMode` MUST give the target mode as a four-digit octal string when known.
- The result MUST omit `mode`, `restoredMode` and `modeFallback` for a file that undo removes.
- When a required `pre_mode` is missing, preview MUST return `mode: "unknown"` and `modeFallback: true` without `restoredMode`.
- An apply MUST refuse the whole turn without writes or removals in that case.
- Clients MUST display `mode` when present, otherwise `restoredMode` when available. They MUST report the `modeFallback` warning independently and MUST NOT invent permissions.
- Before any write or removal, undo MUST check every target against its final `post_sha` and [verify each required pre-image](#pre-image-verification).
- Drift or failed pre-image verification MUST make undo refuse the whole turn without writes or removals.
- A verification refusal for a file that differs from the turn result, or cannot be read, MUST report whether every target is already restored.
- When the record has the `pre_mode` of a removed file, that file counts as restored only with that mode.
- `Thread.UndoFiles` MUST check each file again immediately before it writes or removes that file.
- A file that changed since verification MUST fail the apply before that write or removal.
- A failed apply MUST roll back its writes and removals, including one whose call returned the error.
- Rollback MUST restore a file only while it holds the bytes and permission bits that undo wrote.
- Rollback MUST leave any other content in place, and the error MUST name that path.
- Rollback MUST leave a file that it cannot read in place, and the error MUST name that path.
- A failed restore MUST NOT stop the other restores.
- The error of a failed apply MUST keep the first failure.
- A failed apply that cannot roll back every file MUST NOT return a refusal.
- `Thread.UndoFiles` MUST check every target against the thread's current write boundary before reading target files.
- If any target is forbidden, undo MUST refuse the whole operation without writes and report the path and reason.
- A dry run MUST run the same file checks without writing files or reserving the thread.
- If cancellation arrives during admission, the thread MUST settle the request and release only that request's reservation before returning cancellation.
- If the caller leaves before the thread admits its undo, the thread MUST write no files and MUST accept later input and undo requests.
- A refused or cancelled undo request MUST NOT release the thread while another undo owns it.
