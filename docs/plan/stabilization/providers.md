# Settle provider streams and usage once

Keep the original transport error, finish a stream at its protocol boundary and attribute usage to the attempt that supplied the reply.

**Proposed behavior** · [Stabilization tracker](https://github.com/gosuda/DalGona/issues/311) · 6 issues · 18 acceptance checks

## Commit one reply to one attempt

Keep transport state, assembled calls and usage scoped to the current attempt until the reply is selected. Treat a stream terminator as a signal to validate the assembled reply. It cannot replace validation.

| Input | Decision |
| --- | --- |
| Transport timeout while the caller context remains live | Preserve the wrapped error. Apply the existing pre-content retry rule. |
| Continuation without an ID or name | Use the established identity for that index. Reject conflicting identity before emitting a mixed call. |
| Finish reason, final usage, then the protocol terminator | Include final usage. Validate and finish without waiting for TCP EOF. |
| Usage absent or null at both levels | Publish no replacement. Preserve prior counts. |
| Explicit top-level zero and nonzero choice usage | Use the explicit zero. Reject malformed values. |
| A fails before content and B succeeds | B owns only its own usage. Keep any attempt diagnostics separate. |

Settle the stream and usage-presence rules before changing fallback attribution. Verify both the sequence of notifications and the final assistant record. A correct final count can conceal a spurious intermediate update.

Decide fork totals separately. The proposed aggregate measures active history across a lineage. Billing reconciliation requires a different source of evidence.

## Acceptance checks

### [#299](https://github.com/gosuda/DalGona/issues/299) Preserve transport timeouts while the stream start context is live

Return a wrapped deadline error while the parent request context remains live.

Use the gate’s cause only when it is present. Otherwise retain the wrapped transport error for classification and diagnostics. Keep the existing rules for content already delivered and caller cancellation.

- [ ] Pass wrapped deadline and cancellation errors with a live context. Assert their identity and wrapper survive. Then cancel the gate with a distinct cause and assert that cause wins.
- [ ] Return a timeout from a fake RoundTripper, then a successful stream. On a retryable pre-content request expect two attempts, one completion and no empty-response retry.
- [ ] Repeat after content and under caller cancellation. Ensure no extra request leaves the provider.

Review [llm/retry.go](../../../llm/retry.go).

### [#301](https://github.com/gosuda/DalGona/issues/301) Reject conflicting tool identities in Chat stream fragments

Start index 0 as call A named read. Reuse index 0 for call B named search and finish the stream.

Bind each call index to one consistent ID and name once known. Accept missing fields in continuation fragments. Reject an incompatible reassignment before combining arguments or emitting a mixed call. Require a resolved name before emission.

- [ ] Feed conflicting IDs at one index, conflicting names, one ID at two indices and an arguments-only orphan. Report a decode error and emit no mismatched call.
- [ ] Interleave two valid calls. Include continuations without repeated names or IDs and verify the exact argument bytes and order.
- [ ] Preserve supported freeform inputs and late first identification.

Review [chatcompat/decode.go](../../../llm/chatcompat/decode.go).

### [#300](https://github.com/gosuda/DalGona/issues/300) Finish Chat and Anthropic streams at their protocol terminators

Stop reading on the provider’s terminal event and run the normal final validation. Follow the OpenAI adapter’s terminal-event handling. Allow Chat usage after the finish reason and before `[DONE]`. A terminator alone cannot validate an incomplete response.

- [ ] Port the held-open OpenAI test to both adapters. Flush a complete stream, leave the body open until cancellation and verify prompt release, one Done, final usage and no retry.
- [ ] Omit the finish reason or required stop delta. Leave a tool call unfinished. Each malformed case must still fail.
- [ ] Keep ordinary EOF handling consistent with the adapter’s existing contract.

Review [chatcompat/decode.go](../../../llm/chatcompat/decode.go) · [anthropic/decode.go](../../../llm/anthropic/decode.go).

### [#303](https://github.com/gosuda/DalGona/issues/303) Treat null Chat usage as absent and keep explicit zero counts

Track presence only for a decoded usage object. Prefer a real top-level object, including explicit zeros. Otherwise use the valid choice-level counts. Emit nothing for absent or null usage at both levels.

- [ ] Decode top-level null with choice counts 5 input and 2 output. Verify 5 and 2 reach the consumer.
- [ ] Send valid counts followed by null at both levels. The previous totals must survive.
- [ ] Give explicit top-level zeros and a nonzero choice. Verify the zeros win. Malformed non-null usage must remain an error.

Review [chatcompat/decode.go](../../../llm/chatcompat/decode.go).

### [#302](https://github.com/gosuda/DalGona/issues/302) Keep usage from a failed provider out of the fallback reply

Let the first provider report usage before producing text. Fail it and resolve the request on a second provider.

Keep pre-content usage scoped to an attempt. Publish it with the selected response once that attempt commits or finishes successfully. Keep separate attempt-level telemetry if needed. Never transfer counts between models.

- [ ] Script A reporting 100 input tokens followed by a pre-content failure that exhausts its retries. Let B return text and Done without usage. Verify the assistant record and spend ledger never charge B for A’s 100 tokens.
- [ ] Repeat with B reporting 7 tokens. Assert exactly 7 under B. A successful single provider must retain its early usage.
- [ ] After content from A, inject an error. Confirm fallback remains disabled.

Review [anthropic/decode.go](../../../llm/anthropic/decode.go) · [fallback/fallback.go](../../../internal/dal/model/fallback/fallback.go).

### [#304](https://github.com/gosuda/DalGona/issues/304) Define spend totals for forks that retain a reverted parent turn

Fork after the second turn, then remove that turn from the active parent history. The child still retains it.

Define the displayed total as the union of active message identities within each fork lineage. Count a retained message once even when only descendants still use it. Leave selected-thread totals independent. Document that this is an active-history measure.

- [ ] With two $0.10 turns and a fork after T2, revert the parent before T2. Expect parent $0.10, child $0.20 and combined $0.20.
- [ ] Add a sibling and a grandchild retaining T2. Total remains $0.20. Revert every copy of T2 and verify $0.10.
- [ ] Cover unrelated lineages, incomplete journal prefixes and warm cache reads. Keep exact integer pricing.

Review [agent/spend.go](../../../internal/dal/agent/spend.go).

## Verify the changes

Use scripted transports and synthetic usage. Record request count, event order, tool identity and selected model. Verify malformed replies fail without publishing a mixed call.

Run these commands from the repository root after adding the cases. Confirm that each selected test actually ran.

```sh
go test -count=1 ./llm ./llm/openai ./llm/anthropic ./llm/chatcompat
go test -count=1 ./internal/dal/model/fallback ./internal/dal/app ./internal/dal/agent
go test -count=1 ./internal/dal/rpcserver -run 'Spend|Usage'
```
