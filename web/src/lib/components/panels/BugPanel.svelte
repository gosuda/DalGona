<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { BugBundleResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let note = $state("");
let preview = $state<(BugBundleResult & { digest: string }) | null>(null);
let issueUrl = $state<string>();
const inputs = $derived({ note, open, threadId: session.activeThreadId });
let consent = $state(false);
let pending = $state<"build" | "rebuild" | "submit" | null>(null);
const busy = $derived(pending !== null);
let error = $state("");

$effect(() => {
	if (inputs.open) {
		preview = null;
		consent = false;
		issueUrl = undefined;
		error = "";
	}
});

async function buildPreview(): Promise<void> {
	if (busy) return;
	const requested = inputs;
	pending = preview === null ? "build" : "rebuild";
	error = "";
	issueUrl = undefined;
	preview = null;
	consent = false;
	try {
		const result = await session.createBugBundle({ submit: false, note });
		if (requested !== inputs) return;
		if (!result.digest) {
			error =
				"The preview has no digest. Build a new preview before submitting.";
			return;
		}
		preview = { ...result, digest: result.digest };
	} catch (failure) {
		if (requested === inputs) error = errorMessage(failure);
	} finally {
		pending = null;
	}
}

async function submitBundle(): Promise<void> {
	if (busy || !consent || preview === null) return;
	const requested = inputs;
	const { bundlePath, digest } = preview;
	pending = "submit";
	error = "";
	preview = null;
	consent = false;
	try {
		const result = await session.createBugBundle({
			submit: true,
			note: requested.note,
			bundlePath,
			digest,
		});
		if (requested === inputs) issueUrl = result.issueUrl;
		session.notify("info", "Diagnostic issue bundle prepared");
	} catch (failure) {
		if (requested === inputs) error = errorMessage(failure);
	} finally {
		pending = null;
	}
}
</script>

<Panel title="Bug report" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p class="dim">
				The preview stays on this device. Review the redacted files before you submit the report.
			</p>

			<label class="field">
				<span>What went wrong? (optional)</span>
				<textarea
					rows="3"
					bind:value={note}
					placeholder="The app closed when I opened a thread."
				></textarea>
			</label>

			{#if issueUrl}
				<p>Issue draft: <a href={issueUrl} target="_blank" rel="noreferrer">{issueUrl}</a></p>
			{/if}
			{#if preview !== null}
				<section class="bundle-card" aria-label="Redacted preview">
					<dl class="bundle-facts">
						<div>
							<dt>Local bundle</dt>
							<dd><code>{preview.bundlePath}</code></dd>
						</div>
						<div>
							<dt>Redacted values</dt>
							<dd>{preview.redactedCount}</dd>
						</div>
					</dl>
					<label class="consent-row">
						<input type="checkbox" bind:checked={consent} />
						<span>I reviewed the redacted bundle and want to submit this report.</span>
					</label>
				</section>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
			{#if preview === null && pending !== "rebuild" && pending !== "submit"}
				<button
					type="button"
					class="point"
					aria-disabled={busy ? "true" : undefined}
					onclick={() => void buildPreview()}
				>
					{busy ? "Working…" : "Build redacted preview"}
				</button>
			{:else}
				<button
					type="button"
					class="quiet"
					aria-disabled={busy ? "true" : undefined}
					onclick={() => void buildPreview()}
				>
					Rebuild preview
				</button>
				<button
					type="button"
					class="point"
					aria-disabled={busy || !consent ? "true" : undefined}
					onclick={() => void submitBundle()}
				>
					Submit report
				</button>
			{/if}
		{/if}
	{/snippet}
</Panel>

<style>
	.dim {
		margin: 0 0 var(--space-3);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.field {
		display: grid;
		gap: var(--space-1);
		margin-block-end: var(--space-3);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.field textarea {
		min-width: 0;
		width: 100%;
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
		resize: vertical;
	}

	.bundle-card {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-3);
		margin-block-end: var(--space-2);
	}

	.bundle-facts {
		margin: 0;
		display: grid;
		gap: var(--space-2);
	}

	.bundle-facts dt {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.bundle-facts dd {
		margin: var(--space-1) 0 0;
		overflow-wrap: anywhere;
		font-size: var(--size-small);
	}

	.consent-row {
		font-size: var(--size-small);
		color: var(--text);
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
