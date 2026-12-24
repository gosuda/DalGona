import {
	type Attachments,
	type ShellRun,
	shellOutput,
	shellText,
} from "../attachments";
import { threadTitle } from "../labels";
import {
	type AttentionKind,
	attentionTexts,
	type DesktopNotifications,
	desktopState,
	notificationPermission,
	visibilityState,
} from "../notifications";
import type {
	AppNotification,
	Notice,
	NoticeAction,
	NoticeTone,
	RetryWait,
	ThreadSummary,
	TranscriptItem,
	TranscriptState,
	TurnStatus,
} from "../types";
import { parseCommandExecResponse } from "../validation";
import { errorMessage, type RpcPort } from "./connection.svelte";

const MAX_NOTICES = 5;
const SHELL_TIMEOUT_MS = 120000;
const SHELL_OUTPUT_BYTES = 65536;

export interface SendDraft {
	readonly threadId: string;
	readonly text: string;
	readonly attachments: Attachments;
	readonly model: string;
}

export interface SteerDraft {
	readonly threadId: string;
	readonly turnId: string;
	readonly text: string;
	readonly attachments: Attachments;
}

export interface SeenTurn {
	readonly id: string;
	readonly status: TurnStatus;
}

export type SeenTurns = Readonly<Record<string, SeenTurn>>;

export type OutboxState = "waiting" | "sending" | "refused" | "unknown";

export type OutboxKind = "turn" | "steer";

export interface OutboxEntry {
	readonly operationId: string;
	readonly operationIdSent?: boolean;
	readonly threadId: string;
	readonly kind: OutboxKind;
	readonly expectedTurnId: string | null;
	readonly text: string;
	readonly attachments: Attachments;
	readonly model: string;
	readonly frozenModel?: string;
	readonly state: OutboxState;
	readonly released: boolean;
	readonly held: boolean;
}

export const FOLLOWUP_LIMIT = 32;

export function terminalTurnKey(threadId: string, turnId: string): string {
	return `${threadId}:${turnId}`;
}

export function heldEntries(
	outbox: readonly OutboxEntry[],
	threadId: string,
): readonly OutboxEntry[] {
	return outbox.filter(
		(entry) =>
			entry.threadId === threadId &&
			entry.state === "waiting" &&
			!entry.released,
	);
}

export function nextReadyEntry(
	outbox: readonly OutboxEntry[],
): OutboxEntry | undefined {
	return outbox.find((entry) => entry.state === "waiting" && entry.released);
}

export function withEntryPatch(
	outbox: readonly OutboxEntry[],
	operationId: string,
	patch: Partial<OutboxEntry>,
): readonly OutboxEntry[] {
	return outbox.map((entry) =>
		entry.operationId === operationId ? { ...entry, ...patch } : entry,
	);
}

export function withoutEntry(
	outbox: readonly OutboxEntry[],
	operationId: string,
): readonly OutboxEntry[] {
	return outbox.filter((entry) => entry.operationId !== operationId);
}

export function insertSteerEntry(
	outbox: readonly OutboxEntry[],
	entry: OutboxEntry,
): readonly OutboxEntry[] {
	const index = outbox.findIndex(
		(existing) =>
			existing.threadId === entry.threadId && existing.state === "waiting",
	);
	if (index === -1) return [...outbox, entry];
	return [...outbox.slice(0, index), entry, ...outbox.slice(index)];
}

export function releaseOldestHeld(
	outbox: readonly OutboxEntry[],
	threadId: string,
): readonly OutboxEntry[] {
	const first = heldEntries(outbox, threadId)[0];
	return first === undefined
		? outbox
		: withEntryPatch(outbox, first.operationId, { released: true });
}

export function runOnce(run: () => void): () => void {
	let consumed = false;
	return () => {
		if (consumed) return;
		consumed = true;
		run();
	};
}

export function recordSeenTurn(
	seenTurns: SeenTurns,
	threadId: string,
	turn: SeenTurn,
): SeenTurns {
	const known = seenTurns[threadId];
	if (known?.id === turn.id && known.status !== "inProgress") return seenTurns;
	return { ...seenTurns, [threadId]: { id: turn.id, status: turn.status } };
}

export function recordRepliedTurn(
	seenTurns: SeenTurns,
	threadId: string,
	seenAtRequest: SeenTurn | undefined,
	turn: SeenTurn | undefined,
): SeenTurns {
	return turn === undefined || seenTurns[threadId] !== seenAtRequest
		? seenTurns
		: recordSeenTurn(seenTurns, threadId, turn);
}

export type Effect<K extends AppNotification["type"]> = (
	notification: Extract<AppNotification, { readonly type: K }>,
) => void;

export const effectKinds = [
	"threadStarted",
	"threadStatus",
	"threadName",
	"advisorNote",
	"requestResolved",
	"threadWarning",
	"requestWarning",
	"retryWait",
	"turnEffort",
	"tokenUsage",
	"fileChangesUpdated",
	"loginCompleted",
	"topologyUpdated",
] as const;

export type EffectKind = (typeof effectKinds)[number];

export const reducerKinds = [
	"turnStarted",
	"turnCompleted",
	"itemStarted",
	"itemCompleted",
	"delta",
	"error",
	"plan",
	"childSpawned",
	"toolJudged",
	"turnJudged",
] as const;

export type ReducerKind = (typeof reducerKinds)[number];

export const documentKinds = [
	"documentPatch",
	"documentSnapshot",
	"documentFragment",
] as const;

export type DocumentKind = (typeof documentKinds)[number];

export const _everyNotificationListed: [
	Exclude<AppNotification["type"], EffectKind | ReducerKind | DocumentKind>,
] extends [never]
	? true
	: never = true;

export type Effects = { readonly [K in EffectKind]: Effect<K> };

export function isEffectKind(
	type: AppNotification["type"],
): type is EffectKind {
	return (effectKinds as readonly string[]).includes(type);
}

function shellArgv(command: string, platformFamily: string | null): string[] {
	return platformFamily === "windows"
		? ["cmd", "/C", command]
		: ["sh", "-c", command];
}

export async function runShellCommand(
	rpc: RpcPort,
	platformFamily: string | null,
	n: number,
	cwd: string,
	command: string,
): Promise<{
	readonly item: Extract<TranscriptItem, { readonly kind: "commandExecution" }>;
	readonly run: ShellRun | null;
}> {
	const id = `shell-${n}`;
	const started = Date.now();
	try {
		const result = await rpc.call(
			"command/exec",
			{
				command: shellArgv(command, platformFamily),
				cwd,
				timeoutMs: SHELL_TIMEOUT_MS,
				outputBytesCap: SHELL_OUTPUT_BYTES,
			},
			parseCommandExecResponse,
		);
		const { output, lines } = shellOutput(result.stdout, result.stderr);
		return {
			item: {
				kind: "commandExecution",
				id,
				command,
				output,
				status: result.exitCode === 0 ? "completed" : "failed",
				exitCode: result.exitCode,
				durationMs: Date.now() - started,
			},
			run: {
				n,
				exitCode: result.exitCode,
				lines,
				text: shellText(command, result.exitCode, output),
			},
		};
	} catch (error) {
		return {
			item: {
				kind: "commandExecution",
				id,
				command,
				output: errorMessage(error),
				status: "failed",
				exitCode: null,
				durationMs: Date.now() - started,
			},
			run: null,
		};
	}
}

export function pushNoticeList(
	notices: readonly Notice[],
	id: number,
	tone: NoticeTone,
	text: string,
	actions: readonly NoticeAction[],
): readonly Notice[] {
	const kept = notices.filter((notice) => notice.text !== text);
	return [...kept, { id, tone, text, actions }].slice(-MAX_NOTICES);
}

export function deliverAttentionNotification(
	kind: AttentionKind,
	threadId: string,
	threads: readonly ThreadSummary[],
	enabled: boolean,
): DesktopNotifications {
	const permission = notificationPermission();
	const state = desktopState(permission);
	if (!enabled || permission !== "granted" || visibilityState() !== "hidden") {
		return state;
	}
	const thread = threads.find((entry) => entry.id === threadId);
	try {
		new Notification(attentionTexts[kind], {
			body: thread === undefined ? threadId : threadTitle(thread),
			tag: threadId,
		});
		return state;
	} catch {
		return "unsupported";
	}
}

export function collectHistoryTexts(
	transcript: TranscriptState,
	sentTexts: readonly string[],
): readonly string[] {
	const texts: string[] = [];
	const seen = new Set<string>();
	for (const item of transcript.items) {
		if (item.kind !== "userMessage") continue;
		const text = item.text;
		if (text !== "" && texts[texts.length - 1] !== text) {
			texts.push(text);
			seen.add(text);
		}
	}
	for (const text of sentTexts) {
		if (text !== "" && !seen.has(text)) {
			seen.add(text);
			texts.push(text);
		}
	}
	return texts;
}

export function nextRetryWaits(
	retryWaits: Readonly<Record<string, RetryWait>>,
	threadId: string,
	turnId: string,
	remainingMs: number,
): Readonly<Record<string, RetryWait>> {
	const { [threadId]: _, ...others } = retryWaits;
	return remainingMs > 0
		? { ...others, [threadId]: { turnId, remainingMs } }
		: others;
}

function hexByte(value: number): string {
	return value.toString(16).padStart(2, "0");
}

export function newOperationId(nowMs: number = Date.now()): string {
	const bytes = new Uint8Array(16);
	crypto.getRandomValues(bytes);
	const ms = Math.floor(nowMs);
	const hi = Math.floor(ms / 0x100000000);
	const lo = ms >>> 0;
	bytes[0] = (hi >>> 8) & 0xff;
	bytes[1] = hi & 0xff;
	bytes[2] = (lo >>> 24) & 0xff;
	bytes[3] = (lo >>> 16) & 0xff;
	bytes[4] = (lo >>> 8) & 0xff;
	bytes[5] = lo & 0xff;
	bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x70;
	bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80;
	const hex = Array.from(bytes, hexByte).join("");
	return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
