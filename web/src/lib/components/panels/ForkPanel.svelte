<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import TurnList from "#lib/components/panels/TurnList.svelte";
import { TurnSelection } from "#lib/components/panels/turnSelection.svelte.ts";
import ThreadIdentity from "#lib/components/ThreadIdentity.svelte";
import type { Session } from "#lib/session.svelte.ts";
import { projectThreads, type ThreadIdentityView } from "#lib/sidebar.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
const choice = new TurnSelection();
let busy = $state(false);
const source = $derived.by<ThreadIdentityView | null>(() => {
	const activeId = session.activeThreadId;
	if (activeId === null) return null;
	const projected = projectThreads({
		threads: session.threads,
		requests: session.requests,
		knownChildren: session.knownChildren,
		outcomes: session.threadTurnOutcomes,
	});
	const found = projected.rows.find((row) => row.id === activeId);
	if (found !== undefined) return found;
	return {
		id: activeId,
		title: "",
		project: "",
		suffix: "",
		state: null,
		reason: null,
		remaining: 0,
		bubbled: false,
		updatedAt: null,
		model: null,
	};
});

$effect(() => {
	if (open) void choice.load(session, "fork");
});

async function fork(): Promise<void> {
	if (busy || choice.selected === null) return;
	busy = true;
	choice.error = "";
	const opened = session.openedPanel;
	try {
		await session.forkThread(choice.selected);
		session.closePanelIf(opened);
	} catch (failure) {
		if (opened === session.openedPanel)
			choice.error =
				failure instanceof Error ? failure.message : String(failure);
	} finally {
		busy = false;
	}
}
</script>

<Panel title="Fork at a turn" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p>The fork keeps the thread up to the chosen turn and opens it.</p>
			{#if source !== null}
				<p class="source"><ThreadIdentity identity={source} /></p>
			{/if}
			<TurnList
				name="fork-turn"
				turns={choice.turns}
				selected={choice.selected}
				emptyText="No turns to fork from yet. Send a message first."
				onSelect={(turnId) => (choice.selected = turnId)}
			/>
		{/if}
		<p class="error" role="alert">{choice.error}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" disabled={choice.selected === null} aria-disabled={busy ? "true" : undefined} onclick={() => void fork()}>Fork here</button>
			<button type="button" class="quiet" onclick={() => session.closePanel()}>Close</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.source {
		margin: 0 0 var(--space-3);
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
