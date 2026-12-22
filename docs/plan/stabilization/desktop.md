# Preserve desktop drafts and queued actions

Bind each action to the displayed turn. Retain a queued prompt until admission and retain the unsaved marker until the matching manifest commits.

**Proposed behavior** · [Stabilization tracker](https://github.com/gosuda/DalGona/issues/311) · 5 issues · 13 acceptance checks

## Keep admission separate from persistence

The state owner decides if an action may start. The manifest decides which draft revision can survive restart. Neither decision can stand in for the other.

| Event | State the user must retain | Point at which it may change |
| --- | --- | --- |
| Request steering from the queue | Original item ID, text, attachments and the independent editor draft | The state owner admits that exact item for the displayed turn. |
| A new turn replaces the displayed turn | Unsent input and the queue | A fresh action targets the new turn. Expire the old Escape confirmation. |
| A turn ends without confirmed success | Every pending follow-up | The user explicitly releases the hold. A later idle signal alone cannot release it. |
| A draft file reaches disk | Its dirty revision and the final-close warning | A committed manifest references that exact revision. |
| A manifest commits and cleanup fails | The committed draft and a cleanup diagnostic | A later sweep removes only data no committed draft references. |

Implement the displayed-turn check before moving queued steering into one operation. Replace the composer test that requires separate remove and steer intents. Preserve its keyboard shortcut coverage.

Establish the manifest commit rule before moving attachments out of line. During migration, open an older inline draft, publish a new manifest and restart. Verify its bytes before removing the old storage.

## Acceptance checks

### [#285](https://github.com/gosuda/DalGona/issues/285) Send native steer and interrupt only to the displayed turn

Attach the displayed turn ID to both intents. Compare it with the active ID at admission, preserve unsent text and report an ended turn on mismatch. Bind the Escape guard to that turn and reset it when the turn changes.

- [ ] Hold the action from A, finish A and start B. Deliver the stale steer and interrupt. Neither may produce an RPC. A fresh action must target B.
- [ ] Press Escape once on A, then once on B within the guard interval. B must remain active. Preserve the explicit rate-limit exception.

Review [composer/submit.go](../../../internal/dalgona/gui/composer/submit.go).

### [#284](https://github.com/gosuda/DalGona/issues/284) Make native “Steer now” preserve a queued prompt until admission

Queue a prompt, type a newer draft and select Steer now on the earlier item.

Use one state operation keyed by window, thread, follow-up ID and displayed turn. Read the original queued payload and remove it only after admission. Keep the current composer draft independent.

- [ ] Queue revision 1, type revision 2, then steer the first prompt. Assert one steer with the queued text and attachments, and an unchanged editor.
- [ ] Fill the mutation budget or change turns before the click is consumed. Assert no lost item and no wrong-turn send.
- [ ] Repeat a click for a consumed ID. Verify no second request.

Review [composer/composer_test.go](../../../internal/dalgona/gui/composer/composer_test.go) · [composer/submit.go](../../../internal/dalgona/gui/composer/submit.go) · [state/draft.go](../../../internal/dalgona/gui/state/draft.go).

### [#298](https://github.com/gosuda/DalGona/issues/298) Hold native follow-ups after interrupted or failed turns

Make progression depend on a confirmed successful outcome or explicit release. Keep failed, interrupted and unknown outcomes held across later idle signals and reconnect. Show the user how to release the queue.

- [ ] Queue two prompts, interrupt the active turn and settle the interrupt request. Assert no automatic start. Repeat for failure, missing status, late idle and reconnect.
- [ ] Release explicitly and verify exactly one send. Normal success must still advance once. Keep other windows and endpoints independent.

Review [state/projection.go](../../../internal/dalgona/gui/state/projection.go).

### [#286](https://github.com/gosuda/DalGona/issues/286) Keep native drafts marked unsaved until the manifest commits

Keep the dirty revision for each draft until a successful manifest commit confirms that revision. Distinguish a failed commit from a later orphan-cleanup error. Preserve explicit discard and `/exit` behavior.

- [ ] Block the manifest rename after writing a new draft. The unsaved indicator must remain and ordinary final close must request a decision.
- [ ] Edit the draft while an older save is pending. A late acknowledgment may only clear the revision it committed.
- [ ] Unblock the manifest, save again, restart and compare exact draft content. A post-commit cleanup error must remain visible without declaring saved text lost.

Review [state/restore.go](../../../internal/dalgona/gui/state/restore.go) · [shell/close.go](../../../internal/dalgona/gui/shell/close.go).

### [#287](https://github.com/gosuda/DalGona/issues/287) Apply the native attachment budget separately from draft text

Use an 800 KiB image. Its inline data URL can exceed a 1 MiB draft limit before the separate attachment budget is exhausted.

Store attachment content once by digest under the existing attachment budget. Keep references in the draft, read existing inline drafts during migration and collect unreferenced content only after a successful manifest commit.

- [ ] Round-trip a short prompt with an 800 KiB image and two drafts sharing the same image. Verify one stored blob, correct order and exact bytes.
- [ ] Test both budgets at their limit and one byte over. Preserve visible unsaved state on refusal.
- [ ] Remove one referenced blob. Surface the affected draft and restore unrelated drafts intact.

Review [composer/chips.go](../../../internal/dalgona/gui/composer/chips.go).

## Verify the changes

Run the state checks without a display and the GUI suite with the race detector. Static checks alone cannot establish admission, editor contents or restart behavior.

Run these commands from the repository root after adding the cases. Confirm that each selected test actually ran.

```sh
go test -count=1 ./internal/dalgona/gui/state
just desktop-check-gui
```
