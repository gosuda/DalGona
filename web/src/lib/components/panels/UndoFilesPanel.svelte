<script lang="ts">
import { tick } from "svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import { countLabel, threadTitle } from "#lib/labels.ts";
import { RpcError } from "#lib/protocol.ts";
import { errorMessage, errorSentence } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { UndoFileEntry, UndoFilesResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let refreshButton = $state<HTMLButtonElement | undefined>(undefined);
let closeButton = $state<HTMLButtonElement | undefined>(undefined);

interface View {
	readonly threadId: string | null;
	preview: UndoFilesResult | null;
	loading: boolean;
	applying: boolean;
	restored: boolean;
	reread: boolean;
	stale: boolean;
	failed: boolean;
	checkAgain: boolean;
	error: string;
	interrupted: string;
	revision: number;
}

const restoredText =
	"The files already have their content from before the turn.";

let view = $derived.by(() => {
	if (!open) return null;
	const opened = $state<View>({
		threadId: session.activeThreadId,
		preview: null,
		loading: false,
		applying: false,
		restored: false,
		reread: false,
		stale: false,
		failed: false,
		checkAgain: false,
		error: "",
		interrupted: "",
		revision: 0,
	});
	return opened;
});

let canRestore = $derived(
	view !== null &&
		!view.applying &&
		!view.loading &&
		!view.reread &&
		!view.stale &&
		view.preview !== null &&
		view.preview.files.length > 0,
);

$effect(() => {
	const target = view;
	if (target === null) return;
	void target.revision;
	load(target);
});

$effect(() => {
	const target = view;
	if (target === null || !target.reread || session.connection !== "connected") {
		return;
	}
	target.reread = false;
	target.revision += 1;
});

function load(target: View): void {
	target.loading = true;
	target.error = "";
	target.preview = null;
	session
		.undoFiles(true)
		.then((result) => {
			if (result.files.length > 0 && result.turnId.trim() === "") {
				throw new Error("The preview is missing a turn ID.");
			}
			keepFocus(target);
			target.preview = result;
			target.stale = false;
			target.failed = false;
		})
		.catch((failure: unknown) => {
			if (restoredState(failure) === true) {
				showRestored(target);
				return;
			}
			if (target.interrupted !== "" && session.connection !== "connected") {
				target.reread = true;
				return;
			}
			target.stale = false;
			target.error = previewFailure(failure);
			target.failed = true;
			target.checkAgain = isEmptyUndo(failure);
		})
		.finally(() => {
			target.loading = false;
		});
}

function keepFocus(target: View): void {
	if (view === target && document.activeElement === refreshButton) {
		closeButton?.focus();
	}
}

function showRestored(target: View): void {
	if (view === target) closeButton?.focus();
	target.restored = true;
	target.preview = null;
	target.stale = false;
	target.failed = false;
	target.error = "";
	target.interrupted = "";
}

function restoredState(failure: unknown): boolean | undefined {
	if (!(failure instanceof RpcError)) return undefined;
	const data = failure.data;
	if (typeof data !== "object" || data === null || !("restored" in data)) {
		return undefined;
	}
	return data["restored"] === true;
}

function isRefusal(failure: unknown): failure is RpcError {
	return (
		failure instanceof RpcError &&
		(failure.code === -32600 || failure.code === -32602)
	);
}

function isStale(failure: unknown): boolean {
	return (
		(failure instanceof RpcError && failure.code === -32012) ||
		errorMessage(failure).includes("preview turn no longer matches")
	);
}

function refusalText(failure: RpcError, lead: string): string {
	const plain =
		restoredState(failure) === false
			? "A file is not as the last turn left it, or it cannot be read, so nothing can be restored."
			: lead;
	return `${plain} Details: ${failure.detail}`;
}

function isEmptyUndo(failure: unknown): boolean {
	return errorMessage(failure).includes("no undoable file edits");
}

function previewFailure(failure: unknown): string {
	if (isRefusal(failure)) {
		return refusalText(
			failure,
			"The server refused to preview the file edits.",
		);
	}
	if (isEmptyUndo(failure)) return errorMessage(failure);
	return `Unable to preview file edits: ${errorMessage(failure)}`;
}

function restoreRefusal(failure: RpcError): string {
	return refusalText(
		failure,
		"The server refused to restore the files, so nothing was changed.",
	);
}

function threadName(threadId: string | null): string {
	const thread = session.threads.find((entry) => entry.id === threadId);
	return thread === undefined ? (threadId ?? "") : threadTitle(thread);
}

function unfinishedText(failure: unknown): string {
	return `The restore may not have finished: ${errorSentence(failure)}`;
}

function unseenOutcome(failure: unknown): string {
	if (restoredState(failure) === true) return restoredText;
	if (isStale(failure)) {
		return "This preview was out of date, so nothing was restored.";
	}
	if (isRefusal(failure)) return restoreRefusal(failure);
	return `${unfinishedText(failure)} Open /undo-files in that thread to check.`;
}

function reportUnseen(target: View, failure: unknown): void {
	session.notify(
		restoredState(failure) === true ? "info" : "warning",
		`Undo file edits in "${threadName(target.threadId)}": ${unseenOutcome(failure)}`,
	);
}

async function showFailure(target: View, failure: unknown): Promise<void> {
	if (restoredState(failure) === true) {
		showRestored(target);
	} else if (isStale(failure)) {
		target.stale = true;
		target.error = "This preview is out of date.";
		target.revision += 1;
		await tick();
		if (view === target) refreshButton?.focus();
	} else if (isRefusal(failure)) {
		target.error = restoreRefusal(failure);
	} else {
		target.interrupted = unfinishedText(failure);
		target.reread = true;
	}
}

function refreshPreview(): void {
	if (view === null || view.loading || view.applying) return;
	view.revision += 1;
}

function entryModeFallback(entry: UndoFileEntry): boolean {
	const mode = entry.mode || entry.restoredMode;
	return entry.modeFallback === true || (entry.defaultMode === true && !mode);
}

function entryModeNote(entry: UndoFileEntry): string {
	const mode = entry.mode || entry.restoredMode;
	if (entry.defaultMode === true && !mode) return "mode 0644 (default)";
	if (entry.modeFallback === true) {
		return mode
			? `mode ${mode} (original mode missing)`
			: "original mode missing";
	}
	return mode ? `mode ${mode}` : "";
}

function reportSuccess(target: View, restored: UndoFilesResult): void {
	let done = `Restored ${countLabel(restored.files.length, "file", "files")}`;
	if (view !== target) done += ` in "${threadName(target.threadId)}"`;
	let warning = false;
	for (const entry of restored.files) {
		const note = entryModeNote(entry);
		if (note) done += ` · ${entry.path}: ${note}`;
		if (entryModeFallback(entry) || entry.mode === "unknown") warning = true;
	}
	session.notify(warning ? "warning" : "info", done);
	if (view === target) session.closePanel();
}

async function confirmRestore(): Promise<void> {
	const target = view;
	if (!canRestore || target === null || target.preview === null) return;
	target.applying = true;
	target.error = "";
	target.interrupted = "";
	try {
		const restored = await session.undoFiles(false, target.preview.turnId);
		reportSuccess(target, restored);
	} catch (failure) {
		if (view === target) await showFailure(target, failure);
		else reportUnseen(target, failure);
	} finally {
		target.applying = false;
	}
}
</script>

<Panel title="Undo file edits" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if view !== null}
			{#if view.loading}
				<p class="dim">Checking files edited in the last turn…</p>
			{:else if view.reread}
				<p class="dim">The files will be checked when the connection is back.</p>
			{:else if view.preview !== null}
				{#if view.preview.files.length === 0}
					<p class="dim">No files to restore. The last turn must include file edits.</p>
				{:else}
					<p>
						Preview for turn <code>{view.preview.turnId}</code>.
						Restoring these files overwrites their current contents on disk:
					</p>
					<ul class="undo-list">
						{#each view.preview.files as entry (entry.path)}
							{@const modeNote = entryModeNote(entry)}
							{@const fallback = entryModeFallback(entry)}
							<li>
								<span class="file-path">{entry.path}</span>
								<span class="meta">
									{#if modeNote}
										<span class="mode-note">{modeNote}</span>
									{/if}
									{#if fallback}
										<span class="mode-note">original permissions not recorded</span>
									{/if}
									<code class="sha">{entry.restoredSha.slice(0, 10)}</code>
								</span>
							</li>
						{/each}
					</ul>
				{/if}
			{/if}
		{/if}
		<p class="done" role="status">{view?.restored ? restoredText : ""}</p>
		<p class="error" role="alert">{[view?.interrupted, view?.error].filter(Boolean).join(" ")}</p>
	{/snippet}
	{#snippet footer()}
		{#if view !== null}
			<button
				type="button"
				class="quiet"
				bind:this={closeButton}
				onclick={() => session.closePanel()}
			>
				Close
			</button>
			{#if view.stale || view.failed}
				<button
					type="button"
					class="quiet"
					bind:this={refreshButton}
					aria-disabled={view.loading ? "true" : undefined}
					onclick={refreshPreview}
				>
					{#if view.stale}
						{view.loading ? "Refreshing…" : "Refresh preview"}
					{:else if view.checkAgain}
						{view.loading ? "Checking…" : "Check again"}
					{:else}
						{view.loading ? "Retrying…" : "Retry preview"}
					{/if}
				</button>
			{/if}
			{#if !view.restored}
				<button
					type="button"
					class="point"
					aria-disabled={canRestore ? undefined : "true"}
					onclick={() => void confirmRestore()}
				>
					{view.applying ? "Restoring…" : "Restore files"}
				</button>
			{/if}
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

	.meta {
		display: inline-flex;
		align-items: baseline;
		gap: var(--space-2);
	}

	.mode-note {
		font-size: var(--size-caption);
		color: var(--warning-text);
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

	.done {
		margin: 0;
	}

	.done:empty,
	.error:empty {
		position: absolute;
	}
</style>
