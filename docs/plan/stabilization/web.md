# Keep web actions on the intended thread

Keep the current selection, queued text and attachments intact as replies, history reads and connection changes arrive out of order.

**Proposed behavior** · [Stabilization tracker](https://github.com/gosuda/DalGona/issues/311) · 6 issues · 16 acceptance checks

## Decide which action owns the view

A successful operation may update its original thread after the user has moved on. It may navigate only while it still owns the selection. Keep publication into the thread list separate from replacing the active view.

1. Capture the connection, thread and selection generation before dispatch. Capture the displayed turn for steering and the draft revision for attachments.
2. After each wait, reject work from an obsolete connection. On the same connection, keep a successful background fork or handoff discoverable.
3. Recheck selection immediately before navigation. A pending selection counts even if the old thread still appears active.
4. Refresh the handoff list without automatically resuming the previous thread. Preserve automatic resume for reconnect.
5. Merge history with newer live updates. Advance the queue only on the first accepted success for a turn.

### Distinguish competing navigation rules

| Delayed action | Intervening event | Expected state |
| --- | --- | --- |
| Rewind, leaf change, file undo, fork or handoff on A | Open running B and queue a prompt | B stays selected. Its prompt remains pending. |
| Rewind on A | Start opening B before its resume returns | The newer selection wins when B resolves. |
| Fork on A | Select B and return to A | The later A selection stays active. |
| Handoff on A | Select B during the list refresh | The new thread remains visible without taking focus. |
| Fork on an old connection | Replace the client | The old result changes neither the list nor the selection. |

Run each action again without a newer selection. Rewind, leaf change and undo refresh A. Fork and handoff open their new thread. A guard that prevents every navigation fails this control.

The file undo RPC also needs the expected turn from [the preview](https://github.com/gosuda/DalGona/issues/272). A view guard cannot authorize a file mutation.

## Acceptance checks

### [#283](https://github.com/gosuda/DalGona/issues/283) Clear stale errors and retry timers when the web connection changes

Hold a message send and a settings write across the same disconnect. Separately lose the reset for an active retry timer.

Invalidate transient waits with their connection. Ignore stale completions in request handlers, including catch paths. Preserve the recoverable draft and one current reconnect warning. Never automatically repeat a turn.

- [ ] Close the fake socket with send and save pending. Flush microtasks and check the exact notice list. A fresh failure on the new connection must still appear.
- [ ] Disconnect during a wait and miss its reset. Resume the same turn and deliver text. Verify the normal Escape guard returns. A newly reported live wait must still enable immediate interrupt.

Review [lib/protocol.ts](../../../web/src/lib/protocol.ts) · [session/connection.svelte.ts](../../../web/src/lib/session/connection.svelte.ts).

### [#312](https://github.com/gosuda/DalGona/issues/312) Keep a late web thread action from discarding another thread’s queue

Capture the connection and selection generation before the mutation starts. Allow the result to change the active thread only while the same selection still owns it. Recheck after asynchronous list refreshes, including the one in handoff. Refresh the list for handoff without issuing a second resume of the open thread. Keep successful background changes discoverable in the same connection’s thread list or history. Preserve ordinary navigation when the user stays on A.

- [ ] Defer each of the five replies. Select B, queue one message with `queueFollowup`, then release the reply. B must stay active with the original message pending and no automatic send.
- [ ] Repeat without a newer selection. Rewind, leaf and undo must refresh A. Fork and handoff must open the new thread. Check the list still shows the new thread if the user moved on.
- [ ] Cover A to B to A, a newer selection still awaiting resume, a connection change and a switch during the handoff list refresh. No stale completion may replace the newer view.

Review [lib/session.svelte.ts](../../../web/src/lib/session.svelte.ts).

### [#279](https://github.com/gosuda/DalGona/issues/279) Keep web retries on their original thread and consume each action once

Delay a send on A, switch to B, then return a busy error for A. Invoke the retained retry twice.

Capture the originating connection, thread and expected turn. Check them both when the failure arrives and when the user invokes the action. Remove the action before dispatch. Recover text and attachments on the source draft without replacing newer input.

- [ ] Use a deferred RPC to repeat the A/B sequence. Neither resolving the failure nor invoking a retained callback may submit to B.
- [ ] Double invoke a valid retry. One RPC may leave the client. Only a new failure may offer a new action.
- [ ] On the same thread, finish the old turn and start another. A stale steer must send nothing.

Review [lib/session.svelte.ts](../../../web/src/lib/session.svelte.ts) · [components/NoticeStack.svelte](../../../web/src/lib/components/NoticeStack.svelte).

### [#280](https://github.com/gosuda/DalGona/issues/280) Keep live turn updates when an older web snapshot arrives

Use a single selection for the first two cases. A selection check alone cannot order live events against stale history.

Track live updates during resume and history reads. Merge the snapshot with events newer than its state, preserving each item and terminal transition once. Keep older history from the snapshot. Reject replies from an obsolete connection or selection.

- [ ] Hold a resume with A in progress, deliver completion for A, release the reply and assert completed state and a single queue transition.
- [ ] Hold the fallback read, deliver a new turn and text, return an empty read and assert the text, turn ID and running status survive.
- [ ] Exercise overlapping history and live items, selection changes and reconnect. Preserve order without duplicated deltas.

Review [lib/session.svelte.ts](../../../web/src/lib/session.svelte.ts).

### [#282](https://github.com/gosuda/DalGona/issues/282) Release at most one web follow-up per completed turn

Drive queue release from the first accepted successful transition of a turn. Ignore repeated deliveries and older completions for the active view. Keep a first valid completion usable if the start was missed. Preserve independent history updates.

- [ ] Queue two messages. Deliver completion X twice and verify a single start and one queued message.
- [ ] Start Y and deliver the older X completion again. Y stays active until its own success releases the second message exactly once.
- [ ] Cover failed and interrupted turns and first completion after resume. No automatic replay after reconnect.

Review [lib/reducer.ts](../../../web/src/lib/reducer.ts).

### [#281](https://github.com/gosuda/DalGona/issues/281) Keep pending image reads with the web draft that owns them

Begin two image reads. Submit before either finishes, then resolve the second read first.

Reserve attachment order when reading starts. Keep send and steer unavailable while that draft has pending reads and show why. Invalidate reads on discard or draft switch. Recheck model support and size limits at dispatch.

- [ ] Use deferred readers in the composer DOM tests. Press Enter before resolution and finish in reverse order. Exactly one explicit send after readiness contains both images in original order.
- [ ] Repeat for steer, a failed reader, switching threads and changing to a model that cannot accept images. No late completion may populate another draft.

Review [components/Composer.svelte](../../../web/src/lib/components/Composer.svelte).

## Verify the changes

Repeat the rewind case in a browser. Close the pending panel, choose B in the sidebar and queue a prompt before releasing the reply. Check the selection, pending text and outgoing requests.

Run these commands from the repository root after adding the cases. Confirm that each selected test actually ran.

```sh
cd web && pnpm test src/lib/session.test.ts src/lib/components/Composer.dom.test.ts
```
