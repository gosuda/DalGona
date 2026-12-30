<script lang="ts">
import { tick, untrack } from "svelte";
import type { Attachment } from "svelte/attachments";
import { on } from "svelte/events";
import ApprovalCard from "#lib/components/ApprovalCard.svelte";
import QuestionCard from "#lib/components/QuestionCard.svelte";
import { type PressIdentity, pressIdentity } from "#lib/decisionPress.ts";
import { isImeKey } from "#lib/ime.ts";
import { isQuestionRequest } from "#lib/question.ts";
import type { CapturedOffer, Session } from "#lib/session.svelte.ts";
import type {
	ApprovalDecision,
	ApprovalRequest,
	QuestionRequest,
	QuestionSelection,
	ServerRequest,
} from "#lib/types.ts";

interface Props {
	session: Session;
	request: ServerRequest;
	onBack: () => void;
	onAnnounce?: (text: string) => void;
	onDispatched?: (request: ServerRequest) => void;
	holdFocus?: boolean;
	basicAnswers?:
		| WeakMap<QuestionRequest, readonly QuestionSelection[]>
		| undefined;
}

let {
	session,
	request,
	onBack,
	onAnnounce,
	onDispatched,
	holdFocus = false,
	basicAnswers,
}: Props = $props();

const WAITING_TEXT = "Waiting for the decision to become available.";
const PRESS_BEFORE_TEXT =
	"This press started before the decision became available, so nothing was sent.";

const entry = untrack(() => ({ session, request, holdFocus }));
const leasedSession = entry.session;
const leasedRequest = entry.request;
let capturedFor = $state.raw<ServerRequest | null>(
	entry.holdFocus ? null : entry.request,
);
let captured = $state.raw<CapturedOffer | null>(
	entry.holdFocus ? null : entry.session.captureOffer(entry.request),
);
let dispatched = $state.raw(false);
let forcedStale = $state.raw(false);
let blockedText = $state.raw<string | null>(null);
let waitingAlert = $state.raw(false);
interface QuestionPress {
	beganWaiting: boolean;
	released: boolean;
	origin: Element;
}
const questionPresses = new Map<number, QuestionPress>();
let currentClickBlocked: boolean | null = null;
const questionSent = $derived(
	leasedSession.questionSubmissions.get(leasedRequest.id)?.correction === null,
);
let staleHeading = $state<HTMLElement>();

let announcedFor: ServerRequest | null = null;
let focusedFor: ServerRequest | null = null;
const replaced = $derived(
	request !== leasedRequest || session !== leasedSession,
);

$effect(() => {
	if (!holdFocus && !replaced && capturedFor !== leasedRequest) {
		captured = leasedSession.captureOffer(leasedRequest);
		capturedFor = leasedRequest;
		waitingAlert = false;
		blockedText = null;
	}
	if (
		!replaced &&
		captured !== null &&
		capturedFor === leasedRequest &&
		leasedSession.requests.includes(leasedRequest) &&
		leasedSession.decisionHeads.includes(leasedRequest) &&
		!dispatched
	) {
		forcedStale = false;
	}
});

$effect(() => {
	if (
		holdFocus ||
		dispatched ||
		forcedStale ||
		leasedRequest.method !== "item/fileChange/requestApproval"
	) {
		return;
	}
	const pinned = pinnedOffer();
	if (pinned === null) {
		return;
	}
	const offer = leasedSession.captureOffer(leasedRequest);
	if (offer === null) {
		return;
	}
	if (offer.generation !== pinned.generation) {
		captured = null;
		return;
	}
	if (pinned.changes !== null || offer.changes === null) {
		return;
	}
	captured = offer;
});

const pinnedForRequest = $derived(capturedFor === leasedRequest);
const liveOffer = $derived(pinnedForRequest ? captured : null);
const waitingForCapture = $derived(!replaced && capturedFor !== leasedRequest);
const questionWaiting = $derived(
	isQuestionRequest(leasedRequest) && waitingForCapture,
);
const basicQuestionDeferred = $derived(
	questionWaiting &&
		isQuestionRequest(leasedRequest) &&
		leasedRequest.expiresAt === undefined,
);
const isHead = $derived(leasedSession.decisionHeads.includes(leasedRequest));
const unknown = $derived(
	leasedSession.connection === "disconnected" && !dispatched,
);
const stale = $derived(
	replaced ||
		(pinnedForRequest &&
			(forcedStale ||
				(dispatched && !isQuestionRequest(leasedRequest)) ||
				liveOffer === null ||
				liveOffer.request !== leasedRequest ||
				!leasedSession.requests.includes(leasedRequest) ||
				!isHead ||
				leasedSession.connection === "disconnected")),
);
const staleHeadingText = $derived(
	unknown ? "Outcome unknown" : "Already resolved",
);
const staleText = $derived(
	dispatched
		? "This decision was answered and the reply was sent once."
		: unknown
			? "The connection ended before this decision was confirmed. Nothing more will be sent from here."
			: "This decision is no longer available to answer. Nothing was sent from here.",
);

$effect(() => {
	if (!stale || holdFocus || announcedFor === leasedRequest) return;
	announcedFor = leasedRequest;
	onAnnounce?.(`${staleHeadingText}. ${staleText}`);
	if (focusedFor === leasedRequest) return;
	focusedFor = leasedRequest;
	void tick().then(() => staleHeading?.focus());
});

const ownerThread = $derived(
	leasedSession.threads.find((entry) => entry.id === leasedRequest.threadId),
);
const sourceTitle = $derived(
	ownerThread?.title.trim() || ownerThread?.preview.trim() || undefined,
);
const folder = $derived(ownerThread?.cwd ? ownerThread.cwd : null);
const subagent = $derived.by(() => {
	if (leasedRequest.threadId === leasedSession.activeThreadId) return null;
	return sourceTitle ?? leasedRequest.threadId;
});
const headIndex = $derived(leasedSession.decisionHeads.indexOf(leasedRequest));
const position = $derived(headIndex >= 0 ? headIndex + 1 : 0);
const total = $derived(leasedSession.decisionHeads.length);

function grantable(offer: CapturedOffer): boolean {
	const current = offer.request;
	if (isQuestionRequest(current)) return false;
	if (current.method === "item/fileChange/requestApproval") {
		return offer.changes !== null && offer.changes.length > 0;
	}
	return current.detail.trim() !== "";
}

const canGrant = $derived(liveOffer !== null && grantable(liveOffer));

function reportStale(): void {
	forcedStale = true;
}

function goBack(): void {
	currentClickBlocked = null;
	questionPresses.clear();
	onBack();
}

function unavailable(): void {
	waitingAlert = true;
}

function announceQuestion(text: string): void {
	if (capturedFor !== leasedRequest) return;
	onAnnounce?.(text);
}

function pinnedOffer(): CapturedOffer | null {
	if (replaced || capturedFor !== leasedRequest) return null;
	if (
		captured === null ||
		captured.request !== leasedRequest ||
		!leasedSession.requests.includes(leasedRequest) ||
		!leasedSession.decisionHeads.includes(leasedRequest) ||
		leasedSession.connection === "disconnected"
	) {
		return null;
	}
	return captured;
}

function decide(
	candidate: ApprovalRequest,
	decision: ApprovalDecision,
): boolean {
	if (candidate !== leasedRequest || replaced || dispatched) {
		reportStale();
		return false;
	}
	if (capturedFor !== leasedRequest) {
		unavailable();
		return false;
	}
	const offer = pinnedOffer();
	if (offer === null) {
		reportStale();
		return false;
	}
	const positive = decision === "accept" || decision === "acceptForSession";
	if (positive && !grantable(offer)) {
		onAnnounce?.(
			"This decision cannot be accepted because its details are unavailable. Decline or Cancel and interrupt instead.",
		);
		return false;
	}
	blockedText = null;
	if (!leasedSession.respondToOffer(offer, decision)) {
		if (
			leasedSession.requests.includes(leasedRequest) &&
			leasedSession.decisionHeads.includes(leasedRequest)
		) {
			onAnnounce?.(
				"This decision could not be sent. Nothing more was sent from here.",
			);
			return false;
		}
		reportStale();
		return false;
	}
	dispatched = true;
	onDispatched?.(leasedRequest);
	return true;
}

function clickBlockedFor(button: Element, identity: PressIdentity): boolean {
	if (identity === undefined) return false;
	if (typeof identity === "number") {
		const press = questionPresses.get(identity);
		if (press === undefined || press.origin !== button) return true;
		if (waitingForCapture && !press.released) return true;
		questionPresses.delete(identity);
		return press.beganWaiting;
	}
	let matched: [number, QuestionPress] | undefined;
	for (const entry of questionPresses) {
		if (entry[1].origin !== button) continue;
		if (waitingForCapture && !entry[1].released) continue;
		if (matched !== undefined) return true;
		matched = entry;
	}
	if (matched === undefined) return identity === "unidentified";
	questionPresses.delete(matched[0]);
	return matched[1].beganWaiting;
}

function pressBlockedAtSubmit(): boolean {
	const blocked = currentClickBlocked;
	currentClickBlocked = null;
	return blocked ?? false;
}

const questionPressGuard: Attachment<HTMLElement> = (node) => {
	let pendingSpaceFor: QuestionRequest | null = null;
	const heldKind = (
		event: KeyboardEvent,
	): "Enter" | "Escape" | "Space" | null => {
		if (event.key === "Enter") return "Enter";
		if (event.key === "Escape") return "Escape";
		if (
			event.key === " " ||
			event.key === "Spacebar" ||
			event.code === "Space"
		) {
			return "Space";
		}
		return null;
	};
	const actionTarget = (
		event: KeyboardEvent,
		kind: "Enter" | "Escape" | "Space",
	): Element | null => {
		if (!(event.target instanceof Element)) return null;
		const card = event.target.closest(".question-card");
		if (card === null) return null;
		if (kind === "Escape") return event.target;
		const button = event.target.closest("button");
		if (button === null || !card.contains(button)) return null;
		return button;
	};
	const cardButton = (target: EventTarget | null): Element | null => {
		if (!(target instanceof Element)) return null;
		const card = target.closest(".question-card");
		if (card === null) return null;
		const button = target.closest("button");
		if (button === null || !card.contains(button)) return null;
		return button;
	};
	const onPointerDown = (event: PointerEvent): void => {
		if (!isQuestionRequest(leasedRequest)) return;
		const button = cardButton(event.target);
		if (button === null) return;
		questionPresses.delete(event.pointerId);
		questionPresses.set(event.pointerId, {
			beganWaiting: waitingForCapture,
			released: false,
			origin: button,
		});
	};
	const onPointerUp = (event: PointerEvent): void => {
		const press = questionPresses.get(event.pointerId);
		if (press === undefined) return;
		const origin = press.origin;
		const rect = origin.getBoundingClientRect();
		const insideOrigin =
			event.target instanceof Element &&
			origin.contains(event.target) &&
			event.clientX >= rect.left &&
			event.clientX <= rect.right &&
			event.clientY >= rect.top &&
			event.clientY <= rect.bottom;
		if (!insideOrigin) {
			questionPresses.delete(event.pointerId);
			return;
		}
		press.released = true;
	};
	const onPointerCancel = (event: PointerEvent): void => {
		questionPresses.delete(event.pointerId);
	};
	const onClickCapture = (event: MouseEvent): void => {
		if (!isQuestionRequest(leasedRequest)) return;
		const button = cardButton(event.target);
		if (button === null) return;
		currentClickBlocked =
			clickBlockedFor(button, pressIdentity(event)) || waitingForCapture;
	};
	const onClickBubble = (): void => {
		currentClickBlocked = null;
	};
	const onKeyDown = (event: KeyboardEvent): void => {
		if (!isQuestionRequest(leasedRequest)) return;
		if (isImeKey(event)) return;
		const kind = heldKind(event);
		if (kind === null) return;
		if (actionTarget(event, kind) === null) return;
		if (waitingForCapture || event.repeat) {
			if (kind === "Space" && waitingForCapture) {
				pendingSpaceFor = leasedRequest;
			}
			event.preventDefault();
			if (kind === "Escape") event.stopPropagation();
			return;
		}
		if (kind === "Space") pendingSpaceFor = null;
	};
	const onKeyUp = (event: KeyboardEvent): void => {
		if (!isQuestionRequest(leasedRequest)) return;
		if (isImeKey(event)) return;
		const kind = heldKind(event);
		if (kind !== "Space") return;
		if (pendingSpaceFor === null) return;
		const wasPending = pendingSpaceFor === leasedRequest;
		pendingSpaceFor = null;
		if (wasPending && actionTarget(event, "Space") !== null) {
			event.preventDefault();
		}
	};
	node.addEventListener("pointerdown", onPointerDown, true);
	node.addEventListener("pointerup", onPointerUp, true);
	node.addEventListener("pointercancel", onPointerCancel, true);
	node.addEventListener("click", onClickCapture, true);
	const offClickBubble = on(node, "click", onClickBubble);
	node.addEventListener("keydown", onKeyDown, true);
	node.addEventListener("keyup", onKeyUp, true);
	window.addEventListener("pointerup", onPointerUp);
	window.addEventListener("pointercancel", onPointerCancel);
	return () => {
		node.removeEventListener("pointerdown", onPointerDown, true);
		node.removeEventListener("pointerup", onPointerUp, true);
		node.removeEventListener("pointercancel", onPointerCancel, true);
		node.removeEventListener("click", onClickCapture, true);
		offClickBubble();
		node.removeEventListener("keydown", onKeyDown, true);
		node.removeEventListener("keyup", onKeyUp, true);
		window.removeEventListener("pointerup", onPointerUp);
		window.removeEventListener("pointercancel", onPointerCancel);
		questionPresses.clear();
		currentClickBlocked = null;
	};
};

function submitQuestion(
	candidate: QuestionRequest,
	selections: readonly QuestionSelection[] | null,
): void {
	if (questionSent) return;
	if (candidate !== leasedRequest || replaced) {
		reportStale();
		return;
	}
	if (capturedFor !== leasedRequest) {
		unavailable();
		return;
	}
	if (pinnedOffer() === null) {
		reportStale();
		return;
	}
	if (pressBlockedAtSubmit()) {
		blockedText = PRESS_BEFORE_TEXT;
		return;
	}
	if (selections === null) leasedSession.cancelQuestion(candidate);
	else leasedSession.answerQuestion(candidate, selections);
	if (questionSent) dispatched = true;
	blockedText = questionSent
		? null
		: "This reply could not be sent. Try again.";
}
</script>

<section class="decision-host" {@attach questionPressGuard}>
	{#if isQuestionRequest(leasedRequest) || stale}
		<div class="host-head">
			<p class="host-source">
				{sourceTitle ?? "Source unavailable"}
				{#if sourceTitle === undefined}
					<span class="host-source-id">{String(leasedRequest.threadId)}</span>
				{/if}
			</p>
			<button type="button" aria-label="Back to reading" onclick={goBack}>
				Back
			</button>
		</div>
	{/if}
	{#if questionWaiting}
		<p
			class="host-waiting"
			role={waitingAlert ? "alert" : "status"}
			class:alert={waitingAlert}
		>
			{WAITING_TEXT}
		</p>
	{/if}
	{#if blockedText}<p class="host-blocked" role="alert">{blockedText}</p>{/if}
	{#if stale}
		<div class="host-stale">
			<h2 tabindex="-1" bind:this={staleHeading}>{staleHeadingText}</h2>
			<p>{staleText}</p>
		</div>
	{:else if isQuestionRequest(leasedRequest)}
		{#if !basicQuestionDeferred}
			<QuestionCard
				request={leasedRequest}
				draft={leasedSession.questionDrafts.get(leasedRequest.id)}
				{basicAnswers}
				{holdFocus}
				{position}
				{total}
				{subagent}
				submission={leasedSession.questionSubmissions.get(leasedRequest.id) ?? null}
				onSubmit={submitQuestion}
				onDismiss={(candidate) => submitQuestion(candidate, null)}
				onAnnounce={announceQuestion}
			/>
		{/if}
	{:else}
		<ApprovalCard
			request={leasedRequest}
			changes={liveOffer?.changes ?? []}
			{position}
			{total}
			{subagent}
			{...(sourceTitle !== undefined ? { sourceTitle } : {})}
			{folder}
			{canGrant}
			pendingCapture={capturedFor !== leasedRequest}
			onBack={goBack}
			onStale={reportStale}
			{holdFocus}
			onDecision={decide}
		/>
	{/if}
</section>

<style>
	.decision-host {
		display: flex;
		flex: 1 1 auto;
		box-sizing: border-box;
		width: 100%;
		height: 100%;
		max-width: 100%;
		max-height: 100%;
		min-width: 0;
		min-height: 0;
		flex-direction: column;
		overflow: hidden;
	}

	.host-head {
		display: flex;
		flex: none;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-4) 0;
	}

	.host-source {
		flex: 1 1 auto;
		min-width: 0;
		margin: 0;
		overflow-wrap: anywhere;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.host-source-id {
		margin-inline-start: var(--space-2);
		font-family: var(--face-mono);
		font-size: var(--size-caption);
	}

	.host-blocked {
		flex: none;
		margin: var(--space-2) var(--space-4) 0;
		color: var(--warning-text);
		font-size: var(--size-small);
		overflow-wrap: anywhere;
	}

	.host-waiting {
		flex: none;
		margin: var(--space-2) var(--space-4) 0;
		color: var(--dim);
		font-size: var(--size-small);
		overflow-wrap: anywhere;
	}

	.host-waiting.alert {
		color: var(--warning-text);
		font-weight: var(--weight-strong);
	}

	.host-stale {
		min-width: 0;
		margin: var(--space-4);
		overflow-y: auto;
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		background: var(--surface);
		padding: var(--space-6);
		color: var(--text);
	}

	.host-stale h2 {
		margin: 0;
		overflow-wrap: anywhere;
		font-family: var(--face-title);
		font-size: var(--size-heading);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-title);
		line-height: var(--leading-question);
	}

	.host-stale p {
		margin: var(--space-3) 0 0;
		font-size: var(--size-body);
		line-height: var(--leading-body);
		overflow-wrap: anywhere;
	}
</style>
