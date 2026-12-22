<script lang="ts">
import CommandPalette from "#lib/components/CommandPalette.svelte";
import type { PaletteAction } from "#lib/palette.ts";
import { projectThreads } from "#lib/sidebar.ts";
import type { ThreadSummary, ThreadTurnOutcomes } from "#lib/types.ts";

type DispatchMode = "accept" | "refuse";

const activeId = "019c00000000active0000001";
const collisionAId = "019c00000000alpha0shared000737";
const collisionBId = "019c00000000beta00shared000737";

const threads: readonly ThreadSummary[] = [
	{
		id: activeId,
		title: "Tokenizer notes",
		preview: "Active thread preview",
		status: "idle",
		updatedAt: 1_700_000_100,
		model: "gpt-test",
		cwd: "/work/dalgona",
	},
	{
		id: collisionAId,
		title: "Parser cleanup",
		preview: "Alpha preview unique",
		status: "idle",
		updatedAt: 1_700_000_000,
		model: "gpt-test",
		cwd: "/work/dalgona",
	},
	{
		id: collisionBId,
		title: "Parser cleanup",
		preview: "Beta preview unique",
		status: "active",
		activeFlags: ["waitingOnApproval"],
		updatedAt: 1_700_000_000,
		model: "gpt-test",
		cwd: "/work/dalgona",
	},
];
const threadTurnOutcomes: ThreadTurnOutcomes = new Map([
	[activeId, "completed"],
]);

let open = $state(false);
let running = $state(false);
let dispatchMode = $state<DispatchMode>("accept");
let lastAction = $state("");
let actionCount = $state(0);
let selectedThread = $state("");

function cycleDispatchMode(): void {
	dispatchMode = dispatchMode === "accept" ? "refuse" : "accept";
}

function onAction(action: PaletteAction): boolean {
	lastAction = action.kind === "panel" ? `panel:${action.panel}` : action.kind;
	actionCount += 1;
	return dispatchMode === "accept";
}

function onSelectThread(threadId: string): void {
	selectedThread = threadId;
}
</script>

<main class="fixture">
	<h1>CommandPalette fixture</h1>
	<div class="fixture-controls">
		<button
			id="palette-opener"
			type="button"
			onclick={() => {
				open = true;
			}}>Open command palette</button
		>
		<button
			id="palette-dispatch-mode"
			type="button"
			data-dispatch-mode={dispatchMode}
			onclick={cycleDispatchMode}>Dispatch mode: {dispatchMode}</button
		>
		<button
			id="palette-running-toggle"
			type="button"
			data-running={running ? "true" : "false"}
			onclick={() => {
				running = !running;
			}}>Running: {running ? "on" : "off"}</button
		>
	</div>
	<p
		data-fixture-status
		data-last-action={lastAction}
		data-action-count={actionCount}
		data-selected-thread={selectedThread}
	>
		Last action: {lastAction || "none"} · Actions: {actionCount} · Selected
		thread: {selectedThread || "none"}
	</p>
</main>

<CommandPalette
	{open}
	connected={true}
	activeThreadId={activeId}
	{running}
	{threads}
	identities={projectThreads({ threads, requests: [], knownChildren: {}, outcomes: threadTurnOutcomes }).rows}
	onClose={() => {
		open = false;
	}}
	{onAction}
	{onSelectThread}
/>

<style>
	.fixture {
		display: grid;
		gap: var(--space-3);
		padding: var(--space-4);
		background: var(--canvas);
		color: var(--text);
	}

	.fixture-controls {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.fixture button {
		min-height: var(--control-height);
		padding: var(--space-1) var(--space-3);
		color: var(--dim);
		font-size: var(--size-label);
	}

	.fixture p {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-small);
	}
</style>
