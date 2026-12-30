<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import { approvalText } from "#lib/text/display.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import type {
	BlameAttribution,
	BlameContextReadResult,
	BlameQueryResult,
	BlameSpan,
	BlameStatusResult,
	ChangeReadResult,
} from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

interface ParsedSpec {
	readonly path: string;
	readonly startLine?: number;
	readonly endLine?: number;
}

let { session, open }: Props = $props();
let pathSpec = $state("");
let statusResult = $state<BlameStatusResult | null>(null);
let queryResult = $state<BlameQueryResult | null>(null);
let selectedSpanIndex = $state<number | null>(null);
let candidateIndex = $state(0);
let detail = $state<ChangeReadResult | null>(null);
let promptContext = $state<BlameContextReadResult | null>(null);
let diffContext = $state<BlameContextReadResult | null>(null);
let loading = $state(false);
let loadingPrompt = $state(false);
let loadingDiff = $state(false);
let error = $state("");
let loadSeq = 0;
let promptSeq = 0;
let diffSeq = 0;

function parsePathSpec(raw: string): ParsedSpec {
	const trimmed = raw.trim();
	const match = /^(.+):[Ll]?(\d+)(?:-[Ll]?(\d+))?$/.exec(trimmed);
	if (match === null) {
		return { path: trimmed };
	}
	const basePath = match[1] ?? trimmed;
	const start = Number.parseInt(match[2] ?? "", 10);
	const endRaw = match[3];
	const end = endRaw !== undefined ? Number.parseInt(endRaw, 10) : start;
	if (
		basePath === "" ||
		!Number.isInteger(start) ||
		start < 1 ||
		!Number.isInteger(end) ||
		end < start
	) {
		return { path: trimmed };
	}
	return { path: basePath, startLine: start, endLine: end };
}

function resetDrillDown(): void {
	promptSeq += 1;
	diffSeq += 1;
	selectedSpanIndex = null;
	candidateIndex = 0;
	detail = null;
	promptContext = null;
	diffContext = null;
	loadingPrompt = false;
	loadingDiff = false;
}

function backToSpans(): void {
	loadSeq += 1;
	loading = false;
	error = "";
	resetDrillDown();
}

async function loadStatus(): Promise<void> {
	const seq = ++loadSeq;
	resetDrillDown();
	queryResult = null;
	statusResult = null;
	loading = true;
	error = "";
	try {
		const next = await session.readBlameStatus();
		if (seq !== loadSeq) return;
		statusResult = next;
	} catch (failure) {
		if (seq === loadSeq) {
			statusResult = null;
			error = errorMessage(failure);
		}
	} finally {
		if (seq === loadSeq) loading = false;
	}
}

async function loadPath(rawSpec: string): Promise<void> {
	const parsed = parsePathSpec(rawSpec);
	if (parsed.path === "") {
		await loadStatus();
		return;
	}
	const seq = ++loadSeq;
	resetDrillDown();
	queryResult = null;
	statusResult = null;
	loading = true;
	error = "";
	try {
		const next = await session.queryBlame(parsed.path, {
			...(parsed.startLine !== undefined
				? { startLine: parsed.startLine }
				: {}),
			...(parsed.endLine !== undefined ? { endLine: parsed.endLine } : {}),
		});
		if (seq !== loadSeq) return;
		queryResult = next;
	} catch (failure) {
		if (seq === loadSeq) {
			queryResult = null;
			error = errorMessage(failure);
		}
	} finally {
		if (seq === loadSeq) loading = false;
	}
}

async function openSpanReceipt(
	spanIndex: number,
	nextCandidateIndex: number,
): Promise<void> {
	if (loading) return;
	const currentQuery = queryResult;
	const span = currentQuery?.spans[spanIndex];
	const attr = span?.attributions?.[nextCandidateIndex];
	if (currentQuery === null || span === undefined || attr === undefined) return;
	const targetPath = currentQuery.path;
	const seq = ++loadSeq;
	promptSeq += 1;
	diffSeq += 1;
	promptContext = null;
	diffContext = null;
	loadingPrompt = false;
	loadingDiff = false;
	loading = true;
	error = "";
	try {
		const next = await session.readChange(attr.applicationId, targetPath);
		if (seq !== loadSeq || queryResult?.path !== targetPath) return;
		selectedSpanIndex = spanIndex;
		candidateIndex = nextCandidateIndex;
		detail = next;
	} catch (failure) {
		if (seq === loadSeq) {
			error = errorMessage(failure);
		}
	} finally {
		if (seq === loadSeq) loading = false;
	}
}

async function loadPromptAndPlan(): Promise<void> {
	const currentDetail = detail;
	if (currentDetail === null || loading || loadingPrompt) return;
	const targetApplicationId = currentDetail.applicationId;
	const seq = ++promptSeq;
	loadingPrompt = true;
	error = "";
	try {
		const next = await session.readBlameContext({
			applicationId: targetApplicationId,
			...(queryResult !== null ? { path: queryResult.path } : {}),
			includePrompt: true,
			includePlan: true,
			maxBytes: 65536,
		});
		if (
			seq === promptSeq &&
			!loading &&
			detail?.applicationId === targetApplicationId &&
			next.applicationId === targetApplicationId
		) {
			promptContext = next;
		}
	} catch (failure) {
		if (
			seq === promptSeq &&
			!loading &&
			detail?.applicationId === targetApplicationId
		) {
			error = errorMessage(failure);
		}
	} finally {
		if (seq === promptSeq) loadingPrompt = false;
	}
}

async function loadDiffContext(): Promise<void> {
	const currentDetail = detail;
	if (currentDetail === null || loading || loadingDiff) return;
	const targetApplicationId = currentDetail.applicationId;
	const seq = ++diffSeq;
	loadingDiff = true;
	error = "";
	try {
		const next = await session.readBlameContext({
			applicationId: targetApplicationId,
			...(queryResult !== null ? { path: queryResult.path } : {}),
			includeDiff: true,
			maxBytes: 65536,
		});
		if (
			seq === diffSeq &&
			!loading &&
			detail?.applicationId === targetApplicationId &&
			next.applicationId === targetApplicationId
		) {
			diffContext = next;
		}
	} catch (failure) {
		if (
			seq === diffSeq &&
			!loading &&
			detail?.applicationId === targetApplicationId
		) {
			error = errorMessage(failure);
		}
	} finally {
		if (seq === diffSeq) loadingDiff = false;
	}
}

function spanLocation(span: BlameSpan): string {
	if (span.startLine !== undefined && span.endLine !== undefined) {
		return span.startLine === span.endLine
			? `L${span.startLine}`
			: `L${span.startLine}–L${span.endLine}`;
	}
	return `B${span.startByte}..${span.endByte}`;
}

function attributionHeadline(
	attributions: readonly BlameAttribution[] | undefined,
): string {
	if (attributions === undefined || attributions.length === 0) {
		return "Unattributed";
	}
	const primary = attributions[0];
	if (primary === undefined) return "Unattributed";
	const extra =
		attributions.length > 1 ? ` +${attributions.length - 1} more` : "";
	return `${primary.tool} · ${primary.applicationId}${extra}`;
}

const activeSpan = $derived(
	selectedSpanIndex !== null && queryResult !== null
		? (queryResult.spans[selectedSpanIndex] ?? null)
		: null,
);
const activeCandidates = $derived(activeSpan?.attributions ?? []);

$effect(() => {
	if (!open) {
		loading = false;
		loadingPrompt = false;
		loadingDiff = false;
		error = "";
		return;
	}
	const nextPath = session.blameTarget?.path ?? "";
	pathSpec = nextPath;
	statusResult = null;
	queryResult = null;
	resetDrillDown();
	if (nextPath.trim() !== "") {
		void loadPath(nextPath);
	} else {
		void loadStatus();
	}
	return () => {
		loadSeq += 1;
		promptSeq += 1;
		diffSeq += 1;
	};
});
</script>

<Panel title="Agent blame" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<form
				class="blame-form"
				onsubmit={(event) => {
					event.preventDefault();
					void loadPath(pathSpec);
				}}
			>
				<label class="field">
					<span>File path or range (optional)</span>
					<input
						type="text"
						bind:value={pathSpec}
						placeholder="src/main.ts or src/main.ts:10-25"
						{@attach clusterDeletion}
					/>
				</label>
				<button
					type="submit"
					class="point"
					aria-disabled={loading ? "true" : undefined}
				>
					{loading ? "Loading…" : "Inspect blame"}
				</button>
				{#if queryResult !== null}
					<button
						type="button"
						class="quiet"
						onclick={() => {
							pathSpec = "";
							void loadStatus();
						}}
					>
						Index status
					</button>
				{/if}
			</form>

			{#if session.changedFiles.length > 0 && detail === null}
				<div class="changed-shortcuts" role="group" aria-label="Changed files in thread">
					{#each session.changedFiles.slice(0, 6) as entry (entry.path)}
						<button
							type="button"
							class="quiet"
							onclick={() => {
								pathSpec = entry.path;
								void loadPath(entry.path);
							}}
						>
							{approvalText(entry.path)}
						</button>
					{/each}
				</div>
			{/if}

			{#if detail !== null}
				<section class="blame-section" aria-label="Edit receipt">
					<div class="detail-nav">
						<button
							type="button"
							class="quiet"
							onclick={() => backToSpans()}
						>
							Back to spans
						</button>
						{#if activeCandidates.length > 1 && selectedSpanIndex !== null}
							{@const spanIdx = selectedSpanIndex}
							<span class="meta-text">
								Candidate {candidateIndex + 1} of {activeCandidates.length}
							</span>
							<button
								type="button"
								class="quiet"
								disabled={candidateIndex === 0 || loading}
								onclick={() => void openSpanReceipt(spanIdx, candidateIndex - 1)}
							>
								Previous candidate
							</button>
							<button
								type="button"
								class="quiet"
								disabled={candidateIndex >= activeCandidates.length - 1 || loading}
								onclick={() => void openSpanReceipt(spanIdx, candidateIndex + 1)}
							>
								Next candidate
							</button>
						{/if}
					</div>

					<h3>Receipt {approvalText(detail.applicationId)}</h3>
					<dl class="receipt-grid">
						<div>
							<dt>Edit</dt>
							<dd><code>{approvalText(detail.editId)}</code></dd>
						</div>
						<div>
							<dt>Tool</dt>
							<dd>{approvalText(detail.tool)}{detail.style ? ` (${approvalText(detail.style)})` : ""}</dd>
						</div>
						<div>
							<dt>Outcome</dt>
							<dd>{approvalText(detail.outcome)} · {detail.commitState} · {detail.installed ? "installed" : "not installed"}</dd>
						</div>
						<div>
							<dt>Origin</dt>
							<dd>
								<code>{approvalText(detail.origin.threadId)}</code>{detail.origin.turnId ? ` · turn ${approvalText(detail.origin.turnId)}` : ""}
							</dd>
						</div>
						{#if detail.interference}
							<div>
								<dt>Interference</dt>
								<dd class="warn-text">{detail.interference}</dd>
							</div>
						{/if}
						{#if detail.supersededBy}
							<div>
								<dt>Superseded by</dt>
								<dd><code>{approvalText(detail.supersededBy)}</code></dd>
							</div>
						{/if}
						{#if detail.restoresApplicationId}
							<div>
								<dt>Restores</dt>
								<dd><code>{approvalText(detail.restoresApplicationId)}</code></dd>
							</div>
						{/if}
					</dl>

					{#if detail.origin.threadId !== session.activeThreadId}
						<div class="detail-actions">
							<button
								type="button"
								class="quiet"
								onclick={() => {
									const targetThread = detail?.origin.threadId;
									if (targetThread) {
										session.closePanel();
										void session.selectThread(targetThread);
									}
								}}
							>
								Open origin thread
							</button>
						</div>
					{/if}

					<h4>Touched paths</h4>
					<ul class="item-list">
						{#each detail.paths as entry (`${entry.path}:${entry.op}`)}
							<li class="item-card">
								<div class="row-head">
									<span class="mono-path">{approvalText(entry.path)}</span>
									<span class="tag">{entry.op} · {entry.capturePolicy}</span>
								</div>
								<p class="meta-text">
									{entry.totalBytes} bytes · state {entry.pathState} · {entry.installed ? "installed" : "not installed"}{entry.splices !== undefined ? ` · ${entry.splices.length} splice${entry.splices.length === 1 ? "" : "s"}` : ""}
								</p>
							</li>
						{/each}
					</ul>

					<div class="detail-actions">
						<button
							type="button"
							class="quiet"
							aria-disabled={loading || loadingPrompt ? "true" : undefined}
							onclick={() => void loadPromptAndPlan()}
						>
							{loadingPrompt ? "Loading prompt…" : "Load prompt and plan"}
						</button>
						<button
							type="button"
							class="quiet"
							aria-disabled={loading || loadingDiff ? "true" : undefined}
							onclick={() => void loadDiffContext()}
						>
							{loadingDiff ? "Loading diff…" : "Load diff"}
						</button>
					</div>

					{#if promptContext !== null}
						<section class="context-box" aria-label="Prompt and plan context">
							<h4>
								Prompt
								{#if promptContext.promptRef.truncated}
									<span class="tag warn-tag">truncated</span>
								{/if}
							</h4>
							{#if promptContext.promptRef.available && promptContext.promptRef.text !== undefined}
								<pre class="context-pre">{approvalText(promptContext.promptRef.text)}</pre>
							{:else}
								<p class="dim">Prompt text unavailable ({promptContext.promptRef.bytes} bytes recorded).</p>
							{/if}

							<h4>
								Plan
								{#if promptContext.planRef.truncated}
									<span class="tag warn-tag">truncated</span>
								{/if}
							</h4>
							{#if promptContext.planRef.available && promptContext.planRef.items !== undefined && promptContext.planRef.items.length > 0}
								<ul class="plan-list">
									{#each promptContext.planRef.items as step, idx (`${idx}:${step.status}:${step.text}`)}
										<li><span class="tag">{approvalText(step.status)}</span> {approvalText(step.text)}</li>
									{/each}
								</ul>
							{:else}
								<p class="dim">No plan items recorded for this receipt.</p>
							{/if}
						</section>
					{/if}

					{#if diffContext !== null}
						<section class="context-box" aria-label="Receipt diff context">
							<h4>Receipt diff</h4>
							{#if diffContext.diffs === undefined || diffContext.diffs.length === 0}
								<p class="dim">No diff entries available for this receipt.</p>
							{:else}
								{#each diffContext.diffs as entry (`${entry.path}:${entry.op}`)}
									<div class="diff-entry">
										<div class="row-head">
											<span class="mono-path">{approvalText(entry.path)}</span>
											<span class="tag">
												{approvalText(entry.op)} · {entry.capturePolicy}{entry.truncated ? " · truncated" : ""}
											</span>
										</div>
										{#if entry.withheld}
											<p class="warn-text">Diff content withheld by capture policy ({entry.capturePolicy}).</p>
										{:else if entry.unavailable}
											<p class="dim">Diff content unavailable for this receipt.</p>
										{:else if entry.diff !== undefined}
											<pre class="context-pre">{approvalText(entry.diff)}</pre>
										{/if}
									</div>
								{/each}
							{/if}
						</section>
					{/if}
				</section>
			{:else if queryResult !== null}
				<section class="blame-section" aria-label="File provenance spans">
					<div class="summary-bar">
						<span class="mono-path">{approvalText(queryResult.path)}</span>
						<span class="meta-text">
							{queryResult.targetKind} · {queryResult.capturePolicy} · {queryResult.totalLines} lines · {queryResult.totalBytes} bytes
						</span>
					</div>

					{#if queryResult.capturePolicy === "masked" || queryResult.capturePolicy === "excluded"}
						<p class="warn-text">
							Capture policy {queryResult.capturePolicy} withholds content and attribution details for this path.
						</p>
					{/if}

					{#if queryResult.spans.length === 0}
						<p class="dim">No provenance spans recorded for this range.</p>
					{:else}
						<ul class="item-list">
							{#each queryResult.spans as span, idx (`${idx}:${span.startByte}:${span.endByte}`)}
								<li class="item-card span-card" data-span-state={span.state}>
									<div class="row-head">
										<span class="mono-path">{spanLocation(span)}</span>
										<span class="tag state-tag" data-state={span.state}>{span.state}</span>
										<span class="meta-text">{span.evidence}</span>
									</div>
									<p class="attr-line">
										{approvalText(attributionHeadline(span.attributions))}
									</p>
									{#if span.reason}
										<p class="meta-text">{approvalText(span.reason)}</p>
									{/if}
									{#if span.attributions !== undefined && span.attributions.length > 0}
										<div class="row-actions">
											<button
												type="button"
												class="quiet"
												aria-disabled={loading ? "true" : undefined}
												onclick={() => void openSpanReceipt(idx, 0)}
											>
												{span.attributions.length > 1
													? `Inspect receipts (${span.attributions.length})`
													: "Inspect receipt"}
											</button>
										</div>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}
				</section>
			{:else if statusResult !== null}
				<section class="blame-section" aria-label="Provenance index status">
					<h3>Provenance index</h3>
					<dl class="receipt-grid">
						<div>
							<dt>Threads</dt>
							<dd>
								{statusResult.threadCount}{statusResult.damagedThreadCount > 0 ? ` (${statusResult.damagedThreadCount} damaged)` : ""}
							</dd>
						</div>
						<div>
							<dt>Receipts</dt>
							<dd>
								{statusResult.editCount} edits · {statusResult.installedApplicationCount}/{statusResult.applicationCount} installed
							</dd>
						</div>
						<div>
							<dt>Files and blobs</dt>
							<dd>
								{statusResult.fileCount} files · {statusResult.versionCount} versions · {statusResult.excludedPathCount} excluded
							</dd>
						</div>
						<div>
							<dt>Git aliases</dt>
							<dd>
								{statusResult.aliasCount} ({approvalText(statusResult.aliasWatermark.status)} @ seq {statusResult.aliasWatermark.verifiedSeq})
							</dd>
						</div>
					</dl>

					{#if statusResult.threads.length > 0}
						<h4>Thread watermarks</h4>
						<ul class="item-list">
							{#each statusResult.threads as wm (wm.threadId)}
								<li class="item-card">
									<div class="row-head">
										<span class="mono-path">{approvalText(wm.threadId)}</span>
										<span class="tag">{approvalText(wm.status)}</span>
									</div>
									<p class="meta-text">
										verified {wm.verifiedSeq} / head {wm.headSeq}{wm.damagedSeq !== undefined ? ` · damaged at ${wm.damagedSeq}` : ""}
									</p>
								</li>
							{/each}
						</ul>
					{:else}
						<p class="dim">No indexed edit receipts in this workspace yet.</p>
					{/if}
				</section>
			{:else if loading}
				<p class="dim">Loading provenance…</p>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.blame-form {
		display: flex;
		flex-wrap: wrap;
		align-items: end;
		gap: var(--space-2);
		margin-block-end: var(--space-3);
	}

	.field {
		display: grid;
		gap: var(--space-1);
		flex: 1 1 14rem;
		min-width: 0;
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.field input {
		min-width: 0;
		min-height: var(--control-height);
		padding: 0 var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
	}

	.changed-shortcuts,
	.detail-nav,
	.detail-actions,
	.row-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		min-width: 0;
	}

	.changed-shortcuts {
		margin-block-end: var(--space-3);
	}

	.blame-section {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.blame-section h3,
	.blame-section h4 {
		margin: 0;
		font-size: var(--size-label);
		overflow-wrap: anywhere;
	}

	.summary-bar,
	.row-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-2);
		min-width: 0;
	}

	.mono-path {
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		color: var(--text);
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.meta-text {
		margin: 0;
		font-size: var(--size-caption);
		color: var(--dim);
		font-variant-numeric: tabular-nums;
		overflow-wrap: anywhere;
	}

	.attr-line {
		margin: 0;
		font-size: var(--size-small);
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.tag {
		padding: 0 var(--space-2);
		border-radius: var(--radius-tag);
		background: var(--tone);
		color: var(--text);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
		overflow-wrap: anywhere;
	}

	.state-tag[data-state="exact"] {
		color: var(--added-text);
	}

	.state-tag[data-state="candidate"],
	.state-tag[data-state="ambiguous"],
	.warn-tag {
		color: var(--warning-text);
	}

	.state-tag[data-state="withheld"],
	.state-tag[data-state="unavailable"] {
		color: var(--failed-text);
	}

	.receipt-grid {
		display: grid;
		gap: var(--space-2);
		margin: 0;
		min-width: 0;
	}

	.receipt-grid > div {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.receipt-grid dt {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.receipt-grid dd {
		margin: 0;
		font-size: var(--size-small);
		color: var(--text);
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.item-list,
	.plan-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
		min-width: 0;
	}

	.plan-list li {
		font-size: var(--size-small);
		overflow-wrap: anywhere;
	}

	.item-card {
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-inline-start-width: var(--selection-bar-width);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.span-card[data-span-state="exact"] {
		border-inline-start-color: var(--added-text);
	}

	.span-card[data-span-state="candidate"],
	.span-card[data-span-state="ambiguous"] {
		border-inline-start-color: var(--warning-text);
	}

	.span-card[data-span-state="withheld"],
	.span-card[data-span-state="unavailable"] {
		border-inline-start-color: var(--failed-text);
	}

	.context-box,
	.diff-entry {
		display: grid;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--surface);
		min-width: 0;
	}

	.context-pre {
		padding: var(--space-2);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		color: var(--text);
		font-size: var(--size-caption);
		line-height: var(--leading-code);
	}

	.warn-text {
		margin: 0;
		font-size: var(--size-caption);
		color: var(--warning-text);
		overflow-wrap: anywhere;
	}

	.dim {
		margin: 0;
		color: var(--dim);
		overflow-wrap: anywhere;
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
		overflow-wrap: anywhere;
	}

	.error:empty {
		position: absolute;
	}

	@media (pointer: coarse) {
		.field input {
			min-height: var(--control-height-coarse);
		}
	}
</style>
