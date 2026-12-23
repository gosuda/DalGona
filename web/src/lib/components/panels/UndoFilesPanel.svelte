<script lang="ts">
import { tick } from "svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import { countLabel } from "#lib/labels.ts";
import { RpcError } from "#lib/protocol.ts";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { UndoFilesResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let preview = $state<UndoFilesResult | null>(null);
let loading = $state(false);
let applying = $state(false);
let error = $state("");
let stale = $state(false);
let previewRevision = $state(0);
let refreshButton = $state<HTMLButtonElement | undefined>(undefined);
let closeButton = $state<HTMLButtonElement | undefined>(undefined);

let canRestore = $derived(
	!applying &&
		!loading &&
		!stale &&
		preview !== null &&
		preview.files.length > 0,
);

$effect(() => {
	void previewRevision;
	if (!open) {
		stale = false;
		return;
	}
	let cancelled = false;
	loading = true;
	error = "";
	preview = null;
	session
		.previewUndoFiles()
		.then((result) => {
			if (cancelled) return;
			if (document.activeElement === refreshButton) closeButton?.focus();
			preview = result;
			stale = false;
		})
		.catch((failure: unknown) => {
			if (!cancelled) error = errorMessage(failure);
		})
		.finally(() => {
			if (!cancelled) loading = false;
		});
	return () => {
		cancelled = true;
	};
});

function refreshPreview(): void {
	if (loading) return;
	previewRevision += 1;
}

async function confirmRestore(): Promise<void> {
	if (!canRestore || preview === null) return;
	applying = true;
	error = "";
	try {
		const restored = await session.restoreUndoFiles(preview.turnId);
		session.notify(
			"info",
			`Restored ${countLabel(restored.files.length, "file", "files")}`,
		);
		session.closePanel();
	} catch (failure) {
		if (failure instanceof RpcError && failure.code === -32012) {
			stale = true;
			error = "This preview is out of date.";
			await tick();
			refreshButton?.focus();
		} else {
			error = errorMessage(failure);
		}
	} finally {
		applying = false;
	}
}
</script>

<Panel title="Undo file edits" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			{#if loading}
				<p class="dim">Checking files edited in the last turn…</p>
			{:else if preview !== null}
				{#if preview.files.length === 0}
					<p class="dim">No files to restore. The last turn must include file edits.</p>
				{:else}
					<p>
						Preview for turn <code>{preview.turnId}</code>.
						Restoring these files overwrites their current contents on disk:
					</p>
					<ul class="undo-list">
						{#each preview.files as entry (entry.path)}
							<li>
								<span class="file-path">{entry.path}</span>
								<code class="sha">
									{entry.restoredSha.slice(0, 10)}{entry.mode ? ` · mode ${entry.mode}` : ""}
								</code>
							</li>
						{/each}
					</ul>
				{/if}
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button
				type="button"
				class="quiet"
				bind:this={closeButton}
				onclick={() => session.closePanel()}
			>
				Close
			</button>
			{#if stale}
				<button
					type="button"
					class="quiet"
					bind:this={refreshButton}
					aria-disabled={loading ? "true" : undefined}
					onclick={refreshPreview}
				>
					{loading ? "Refreshing…" : "Refresh preview"}
				</button>
			{/if}
			<button
				type="button"
				class="point"
				aria-disabled={canRestore ? undefined : "true"}
				onclick={() => void confirmRestore()}
			>
				{applying ? "Restoring…" : "Restore files"}
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.undo-list {
		list-style: none;
		margin: var(--space-3) 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.undo-list li {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
	}

	.file-path {
		overflow-wrap: anywhere;
	}

	.sha {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.dim {
		color: var(--dim);
		margin: 0;
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
