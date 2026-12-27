import type {
	AppNotification,
	EditReview,
	FileChange,
	RequestId,
	ServerRequest,
	ThreadDetail,
	ThreadSummary,
	ThreadTurnOutcomes,
	TranscriptItem,
	TranscriptState,
	TurnStatus,
} from "./types";
import { isPrivateAsk, isToolItem, type ToolItem } from "./verbosity";

export type KnownChildThreads = Readonly<Record<string, readonly string[]>>;

const emptySettled: ReadonlySet<string> = new Set();
const settledTurns = new WeakMap<TranscriptState, ReadonlySet<string>>();

export function settledTurnIds(state: TranscriptState): ReadonlySet<string> {
	const recorded = settledTurns.get(state);
	if (recorded !== undefined) return recorded;
	const inferred = new Set<string>();
	if (
		state.turnId !== null &&
		state.turnStatus !== null &&
		state.turnStatus !== "inProgress"
	) {
		inferred.add(state.turnId);
	}
	if (
		state.lastOutcomeTurnId !== null &&
		state.lastOutcomeTurnId !== state.turnId
	) {
		inferred.add(state.lastOutcomeTurnId);
	}
	return inferred.size > 0 ? inferred : emptySettled;
}

function withSettled(
	state: TranscriptState,
	settled: ReadonlySet<string>,
): TranscriptState {
	settledTurns.set(state, settled);
	return state;
}

export function inheritSettledTurns(
	previous: TranscriptState,
	next: TranscriptState,
): TranscriptState {
	if (settledTurns.has(next)) return next;
	const settled = settledTurns.get(previous);
	if (settled !== undefined) settledTurns.set(next, settled);
	return next;
}

function addSettled(
	settled: ReadonlySet<string>,
	turnId: string | null,
): ReadonlySet<string> {
	if (turnId === null || settled.has(turnId)) return settled;
	const next = new Set(settled);
	next.add(turnId);
	return next;
}

export function appendThreadPage(
	current: readonly ThreadSummary[],
	page: readonly ThreadSummary[],
): readonly ThreadSummary[] {
	const seen = new Set(current.map((thread) => thread.id));
	const threads = [...current];
	for (const thread of page) {
		if (seen.has(thread.id)) continue;
		seen.add(thread.id);
		threads.push(thread);
	}
	return threads;
}

export function recordChildThread(
	known: KnownChildThreads,
	threadId: string,
	childId: string,
): KnownChildThreads {
	const existing: readonly string[] = known[threadId] ?? [];
	if (existing.includes(childId)) {
		return known;
	}
	return { ...known, [threadId]: [...existing, childId] };
}

export function emptyTranscript(threadId: string | null): TranscriptState {
	return withSettled(
		{
			threadId,
			turnId: null,
			turnStatus: null,
			items: [],
			itemIndex: new Map(),
			error: null,
			plan: null,
			childThreadIds: [],
			turnStartedAtMs: null,
			turnReview: null,
			consecutiveVerificationFailures: 0,
			lastTurnVerified: false,
			lastOutcomeTurnId: null,
		},
		emptySettled,
	);
}

function hasFailedCommand(
	items: readonly TranscriptItem[],
	turnId: string,
): boolean {
	return items.some(
		(entry) =>
			entry.turnId === turnId &&
			entry.kind === "commandExecution" &&
			(entry.status === "failed" ||
				(entry.exitCode !== null && entry.exitCode !== 0)),
	);
}

function hasPassedCommand(
	items: readonly TranscriptItem[],
	turnId: string,
): boolean {
	return items.some(
		(entry) =>
			entry.turnId === turnId &&
			entry.kind === "commandExecution" &&
			entry.status === "completed" &&
			entry.exitCode === 0,
	);
}

function reviewFailed(review: EditReview | null): boolean {
	return review?.verdict === "error" || review?.verdict === "flagged";
}

interface TurnVerificationOutcome {
	readonly consecutiveVerificationFailures: number;
	readonly lastTurnVerified: boolean;
	readonly lastOutcomeTurnId: string | null;
}

function applyTurnOutcome(
	state: Pick<
		TranscriptState,
		| "items"
		| "consecutiveVerificationFailures"
		| "lastTurnVerified"
		| "lastOutcomeTurnId"
	>,
	turnId: string,
	status: TurnStatus,
	review: EditReview | null,
): TurnVerificationOutcome {
	if (status === "inProgress") {
		return {
			consecutiveVerificationFailures: state.consecutiveVerificationFailures,
			lastTurnVerified: false,
			lastOutcomeTurnId: state.lastOutcomeTurnId,
		};
	}
	if (status === "interrupted") {
		return {
			consecutiveVerificationFailures: state.consecutiveVerificationFailures,
			lastTurnVerified: false,
			lastOutcomeTurnId: turnId,
		};
	}
	const alreadyCounted = state.lastOutcomeTurnId === turnId;
	if (
		status === "failed" ||
		hasFailedCommand(state.items, turnId) ||
		reviewFailed(review)
	) {
		return {
			consecutiveVerificationFailures: alreadyCounted
				? state.consecutiveVerificationFailures
				: state.consecutiveVerificationFailures + 1,
			lastTurnVerified: false,
			lastOutcomeTurnId: turnId,
		};
	}
	return {
		consecutiveVerificationFailures: 0,
		lastTurnVerified:
			hasPassedCommand(state.items, turnId) || review?.verdict === "clean",
		lastOutcomeTurnId: turnId,
	};
}

export function transcriptForThread(
	thread: ThreadDetail,
	knownChildren: KnownChildThreads = {},
): TranscriptState {
	const items: TranscriptItem[] = [];
	let turnId: string | null = null;
	let turnStatus: TurnStatus | null = null;
	let error: string | null = null;
	let turnStartedAtMs: number | null = null;
	let outcome: TurnVerificationOutcome = {
		consecutiveVerificationFailures: 0,
		lastTurnVerified: false,
		lastOutcomeTurnId: null,
	};
	const settled = new Set<string>();
	const lastTurnIndex = thread.turns.length - 1;
	for (let index = 0; index < thread.turns.length; index += 1) {
		const turn = thread.turns[index];
		if (turn === undefined) continue;
		if (index < lastTurnIndex || turn.status !== "inProgress") {
			settled.add(turn.id);
		}
		turnId = turn.id;
		turnStatus = turn.status;
		turnStartedAtMs = turn.startedAtMs ?? null;
		error = turn.error;
		const placed: TranscriptItem[] = [];
		let compacted = false;
		for (const item of turn.items) {
			const entry = placedItem(item, turn.id);
			if (entry.kind === "contextCompaction") compacted = true;
			items.push(entry);
			placed.push(entry);
		}
		if (compacted) {
			outcome = {
				consecutiveVerificationFailures: 0,
				lastTurnVerified: false,
				lastOutcomeTurnId: turn.id,
			};
			continue;
		}
		outcome = applyTurnOutcome(
			{ ...outcome, items: placed },
			turn.id,
			turn.status,
			null,
		);
	}
	const preserved: readonly string[] = knownChildren[thread.summary.id] ?? [];
	return withSettled(
		{
			threadId: thread.summary.id,
			turnId,
			turnStatus,
			items,
			itemIndex: buildItemIndex(items),
			error,
			plan: null,
			childThreadIds: [...preserved],
			turnStartedAtMs,
			turnReview: null,
			...outcome,
		},
		settled.size > 0 ? settled : emptySettled,
	);
}

function buildItemIndex(
	items: readonly TranscriptItem[],
): ReadonlyMap<string, number> {
	const map = new Map<string, number>();
	for (let i = 0; i < items.length; i += 1) {
		const entry = items[i];
		if (entry !== undefined) {
			map.set(itemKey(entry.turnId, entry.id), i);
		}
	}
	return map;
}

function resolveItemIndex(
	state: TranscriptState,
	id: string,
	turnId: string | undefined,
): { readonly index: number; readonly indexMap: ReadonlyMap<string, number> } {
	const key = itemKey(turnId, id);
	const cached = state.itemIndex;
	if (cached !== undefined && (cached.size > 0 || state.items.length === 0)) {
		const found = cached.get(key);
		if (found === undefined) {
			if (cached.size === state.items.length) {
				return { index: -1, indexMap: cached };
			}
		} else {
			const entry = state.items[found];
			if (entry !== undefined && entry.id === id && entry.turnId === turnId) {
				return { index: found, indexMap: cached };
			}
		}
	}
	const rebuilt = buildItemIndex(state.items);
	return { index: rebuilt.get(key) ?? -1, indexMap: rebuilt };
}

type CommandItem = Extract<TranscriptItem, { kind: "commandExecution" }>;

const liveOutputBytes = 64 * 1024;

function lastScalarBytes(text: string, end: number): number {
	const unit = text.charCodeAt(end - 1);
	if (unit < 128) return 1;
	if (unit < 2048) return 2;
	if (
		end >= 2 &&
		unit >= 0xdc00 &&
		unit <= 0xdfff &&
		(text.codePointAt(end - 2) ?? 0) > 0xffff
	)
		return 4;
	return 3;
}

function tailStart(text: string): number {
	if (text.length * 3 <= liveOutputBytes) return 0;
	const start = Math.max(0, text.length - liveOutputBytes);
	if (!/\P{ASCII}/u.test(text.slice(start))) return start;
	let remaining = liveOutputBytes;
	let cursor = text.length;
	while (cursor > start) {
		const size = lastScalarBytes(text, cursor);
		if (size > remaining) break;
		remaining -= size;
		cursor -= size === 4 ? 2 : 1;
	}
	return cursor;
}

function liveCommand(item: CommandItem, output: string): CommandItem {
	const start = tailStart(output);
	if (start)
		return { ...item, output: output.slice(start), outputTruncated: true };
	return { ...item, output };
}

function placedItem(item: TranscriptItem, turnId: string): TranscriptItem {
	if (isPrivateAsk(item)) {
		return {
			kind: item.kind,
			id: item.id,
			turnId,
			name: item.name,
			status: item.status,
			durationMs: null,
			arguments: null,
			output: "",
		};
	}
	if (
		item.kind === "commandExecution" &&
		item.status === "inProgress" &&
		item.output.length * 3 > liveOutputBytes
	) {
		return liveCommand({ ...item, turnId }, item.output);
	}
	return { ...item, turnId };
}

function sameThread(state: TranscriptState, threadId: string): boolean {
	return state.threadId !== null && state.threadId === threadId;
}

function turnStart(state: TranscriptState, turnId: string): number | null {
	return state.turnId === turnId ? state.turnStartedAtMs : null;
}

function mergeCommandStart(
	existing: CommandItem,
	started: CommandItem,
): CommandItem {
	if (existing.outputTruncated)
		return { ...started, output: existing.output, outputTruncated: true };
	if (started.output.startsWith(existing.output)) return started;
	if (existing.output.startsWith(started.output))
		return { ...started, output: existing.output };
	return liveCommand(started, started.output + existing.output);
}

function mergeStartedItem(
	existing: TranscriptItem,
	started: TranscriptItem,
): TranscriptItem {
	if (
		((existing.kind === "agentMessage" && started.kind === "agentMessage") ||
			(existing.kind === "reasoning" && started.kind === "reasoning")) &&
		!existing.complete
	) {
		return { ...started, text: started.text + existing.text };
	}
	if (
		existing.kind === "commandExecution" &&
		started.kind === "commandExecution"
	)
		return mergeCommandStart(existing, started);
	return started;
}

function finishedStream(item: TranscriptItem): boolean {
	if (isToolItem(item)) return item.status !== "inProgress";
	return (
		(item.kind === "agentMessage" || item.kind === "reasoning") && item.complete
	);
}

const occurrences = new WeakMap<TranscriptItem, symbol>();

export function itemOccurrence(item: TranscriptItem): symbol {
	const known = occurrences.get(item);
	if (known !== undefined) return known;
	const token = Symbol();
	occurrences.set(item, token);
	return token;
}

function updateItem(
	state: TranscriptState,
	item: TranscriptItem,
	event: "itemStarted" | "itemCompleted",
): Pick<TranscriptState, "items" | "itemIndex"> | null {
	const { index, indexMap } = resolveItemIndex(state, item.id, item.turnId);
	if (index < 0) {
		const nextMap = new Map(indexMap);
		nextMap.set(itemKey(item.turnId, item.id), state.items.length);
		return { items: [...state.items, item], itemIndex: nextMap };
	}
	const existing = state.items[index];
	if (existing === undefined || finishedStream(existing)) return null;
	const updated =
		event === "itemStarted" ? mergeStartedItem(existing, item) : item;
	if (existing.kind === updated.kind)
		occurrences.set(updated, itemOccurrence(existing));
	return { items: state.items.with(index, updated), itemIndex: indexMap };
}

function appendDelta(
	item: TranscriptItem,
	channel: "agent" | "reasoning" | "command",
	delta: string,
): TranscriptItem {
	if (channel === "command" && item.kind === "commandExecution") {
		return liveCommand(item, item.output + delta);
	}
	if (channel === "agent" && item.kind === "agentMessage") {
		return { ...item, text: item.text + delta };
	}
	if (channel === "reasoning" && item.kind === "reasoning") {
		return { ...item, text: item.text + delta };
	}
	return item;
}

function placeholder(
	channel: "agent" | "reasoning" | "command",
	itemId: string,
	delta: string,
): TranscriptItem {
	if (channel === "command") {
		return {
			id: itemId,
			kind: "commandExecution",
			durationMs: null,
			command: "",
			output: delta,
			status: "inProgress",
			exitCode: null,
		};
	}
	if (channel === "reasoning") {
		return { id: itemId, kind: "reasoning", text: delta, complete: false };
	}
	return { id: itemId, kind: "agentMessage", text: delta, complete: false };
}

type Items = readonly TranscriptItem[];
const streamBases = new WeakMap<Items, Items>();

export function streamBase(items: Items): Items {
	return streamBases.get(items) ?? items;
}

function replaceDelta(
	items: Items,
	index: number,
	item: TranscriptItem,
): Items {
	if (
		index !== items.length - 1 ||
		!Object.isExtensible(items) ||
		(item.kind === "commandExecution" && item.status === "completed")
	) {
		return items.with(index, item);
	}
	const base = streamBase(items);
	const slot = String(index);
	const snapshot = new Proxy(base, {
		getOwnPropertyDescriptor(target, key) {
			const descriptor = Reflect.getOwnPropertyDescriptor(target, key);
			return key === slot ? { ...descriptor, value: item } : descriptor;
		},
		get(target, key, receiver) {
			return key === slot ? item : Reflect.get(target, key, receiver);
		},
	});
	streamBases.set(snapshot, base);
	return snapshot;
}

function applyDelta(
	state: TranscriptState,
	notification: Extract<AppNotification, { type: "delta" }>,
): TranscriptState {
	const { index, indexMap } = resolveItemIndex(
		state,
		notification.itemId,
		notification.turnId,
	);
	if (index < 0) {
		const nextMap = new Map(indexMap);
		nextMap.set(
			itemKey(notification.turnId, notification.itemId),
			state.items.length,
		);
		return {
			...state,
			items: [
				...state.items,
				placedItem(
					placeholder(
						notification.channel,
						notification.itemId,
						notification.delta,
					),
					notification.turnId,
				),
			],
			itemIndex: nextMap,
		};
	}
	const current = state.items[index];
	if (current === undefined || finishedStream(current)) {
		return state;
	}
	const updated = appendDelta(
		current,
		notification.channel,
		notification.delta,
	);
	if (updated === current) return state;
	occurrences.set(updated, itemOccurrence(current));
	const next = replaceDelta(state.items, index, updated);
	return { ...state, items: next, itemIndex: indexMap };
}

function withToolReview(
	state: TranscriptState,
	itemId: string,
	turnId: string,
	review: EditReview,
): TranscriptState {
	const { index, indexMap } = resolveItemIndex(state, itemId, turnId);
	const current = state.items[index];
	if (current?.kind !== "fileChange") {
		return state;
	}
	const updated = { ...current, review };
	occurrences.set(updated, itemOccurrence(current));
	return {
		...state,
		items: state.items.with(index, updated),
		itemIndex: indexMap,
	};
}

const UUID_V7_RE =
	/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const NUMBERED_TURN_RE = /^(.*?)(\d+)$/;

export function isOlderUnseenTurnId(
	candidate: string,
	active: string,
): boolean {
	if (UUID_V7_RE.test(candidate) && UUID_V7_RE.test(active)) {
		return (
			candidate.slice(0, 13).toLowerCase() < active.slice(0, 13).toLowerCase()
		);
	}
	const left = NUMBERED_TURN_RE.exec(candidate);
	const right = NUMBERED_TURN_RE.exec(active);
	if (left !== null && right !== null && left[1] === right[1]) {
		return Number(left[2]) < Number(right[2]);
	}
	return false;
}

export function reduceNotification(
	state: TranscriptState,
	notification: AppNotification,
): TranscriptState {
	const settled = settledTurnIds(state);
	switch (notification.type) {
		case "threadStarted": {
			if (
				state.threadId !== null &&
				notification.thread.summary.id !== state.threadId
			) {
				return state;
			}
			const rebuilt = transcriptForThread(notification.thread);
			if (state.threadId !== null && state.threadId === rebuilt.threadId) {
				return withSettled(
					{ ...rebuilt, childThreadIds: [...state.childThreadIds] },
					settledTurnIds(rebuilt),
				);
			}
			return rebuilt;
		}
		case "threadStatus":
		case "threadName":
		case "advisorNote":
		case "requestResolved":
		case "threadWarning":
		case "requestWarning":
			return state;
		case "childSpawned": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			if (state.childThreadIds.includes(notification.childId)) {
				return state;
			}
			return withSettled(
				{
					...state,
					childThreadIds: [...state.childThreadIds, notification.childId],
				},
				settled,
			);
		}
		case "plan": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			if (
				settled.has(notification.turnId) &&
				state.turnId !== null &&
				state.turnId !== notification.turnId
			) {
				return state;
			}
			const { turnId, explanation, steps } = notification;
			return withSettled(
				{ ...state, plan: { turnId, explanation, steps } },
				settled,
			);
		}
		case "turnStarted": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			if (
				settled.has(notification.turn.id) ||
				(state.turnId === notification.turn.id &&
					state.turnStatus !== null &&
					state.turnStatus !== "inProgress")
			) {
				return state;
			}
			let nextSettled =
				state.turnId !== null && state.turnId !== notification.turn.id
					? addSettled(settled, state.turnId)
					: settled;
			if (notification.turn.status !== "inProgress") {
				nextSettled = addSettled(nextSettled, notification.turn.id);
			}
			return withSettled(
				{
					...state,
					turnId: notification.turn.id,
					turnStatus: notification.turn.status,
					error: notification.turn.error,
					plan: state.plan?.turnId === notification.turn.id ? state.plan : null,
					turnStartedAtMs:
						notification.turn.startedAtMs ??
						turnStart(state, notification.turn.id),
					turnReview:
						state.turnId === notification.turn.id ? state.turnReview : null,
					lastTurnVerified:
						notification.turn.status === "inProgress"
							? false
							: state.lastTurnVerified,
				},
				nextSettled,
			);
		}
		case "turnCompleted": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			if (
				settled.has(notification.turn.id) ||
				(state.turnStatus === "inProgress" &&
					state.turnId !== null &&
					state.turnId !== notification.turn.id &&
					isOlderUnseenTurnId(notification.turn.id, state.turnId))
			) {
				return state;
			}
			const review =
				state.turnId === notification.turn.id ? state.turnReview : null;
			const outcome = applyTurnOutcome(
				state,
				notification.turn.id,
				notification.turn.status,
				review,
			);
			let nextSettled =
				state.turnId !== null && state.turnId !== notification.turn.id
					? addSettled(settled, state.turnId)
					: settled;
			if (notification.turn.status !== "inProgress") {
				nextSettled = addSettled(nextSettled, notification.turn.id);
			}
			return withSettled(
				{
					...state,
					turnId: notification.turn.id,
					turnStatus: notification.turn.status,
					error: notification.turn.error,
					plan: state.plan?.turnId === notification.turn.id ? state.plan : null,
					turnStartedAtMs:
						notification.turn.startedAtMs ??
						turnStart(state, notification.turn.id),
					...outcome,
				},
				nextSettled,
			);
		}
		case "itemStarted":
		case "itemCompleted": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			const compacted = notification.item.kind === "contextCompaction";
			const updated = updateItem(
				state,
				placedItem(notification.item, notification.turnId),
				notification.type,
			);
			if (updated === null) return state;
			const keepActive =
				settled.has(notification.turnId) &&
				state.turnId !== null &&
				state.turnId !== notification.turnId;
			const nextTurnId = keepActive ? state.turnId : notification.turnId;
			const nextSettled =
				!keepActive &&
				state.turnId !== null &&
				state.turnId !== notification.turnId
					? addSettled(settled, state.turnId)
					: settled;
			return withSettled(
				{
					...state,
					...updated,
					turnId: nextTurnId,
					turnStartedAtMs: keepActive
						? state.turnStartedAtMs
						: turnStart(state, notification.turnId),
					consecutiveVerificationFailures: compacted
						? 0
						: state.consecutiveVerificationFailures,
					lastTurnVerified: compacted ? false : state.lastTurnVerified,
				},
				nextSettled,
			);
		}
		case "delta": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			const updated = applyDelta(state, notification);
			if (updated === state) return state;
			const keepActive =
				settled.has(notification.turnId) &&
				state.turnId !== null &&
				state.turnId !== notification.turnId;
			const nextTurnId = keepActive ? state.turnId : notification.turnId;
			const nextSettled =
				!keepActive &&
				state.turnId !== null &&
				state.turnId !== notification.turnId
					? addSettled(settled, state.turnId)
					: settled;
			return withSettled(
				{
					...updated,
					turnId: nextTurnId,
					turnStartedAtMs: keepActive
						? state.turnStartedAtMs
						: turnStart(state, notification.turnId),
				},
				nextSettled,
			);
		}
		case "error": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			if (
				settled.has(notification.turnId) &&
				state.turnId !== null &&
				state.turnId !== notification.turnId
			) {
				return state;
			}
			const nextSettled =
				state.turnId !== null && state.turnId !== notification.turnId
					? addSettled(settled, state.turnId)
					: settled;
			const outcome = notification.willRetry
				? {
						consecutiveVerificationFailures:
							state.consecutiveVerificationFailures,
						lastTurnVerified: state.lastTurnVerified,
						lastOutcomeTurnId: state.lastOutcomeTurnId,
					}
				: applyTurnOutcome(
						state,
						notification.turnId,
						"failed",
						state.turnReview,
					);
			return withSettled(
				{
					...state,
					turnId: notification.turnId,
					turnStartedAtMs: turnStart(state, notification.turnId),
					turnStatus: notification.willRetry ? state.turnStatus : "failed",
					error: notification.message,
					...outcome,
				},
				nextSettled,
			);
		}
		case "toolJudged": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			const updated = withToolReview(
				state,
				notification.itemId,
				notification.turnId,
				notification.review,
			);
			return updated === state ? state : withSettled(updated, settled);
		}
		case "turnJudged": {
			if (
				!sameThread(state, notification.threadId) ||
				notification.turnId !== state.turnId
			) {
				return state;
			}
			const base: TranscriptState = {
				...state,
				turnReview: notification.review,
			};
			if (state.turnStatus !== "completed") {
				return withSettled(base, settled);
			}
			const failed =
				hasFailedCommand(state.items, notification.turnId) ||
				reviewFailed(notification.review);
			if (failed) {
				const alreadyFailed =
					hasFailedCommand(state.items, notification.turnId) ||
					reviewFailed(state.turnReview);
				return withSettled(
					{
						...base,
						consecutiveVerificationFailures: alreadyFailed
							? state.consecutiveVerificationFailures
							: state.consecutiveVerificationFailures + 1,
						lastTurnVerified: false,
						lastOutcomeTurnId: notification.turnId,
					},
					settled,
				);
			}
			return withSettled(
				{
					...base,
					consecutiveVerificationFailures: 0,
					lastTurnVerified:
						hasPassedCommand(state.items, notification.turnId) ||
						notification.review.verdict === "clean",
					lastOutcomeTurnId: notification.turnId,
				},
				settled,
			);
		}
		case "documentPatch":
		case "documentSnapshot":
		case "documentFragment":
			return state;
		default:
			return state;
	}
}

interface OpenThreadState {
	readonly transcript: TranscriptState;
	readonly knownChildren: KnownChildThreads;
	readonly activeThreadId: string | null;
}

interface OpenThreadUpdate {
	readonly transcript: TranscriptState;
	readonly knownChildren: KnownChildThreads;
	readonly sendFollowup: boolean;
}

export function applyOpenThreadNotification(
	state: OpenThreadState,
	notification: AppNotification,
): OpenThreadUpdate {
	const previouslySettled = settledTurnIds(state.transcript);
	const transcript = reduceNotification(state.transcript, notification);
	const knownChildren =
		notification.type === "childSpawned"
			? recordChildThread(
					state.knownChildren,
					notification.threadId,
					notification.childId,
				)
			: state.knownChildren;
	const sendFollowup =
		notification.type === "turnCompleted" &&
		notification.threadId === state.activeThreadId &&
		notification.turn.status === "completed" &&
		transcript !== state.transcript &&
		!previouslySettled.has(notification.turn.id) &&
		transcript.turnId === notification.turn.id &&
		transcript.turnStatus === "completed";
	return { transcript, knownChildren, sendFollowup };
}

export interface SnapshotMergeResult {
	readonly transcript: TranscriptState;
	readonly sendFollowup: boolean;
}

function unseenDeltaSuffix(
	snapshotText: string,
	deltas: readonly string[],
): string {
	const text = deltas.join("");
	if (text.startsWith(snapshotText)) return text.slice(snapshotText.length);
	let end = text.length;
	for (let index = deltas.length - 1; index >= 0; index -= 1) {
		if (
			end <= snapshotText.length &&
			snapshotText.endsWith(text.slice(0, end))
		) {
			return text.slice(end);
		}
		end -= deltas[index]?.length ?? 0;
	}
	return text;
}

function reconcileStreamingItem(
	snapshotItem: TranscriptItem,
	liveItem: TranscriptItem,
	sawStart: boolean,
	deltas: readonly string[],
): TranscriptItem {
	if (finishedStream(snapshotItem)) return snapshotItem;
	if (finishedStream(liveItem)) return liveItem;
	if (
		(snapshotItem.kind === "agentMessage" &&
			liveItem.kind === "agentMessage") ||
		(snapshotItem.kind === "reasoning" && liveItem.kind === "reasoning")
	) {
		if (sawStart) {
			return snapshotItem.text.length > liveItem.text.length &&
				snapshotItem.text.startsWith(liveItem.text)
				? snapshotItem
				: liveItem;
		}
		if (deltas.length === 0) return snapshotItem;
		const suffix = unseenDeltaSuffix(snapshotItem.text, deltas);
		return suffix === ""
			? snapshotItem
			: { ...snapshotItem, text: snapshotItem.text + suffix };
	}
	if (
		snapshotItem.kind === "commandExecution" &&
		liveItem.kind === "commandExecution"
	) {
		if (sawStart) {
			return snapshotItem.output.length > liveItem.output.length &&
				snapshotItem.output.startsWith(liveItem.output)
				? snapshotItem
				: liveItem;
		}
		if (deltas.length === 0) return snapshotItem;
		const suffix = unseenDeltaSuffix(snapshotItem.output, deltas);
		return suffix === ""
			? snapshotItem
			: liveCommand(snapshotItem, snapshotItem.output + suffix);
	}
	return liveItem;
}

export function mergeTranscriptSnapshot(
	snapshot: TranscriptState,
	notifications: readonly AppNotification[],
	alreadySettled: ReadonlySet<string> = emptySettled,
): SnapshotMergeResult {
	if (notifications.length === 0 || snapshot.threadId === null) {
		return { transcript: snapshot, sendFollowup: false };
	}
	const startedKeys = new Set<string>();
	const deltasByKey = new Map<string, string[]>();
	let live = emptyTranscript(snapshot.threadId);
	for (const notification of notifications) {
		live = reduceNotification(live, notification);
		if (notification.type === "itemStarted") {
			startedKeys.add(itemKey(notification.turnId, notification.item.id));
		} else if (notification.type === "delta") {
			const key = itemKey(notification.turnId, notification.itemId);
			const bucket = deltasByKey.get(key);
			if (bucket === undefined) {
				deltasByKey.set(key, [notification.delta]);
			} else {
				bucket.push(notification.delta);
			}
		}
	}
	const liveByKey = new Map<string, TranscriptItem>();
	for (const item of live.items) {
		liveByKey.set(itemKey(item.turnId, item.id), item);
	}
	const reconciledKeys = new Set<string>();
	let mergedItems: TranscriptItem[] | null = null;
	for (let index = 0; index < snapshot.items.length; index += 1) {
		const entry = snapshot.items[index];
		if (entry === undefined) continue;
		const key = itemKey(entry.turnId, entry.id);
		const liveEntry = liveByKey.get(key);
		if (liveEntry === undefined) continue;
		reconciledKeys.add(key);
		const reconciled = reconcileStreamingItem(
			entry,
			liveEntry,
			startedKeys.has(key),
			deltasByKey.get(key) ?? [],
		);
		if (reconciled !== entry) {
			mergedItems ??= snapshot.items.slice();
			if (entry.kind === reconciled.kind) {
				occurrences.set(reconciled, itemOccurrence(entry));
			}
			mergedItems[index] = reconciled;
		}
	}
	let current =
		mergedItems === null
			? snapshot
			: withSettled(
					{
						...snapshot,
						items: mergedItems,
						itemIndex: buildItemIndex(mergedItems),
					},
					settledTurnIds(snapshot),
				);
	let completedTurnId: string | null = null;
	for (const notification of notifications) {
		if (
			notification.type === "itemStarted" ||
			notification.type === "itemCompleted"
		) {
			const key = itemKey(notification.turnId, notification.item.id);
			if (reconciledKeys.has(key)) continue;
		} else if (notification.type === "delta") {
			const key = itemKey(notification.turnId, notification.itemId);
			if (reconciledKeys.has(key)) continue;
		}
		const beforeSettled = settledTurnIds(current);
		if (
			notification.type === "error" &&
			beforeSettled.has(notification.turnId)
		) {
			continue;
		}
		const next = reduceNotification(current, notification);
		if (
			notification.type === "turnCompleted" &&
			notification.threadId === snapshot.threadId &&
			notification.turn.status === "completed" &&
			next !== current &&
			!beforeSettled.has(notification.turn.id) &&
			!alreadySettled.has(notification.turn.id)
		) {
			completedTurnId = notification.turn.id;
		}
		current = next;
	}
	if (alreadySettled.size > 0) {
		let combined = settledTurnIds(current);
		for (const turnId of alreadySettled) {
			combined = addSettled(combined, turnId);
		}
		current = withSettled(current, combined);
	}
	return {
		transcript: current,
		sendFollowup:
			completedTurnId !== null &&
			current.turnId === completedTurnId &&
			current.turnStatus === "completed",
	};
}

export function itemKey(turnId: string | undefined, itemId: string): string {
	return JSON.stringify([turnId ?? null, itemId]);
}

export type PatchChanges = Readonly<
	Record<
		string,
		Readonly<Record<string, Readonly<Record<string, readonly FileChange[]>>>>
	>
>;

export function recordPatchChanges(
	patches: PatchChanges,
	threadId: string,
	turnId: string,
	itemId: string,
	changes: readonly FileChange[],
): PatchChanges {
	const byTurn = Object.hasOwn(patches, threadId)
		? patches[threadId]
		: undefined;
	const byItem =
		byTurn !== undefined && Object.hasOwn(byTurn, turnId)
			? byTurn[turnId]
			: undefined;
	return {
		...patches,
		[threadId]: {
			...(byTurn ?? {}),
			[turnId]: { ...(byItem ?? {}), [itemId]: changes },
		},
	};
}

export function patchChangesFor(
	patches: PatchChanges,
	threadId: string,
	turnId: string,
	itemId: string,
): readonly FileChange[] | null {
	if (!Object.hasOwn(patches, threadId)) return null;
	const byTurn = patches[threadId];
	if (byTurn === undefined || !Object.hasOwn(byTurn, turnId)) return null;
	const byItem = byTurn[turnId];
	if (byItem === undefined || !Object.hasOwn(byItem, itemId)) return null;
	return byItem[itemId] ?? null;
}

export function forgetPatchChanges(
	patches: PatchChanges,
	request: ServerRequest,
): PatchChanges {
	if (
		patchChangesFor(
			patches,
			request.threadId,
			request.turnId,
			request.itemId,
		) === null
	) {
		return patches;
	}
	const byTurn: Readonly<
		Record<string, Readonly<Record<string, readonly FileChange[]>>>
	> = patches[request.threadId] ?? {};
	const byItem: Readonly<Record<string, readonly FileChange[]>> =
		byTurn[request.turnId] ?? {};
	const keptByItem = Object.fromEntries(
		Object.entries(byItem).filter(([itemId]) => itemId !== request.itemId),
	);
	if (Object.keys(keptByItem).length === 0) {
		const keptByTurn = Object.fromEntries(
			Object.entries(byTurn).filter(([turnId]) => turnId !== request.turnId),
		);
		return { ...patches, [request.threadId]: keptByTurn };
	}
	return {
		...patches,
		[request.threadId]: { ...byTurn, [request.turnId]: keptByItem },
	};
}

export function keepPendingPatchChanges(
	patches: PatchChanges,
	requests: readonly ServerRequest[],
): PatchChanges {
	let kept: PatchChanges = {};
	for (const request of requests) {
		const changes = patchChangesFor(
			patches,
			request.threadId,
			request.turnId,
			request.itemId,
		);
		if (changes !== null) {
			kept = recordPatchChanges(
				kept,
				request.threadId,
				request.turnId,
				request.itemId,
				changes,
			);
		}
	}
	return kept;
}

function isOpenRequest(
	threadId: string | null,
	childThreadIds: readonly string[],
	entryThreadId: string,
): boolean {
	return (
		threadId !== null &&
		(entryThreadId === threadId || childThreadIds.includes(entryThreadId))
	);
}

function threadRoot(
	threadId: string,
	firstParent: ReadonlyMap<string, string>,
	resolvedRoots: Map<string, string>,
): string {
	const cachedRoot = resolvedRoots.get(threadId);
	if (cachedRoot !== undefined) {
		return cachedRoot;
	}
	const path: string[] = [];
	const positions = new Map<string, number>();
	let current = threadId;
	let root = threadId;
	for (;;) {
		const cycleStart = positions.get(current);
		if (cycleStart !== undefined) {
			root = current;
			for (let index = cycleStart; index < path.length; index += 1) {
				const node = path[index];
				if (node !== undefined && node < root) root = node;
			}
			break;
		}
		const memoized = resolvedRoots.get(current);
		if (memoized !== undefined) {
			root = memoized;
			break;
		}
		positions.set(current, path.length);
		path.push(current);
		const parent = firstParent.get(current);
		if (parent === undefined) {
			root = current;
			break;
		}
		current = parent;
	}
	for (const node of path) {
		resolvedRoots.set(node, root);
	}
	return root;
}

export function threadRootLookup(
	knownChildren: KnownChildThreads,
): (threadId: string) => string {
	const firstParent = new Map<string, string>();
	for (const [parentId, childIds] of Object.entries(knownChildren)) {
		for (const childId of childIds) {
			if (!firstParent.has(childId)) {
				firstParent.set(childId, parentId);
			}
		}
	}
	const resolvedRoots = new Map<string, string>();
	return (threadId) => threadRoot(threadId, firstParent, resolvedRoots);
}

export function familyHeads(
	requests: readonly ServerRequest[],
	knownChildren: KnownChildThreads | ((threadId: string) => string),
	pinned: ServerRequest | null,
	reviewed: ServerRequest | null = null,
): readonly ServerRequest[] {
	const rootOf =
		typeof knownChildren === "function"
			? knownChildren
			: threadRootLookup(knownChildren);
	const seenIds = new Set<RequestId>();
	const headsByRoot = new Map<
		string,
		{ entry: ServerRequest; index: number }
	>();
	requests.forEach((entry, index) => {
		if (seenIds.has(entry.id)) return;
		seenIds.add(entry.id);
		const root = rootOf(entry.threadId);
		if (
			entry === reviewed ||
			!headsByRoot.has(root) ||
			(entry === pinned && headsByRoot.get(root)?.entry !== reviewed)
		) {
			headsByRoot.set(root, { entry, index });
		}
	});
	return [...headsByRoot.values()]
		.sort((left, right) => left.index - right.index)
		.map(({ entry }) => entry);
}

export function dropSentFollowup(queue: readonly string[]): readonly string[] {
	return queue.slice(1);
}

export type ScrollFollowMode = "following" | "scrolledBack";

export interface ScrollFollowState {
	readonly mode: ScrollFollowMode;
	readonly disengagedByUpwardInput: boolean;
	readonly lastScrollTop: number;
	readonly unseen: number;
}

export const SCROLL_BOTTOM_THRESHOLD_PX: number = 32;
export const SCROLL_FLOOR_TOLERANCE_PX: number = 2;

export function initialScrollFollow(): ScrollFollowState {
	return {
		mode: "following",
		disengagedByUpwardInput: false,
		lastScrollTop: 0,
		unseen: 0,
	};
}

export function onScrollUpIntent(
	state: ScrollFollowState,
	scrollTop: number,
	hasOverflow: boolean,
): ScrollFollowState {
	if (!hasOverflow) {
		return state;
	}
	return {
		mode: "scrolledBack",
		disengagedByUpwardInput: true,
		lastScrollTop: scrollTop,
		unseen: state.unseen,
	};
}

export function onScrollPosition(
	state: ScrollFollowState,
	scrollTop: number,
	distanceFromEnd: number,
	thresholdPx: number = SCROLL_BOTTOM_THRESHOLD_PX,
): ScrollFollowState {
	if (state.disengagedByUpwardInput) {
		if (distanceFromEnd >= thresholdPx) {
			return {
				mode: "scrolledBack",
				disengagedByUpwardInput: false,
				lastScrollTop: scrollTop,
				unseen: state.unseen,
			};
		}
		if (
			distanceFromEnd <= SCROLL_FLOOR_TOLERANCE_PX &&
			scrollTop > state.lastScrollTop
		) {
			return {
				mode: "following",
				disengagedByUpwardInput: false,
				lastScrollTop: scrollTop,
				unseen: 0,
			};
		}
		return {
			mode: "scrolledBack",
			disengagedByUpwardInput: true,
			lastScrollTop: Math.min(state.lastScrollTop, scrollTop),
			unseen: state.unseen,
		};
	}
	if (distanceFromEnd < thresholdPx) {
		return {
			mode: "following",
			disengagedByUpwardInput: false,
			lastScrollTop: scrollTop,
			unseen: 0,
		};
	}
	return {
		mode: "scrolledBack",
		disengagedByUpwardInput: false,
		lastScrollTop: scrollTop,
		unseen: state.unseen,
	};
}

export function onTranscriptItemsAdded(
	state: ScrollFollowState,
	addedCount: number,
	reengage: boolean = false,
): ScrollFollowState {
	if (reengage) {
		return {
			mode: "following",
			disengagedByUpwardInput: false,
			lastScrollTop: state.lastScrollTop,
			unseen: 0,
		};
	}
	if (state.mode === "following") {
		return state;
	}
	return {
		...state,
		unseen: state.unseen + Math.max(0, addedCount),
	};
}

export function onJumpToLatest(scrollTop: number): ScrollFollowState {
	return {
		mode: "following",
		disengagedByUpwardInput: false,
		lastScrollTop: scrollTop,
		unseen: 0,
	};
}

export function shouldFollowResize(
	state: ScrollFollowState,
	threadOpen: boolean,
): boolean {
	return threadOpen && state.mode === "following";
}

export type CandyState = "intact" | "hairline-crack" | "stamped-clean";

export interface CandyStatus {
	readonly state: CandyState;
	readonly label: string;
}

export const CANDY_CONTEXT_STRAIN_PCT: number = 85;
export const CANDY_FAILURE_STRAIN_COUNT: number = 3;

export function deriveCandyStatus(
	transcript: Pick<
		TranscriptState,
		"turnStatus" | "consecutiveVerificationFailures" | "lastTurnVerified"
	>,
	contextPct: number | null,
): CandyStatus {
	if (contextPct !== null && contextPct >= CANDY_CONTEXT_STRAIN_PCT) {
		return { state: "hairline-crack", label: "High context · 85%+" };
	}
	if (
		transcript.consecutiveVerificationFailures >= CANDY_FAILURE_STRAIN_COUNT
	) {
		return {
			state: "hairline-crack",
			label: `Stuck · ${transcript.consecutiveVerificationFailures} fails`,
		};
	}
	if (transcript.turnStatus !== "inProgress" && transcript.lastTurnVerified) {
		return { state: "stamped-clean", label: "Verified" };
	}
	return { state: "intact", label: "Ready" };
}

export interface VisualViewportSnapshot {
	readonly height: number;
	readonly offsetTop: number;
}

export interface VisualViewportMetrics {
	readonly height: string;
	readonly bottomOffset: string;
}

export function computeVisualViewportMetrics(
	innerHeight: number,
	viewport: VisualViewportSnapshot | null | undefined,
): VisualViewportMetrics {
	if (
		viewport === null ||
		viewport === undefined ||
		!Number.isFinite(viewport.height) ||
		viewport.height <= 0
	) {
		return { height: "100dvh", bottomOffset: "0px" };
	}
	const height = Math.round(viewport.height);
	const offsetTop = Number.isFinite(viewport.offsetTop)
		? viewport.offsetTop
		: 0;
	const keyboardOffset = Math.max(
		0,
		Math.round(innerHeight - viewport.height - offsetTop),
	);
	return {
		height: `${height}px`,
		bottomOffset: `${keyboardOffset}px`,
	};
}

export function itemsAwaitingApproval(
	requests: readonly ServerRequest[],
	threadId: string | null,
	childThreadIds: readonly string[],
): ReadonlySet<string> {
	return new Set(
		requests
			.filter((entry) =>
				isOpenRequest(threadId, childThreadIds, entry.threadId),
			)
			.map((entry) =>
				JSON.stringify([entry.threadId, entry.turnId, entry.itemId]),
			),
	);
}

export function itemDisplayStatus(
	item: Pick<ToolItem, "id" | "turnId" | "status">,
	threadId: string | null,
	awaitingApproval: ReadonlySet<string>,
): string {
	if (item.status !== "inProgress" || !awaitingApproval.size)
		return item.status;
	const key = JSON.stringify([threadId, item.turnId, item.id]);
	return awaitingApproval.has(key) ? "awaitingApproval" : item.status;
}

export function acceptThreadStatus(
	applied: Readonly<Record<string, number>>,
	threadId: string,
	seq: number,
): Readonly<Record<string, number>> | null {
	const previous = applied[threadId] ?? 0;
	if (seq > 0 && seq < previous) {
		return null;
	}
	return { ...applied, [threadId]: Math.max(seq, previous) };
}

export function recordThreadTurn(
	outcomes: ThreadTurnOutcomes,
	threadId: string,
	status: TurnStatus | null,
): ThreadTurnOutcomes {
	if (status !== null && status !== "inProgress") {
		if (outcomes.get(threadId) === status) return outcomes;
		return new Map(outcomes).set(threadId, status);
	}
	if (!outcomes.has(threadId)) return outcomes;
	const next = new Map(outcomes);
	next.delete(threadId);
	return next;
}

export function lastTurnStatus(thread: ThreadDetail): TurnStatus | null {
	return thread.turns[thread.turns.length - 1]?.status ?? null;
}
