<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { countLabel } from "#lib/labels.ts";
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

async function loadPreview(
	isCancelled: () => boolean = () => false,
): Promise<void> {
	loading = true;
	error = "";
	preview = null;
	try {
		const result = await session.undoFiles(true);
		if (!isCancelled()) preview = result;
	} catch (failure: unknown) {
		if (!isCancelled()) error = errorMessage(failure);
	} finally {
		if (!isCancelled()) loading = false;
	}
}

$effect(() => {
	if (!open) return;
	let cancelled = false;
	void loadPreview(() => cancelled);
	return () => {
		cancelled = true;
	};
});

async function refreshPreviewAfterStaleTurn(): Promise<void> {
	await loadPreview();
}

async function confirmRestore(): Promise<void> {
	if (applying || preview === null || preview.files.length === 0) return;
	const expectedTurnId = preview.turnId;
	applying = true;
	error = "";
	try {
		const restored = await session.undoFiles(false, expectedTurnId);
		session.notify(
			"info",
			`Restored ${countLabel(restored.files.length, "file", "files")}`,
		);
		session.closePanel();
	} catch (failure) {
		const msg = errorMessage(failure);
		error = msg;
		if (msg.includes("preview turn no longer matches")) {
			await refreshPreviewAfterStaleTurn();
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
						Preview for turn <code>{preview.turnId || "latest"}</code>.
						Restoring these files overwrites their current contents on disk:
					</p>
					<ul class="undo-list">
						{#each preview.files as entry (entry.path)}
							<li>
								<span class="file-path">{entry.path}</span>
								<span class="file-meta">
									{#if entry.defaultMode}
										<span class="mode-note">mode 0644 (default)</span>
									{/if}
									<code class="sha">{entry.restoredSha.slice(0, 10)}</code>
								</span>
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
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
			{#if preview === null && !loading}
				<button type="button" class="quiet" onclick={() => void loadPreview()}>
					Check again
				</button>
			{/if}
			<button
				type="button"
				class="point"
				aria-disabled={applying || loading || preview === null || preview.files.length === 0 ? "true" : undefined}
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

	.file-meta {
		display: inline-flex;
		align-items: baseline;
		gap: var(--space-2);
	}

	.mode-note {
		font-size: var(--size-caption);
		color: var(--dim);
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
