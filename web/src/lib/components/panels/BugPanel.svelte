<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { RpcError } from "#lib/protocol.ts";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { BugBundleResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

type Reviewed = BugBundleResult & {
	readonly digest: string;
	readonly title: string;
	readonly body: string;
};

type Delivery = {
	readonly report: Reviewed;
	readonly note: string;
	readonly outcome: "sending" | "checking" | "unknown" | "sent";
	readonly issueUrl?: string | undefined;
};

let { session, open }: Props = $props();
let note = $state("");
let preview = $state<Reviewed | null>(null);
let delivery = $state<Delivery | null>(null);
let sendError = $state("");
const inputs = $derived({ note, open, threadId: session.activeThreadId });
let consent = $state(false);
let pending = $state<"build" | "rebuild" | "submit" | null>(null);
const busy = $derived(pending !== null);
let error = $state("");
const unresolved = $derived(
	delivery?.outcome === "unknown" || delivery?.outcome === "checking",
);

function reviewed(result: BugBundleResult): Reviewed | null {
	if (
		result.digest === undefined ||
		result.title === undefined ||
		result.body === undefined
	) {
		return null;
	}
	return {
		...result,
		digest: result.digest,
		title: result.title,
		body: result.body,
	};
}

function outdatedDaemon(): string {
	return "This daemon returned no title and body to review. Update dalgona, then build a new preview.";
}

function submitBlocked(): string {
	if (busy) return "Submit waits until the running request ends.";
	if (!consent)
		return "Submit is unavailable until you consent to sending the report above.";
	return "";
}

$effect(() => {
	if (!inputs.open) return;
	preview = null;
	consent = false;
});

$effect(() => {
	if (!open) return;
	error = "";
});

async function buildPreview(): Promise<void> {
	if (busy) return;
	const requested = inputs;
	pending = preview === null ? "build" : "rebuild";
	error = "";
	delivery = null;
	sendError = "";
	preview = null;
	consent = false;
	try {
		const result = await session.createBugBundle({ submit: false, note });
		if (requested !== inputs) return;
		const shown = reviewed(result);
		if (shown === null) {
			error = outdatedDaemon();
			return;
		}
		preview = shown;
	} catch (failure) {
		if (requested === inputs) error = errorMessage(failure);
	} finally {
		pending = null;
	}
}

function refused(failure: unknown): boolean {
	return (
		failure instanceof RpcError &&
		(failure.code === -32602 || failure.code === -32600)
	);
}

async function submitBundle(): Promise<void> {
	if (busy || !consent || preview === null) return;
	const report = preview;
	preview = null;
	consent = false;
	await send(report, inputs.note, "sending");
}

async function checkAgain(): Promise<void> {
	if (busy || delivery === null) return;
	await send(delivery.report, delivery.note, "checking");
}

async function send(
	report: Reviewed,
	sentNote: string,
	outcome: "sending" | "checking",
): Promise<void> {
	const { bundlePath, digest } = report;
	delivery = { report, note: sentNote, outcome };
	pending = "submit";
	sendError = "";
	try {
		const result = await session.createBugBundle({
			submit: true,
			note: sentNote,
			bundlePath,
			digest,
		});
		delivery = {
			report,
			note: sentNote,
			outcome: "sent",
			issueUrl: result.issueUrl,
		};
		session.notify("info", "Diagnostic issue bundle submitted");
	} catch (failure) {
		const notSent = refused(failure);
		if (notSent) preview = report;
		delivery = notSent ? null : { report, note: sentNote, outcome: "unknown" };
		const verdict = notSent ? "Report not sent" : "The result is unknown";
		sendError = `${verdict}: ${errorMessage(failure)}`;
		session.notify("error", sendError);
	} finally {
		pending = null;
	}
}
</script>

<Panel title="Bug report" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p class="dim">
				The preview stays on this device. Review the exact report before you submit it.
			</p>

			<label class="field">
				<span>What went wrong? (optional)</span>
				<textarea
					rows="3"
					bind:value={note}
					disabled={pending === "submit"}
					placeholder="The app closed when I opened a thread."
				></textarea>
			</label>

			{#if delivery !== null}
				{#if delivery.issueUrl}
					<p>
						Issue created:
						<a href={delivery.issueUrl} target="_blank" rel="noreferrer">{delivery.issueUrl}</a>
					</p>
				{/if}
				<section class="bundle-card" aria-label="Sent report">
					<dl class="bundle-facts">
						<div>
							<dt>Issue title</dt>
							<dd><code>{delivery.report.title}</code></dd>
						</div>
						<div>
							<dt>Issue body</dt>
							<dd><pre class="report">{delivery.report.body}</pre></dd>
						</div>
					</dl>
				</section>
			{/if}
			{#if preview !== null}
				<section class="bundle-card" aria-label="Report preview">
					<dl class="bundle-facts">
						<div>
							<dt>Issue title</dt>
							<dd><code>{preview.title}</code></dd>
						</div>
						<div>
							<dt>Issue body</dt>
							<dd><pre class="report">{preview.body}</pre></dd>
						</div>
						<div>
							<dt>Local bundle</dt>
							<dd><code>{preview.bundlePath}</code></dd>
						</div>
						<div>
							<dt>Digest</dt>
							<dd><code>{preview.digest}</code></dd>
						</div>
						<div>
							<dt>Redacted values</dt>
							<dd>{preview.redactedCount}</dd>
						</div>
					</dl>
					<p class="dim">The title and body above are sent unchanged.</p>
					<label class="consent-row">
						<input type="checkbox" bind:checked={consent} />
						<span>I reviewed the redacted report and want to submit it.</span>
					</label>
				</section>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? (sendError || error) : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
			{#if unresolved}
				<button
					type="button"
					class="quiet"
					aria-disabled={busy ? "true" : undefined}
					onclick={() => void buildPreview()}
				>
					Build redacted preview
				</button>
				<button
					type="button"
					class="point"
					aria-disabled={busy ? "true" : undefined}
					onclick={() => void checkAgain()}
				>
					Check again
				</button>
			{:else if preview === null && pending !== "rebuild" && pending !== "submit"}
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
				{#if submitBlocked() !== ""}
					<span class="dim submit-reason" id="bug-submit-reason">{submitBlocked()}</span>
				{/if}
				<button
					type="button"
					class="point"
					aria-disabled={submitBlocked() !== "" ? "true" : undefined}
					aria-describedby={submitBlocked() !== "" ? "bug-submit-reason" : undefined}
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

	.report {
		margin: var(--space-1) 0 0;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		font-family: var(--font-mono);
		font-size: var(--size-small);
	}

	.field textarea:disabled {
		color: var(--dim);
	}

	.submit-reason {
		margin: 0 var(--space-2) 0 0;
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
