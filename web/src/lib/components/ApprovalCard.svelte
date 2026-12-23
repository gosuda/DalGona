<script lang="ts">
import { untrack } from "svelte";
import DiffCard from "#lib/components/DiffCard.svelte";
import { pressIdentity } from "#lib/decisionPress.ts";
import { scrollDetails } from "#lib/decisionScroll.ts";
import { handoffFocus, isDrafting } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";
import { approvalText } from "#lib/text/display.ts";
import type {
	ApprovalDecision,
	ApprovalRequest,
	FileChange,
} from "#lib/types.ts";

interface Props {
	request: ApprovalRequest;
	changes: readonly FileChange[];
	position: number;
	total: number;
	subagent: string | null;
	onDecision: (request: ApprovalRequest, decision: ApprovalDecision) => boolean;
	sourceTitle?: string;
	folder?: string | null;
	canGrant?: boolean;
	onBack?: () => void;
	onStale?: () => void;
	holdFocus?: boolean;
	parentRestoresFocus?: boolean;
	pendingCapture?: boolean;
}

let {
	request,
	changes,
	position,
	total,
	subagent,
	onDecision,
	sourceTitle,
	folder = null,
	canGrant,
	onBack,
	onStale,
	holdFocus = false,
	parentRestoresFocus = false,
	pendingCapture = false,
}: Props = $props();
let card = $state<HTMLElement>();
let heading = $state<HTMLElement>();
let details = $state<HTMLElement>();
let expanded = $state(false);
let staleNotice = $state(false);
let wholeFlow = $state(false);
let pressedByPointer = new Map<
	number,
	{
		bound: ApprovalRequest;
		beganDisabled: boolean;
		ended: boolean;
		origin: HTMLElement | null;
	}
>();
let blockedNotice = $state<string | null>(null);

const shortcuts: Readonly<Record<string, ApprovalDecision>> = {
	y: "accept",
	a: "acceptForSession",
	n: "decline",
	Escape: "cancel",
};

const WAITING_FOR_DECISION = "Waiting for the decision to become available.";
const PRESS_BEFORE_DECISION =
	"This press started before the decision became available, so nothing was sent.";
const UNMATCHED_PRESS =
	"This press could not be matched to a single held press, so nothing was sent.";
const NOT_SENT =
	"This decision could not be sent. Nothing more was sent from here.";

const title = $derived(
	request.method === "item/fileChange/requestApproval"
		? "Apply these changes?"
		: "Run this command?",
);
const isFileChange = $derived(
	request.method === "item/fileChange/requestApproval",
);
const rawDetail = $derived(request.detail ?? "");
const detailLines = $derived.by((): string[] => {
	const lines = rawDetail.split("\n");
	if (lines.length > 1 && lines[lines.length - 1] === "") lines.pop();
	return lines;
});
const lineCount = $derived(detailLines.length);
const collapsible = $derived(lineCount > 1 || rawDetail.length > 160);
const shownDetail = $derived(approvalText(rawDetail));
const shownFirstLine = $derived(approvalText(detailLines[0] ?? ""));
const cwdText = $derived(request.cwd ? approvalText(request.cwd) : null);
const folderText = $derived.by((): string | null => {
	if (!folder) return null;
	const shown = approvalText(folder);
	return shown === cwdText ? null : shown;
});
const shownSource = $derived(
	sourceTitle ? approvalText(sourceTitle) : approvalText(request.threadId),
);
const missingEvidence = $derived.by((): string | null => {
	if (isFileChange) {
		if (changes.length === 0) return "Offered changes unavailable.";
		if (
			changes.every((change) => {
				if (change.diffOmitted) return true;
				if (change.diff.trim() !== "") return false;
				return (
					change.diff !== "" ||
					(change.kind !== "add" && change.kind !== "delete") ||
					change.additions !== 0 ||
					change.deletions !== 0
				);
			})
		) {
			return "Offered patch unavailable.";
		}
		return null;
	}
	return rawDetail.trim() === "" ? "Command unavailable." : null;
});
const grantBlock = $derived.by((): string | null => {
	if (pendingCapture) return null;
	return (
		missingEvidence ??
		(canGrant === false
			? "Grant unavailable: required evidence is missing."
			: null)
	);
});
const grantEnabled = $derived(grantBlock === null && !pendingCapture);
const waitingDescribedBy = $derived(
	blockedNotice === WAITING_FOR_DECISION
		? "request-grant-blocked"
		: "request-waiting",
);
const acceptDescribedBy = $derived(
	pendingCapture
		? waitingDescribedBy
		: grantBlock !== null
			? "request-grant-reason"
			: undefined,
);
const threadDescribedBy = $derived(
	pendingCapture
		? `request-grant-warning ${waitingDescribedBy}`
		: grantBlock !== null
			? "request-grant-warning request-grant-reason"
			: "request-grant-warning",
);

$effect(() => {
	void request;
	expanded = false;
	staleNotice = false;
	blockedNotice = null;
});

$effect(() => {
	void pendingCapture;
	blockedNotice = null;
});

let previousGrantBlock: string | null | undefined;

$effect(() => {
	const currentGrantBlock = grantBlock;
	if (
		previousGrantBlock !== undefined &&
		currentGrantBlock !== previousGrantBlock &&
		untrack(() => blockedNotice) === previousGrantBlock
	) {
		blockedNotice = null;
	}
	previousGrantBlock = currentGrantBlock;
});

let focusedRequest: ApprovalRequest | undefined;
$effect(() => {
	if (request === focusedRequest || holdFocus || !heading) return;
	focusedRequest = request;
	if (!isDrafting()) heading.focus();
});

$effect(() => {
	const cardEl = card;
	const bodyEl = details;
	if (
		cardEl === undefined ||
		bodyEl === undefined ||
		typeof ResizeObserver === "undefined"
	) {
		return;
	}
	const measure = (): boolean => {
		const height = cardEl.clientHeight;
		if (height <= 0) return false;
		let required = cardEl.scrollHeight;
		const inFlow = cardEl.classList.contains("flow");
		if (required > height + 1 && inFlow) {
			const minimum = Number.parseFloat(getComputedStyle(bodyEl).minHeight);
			required -= bodyEl.offsetHeight - minimum;
		}
		const next = required > height + 1;
		if (next === inFlow) return false;
		wholeFlow = next;
		return true;
	};
	let frame: number | undefined;
	const observe = (): void => {
		frame = undefined;
		observer.observe(cardEl);
		for (const child of cardEl.children) observer.observe(child);
	};
	const observer = new ResizeObserver(() => {
		if (!measure() || frame !== undefined) return;
		observer.disconnect();
		frame = requestAnimationFrame(observe);
	});
	measure();
	observe();
	return () => {
		observer.disconnect();
		if (frame !== undefined) cancelAnimationFrame(frame);
	};
});

function reportStale(): void {
	staleNotice = true;
	onStale?.();
	if (!holdFocus && !isDrafting()) heading?.focus();
}

function takePressed(event?: MouseEvent): {
	bound: ApprovalRequest;
	beganDisabled: boolean;
} | null {
	const click = event === undefined ? undefined : pressIdentity(event);
	if (click === undefined) {
		return { bound: request, beganDisabled: false };
	}
	if (typeof click === "number") {
		const byPointer = pressedByPointer.get(click);
		if (byPointer !== undefined && byPointer.origin === event?.currentTarget) {
			pressedByPointer.delete(click);
			return byPointer;
		}
		return null;
	}
	let activeCount = 0;
	let endedCount = 0;
	let soleActiveId: number | undefined;
	let soleEndedId: number | undefined;
	for (const [id, record] of pressedByPointer.entries()) {
		if (record.origin !== event?.currentTarget) continue;
		if (record.ended) {
			endedCount++;
			soleEndedId = id;
		} else {
			activeCount++;
			soleActiveId = id;
		}
	}
	if (endedCount === 1 && soleEndedId !== undefined) {
		const ended = pressedByPointer.get(soleEndedId);
		pressedByPointer.delete(soleEndedId);
		return ended ?? null;
	}
	if (endedCount > 1) {
		return null;
	}
	if (activeCount === 1 && soleActiveId !== undefined) {
		const active = pressedByPointer.get(soleActiveId);
		pressedByPointer.delete(soleActiveId);
		return active ?? null;
	}
	if (activeCount > 1 || click === "unidentified") return null;
	return { bound: request, beganDisabled: false };
}

function bindPress(event: PointerEvent): void {
	for (const entry of pressedByPointer.entries()) {
		if (entry[1].ended) {
			pressedByPointer.delete(entry[0]);
		}
	}
	pressedByPointer.set(event.pointerId, {
		bound: request,
		beganDisabled: !grantEnabled,
		ended: false,
		origin:
			event.currentTarget instanceof HTMLElement ? event.currentTarget : null,
	});
}

function releasePress(event: PointerEvent): void {
	pressedByPointer.delete(event.pointerId);
}

function endPress(event: PointerEvent): void {
	const record = pressedByPointer.get(event.pointerId);
	if (record !== undefined) {
		record.ended = true;
	}
}

function expireAbortedPress(event: PointerEvent): void {
	const record = pressedByPointer.get(event.pointerId);
	if (record === undefined) {
		return;
	}
	if (record.origin === null) {
		record.ended = true;
		return;
	}
	const target = event.target;
	const rect = record.origin.getBoundingClientRect();
	const insideRect =
		event.clientX >= rect.left &&
		event.clientX <= rect.right &&
		event.clientY >= rect.top &&
		event.clientY <= rect.bottom;
	if (
		!(target instanceof Node && record.origin.contains(target)) ||
		!insideRect
	) {
		pressedByPointer.delete(event.pointerId);
		return;
	}
	record.ended = true;
}

function activate(decision: ApprovalDecision, event?: MouseEvent): void {
	const press = takePressed(event);
	if (press === null) {
		blockedNotice = UNMATCHED_PRESS;
		return;
	}
	const { bound, beganDisabled } = press;
	if (bound !== request) {
		reportStale();
		return;
	}
	if (pendingCapture) {
		blockedNotice = WAITING_FOR_DECISION;
		return;
	}
	if (
		(decision === "accept" || decision === "acceptForSession") &&
		!grantEnabled
	) {
		blockedNotice = grantBlock;
		return;
	}
	if (
		beganDisabled &&
		(decision === "accept" || decision === "acceptForSession")
	) {
		blockedNotice = PRESS_BEFORE_DECISION;
		return;
	}
	blockedNotice = onDecision(request, decision) ? null : NOT_SENT;
}

function activateBack(event?: MouseEvent): void {
	const press = takePressed(event);
	if (press === null) {
		blockedNotice = UNMATCHED_PRESS;
		return;
	}
	const { bound } = press;
	if (bound !== request) {
		reportStale();
		return;
	}
	onBack?.();
}

function toggleCommand(): void {
	expanded = !expanded;
}

function isEditable(target: EventTarget | null): boolean {
	return (
		target instanceof HTMLElement &&
		target.matches("input, textarea, select, [contenteditable]")
	);
}

function scrollFlowCard(
	event: KeyboardEvent,
	el: HTMLElement | undefined,
): void {
	if (el === undefined) return;
	const page = Math.max(48, el.clientHeight - 48);
	const moves: Readonly<Record<string, () => void>> = {
		ArrowUp: () => el.scrollBy({ top: -48, behavior: "auto" }),
		ArrowDown: () => el.scrollBy({ top: 48, behavior: "auto" }),
		PageUp: () => el.scrollBy({ top: -page, behavior: "auto" }),
		PageDown: () => el.scrollBy({ top: page, behavior: "auto" }),
		Home: () => el.scrollTo({ top: 0, behavior: "auto" }),
		End: () => el.scrollTo({ top: el.scrollHeight, behavior: "auto" }),
	};
	const move = moves[event.key];
	if (move === undefined) return;
	event.preventDefault();
	move();
}

function onKeydown(event: KeyboardEvent): void {
	if (isImeKey(event)) return;
	if (!(event.target instanceof Node) || card?.contains(event.target) !== true)
		return;
	if (event.ctrlKey || event.metaKey || event.altKey) return;
	if (isEditable(event.target)) return;
	const decision = shortcuts[event.key];
	if (decision !== undefined) {
		event.preventDefault();
		if (event.repeat) return;
		activate(decision);
		return;
	}
	scrollApproval(event, event.target);
}

function scrollApproval(event: KeyboardEvent, target: Node): void {
	const cardEl = card;
	const bodyEl = details;
	if (bodyEl?.contains(target)) return;
	const owner =
		cardEl !== undefined &&
		bodyEl !== undefined &&
		cardEl.scrollHeight > cardEl.clientHeight &&
		bodyEl.scrollHeight <= bodyEl.clientHeight
			? cardEl
			: bodyEl;
	if (owner === cardEl) {
		scrollFlowCard(event, cardEl);
	} else {
		scrollDetails(event, target, owner);
	}
}
</script>

<svelte:window onkeydown={onKeydown} onpointerup={expireAbortedPress} onpointercancel={releasePress} />

<section
	class="request-card"
	class:flow={wholeFlow}
	aria-labelledby="request-title"
	bind:this={card}
	{@attach parentRestoresFocus ? undefined : handoffFocus(() => document.getElementById("prompt") ?? undefined)}
>
	<div class="request-head">
		<div class="request-head-text">
			<p class="kicker">
				Approval required{total > 1 ? ` · ${position} of ${total}` : ""}
			</p>
			<h2 id="request-title" tabindex="-1" bind:this={heading} aria-describedby={request.escalated ? "request-escalation" : undefined}>{title}</h2>
			{#if staleNotice}
				<p class="stale" role="status">Already resolved</p>
			{/if}
		</div>
		{#if onBack}
			<button type="button" class="quiet back" onpointerdown={bindPress} onpointercancel={releasePress} onpointerup={endPress} onlostpointercapture={endPress} onclick={(event) => activateBack(event)}>Back</button>
		{/if}
	</div>
	<div class="scope-block">
		<p class="source">{shownSource}</p>
		{#if subagent !== null}
			<p class="subagent">From subagent {approvalText(subagent)}</p>
		{/if}
		{#if cwdText !== null}
			<p class="scope">Working directory: {cwdText}</p>
		{/if}
		{#if folderText !== null}
			<p class="scope">Thread folder: {folderText}</p>
		{/if}
		{#if cwdText === null}
			<p class="scope">Execution directory unavailable.</p>
		{/if}
		{#if request.escalated}
			<p class="escalated" id="request-escalation">
				Escalated: this command runs outside the harness sandbox.
			</p>
		{/if}
		{#if request.reason}
			<p class="reason">{approvalText(request.reason)}</p>
		{/if}
		{#if pendingCapture && blockedNotice === WAITING_FOR_DECISION}
			<p class="missing" id="request-grant-blocked" role="alert">{WAITING_FOR_DECISION}</p>
		{:else if pendingCapture}
			<p class="scope" id="request-waiting" role="status">{WAITING_FOR_DECISION}</p>
		{:else if grantBlock !== null}
			<p class="missing" id="request-grant-reason" role={blockedNotice === grantBlock ? "alert" : undefined}>{grantBlock}</p>
		{/if}
		{#if blockedNotice !== null && blockedNotice !== WAITING_FOR_DECISION && blockedNotice !== grantBlock}
			<p class="missing" id="request-grant-blocked" role="alert">{blockedNotice}</p>
		{/if}
	</div>
	<div
		class="request-body"
		role="region"
		aria-label="Request details"
		bind:this={details}
	>
		{#if !isFileChange && rawDetail.trim() !== ""}
			{#if collapsible}
				{#if !expanded}
					<p class="command command-preview">{shownFirstLine}</p>
				{/if}
				<button type="button" class="quiet command-toggle" aria-expanded={expanded} aria-controls="request-command-full" onclick={toggleCommand}>{`Command · ${lineCount} lines`}</button>
				<pre class="command" id="request-command-full" hidden={!expanded}>{shownDetail}</pre>
			{:else}
				<pre class="command">{shownDetail}</pre>
			{/if}
		{/if}
		{#each changes as change, index (`${index}:${change.path}`)}
			<DiffCard change={{ ...change, path: approvalText(change.path) }} open={true} />
		{/each}
	</div>
	<div class="request-actions">
		<button type="button" class="point" disabled={!grantEnabled} aria-describedby={acceptDescribedBy} onpointerdown={bindPress} onpointercancel={releasePress} onpointerup={endPress} onlostpointercapture={endPress} onclick={(event) => activate("accept", event)}>Accept</button>
		<span class="grant-cell">
			<span class="grant-warning" id="request-grant-warning">Accept for thread can approve matching requests without asking again. Thread grants survive restarts.</span>
			<button type="button" disabled={!grantEnabled} aria-describedby={threadDescribedBy} onpointerdown={bindPress} onpointercancel={releasePress} onpointerup={endPress} onlostpointercapture={endPress} onclick={(event) => activate("acceptForSession", event)}>Accept for thread</button>
		</span>
		<button type="button" class="quiet" disabled={pendingCapture} aria-describedby={pendingCapture ? waitingDescribedBy : undefined} onpointerdown={bindPress} onpointercancel={releasePress} onpointerup={endPress} onlostpointercapture={endPress} onclick={(event) => activate("decline", event)}>Decline</button>
		<button type="button" class="quiet" disabled={pendingCapture} aria-describedby={pendingCapture ? waitingDescribedBy : undefined} onpointerdown={bindPress} onpointercancel={releasePress} onpointerup={endPress} onlostpointercapture={endPress} onclick={(event) => activate("cancel", event)}>Cancel and interrupt</button>
	</div>
</section>

<style>
	.request-card {
		box-sizing: border-box;
		display: flex;
		flex: none;
		min-width: 0;
		min-height: 0;
		max-width: 100%;
		max-height: calc(100% - var(--space-2));
		flex-direction: column;
		container-type: inline-size;
		margin: var(--space-2) var(--space-6) 0;
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		background: var(--surface);
		color: var(--text);
		padding: var(--space-3) var(--space-4);
	}

	:global(.decision-host) .request-card {
		height: 100%;
	}

	.request-head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--space-3);
	}

	.request-head-text {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: var(--space-1) var(--space-3);
		min-width: 0;
	}

	.back {
		flex: none;
	}

	.kicker {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.escalated {
		margin: var(--space-2) 0 0;
		color: var(--warning-text);
		font-size: var(--size-small);
	}

	.stale,
	.missing {
		margin: var(--space-2) 0 0;
		color: var(--warning-text);
		font-size: var(--size-small);
		font-weight: var(--weight-strong);
	}

	.source {
		margin: var(--space-2) 0 0;
		font-size: var(--size-small);
		font-weight: var(--weight-strong);
		overflow-wrap: anywhere;
	}

	.scope {
		margin: var(--space-1) 0 0;
		color: var(--dim);
		font-size: var(--size-small);
		overflow-wrap: anywhere;
	}

	h2 {
		margin: 0;
		overflow-wrap: anywhere;
		font-family: var(--face-title);
		font-size: var(--size-title);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-display);
		line-height: var(--leading-card-title);
		text-wrap-style: stable;
	}

	.request-body {
		flex: 0 1 auto;
		max-height: min(60dvh, 40rem);
		min-height: var(--control-height-coarse);
		min-width: 0;
		margin-block-start: var(--space-2);
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.request-body:empty {
		min-height: 0;
		margin: 0;
	}

	:global(:where(.decision-host)) .request-body {
		flex-grow: 1;
		max-height: none;
	}

	.request-body :global(pre) {
		overflow: visible;
	}

	.request-card.flow {
		flex-shrink: 1;
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.request-card.flow .request-body {
		flex: none;
		max-height: none;
		overflow-y: visible;
	}

	.command {
		min-width: 0;
		max-width: 100%;
		margin: 0;
		border-inline-start: var(--space-1) solid var(--text);
		border-radius: var(--radius-control);
		background: var(--tone);
		padding: var(--space-2) var(--space-3);
		font-family: var(--face-mono);
		font-size: var(--size-body);
		font-weight: var(--weight-text);
		letter-spacing: 0;
		line-height: var(--leading-code);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
	}

	.command-toggle {
		margin: var(--space-1);
	}

	.reason {
		margin: var(--space-2) 0 0;
		font-family: var(--face-text);
		font-size: var(--size-body);
		letter-spacing: var(--tracking-body);
		line-height: var(--leading-reason);
		overflow-wrap: anywhere;
	}

	.subagent {
		margin: var(--space-1) 0 0;
		color: var(--dim);
		font-size: var(--size-small);
		overflow-wrap: anywhere;
	}

	.request-actions {
		display: grid;
		flex: none;
		grid-template-columns: repeat(4, auto);
		gap: var(--space-2);
		margin-block-start: var(--space-2);
		background: var(--surface);
	}

	.request-actions button {
		grid-row: 2;
		min-width: 0;
		max-width: 100%;
		min-height: var(--decision-height);
		white-space: normal;
		overflow-wrap: anywhere;
	}

	.request-actions button.point {
		min-height: var(--primary-decision-height);
	}

	.grant-cell {
		display: contents;
	}

	.grant-cell button {
		width: 100%;
	}

	.grant-warning {
		grid-column: 2 / -1;
		grid-row: 1;
		color: var(--dim);
		font-size: var(--size-small);
		line-height: var(--leading-description);
		overflow-wrap: anywhere;
	}

	@container (max-width: 28rem) {
		.request-actions {
			grid-template-columns: minmax(0, 1fr);
		}

		.grant-cell {
			display: flex;
			flex-direction: column;
			gap: var(--space-1);
			min-width: 0;
		}

		.request-actions button,
		.request-actions button.point {
			grid-row: auto;
			min-height: var(--control-height-coarse);
		}
	}

	@media (max-width: 52rem) {
		.request-card {
			margin: var(--space-2) var(--space-4) 0;
			padding: var(--space-3);
		}

		h2 {
			font-size: var(--size-heading);
		}
	}

	@media (max-width: 28rem) {
		.request-card {
			margin: var(--space-2) var(--space-2) 0;
		}
	}

	@media (max-height: 30rem) {
		.request-card {
			flex-shrink: 1;
			overflow-y: auto;
			overscroll-behavior: contain;
		}

		.request-body {
			flex: none;
			max-height: none;
			min-height: 0;
			overflow-y: visible;
		}
	}

	@media (pointer: coarse) {
		.request-actions button {
			min-height: var(--control-height-coarse);
		}
	}
</style>
