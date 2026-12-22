<script lang="ts">
import type { ComponentProps } from "svelte";
import { untrack } from "svelte";
import ThreadHeader from "#lib/components/ThreadHeader.svelte";
import type { TokenUsage } from "#lib/types.ts";

type Props = ComponentProps<typeof ThreadHeader> & { threadTitle: string };

let {
	identity: identityProp,
	state: stateProp,
	startedAtMs: startedProp = null,
	tick: tickProp = 0,
	point: pointProp = false,
	retryRemainingMs: retryProp = null,
	waitingCount: waitingProp,
	status,
	threadTitle,
	effortPick = null,
	models,
	selectedModel,
	modelDisabled,
	usage: usageProp,
	statusHide: statusHideProp,
	folder,
	queued,
	candy = { state: "intact", label: "Ready" },
	onOpenModel,
	onOpenWaiting,
}: Props = $props();

let identity = $state<Props["identity"]>(untrack(() => ({ ...identityProp })));
let headerState = $state<Props["state"]>(untrack(() => stateProp));
let startedAtMs = $state<number | null>(untrack(() => startedProp));
let tick = $state(untrack(() => tickProp));
let point = $state(untrack(() => pointProp));
let retryRemainingMs = $state<number | null>(untrack(() => retryProp));
let waitingCount = $state(untrack(() => waitingProp));
let statusHide = $state<readonly string[]>(untrack(() => [...statusHideProp]));
let usage = $state<TokenUsage | null>(untrack(() => usageProp));
let waitingOpens = $state(0);
let modelOpens = $state(0);

function openWaiting(): void {
	waitingOpens += 1;
	onOpenWaiting();
}

function openModel(): void {
	modelOpens += 1;
	onOpenModel();
}

function setElapsed(elapsedMs: number): void {
	headerState = "inProgress";
	identity = { ...identity, state: "inProgress", reason: null, remaining: 0 };
	retryRemainingMs = null;
	startedAtMs = Date.now() - elapsedMs;
	tick += 1;
}

function setRetry(): void {
	headerState = "inProgress";
	identity = { ...identity, state: "inProgress", reason: null, remaining: 0 };
	startedAtMs = Date.now() - 59_000;
	retryRemainingMs = 125_000;
	tick += 1;
}

function setOffline(): void {
	headerState = "disconnected";
	identity = { ...identity, state: "disconnected", reason: null, remaining: 0 };
	retryRemainingMs = null;
}

function toggleWaiting(): void {
	headerState = "awaitingApproval";
	const answer = identity.reason !== "needs an answer";
	identity = {
		...identity,
		state: "awaitingApproval",
		reason: answer ? "needs an answer" : "needs approval",
	};
	waitingCount = answer ? 3 : 2;
}

function toggleHidden(): void {
	statusHide = statusHide.length === 0 ? ["folder", "queue"] : [];
}

function toggleUsage(): void {
	usage = usage === null ? usageProp : null;
}

function togglePoint(): void {
	point = !point;
}
</script>

<ThreadHeader
	{identity}
	state={headerState}
	{startedAtMs}
	{tick}
	{point}
	{retryRemainingMs}
	{waitingCount}
	{status}
	{threadTitle}
	{effortPick}
	{models}
	{selectedModel}
	{modelDisabled}
	{usage}
	{statusHide}
	{folder}
	{queued}
	{candy}
	onOpenModel={openModel}
	onOpenWaiting={openWaiting}
/>

<aside class="fixture-controls" data-fixture-controls>
	<button type="button" data-control="elapsed-59" onclick={() => setElapsed(59_000)}>
		Elapsed 59s
	</button>
	<button type="button" data-control="elapsed-60" onclick={() => setElapsed(60_000)}>
		Elapsed 60s
	</button>
	<button type="button" data-control="retry" onclick={setRetry}>Retry wait</button>
	<button type="button" data-control="offline" onclick={setOffline}>Offline</button>
	<button type="button" data-control="waiting" onclick={toggleWaiting}>
		Toggle waiting reason
	</button>
	<button type="button" data-control="hide" onclick={toggleHidden}>
		Toggle hidden items
	</button>
	<button type="button" data-control="usage" onclick={toggleUsage}>
		Toggle context
	</button>
	<button type="button" data-control="point" onclick={togglePoint}>
		Toggle point
	</button>
	<output data-fixture-waiting-opens>{waitingOpens}</output>
	<output data-fixture-model-opens>{modelOpens}</output>
</aside>

<style>
	.fixture-controls {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-4);
	}

	.fixture-controls button {
		min-height: var(--control-height);
		padding: 0 var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
		cursor: pointer;
	}
</style>
