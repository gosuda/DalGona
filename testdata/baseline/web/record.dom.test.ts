import { appendFileSync, closeSync, lstatSync, mkdtempSync, openSync, readFileSync, realpathSync, rmSync, writeSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, dirname, isAbsolute, join } from "node:path";
import { isDeepStrictEqual } from "node:util";
import { cleanup, fireEvent, render, type RenderResult, within } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, beforeAll, expect, test, vi } from "vitest";
import Transcript from "#lib/components/Transcript.svelte";
import MessageRow from "#lib/components/rows/MessageRow.svelte";
import * as reducer from "#lib/reducer.ts";
import { transcriptEntryKey } from "#lib/transcript.ts";
import type { TranscriptState, TurnSnapshot } from "#lib/types.ts";

interface ReplayRow {
	readonly id: string;
	readonly index: number;
	readonly role: "user" | "assistant";
	readonly text: string;
}

interface BaseView {
	readonly text: string;
	readonly html: string;
	readonly elements: readonly string[];
	readonly roles: readonly string[];
}

interface ReplayView extends BaseView {
	readonly intermediate?: BaseView;
}

interface ReplayRecord {
	readonly id: string;
	readonly index: number;
	readonly mode: "live" | "resumed";
	readonly view: ReplayView;
	readonly links: readonly string[];
	readonly copy: string;
	readonly notes: readonly string[];
}

type Reason = "input" | "deadline" | "delivery" | "settle" | "retention" | "view" | "copy" | "stats" | "output";

class Gap extends Error {
	constructor(readonly reason: Reason) {
		super(`replay rejected: ${reason}`);
	}
}

let deadlineNs: bigint;
function checkTime(reserve = 0n): void {
	if (process.hrtime.bigint() + reserve >= deadlineNs) throw new Gap("deadline");
}

const threadId = "replay-thread";
const awaiting: ReadonlySet<string> = new Set<string>();

function envValue(name: string): string | null {
	const value = process.env[name];
	return value !== undefined && value !== "" ? value : null;
}

function isRecord(value: unknown): value is Record<string, unknown> {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function hasExactKeys(
	value: Record<string, unknown>,
	keys: readonly string[],
): boolean {
	const actualKeys = Object.keys(value);
	return (
		actualKeys.length === keys.length &&
		keys.every((key) => Object.hasOwn(value, key))
	);
}

function loadRows(path: string): ReplayRow[] {
	const info = lstatSync(path);
	if (!info.isFile() || (info.mode & 0o777) !== 0o600) throw new Error("invalid replay file");
	const raw = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(
		readFileSync(path),
	);
	if (!raw.endsWith("\n") || raw.indexOf("\n") !== raw.length - 1) {
		throw new Error("invalid replay line");
	}
	let fields = 0;
	for (const token of raw.matchAll(/"(?:[^"\\]|\\.)*"|:/gu)) {
		if (token[0] === ":") fields++;
	}
	try {
		return parseRows(JSON.parse(raw), fields);
	} catch {
		throw new Error("invalid replay JSON");
	}
}

function parseRows(parsed: unknown, fields: number): ReplayRow[] {
	if (
		!isRecord(parsed) || !hasExactKeys(parsed, ["id", "turns"]) ||
		typeof parsed.id !== "string" || !/^[1-9]\d*$/u.test(parsed.id) || !Array.isArray(parsed.turns)
	) {
		throw new Error("invalid replay source");
	}
	if (fields !== 2 + 2 * parsed.turns.length) throw new Error("invalid replay fields");
	const id = parsed.id;
	return parsed.turns.map((turn: unknown, index: number) => {
		if (
			!isRecord(turn) || !hasExactKeys(turn, ["role", "text"]) ||
			(turn.role !== "user" && turn.role !== "assistant") ||
			typeof turn.text !== "string"
		) {
			throw new Error("invalid replay turn");
		}
		return { id, index, role: turn.role, text: turn.text };
	});
}

function snapshot(row: ReplayRow): TurnSnapshot {
	const turnId = `replay-turn-${row.index}`;
	const message = { id: `replay-item-${row.index}`, turnId, text: row.text };
	return {
		id: turnId,
		status: "completed",
		error: null,
		items: [row.role === "assistant"
			? { ...message, kind: "agentMessage", complete: true }
			: { ...message, kind: "userMessage", keywords: [] }],
	};
}

function unexpectedAction(): never {
	throw new Error("unexpected transcript action");
}

function mount(state: TranscriptState) {
	return render(Transcript, {
		props: {
			threadId,
			items: state.items,
			turnStatus: state.turnStatus,
			error: state.error,
			plan: state.plan,
			turnReview: state.turnReview,
			childThreadIds: state.childThreadIds,
			connected: true,
			loading: false,
			awaitingApproval: awaiting,
			threads: [],
			userAgent: null,
			starting: false,
			onOpenThread: unexpectedAction,
			onStart: unexpectedAction,
			readOutput: unexpectedAction,
		},
	});
}

type Rendered = RenderResult<typeof Transcript>;

function assistantKey(state: TranscriptState, index: number): string {
	const item = state.items[index];
	if (item?.kind !== "agentMessage" || item.id !== `replay-item-${index}`) {
		throw new Gap("retention");
	}
	return transcriptEntryKey(item, index);
}

function targetRow(rendered: Rendered, state: TranscriptState, index: number): HTMLElement {
	const key = assistantKey(state, index);
	const target = rendered.container.querySelector<HTMLElement>(`li[data-entry-key="${key}"]`);
	if (!target) throw new Gap("retention");
	return target;
}

function proseOf(container: HTMLElement): HTMLElement {
	const prose = container.querySelector<HTMLElement>("article.agent-message .prose");
	if (prose === null) {
		throw new Gap("view");
	}
	return prose;
}

const implicitRoles: Readonly<Partial<Record<string, string>>> = {
	H1: "heading",
	H2: "heading",
	H3: "heading",
	H4: "heading",
	H5: "heading",
	H6: "heading",
	UL: "list",
	OL: "list",
	LI: "listitem",
	P: "paragraph",
	TABLE: "table",
	THEAD: "rowgroup",
	TBODY: "rowgroup",
	TFOOT: "rowgroup",
	TR: "row",
	TD: "cell",
	BUTTON: "button",
	HR: "separator",
	STRONG: "strong",
	EM: "emphasis",
	DEL: "deletion",
	CODE: "code",
	BLOCKQUOTE: "blockquote",
	DIV: "generic",
	PRE: "generic",
	SPAN: "generic",
};

function implicitRole(element: Element): string | null {
	const declared = element.getAttribute("role")?.trim().split(/\s+/u)[0];
	if (declared) return declared;
	if (element.tagName === "A") {
		return element.hasAttribute("href") ? "link" : "generic";
	}
	if (element.tagName === "IMG") {
		return (element.getAttribute("alt") ?? "") === "" ? null : "img";
	}
	if (element.tagName === "TH") {
		const scope = element.getAttribute("scope")?.trim().toLowerCase();
		return scope === "row" || scope === "rowgroup"
			? "rowheader"
			: "columnheader";
	}
	return implicitRoles[element.tagName] ?? null;
}

function captureView(container: HTMLElement): BaseView {
	const prose = proseOf(container);
	const elements = [...prose.querySelectorAll("*")];
	return {
		text: prose.textContent ?? "",
		html: prose.innerHTML,
		elements: elements.map((element) => element.tagName.toLowerCase()),
		roles: elements.flatMap((element) => {
			const role = implicitRole(element);
			return role === null ? [] : [role];
		}),
	};
}

function linksOf(container: HTMLElement): string[] {
	return [...proseOf(container).querySelectorAll<HTMLAnchorElement>("a[href]")].map(
		(anchor) => anchor.getAttribute("href") ?? "",
	);
}

async function nextFrame(): Promise<void> {
	checkTime();
	const { promise, resolve, reject } = Promise.withResolvers<void>();
	const timer = setTimeout(() => reject(new Gap("deadline")),
		Number((deadlineNs - process.hrtime.bigint()) / 1_000_000n));
	const frame = requestAnimationFrame(() => resolve());
	try {
		await promise;
		checkTime();
	} finally {
		clearTimeout(timer);
		cancelAnimationFrame(frame);
	}
}

async function settleView(
	container: HTMLElement,
	phase: "streaming" | "completed",
): Promise<void> {
	let previous: string | null = null;
	let stable = 0;
	for (let attempt = 0; attempt < 240; attempt += 1) {
		await tick();
		await nextFrame();
		const prose = proseOf(container);
		const html = prose.innerHTML;
		if (html === previous) {
			stable += 1;
		} else {
			stable = 0;
			previous = html;
		}
		const diagramsDone =
			prose.querySelector(
				"pre.diagram[class*=language-]:not(.diagram-pending):not(.diagram-error)",
			) === null &&
			(phase === "streaming" || prose.querySelector(".diagram-pending") === null);
		if (stable >= 2 && diagramsDone) return;
	}
	throw new Gap("settle");
}

async function captureCopy(
	container: HTMLElement,
	expected: string,
	notes: string[],
): Promise<string> {
	const writes: string[] = [];
	const original = Object.getOwnPropertyDescriptor(navigator, "clipboard");
	Object.defineProperty(navigator, "clipboard", {
		configurable: true,
		value: {
			writeText: (text: string): Promise<void> => {
				writes.push(text);
				return Promise.resolve();
			},
		},
	});
	try {
		const articles =
			container.querySelectorAll<HTMLElement>("article.agent-message");
		const article = articles[0];
		if (articles.length !== 1 || article === undefined) {
			throw new Gap("copy");
		}
		const buttons = within(article).queryAllByRole("button", { name: "Copy" });
		if (buttons.length === 0 && expected === "") {
			notes.push("no whole-answer copy target for this answer");
			return "";
		}
		const button = buttons[0];
		if (buttons.length !== 1 || button === undefined) {
			throw new Gap("copy");
		}
		await fireEvent.click(button);
		await tick();
		await Promise.resolve();
		await tick();
		const copied = writes[0];
		if (writes.length !== 1 || copied !== expected) {
			throw new Gap("copy");
		}
		if (copied === undefined) {
			throw new Gap("copy");
		}
		return copied;
	} finally {
		if (original !== undefined) {
			Object.defineProperty(navigator, "clipboard", original);
		} else {
			Reflect.deleteProperty(navigator, "clipboard");
		}
	}
}

afterEach(cleanup);

async function capture(
	target: HTMLElement,
	row: ReplayRow,
	mode: ReplayRecord["mode"],
	intermediate?: BaseView,
	referenceDepth?: string,
): Promise<ReplayRecord> {
	const view = captureView(target);
	if (row.text !== "" && view.text === "" && view.html === "") {
		throw new Gap("view");
	}
	const links = linksOf(target);
	const notes: string[] = [];
	let copy: string;
	try {
		copy = await captureCopy(target, row.text, notes);
	} catch (error) {
		if (referenceDepth && error instanceof Gap && error.reason === "copy" && envValue("DALGONA_REFERENCE_INPUTS")) {
			referenceMatch(false, `${referenceDepth} index ${row.index}: copy`);
		}
		throw error;
	}
	for (let frame = 0; frame < 10; frame++) await nextFrame();
	if (!isDeepStrictEqual(captureView(target), view) ||
		!isDeepStrictEqual(linksOf(target), links)) {
		throw new Gap("settle");
	}
	if (mode === "resumed") {
		notes.push("resumed from a completed snapshot; no streaming intermediate");
	} else if (row.text === "") {
		notes.push("empty answer: no live increment");
	} else if (/^.$/su.test(row.text)) {
		notes.push("single code point: no intermediate split");
	} else if (!intermediate?.text && !intermediate?.html) {
		notes.push("no intermediate streaming text observed");
	}
	return { id: row.id, index: row.index, mode, view: intermediate ? { ...view, intermediate } : view, links, copy, notes };
}

async function paint(rendered: Rendered, state: TranscriptState): Promise<void> {
	await rendered.rerender({ items: state.items, turnStatus: state.turnStatus });
}

async function feed(
	rendered: Rendered,
	state: TranscriptState,
	row: ReplayRow,
	firstIndex: number,
): Promise<{ state: TranscriptState; intermediate: BaseView | undefined }> {
	const turn = snapshot(row);
	const turnId = turn.id;
	const item = turn.items[0];
	if (!item) throw new Error("missing replay item");
	state = reducer.reduceNotification(state, {
		type: "turnStarted", threadId,
		turn: { id: turnId, status: "inProgress", items: [], error: null },
	});
	let intermediate: BaseView | undefined;
	if (item.kind === "agentMessage") {
		state = reducer.reduceNotification(state, {
			type: "itemStarted", threadId, turnId,
			item: { ...item, text: "", complete: false },
		});
		await paint(rendered, state);
		const points = Array.from(row.text);
		const midpoint = Math.ceil(points.length / 2);
		for (const start of [0, midpoint]) {
			if (start >= points.length) break;
			state = reducer.reduceNotification(state, {
				type: "delta", channel: "agent", threadId, turnId, itemId: item.id,
				delta: points.slice(start, start + midpoint).join(""),
			});
			await paint(rendered, state);
			const target = targetRow(rendered, state, row.index);
			await settleView(target, "streaming");
			if (row.index < firstIndex || start !== 0 || points.length === 1) continue;
			intermediate = captureView(target);
		}
	}
	state = reducer.reduceNotification(state, { type: "itemCompleted", threadId, turnId, item });
	state = reducer.reduceNotification(state, { type: "turnCompleted", threadId, turn });
	await paint(rendered, state);
	return { state, intermediate };
}

function matchesHistory(rows: readonly ReplayRow[], turns: readonly TurnSnapshot[]): boolean {
	return turns.length === rows.length && rows.every((row, index) => {
		const turn = turns[index];
		const item = turn?.items[0];
		return turn?.id === `replay-turn-${index}` && turn.items.length === 1 &&
			item?.id === `replay-item-${index}` && item.turnId === turn.id &&
			item.kind === (row.role === "assistant" ? "agentMessage" : "userMessage") &&
			item.text === row.text;
	});
}

function resume(rows: readonly ReplayRow[]): TranscriptState {
	const turns = rows.map(row => { checkTime(); if (row.role === "assistant") attempt.feeds++; return snapshot(row); });
	if (!matchesHistory(rows, turns)) throw new Gap("delivery");
	return reducer.reduceNotification(reducer.emptyTranscript(null), {
		type: "threadStarted",
		thread: {
			summary: {
				id: threadId, title: "", preview: "", status: "idle",
				updatedAt: 0, model: null, cwd: "",
			},
			turns,
		},
	});
}

interface Shard {
	readonly mode: ReplayRecord["mode"];
	readonly rows: readonly ReplayRow[];
	readonly firstIndex: number;
	readonly last: number;
	readonly referenceDepth?: string;
}

function loadShard(path: string): Shard {
	const mode = envValue("DALGONA_REPLAY_LANE");
	if (mode !== "live" && mode !== "resumed") throw new Error("invalid replay lane");
	const rows = loadRows(path);
	const answers = rows.filter(row => row.role === "assistant");
	const range = envValue("DALGONA_REPLAY_RANGE") ?? "";
	const match = /^([1-9]\d*)-([1-9]\d*)$/u.exec(range);
	if (!match) throw new Error("invalid replay range");
	const first = Number(match[1]);
	const last = Number(match[2]);
	const start = answers[first - 1];
	const end = answers[last - 1];
	if (!start || !end || first > last) throw new Error("invalid replay range");
	rows.length = end.index + 1;
	return { mode, rows, firstIndex: start.index, last };
}

function absolutePath(name: string): string {
	const path = envValue(name);
	if (!path || !isAbsolute(path)) throw new Error("invalid replay path");
	if (path.endsWith("/")) throw new Error("invalid replay path");
	const base = basename(path);
	if (base === "." || base === "..") throw new Error("invalid replay path");
	const parent = realpathSync.native(dirname(path));
	for (let dir = parent; ; dir = dirname(dir)) {
		if (lstatSync(join(dir, ".git"), { throwIfNoEntry: false })) {
			throw new Error("invalid replay path");
		}
		if (dirname(dir) === dir) break;
	}
	return join(parent, base);
}

function writeLine(fd: number, value: object): void {
	const bytes = Buffer.from(`${JSON.stringify(value)}\n`);
	let offset = 0;
	while (offset < bytes.length) {
		const written = writeSync(fd, bytes, offset, bytes.length - offset);
		if (written <= 0) throw new Error("replay write failed");
		offset += written;
	}
}

interface Clock {
	readonly started: bigint;
	readonly launchNs: number;
}

const lane = envValue("DALGONA_REPLAY_LANE");
const attempt = {
	answer: Number(envValue("DALGONA_REPLAY_RANGE")?.split("-")[0]) || 1,
	complete: false,
	feeds: 0,
	longest: 0n,
};

function append(fd: number, line: object, kind: "output" | "stats"): void {
	try {
		writeLine(fd, line);
	} catch {
		throw new Gap(kind);
	}
}

async function mountShard(state: TranscriptState, { mode, last }: Shard): Promise<Rendered> {
	const rendered = mount(state);
	if (mode === "resumed") {
		await tick();
		if (rendered.container.querySelectorAll("article.agent-message").length !== last) {
			throw new Gap("retention");
		}
	}
	return rendered;
}

function startTurn(row: ReplayRow): bigint {
	if (row.role === "assistant") {
		checkTime(attempt.longest);
	} else {
		checkTime();
	}
	return process.hrtime.bigint();
}

function finishAnswer(start: bigint): void {
	const duration = process.hrtime.bigint() - start;
	if (duration > attempt.longest) attempt.longest = duration;
}

async function replay(shard: Shard, output: number, stats: number, clock: Clock): Promise<void> {
	const { mode, rows, firstIndex } = shard;
	let state = mode === "live" ? reducer.emptyTranscript(threadId) : resume(rows);
	const rendered = await mountShard(state, shard);
	let prefixNs = 0;
	for (const row of rows) {
		if (mode === "resumed" && (row.index < firstIndex || row.role === "user")) continue;
		const start = startTurn(row);
		if (row.index === firstIndex) prefixNs = Number(start - clock.started);
		let intermediate: BaseView | undefined;
		if (mode === "live") {
			const result = await feed(rendered, state, row, firstIndex);
			state = result.state;
			intermediate = result.intermediate;
			if (row.role === "user") continue;
			attempt.feeds++;
		}
		const target = targetRow(rendered, state, row.index);
		if (mode === "resumed") target.scrollIntoView({ block: "center" });
		await settleView(target, "completed");
		if (row.index >= firstIndex) {
			const record = await capture(target, row, mode, intermediate, shard.referenceDepth);
			checkTime();
			append(output, record, "output");
			append(stats, {
				kind: "capture",
				answer: attempt.answer,
				lane: mode,
				width: 0,
				elapsed_ns: Number(process.hrtime.bigint() - clock.started),
				prefix_ns: prefixNs,
				launch_ns: clock.launchNs,
				feeds: attempt.feeds,
			}, "stats");
			attempt.answer++;
			attempt.complete = attempt.answer > shard.last;
		}
		finishAnswer(start);
	}
}

function timestamp(name: string): bigint | null {
	const raw = envValue(name);
	if (!raw || !/^[1-9]\d{0,18}$/u.test(raw)) return null;
	return BigInt(raw);
}

const planned = timestamp("DALGONA_REPLAY_DEADLINE_NS");
const timeoutMs = planned === null ? 1 : Number((planned - BigInt(Date.now()) * 1_000_000n) / 1_000_000n);

function begin(stats: number, started: bigint, now: bigint): Clock {
	const epochNs = timestamp("DALGONA_REPLAY_EPOCH_NS");
	if (epochNs === null) throw new Gap("input");
	const elapsed = now - epochNs;
	const launchNs = Math.max(0, Number(elapsed));
	append(stats, { kind: "launch", launch_ns: launchNs }, "stats");
	if (elapsed <= -1_000_000n || planned === null || planned <= epochNs) throw new Gap("input");
	const actual = epochNs + (720_000_000_000n - BigInt(launchNs)) * 4n / 5n;
	deadlineNs = started + (actual < planned ? actual : planned) - epochNs - BigInt(launchNs);
	if (timeoutMs <= 0) throw new Gap("deadline");
	checkTime();
	return { started, launchNs };
}

async function record(stats: number, clock: Clock): Promise<void> {
	let shard: Shard;
	try {
		shard = loadShard(absolutePath("DALGONA_REPLAY_SOURCE"));
	} catch {
		throw new Gap("input");
	}
	checkTime();
	let output: number;
	try {
		output = openSync(absolutePath("DALGONA_REPLAY_OUTPUT"), "wx", 0o600);
	} catch {
		throw new Gap("output");
	}
	try {
		await replay(shard, output, stats, clock);
	} finally {
		closeSync(output);
	}
}

function referenceRows(count: number): ReplayRow[] {
	const dir = envValue("DALGONA_REFERENCE_INPUTS");
	if (dir && count !== 2) return loadRows(join(dir, `${count}.jsonl`));
	const rows: ReplayRow[] = [
		{ id: "1", index: 0, role: "assistant", text: "[One](https://one.test/)" },
		{ id: "1", index: 1, role: "user", text: "Next" },
		{ id: "1", index: 2, role: "assistant", text: "[Two](https://two.test/)" },
	];
	for (let i = 2; i < count; i++) {
		rows.push({ id: "1", index: rows.length, role: "assistant", text: `[Answer ${i}](https://example.test/${i})` });
	}
	return rows;
}

function referenceMatch(matches: boolean, label: string): void {
	const dir = envValue("DALGONA_REFERENCE_INPUTS");
	if (!matches && dir) appendFileSync(join(dir, "web-differences"), `${label}\n`, { mode: 0o600 });
	expect.soft(matches, label).toBe(true);
}

function compareLiveTargets(whole: ReplayRecord[], split: ReplayRecord[]): void {
	for (const [offset, actual] of split.entries()) {
		const target = whole[offset + 1];
		if (!target) throw new Gap("delivery");
		const label = `split depth ${whole.length} index ${target.index}`;
		for (const key of ["text", "html", "elements", "roles", "intermediate"] as const) {
			referenceMatch(isDeepStrictEqual(actual.view[key], target.view[key]), `${label}: view.${key}`);
		}
		for (const key of ["links", "copy", "notes"] as const) {
			referenceMatch(isDeepStrictEqual(actual[key], target[key]), `${label}: ${key}`);
		}
	}
}

function sourceEvents(row: ReplayRow) {
	const turnId = `replay-turn-${row.index}`;
	const base = { threadId, turnId };
	const message = { id: `replay-item-${row.index}`, turnId, text: row.text };
	const item = row.role === "assistant"
		? { ...message, kind: "agentMessage", complete: true }
		: { ...message, kind: "userMessage", keywords: [] };
	const events: object[] = [
		{ type: "turnStarted", threadId, turn: { id: turnId, status: "inProgress", items: [], error: null } },
	];
	if (row.role === "assistant") {
		events.push({ type: "itemStarted", ...base, item: { ...item, text: "", complete: false } });
		const points = [...row.text];
		const middle = Math.ceil(points.length / 2);
		for (const part of [points.slice(0, middle), points.slice(middle)]) {
			if (part.length) events.push({ type: "delta", ...base, itemId: item.id, channel: "agent", delta: part.join("") });
		}
	}
	events.push(
		{ type: "itemCompleted", ...base, item },
		{ type: "turnCompleted", threadId, turn: { id: turnId, status: "completed", error: null, items: [item] } },
	);
	return events;
}

async function referenceLiveShard(rows: ReplayRow[], first: number, count: number): Promise<ReplayRecord[]> {
	const answers = rows.filter(row => row.role === "assistant");
	const start = answers[first - 1];
	if (!start || answers.length !== count) throw new Gap("input");
	const dir = mkdtempSync(join(envValue("DALGONA_REFERENCE_INPUTS") ?? tmpdir(), "live-shard-"));
	const path = join(dir, "records");
	const output = openSync(path, "wx", 0o600);
	const stats = openSync(`${path}.stats`, "wx", 0o600);
	const events = vi.spyOn(reducer, "reduceNotification");
	try {
		Object.assign(attempt, { answer: first, feeds: 0, longest: 0n, complete: false });
		const started = process.hrtime.bigint();
		deadlineNs = started + 30_000_000_000n;
		await replay({ mode: "live", rows, firstIndex: start.index, last: count, referenceDepth: `split depth ${count}` }, output, stats, { started, launchNs: 0 });
		const received = events.mock.calls.map(([, event]) => event);
		expect(isDeepStrictEqual(received, rows.flatMap(sourceEvents)), "ordered live source events").toBe(true);
		expect(attempt.feeds).toBe(count);
		const records: ReplayRecord[] = readFileSync(path, "utf8").trimEnd().split("\n").map(line => JSON.parse(line));
		expect(records.length).toBe(count - first + 1);
		for (const [offset, record] of records.entries()) {
			const row = answers[first - 1 + offset];
			if (!row || record.index !== row.index || record.id !== row.id || record.mode !== "live") throw new Gap("delivery");
			referenceMatch(record.copy === row.text, `split depth ${count} index ${row.index}: copy`);
		}
		return records;
	} finally {
		events.mockRestore();
		closeSync(output);
		closeSync(stats);
		cleanup();
		rmSync(dir, { recursive: true, force: true });
	}
}
function retainedAnswers(rendered: Rendered, state: TranscriptState, rows: readonly ReplayRow[]) {
	const articles = rendered.container.querySelectorAll("article.agent-message");
	let offset = 0;
	for (const row of rows) {
		if (row.role !== "assistant") continue;
		const article = articles[offset++];
		if (article?.closest("li[data-entry-key]")?.getAttribute("data-entry-key") !== assistantKey(state, row.index)) {
			throw new Gap("retention");
		}
	}
	if (offset !== articles.length) throw new Gap("retention");
	return articles;
}
async function observeFullDepth(): Promise<void> {
	if (lane !== "resumed" || envValue("DALGONA_REPLAY_RANGE") !== "1-1065") throw new Gap("input");
	const rows = loadRows(absolutePath("DALGONA_REPLAY_SOURCE"));
	const first = rows.find(row => row.role === "assistant");
	if (!first) throw new Gap("input");
	const state = resume(rows);
	if (attempt.feeds !== 1065 || state.items.length !== rows.length) throw new Gap("delivery");
	const rendered = await mountShard(state, { mode: "resumed", rows, firstIndex: first.index, last: 1065 });
	const target = targetRow(rendered, state, first.index);
	target.scrollIntoView({ block: "center" });
	await settleView(target, "completed");
	const articles = retainedAnswers(rendered, state, rows);
	if (articles.length !== 1065 || !target.contains(articles.item(0))) throw new Gap("retention");
	const notes: string[] = [];
	const copied = await captureCopy(target, first.text, notes);
	if (notes.length !== 0 || copied !== first.text) throw new Gap("copy");
	checkTime();
	const output = openSync(absolutePath("DALGONA_REPLAY_OUTPUT"), "wx", 0o600);
	try {
		append(output, { turns: state.items.length, articles: articles.length, copies: 1 }, "output");
	} finally {
		closeSync(output);
	}
}
if (!Object.keys(process.env).some(key => key.startsWith("DALGONA_REPLAY_"))) {
	const referenceDir = envValue("DALGONA_REFERENCE_INPUTS");
	if (referenceDir) {
		beforeAll(() => {
			closeSync(openSync(join(referenceDir, "web-launch"), "wx", 0o600));
		});
		test.each([4, 8, 16])("split live replay streams approved depth %i", async count => {
			const rows = referenceRows(count);
			const whole = await referenceLiveShard(rows, 1, count);
			const split = await referenceLiveShard(rows, 2, count);
			compareLiveTargets(whole, split);
		}, 60_000);
	}
	test("resumed history includes early users before the requested suffix", () => {
		const user: ReplayRow = { id: "1", index: 0, role: "user", text: "early" };
		const answer: ReplayRow = { id: "1", index: 1, role: "assistant", text: "answer" };
		const rows = [user, answer];
		const history = rows.map(snapshot);
		expect(matchesHistory(rows, history)).toBe(true);
		expect(matchesHistory(rows, history.slice(1))).toBe(false);
		expect(matchesHistory(rows, [snapshot({ ...user, text: "changed" }), snapshot(answer)])).toBe(false);
	});
	test("split live replay streams every prefix and captures the target midpoint", async () => {
		const rows: ReplayRow[] = [
			{ id: "1", index: 0, role: "user", text: "early" },
			{ id: "1", index: 1, role: "assistant", text: "AlphaOmega" },
			{ id: "1", index: 2, role: "user", text: "next" },
			{ id: "1", index: 3, role: "assistant", text: "BravoDelta" },
		];
		const whole = await referenceLiveShard(rows, 1, 2);
		expect(whole).toHaveLength(2);
		for (const [index, text] of ["Alpha", "Bravo"].entries()) {
			const oracle = render(MessageRow, { props: {
				item: { id: "oracle", kind: "agentMessage", text, complete: false },
				running: true, awaiting,
			} });
			await settleView(oracle.container, "streaming");
			expect(whole[index]?.view.intermediate).toEqual(captureView(oracle.container));
			await oracle.unmount();
		}
		expect(await referenceLiveShard(rows, 2, 2)).toEqual(whole.slice(1));
	}, 30_000);
	test("first answer remains copyable on a full resumed mount", async () => {
		deadlineNs = process.hrtime.bigint() + 60_000_000_000n;
		const first: ReplayRow = { id: "1", index: 0, role: "assistant", text: "First answer" };
		const rows: ReplayRow[] = [first];
		for (let index = 1; index < 1065; index++) {
			rows.push({ id: "1", index, role: "assistant", text: index % 2 === 0 ? "" : "Later answer" });
		}
		const state = resume(rows);
		const rendered = await mountShard(state, { mode: "resumed", rows, firstIndex: 0, last: rows.length });
		const target = targetRow(rendered, state, 0);
		await settleView(target, "completed");
		expect(retainedAnswers(rendered, state, rows)).toHaveLength(1065);
		expect(await captureCopy(target, first.text, [])).toBe(first.text);
		targetRow(rendered, state, 532).setAttribute("data-entry-key", assistantKey(state, 533));
		expect(() => retainedAnswers(rendered, state, rows)).toThrow("replay rejected: retention");
	}, 60_000);
	for (const mode of ["live", "resumed"] as const) {
		test.each([2, 4, 8, 16])(`reconstructed MessageRow scope: ${mode}, %i answers`, async (count) => {
			deadlineNs = process.hrtime.bigint() + 30_000_000_000n;
			const rows = referenceRows(count);
			let state = mode === "live" ? reducer.emptyTranscript(threadId) : resume(rows);
			const rendered = await mountShard(state, { mode, rows, firstIndex: 0, last: count });
			for (const row of rows) {
				let intermediate: BaseView | undefined;
				if (mode === "live") {
					const result = await feed(rendered, state, row, 0);
					state = result.state;
					intermediate = result.intermediate;
				}
				if (row.role !== "assistant") continue;
				const target = targetRow(rendered, state, row.index);
				if (mode === "resumed") target.scrollIntoView({ block: "center" });
				await settleView(target, "completed");
				const actual = await capture(target, row, mode, intermediate, `${mode} depth ${count}`);
				const item = snapshot(row).items[0];
				if (item?.kind !== "agentMessage") throw new Error("invalid oracle item");
				const oracle = render(MessageRow, { props: { item, running: false, awaiting } });
				await settleView(oracle.container, "completed");
				const want = captureView(oracle.container);
				for (const key of ["text", "html", "elements", "roles"] as const) {
					referenceMatch(isDeepStrictEqual(actual.view[key], want[key]), `${mode} depth ${count} index ${row.index}: view.${key}`);
				}
				referenceMatch(isDeepStrictEqual(actual.links, linksOf(oracle.container)), `${mode} depth ${count} index ${row.index}: links`);
				referenceMatch(actual.copy === row.text, `${mode} depth ${count} index ${row.index}: copy`);
				await oracle.unmount();
				if (mode === "resumed") {
					const prefix = rows.slice(0, row.index + 1);
					const history = resume(prefix);
					const alone = await mountShard(history, {
						mode,
						rows: prefix,
						firstIndex: row.index,
						last: prefix.filter(turn => turn.role === "assistant").length,
					});
					const earlier = targetRow(alone, history, row.index);
					earlier.scrollIntoView({ block: "center" });
					await settleView(earlier, "completed");
					const reference = await capture(earlier, row, mode, undefined, `prefix depth ${count}`);
					for (const key of ["view", "links", "copy", "notes"] as const) {
						referenceMatch(isDeepStrictEqual(actual[key], reference[key]), `prefix depth ${count} index ${row.index}: ${key}`);
					}
					await alone.unmount();
				}
			}
		}, 30_000);
	}
} else if (envValue("DALGONA_FULL_DEPTH_SOURCE") !== null &&
	envValue("DALGONA_FULL_DEPTH_SOURCE") === envValue("DALGONA_REPLAY_SOURCE")) {
	test("approved full-depth resumed mount", async () => {
		const started = process.hrtime.bigint();
		const now = BigInt(Date.now()) * 1_000_000n;
		const stats = openSync(absolutePath("DALGONA_REPLAY_STATS"), "wx", 0o600);
		try {
			begin(stats, started, now);
			await observeFullDepth();
		} finally {
			closeSync(stats);
		}
	}, Math.min(2_147_483_647, Math.max(1, timeoutMs)));
} else test("record transcript shard", async () => {
	const started = process.hrtime.bigint();
	const now = BigInt(Date.now()) * 1_000_000n;
	const stats = openSync(absolutePath("DALGONA_REPLAY_STATS"), "wx", 0o600);
	try {
		await record(stats, begin(stats, started, now));
	} catch (error) {
		if (attempt.complete) throw error;
		const reason = error instanceof Gap ? error.reason : "delivery";
		writeLine(stats, { kind: "gap", answer: attempt.answer, lane, width: 0, reason });
		throw new Gap(reason);
	} finally {
		closeSync(stats);
	}
}, Math.min(2_147_483_647, Math.max(1, timeoutMs)));
