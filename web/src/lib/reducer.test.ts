import { describe, expect, test } from "vitest";
import { advisorLabel, kindLabel, stateKey } from "./labels";
import { stateWords } from "./language.generated";
import {
	acceptThreadStatus,
	activeRequest,
	applyOpenThreadNotification,
	computeVisualViewportMetrics,
	deriveCandyStatus,
	dropSentFollowup,
	emptyTranscript,
	familyHeads,
	forgetPatchChanges,
	initialScrollFollow,
	itemDisplayStatus,
	itemKey,
	itemsAwaitingApproval,
	keepPendingPatchChanges,
	onJumpToLatest,
	onScrollPosition,
	onScrollUpIntent,
	onTranscriptItemsAdded,
	type PatchChanges,
	patchChangesFor,
	recordPatchChanges,
	reduceNotification,
	resolveRequest,
	selectActiveRequest,
	shouldFollowResize,
	trackRequest,
	transcriptForThread,
} from "./reducer";
import { transcriptRowKeys } from "./transcript";
import type {
	AppNotification,
	ApprovalRequest,
	FileChange,
	QuestionRequest,
	ServerRequest,
	ThreadDetail,
	TranscriptItem,
} from "./types";

function agent(
	id: string,
	text: string,
	complete: boolean,
): Extract<TranscriptItem, { kind: "agentMessage" }> {
	return { id, turnId: "turn-1", kind: "agentMessage", text, complete };
}

function command(
	id: string,
	output: string,
): Extract<TranscriptItem, { kind: "commandExecution" }> {
	return {
		id,
		turnId: "turn-1",
		kind: "commandExecution",
		command: "ls",
		output,
		status: "inProgress",
		exitCode: null,
		durationMs: null,
	};
}

function thread(turns: ThreadDetail["turns"]): ThreadDetail {
	return {
		summary: {
			id: "thread-1",
			title: "notes",
			preview: "notes",
			status: "idle",
			updatedAt: 10,
			model: "gpt",
			cwd: "/work",
		},
		turns,
	};
}

describe("transcript reducer", () => {
	test("live command tails preserve whole Unicode scalars and later authoritative output across every split", () => {
		const ids = { threadId: "thread-1", turnId: "turn-1" };
		const title = command("shell", "");
		const seed = reduceNotification(emptyTranscript(ids.threadId), {
			...ids,
			type: "itemStarted",
			item: title,
		});
		const stream = (state: typeof seed, delta: string) =>
			reduceNotification(state, {
				...ids,
				type: "delta",
				channel: "command",
				itemId: title.id,
				delta,
			});
		const suffix = `${"文".repeat(21843)}\u001b[31mx`;
		const source = `omit\u{10000}${suffix}`;
		for (const cut of [0, 4, 6, 7, source.length - 2, source.length]) {
			const first = stream(seed, source.slice(0, cut));
			const second = stream(first, source.slice(cut));
			expect(second.items[0]).toMatchObject({
				output: suffix,
				outputTruncated: true,
			});
			const complete = { ...title, output: "final", status: "completed" };
			expect(
				reduceNotification(second, {
					...ids,
					type: "itemCompleted",
					item: complete,
				}).items,
			).toEqual([complete]);
		}
	});
	test("repeated command starts retain one copy of the observed prefix and subsequent output", () => {
		const ids = { threadId: "thread-1", turnId: "turn-1" };
		const started = {
			...ids,
			type: "itemStarted" as const,
			item: command("shell", "first"),
		};
		const running = reduceNotification(emptyTranscript(ids.threadId), started);
		const streamed = reduceNotification(running, {
			...ids,
			type: "delta",
			channel: "command",
			itemId: "shell",
			delta: " second",
		});
		expect(reduceNotification(streamed, started).items).toEqual([
			command("shell", "first second"),
		]);
	});
	test.each([
		{
			kind: "toolCall",
			id: "done",
			name: "read",
			arguments: {},
			output: "ok",
			durationMs: 0,
			status: "completed",
		},
		{
			kind: "fileChange",
			id: "done",
			changes: [],
			review: null,
			status: "declined",
		},
	] as const)("late starts and completions cannot reopen $kind", (item) => {
		const ids = { threadId: "thread-1", turnId: "turn-1" };
		const finished = reduceNotification(emptyTranscript(ids.threadId), {
			...ids,
			type: "itemCompleted",
			item,
		});
		for (const type of ["itemStarted", "itemCompleted"] as const)
			expect(
				reduceNotification(finished, {
					...ids,
					type,
					item: { ...item, status: "inProgress" },
				}).items,
			).toEqual([{ ...item, turnId: ids.turnId }]);
	});
	test.each([
		["agent", agent("row", "final", true)],
		[
			"reasoning",
			{ id: "row", kind: "reasoning", text: "final", complete: true },
		],
		["command", { ...command("row", "final"), status: "completed" }],
		["command", { ...command("row", "final"), status: "failed" }],
	] as const)(
		"keeps the first finished %s row through late deltas and repeated completion (%#)",
		(channel, item) => {
			const ids = { threadId: "thread-1", turnId: "turn-1" };
			const done = reduceNotification(emptyTranscript(ids.threadId), {
				...ids,
				type: "itemCompleted",
				item,
			});
			const late = reduceNotification(done, {
				...ids,
				type: "delta",
				channel,
				itemId: item.id,
				delta: " late",
			});
			const repeated = reduceNotification(late, {
				...ids,
				type: "itemCompleted",
				item:
					item.kind === "commandExecution"
						? { ...item, output: "replacement" }
						: { ...item, text: "replacement" },
			});
			const expected = [{ ...item, turnId: ids.turnId }];
			expect.soft(late.items).toEqual(expected);
			expect(repeated.items).toEqual(expected);
		},
	);

	test("duplicate command keys follow the live stream through tail and interior deltas", () => {
		const ids = { threadId: "thread-1", turnId: "turn-1" };
		const past = { ...command("shell", "prior"), status: "completed" };
		const live = command("shell", "now");
		for (const suffix of [[], [agent("reply", "later", true)]]) {
			const state = transcriptForThread(
				thread([
					{
						id: ids.turnId,
						status: "inProgress",
						error: null,
						items: [past, live, ...suffix],
					},
				]),
			);
			const keys = transcriptRowKeys(state.items);
			const streamed = reduceNotification(state, {
				...ids,
				type: "delta",
				channel: "command",
				itemId: live.id,
				delta: " streaming",
			});
			expect(streamed.items).toEqual([
				past,
				{ ...live, output: "now streaming" },
				...suffix,
			]);
			expect(transcriptRowKeys(streamed.items)).toEqual(keys);
			const finished = { ...live, output: "final", status: "completed" };
			const done = reduceNotification(streamed, {
				...ids,
				type: "itemCompleted",
				item: finished,
			});
			expect(done.items).toEqual([past, finished, ...suffix]);
			expect(transcriptRowKeys(done.items)).toEqual(keys);
		}
	});

	test("judging one duplicate edit keeps its disclosure key and its sibling's review", () => {
		const edit = {
			kind: "fileChange" as const,
			id: "edit",
			turnId: "turn-1",
			status: "completed",
			changes: [],
			review: null,
		};
		const state = transcriptForThread(
			thread([
				{
					id: edit.turnId,
					status: "completed",
					error: null,
					items: [edit, edit],
				},
			]),
		);
		const keys = transcriptRowKeys(state.items);
		const review = { verdict: "clean" as const, summary: "Checked" };
		const judged = reduceNotification(state, {
			type: "toolJudged",
			threadId: "thread-1",
			turnId: edit.turnId,
			itemId: edit.id,
			review,
		});
		expect(judged.items).toEqual([edit, { ...edit, review }]);
		expect(transcriptRowKeys(judged.items)).toEqual(keys);
	});

	test("keeps repeated tool ids distinct by turn during resume and live updates", () => {
		const first = command("call-patch", "first");
		const second = command("call-patch", "second");
		const resumed = transcriptForThread(
			thread([
				{ id: "turn-1", status: "completed", items: [first], error: null },
				{ id: "turn-2", status: "inProgress", items: [second], error: null },
			]),
		);
		expect(resumed.items.map((item) => item.turnId)).toEqual([
			"turn-1",
			"turn-2",
		]);
		const streamed = reduceNotification(resumed, {
			type: "delta",
			channel: "command",
			threadId: "thread-1",
			turnId: "turn-2",
			itemId: "call-patch",
			delta: " output",
		});
		expect(streamed.items).toEqual([
			{ ...first, turnId: "turn-1" },
			{ ...second, turnId: "turn-2", output: "second output" },
		]);
		const completed = {
			...second,
			status: "completed",
			output: "final",
		};
		const notification: AppNotification = {
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-2",
			item: completed,
		};
		const done = reduceNotification(
			reduceNotification(streamed, notification),
			notification,
		);
		expect(done.items).toEqual([
			{ ...first, turnId: "turn-1" },
			{ ...completed, turnId: "turn-2" },
		]);
		const next = reduceNotification(done, {
			type: "itemStarted",
			threadId: "thread-1",
			turnId: "turn-3",
			item: command("call-patch", ""),
		});
		expect(next.items).toHaveLength(3);
		expect(next.items[0]).toEqual(done.items[0]);
		expect(next.items[1]).toEqual(done.items[1]);
		expect(next.items[2]?.turnId).toBe("turn-3");
		const change: TranscriptItem = {
			id: "call-patch",
			kind: "fileChange",
			changes: [],
			status: "completed",
			review: null,
		};
		const history = transcriptForThread(
			thread([
				{ id: "turn-1", status: "completed", items: [change], error: null },
				{ id: "turn-2", status: "completed", items: [change], error: null },
			]),
		);
		const review = {
			verdict: "flagged" as const,
			summary: "Flagged: removed code",
		};
		const judged = reduceNotification(history, {
			type: "toolJudged",
			threadId: "thread-1",
			turnId: "turn-2",
			itemId: "call-patch",
			review,
		});
		expect(judged.items).toEqual([
			{ ...change, turnId: "turn-1" },
			{ ...change, turnId: "turn-2", review },
		]);
		const older = reduceNotification(judged, {
			type: "toolJudged",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "call-patch",
			review,
		});
		expect(older.items[0]).toEqual({ ...change, turnId: "turn-1", review });
		expect(older.items[1]).toBe(judged.items[1]);
	});

	test("keeps two rows for one item id in two turns", () => {
		const row = agent("item-1", "one", true);
		const state = transcriptForThread(
			thread([
				{ id: "turn-1", status: "completed", items: [row], error: null },
				{
					id: "turn-2",
					status: "inProgress",
					items: [agent("item-1", "two", false)],
					error: null,
				},
			]),
		);
		const streamed = reduceNotification(state, {
			type: "delta",
			channel: "agent",
			threadId: "thread-1",
			turnId: "turn-2",
			itemId: "item-1",
			delta: "!",
		});
		expect(streamed.items[0]).toEqual({ ...row, turnId: "turn-1" });
		expect(streamed.items[1]).toEqual({
			...agent("item-1", "two!", false),
			turnId: "turn-2",
		});
		const other = reduceNotification(streamed, {
			type: "delta",
			channel: "agent",
			threadId: "thread-1",
			turnId: "turn-3",
			itemId: "item-1",
			delta: "!",
		});
		expect(other.items[0]).toEqual(streamed.items[0]);
		expect(other.items[1]).toEqual(streamed.items[1]);
	});

	test("concatenates deltas onto the matching item without mutating the previous list", () => {
		const start = emptyTranscript("thread-1");
		const seeded = reduceNotification(start, {
			type: "itemStarted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: agent("item-1", "hel", false),
		});
		const before = seeded.items;
		const next = reduceNotification(seeded, {
			type: "delta",
			channel: "agent",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "item-1",
			delta: "lo",
		});
		expect(before).toEqual([agent("item-1", "hel", false)]);
		expect(next.items).toEqual([agent("item-1", "hello", false)]);
		expect(next.items).not.toBe(before);
	});

	test("tracks turn status from started through completed and keeps the turn error", () => {
		const started = reduceNotification(emptyTranscript("thread-1"), {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { id: "turn-1", status: "inProgress", items: [], error: null },
		});
		expect(started.turnId).toBe("turn-1");
		expect(started.turnStatus).toBe("inProgress");
		const completed = reduceNotification(started, {
			type: "turnCompleted",
			threadId: "thread-1",
			turn: { id: "turn-1", status: "failed", items: [], error: "boom" },
		});
		expect(completed.turnStatus).toBe("failed");
		expect(completed.error).toBe("boom");
		expect(started.turnStatus).toBe("inProgress");
	});

	test("keeps the start of the open turn for the live counter", () => {
		const started = reduceNotification(emptyTranscript("thread-1"), {
			type: "turnStarted",
			threadId: "thread-1",
			turn: {
				id: "turn-1",
				status: "inProgress",
				items: [],
				error: null,
				startedAtMs: 5000,
			},
		});
		expect(started.turnStartedAtMs).toBe(5000);
		const completed = reduceNotification(started, {
			type: "turnCompleted",
			threadId: "thread-1",
			turn: {
				id: "turn-1",
				status: "completed",
				items: [],
				error: null,
				startedAtMs: 5000,
			},
		});
		expect(completed.turnStartedAtMs).toBe(5000);
		const withoutTimestamp = reduceNotification(started, {
			type: "turnCompleted",
			threadId: "thread-1",
			turn: { id: "turn-1", status: "completed", items: [], error: null },
		});
		expect(withoutTimestamp.turnStartedAtMs).toBe(5000);
		const otherTurn = reduceNotification(completed, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { id: "turn-2", status: "inProgress", items: [], error: null },
		});
		expect(otherTurn.turnStartedAtMs).toBeNull();
	});

	test("a notification that names another turn drops the earlier turn start", () => {
		const first = reduceNotification(emptyTranscript("thread-1"), {
			type: "turnStarted",
			threadId: "thread-1",
			turn: {
				id: "turn-1",
				status: "inProgress",
				items: [],
				error: null,
				startedAtMs: 5000,
			},
		});
		const sameTurn = reduceNotification(first, {
			type: "itemStarted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: agent("item-1", "one", false),
		});
		expect(sameTurn.turnStartedAtMs).toBe(5000);
		const later: readonly AppNotification[] = [
			{
				type: "itemStarted",
				threadId: "thread-1",
				turnId: "turn-2",
				item: agent("item-2", "two", false),
			},
			{
				type: "itemCompleted",
				threadId: "thread-1",
				turnId: "turn-2",
				item: agent("item-2", "two", true),
			},
			{
				type: "delta",
				channel: "agent",
				threadId: "thread-1",
				turnId: "turn-2",
				itemId: "item-2",
				delta: "!",
			},
			{
				type: "error",
				threadId: "thread-1",
				turnId: "turn-2",
				message: "rate limited",
				willRetry: true,
			},
			{
				type: "turnCompleted",
				threadId: "thread-1",
				turn: { id: "turn-2", status: "completed", items: [], error: null },
			},
		];
		for (const notification of later) {
			const moved = reduceNotification(sameTurn, notification);
			expect(moved.turnId, notification.type).toBe("turn-2");
			expect(moved.turnStartedAtMs, notification.type).toBeNull();
			const started = reduceNotification(moved, {
				type: "turnStarted",
				threadId: "thread-1",
				turn: { id: "turn-2", status: "inProgress", items: [], error: null },
			});
			expect(started.turnStartedAtMs, notification.type).toBeNull();
		}
	});

	test("keeps the turn start when the turn/start response follows the turn/started notification", () => {
		const notified = reduceNotification(emptyTranscript("thread-1"), {
			type: "turnStarted",
			threadId: "thread-1",
			turn: {
				id: "turn-2",
				status: "inProgress",
				items: [],
				error: null,
				startedAtMs: 1_000_000,
			},
		});
		expect(notified.turnStartedAtMs).toBe(1_000_000);
		const response = reduceNotification(notified, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { id: "turn-2", status: "inProgress", items: [], error: null },
		});
		expect(response.turnStartedAtMs).toBe(1_000_000);
		const otherTurn = reduceNotification(notified, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { id: "turn-3", status: "inProgress", items: [], error: null },
		});
		expect(otherTurn.turnStartedAtMs).toBeNull();
	});

	test("hydrates turns in order and keeps the last turn status", () => {
		const state = transcriptForThread(
			thread([
				{
					id: "turn-1",
					status: "completed",
					items: [agent("a", "one", true), command("c", "out")],
					error: null,
				},
				{
					id: "turn-2",
					status: "interrupted",
					items: [agent("b", "two", true)],
					error: "stopped",
				},
			]),
		);
		expect(state.items.map((item) => item.id)).toEqual(["a", "c", "b"]);
		expect(state.turnId).toBe("turn-2");
		expect(state.turnStatus).toBe("interrupted");
		expect(state.error).toBe("stopped");
	});

	test("creates an in-progress item when a delta arrives before item/started", () => {
		const next = reduceNotification(emptyTranscript("thread-1"), {
			type: "delta",
			channel: "command",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "cmd-1",
			delta: "hi",
		});
		expect(next.items).toEqual([
			{
				id: "cmd-1",
				turnId: "turn-1",
				kind: "commandExecution",
				command: "",
				output: "hi",
				status: "inProgress",
				exitCode: null,
				durationMs: null,
			},
		]);
		const grown = reduceNotification(next, {
			type: "delta",
			channel: "command",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "cmd-1",
			delta: "!",
		});
		expect(grown.items[0]).toMatchObject({ output: "hi!" });
		const started = reduceNotification(grown, {
			type: "itemStarted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: {
				id: "cmd-1",
				kind: "commandExecution",
				command: "pwd",
				output: "",
				status: "inProgress",
				exitCode: null,
				durationMs: null,
			},
		});
		expect(started.items).toEqual([
			{
				id: "cmd-1",
				turnId: "turn-1",
				kind: "commandExecution",
				command: "pwd",
				output: "hi!",
				status: "inProgress",
				exitCode: null,
				durationMs: null,
			},
		]);
	});

	test("keeps the latest plan for the current turn and clears it on a new turn", () => {
		const steps = [{ step: "fix", status: "inProgress" as const }];
		const planned = reduceNotification(emptyTranscript("thread-1"), {
			type: "plan",
			threadId: "thread-1",
			turnId: "turn-1",
			explanation: null,
			steps,
		});
		expect(planned.plan).toEqual({
			turnId: "turn-1",
			explanation: null,
			steps,
		});
		const otherThread = reduceNotification(planned, {
			type: "plan",
			threadId: "thread-2",
			turnId: "turn-9",
			explanation: null,
			steps: [],
		});
		expect(otherThread).toBe(planned);
		const turn = { status: "inProgress" as const, items: [], error: null };
		const sameTurn = reduceNotification(planned, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { ...turn, id: "turn-1" },
		});
		expect(sameTurn.plan).toEqual(planned.plan);
		const nextTurn = reduceNotification(planned, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { ...turn, id: "turn-2" },
		});
		expect(nextTurn.plan).toBeNull();
	});
});

describe("approval tracking", () => {
	const request: ApprovalRequest = {
		id: 7,
		method: "item/commandExecution/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "cmd-1",
		title: "Run ls",
		detail: "ls",
		reason: null,
	};

	function statusLabel(
		approvals: readonly ServerRequest[],
		itemId: string,
	): string {
		const key = stateKey(
			itemDisplayStatus(
				{ status: "inProgress", id: itemId, turnId: request.turnId },
				"thread-1",
				itemsAwaitingApproval(approvals, "thread-1", []),
			),
		);
		return key === null ? "inProgress" : stateWords[key];
	}

	test("labels the requested item as waiting until the request resolves", () => {
		const pending = trackRequest([], request);
		expect(statusLabel(pending, "cmd-1")).toBe("Waiting");
		expect(statusLabel(pending, "cmd-2")).toBe("Working");
		const resolved = resolveRequest(pending, request.id);
		expect(statusLabel(resolved, "cmd-1")).toBe("Working");
	});

	test("keeps finished items and other threads on their own status", () => {
		const pending = trackRequest([], {
			...request,
			method: "item/fileChange/requestApproval",
		});
		const awaiting = itemsAwaitingApproval(pending, "thread-1", []);
		expect(
			itemDisplayStatus(
				{ status: "completed", id: "cmd-1", turnId: "turn-1" },
				"thread-1",
				awaiting,
			),
		).toBe("completed");
		expect(itemsAwaitingApproval(pending, "thread-2", []).size).toBe(0);
		expect(
			itemDisplayStatus(
				{ status: "inProgress", id: "cmd-1", turnId: "turn-2" },
				"thread-1",
				awaiting,
			),
		).toBe("inProgress");
	});

	test('trackRequest distinguishes numeric id 7 from string id "7"', () => {
		const stringRequest: ApprovalRequest = { ...request, id: "7" };
		const queue = trackRequest(trackRequest([], request), stringRequest);
		expect(queue).toEqual([request, stringRequest]);
		const redelivered: ApprovalRequest = { ...request, detail: "ls -la" };
		const again = trackRequest(queue, redelivered);
		expect(again).toStrictEqual([redelivered, stringRequest]);
		expect(again[0]).toBe(redelivered);
		expect(again[1]).toBe(stringRequest);
	});
});

describe("active approval filtering", () => {
	const first: ApprovalRequest = {
		id: 7,
		method: "item/commandExecution/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "cmd-1",
		title: "Run ls",
		detail: "ls",
		reason: null,
	};
	const other: ApprovalRequest = { ...first, id: 8, threadId: "thread-2" };

	test("shows the approval that belongs to the active thread", () => {
		expect(activeRequest([other, first], "thread-1", [])).toBe(first);
		expect(activeRequest([other, first], "thread-2", [])).toBe(other);
	});

	test("a re-delivered request keeps its place in the queue", () => {
		const younger: ApprovalRequest = { ...first, id: 9, itemId: "cmd-2" };
		const redelivered: ApprovalRequest = { ...first, detail: "ls -la" };
		const queue = trackRequest(trackRequest([], first), younger);
		const again = trackRequest(queue, redelivered);
		expect(again).toStrictEqual([redelivered, younger]);
		expect(activeRequest(again, "thread-1", [])).toBe(redelivered);
	});

	test("shows nothing when no approval belongs to the active thread", () => {
		expect(activeRequest([other], "thread-1", [])).toBeNull();
		expect(activeRequest([other], null, [])).toBeNull();
	});

	test("pins shownID so arriving or newly visible requests never hijack the active card", () => {
		const childReq: ApprovalRequest = {
			...first,
			id: "req-child",
			threadId: "child-1",
			itemId: "cmd-child",
		};
		const questionReq: QuestionRequest = {
			id: "req-question",
			method: "item/tool/requestUserInput",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "q-1",
			questions: [],
		};

		const initial = selectActiveRequest(
			[childReq, first],
			"thread-1",
			[],
			null,
		);
		expect(initial).toEqual({ request: first, shownID: first.id });

		const afterChildAppears = selectActiveRequest(
			[childReq, first],
			"thread-1",
			["child-1"],
			initial.shownID,
		);
		expect(afterChildAppears).toEqual({ request: first, shownID: first.id });

		const afterQuestionPrepend = selectActiveRequest(
			[questionReq, childReq, first],
			"thread-1",
			["child-1"],
			afterChildAppears.shownID,
		);
		expect(afterQuestionPrepend).toEqual({ request: first, shownID: first.id });

		const afterResolved = selectActiveRequest(
			resolveRequest([questionReq, childReq, first], first.id),
			"thread-1",
			["child-1"],
			afterQuestionPrepend.shownID,
		);
		expect(afterResolved).toEqual({
			request: questionReq,
			shownID: questionReq.id,
		});

		const afterThreadSwitch = selectActiveRequest(
			[questionReq, other],
			"thread-2",
			[],
			afterResolved.shownID,
		);
		expect(afterThreadSwitch).toEqual({ request: other, shownID: other.id });

		const zeroId: ApprovalRequest = { ...first, id: 0, itemId: "cmd-0" };
		expect(activeRequest([other, first, zeroId], "thread-1", [], 0)).toBe(
			zeroId,
		);
	});
});

function fileChange(path: string): FileChange {
	return {
		path,
		diff: `diff ${path}`,
		kind: "modified",
		diffOmitted: false,
	};
}

function approvalRequest(
	id: string | number,
	threadId: string,
	itemId: string,
): ApprovalRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId,
		turnId: "turn-1",
		itemId,
		title: "Run ls",
		detail: "ls",
		reason: null,
	};
}

function questionRequest(
	id: string | number,
	threadId: string,
): QuestionRequest {
	return {
		id,
		method: "item/tool/requestUserInput",
		threadId,
		turnId: "turn-1",
		itemId: "q-1",
		questions: [],
	};
}

describe("offered patch changes", () => {
	test("keeps each turn's changes separate when two turns reuse one item id and returns null for an unrecorded turn", () => {
		let patches: PatchChanges = {};
		patches = recordPatchChanges(patches, "thread-1", "turn-1", "call-1", [
			fileChange("a.ts"),
		]);
		patches = recordPatchChanges(patches, "thread-1", "turn-2", "call-1", [
			fileChange("b.ts"),
		]);
		expect(patchChangesFor(patches, "thread-1", "turn-1", "call-1")).toEqual([
			fileChange("a.ts"),
		]);
		expect(patchChangesFor(patches, "thread-1", "turn-2", "call-1")).toEqual([
			fileChange("b.ts"),
		]);
		expect(patchChangesFor(patches, "thread-1", "turn-3", "call-1")).toBeNull();
	});

	test("keeps own thread and child thread changes separate for the same turn and item", () => {
		let patches: PatchChanges = {};
		patches = recordPatchChanges(patches, "thread-1", "turn-1", "call-1", [
			fileChange("a.ts"),
		]);
		patches = recordPatchChanges(patches, "child-1", "turn-1", "call-1", [
			fileChange("b.ts"),
		]);
		expect(patchChangesFor(patches, "thread-1", "turn-1", "call-1")).toEqual([
			fileChange("a.ts"),
		]);
		expect(patchChangesFor(patches, "child-1", "turn-1", "call-1")).toEqual([
			fileChange("b.ts"),
		]);
	});

	test("records prototype-like ids and reads them back without polluting a fresh object", () => {
		for (const itemId of ["__proto__", "constructor", "toString"]) {
			const patches = recordPatchChanges({}, "thread-1", "turn-1", itemId, [
				fileChange("a.ts"),
			]);
			expect(patchChangesFor(patches, "thread-1", "turn-1", itemId)).toEqual([
				fileChange("a.ts"),
			]);
		}
		expect(patchChangesFor({}, "thread-1", "turn-1", "__proto__")).toBeNull();
		expect(patchChangesFor({}, "__proto__", "turn-1", "item-1")).toBeNull();
		const threadPatches = recordPatchChanges(
			{},
			"__proto__",
			"turn-1",
			"item-1",
			[fileChange("b.ts")],
		);
		expect(
			patchChangesFor(threadPatches, "__proto__", "turn-1", "item-1"),
		).toEqual([fileChange("b.ts")]);
		const turnPatches = recordPatchChanges(
			{},
			"thread-1",
			"__proto__",
			"item-1",
			[fileChange("c.ts")],
		);
		expect(
			patchChangesFor(turnPatches, "thread-1", "__proto__", "item-1"),
		).toEqual([fileChange("c.ts")]);
		const fresh: Record<string, unknown> = {};
		expect(Object.keys(fresh)).toEqual([]);
		expect(Object.hasOwn(fresh, "polluted")).toBe(false);
		expect(Object.hasOwn(fresh, "turn-1")).toBe(false);
		expect(Object.hasOwn(fresh, "item-1")).toBe(false);
	});

	test("forgetPatchChanges removes only the requested turn triple and returns the identical patches for an unknown request", () => {
		let patches: PatchChanges = {};
		patches = recordPatchChanges(patches, "thread-1", "turn-1", "call-1", [
			fileChange("a.ts"),
		]);
		patches = recordPatchChanges(patches, "thread-1", "turn-2", "call-1", [
			fileChange("b.ts"),
		]);
		const forgotten = forgetPatchChanges(
			patches,
			approvalRequest(7, "thread-1", "call-1"),
		);
		expect(
			patchChangesFor(forgotten, "thread-1", "turn-1", "call-1"),
		).toBeNull();
		expect(patchChangesFor(forgotten, "thread-1", "turn-2", "call-1")).toEqual([
			fileChange("b.ts"),
		]);
		expect(
			forgetPatchChanges(patches, {
				...approvalRequest(9, "thread-1", "call-1"),
				turnId: "turn-9",
			}),
		).toBe(patches);
	});

	test("forgetPatchChanges drops the emptied turn key while keeping sibling items, sibling turns and re-recording", () => {
		let patches: PatchChanges = {};
		patches = recordPatchChanges(patches, "thread-1", "turn-1", "call-1", [
			fileChange("a.ts"),
		]);
		patches = recordPatchChanges(patches, "thread-1", "turn-1", "call-2", [
			fileChange("b.ts"),
		]);
		patches = recordPatchChanges(patches, "thread-1", "turn-2", "call-1", [
			fileChange("c.ts"),
		]);
		const forgotten = forgetPatchChanges(
			patches,
			approvalRequest(7, "thread-1", "call-1"),
		);
		expect(
			patchChangesFor(forgotten, "thread-1", "turn-1", "call-1"),
		).toBeNull();
		expect(patchChangesFor(forgotten, "thread-1", "turn-1", "call-2")).toEqual([
			fileChange("b.ts"),
		]);
		expect(Object.hasOwn(forgotten["thread-1"] ?? {}, "turn-1")).toBe(true);
		const forgottenSibling = forgetPatchChanges(
			forgotten,
			approvalRequest(8, "thread-1", "call-2"),
		);
		expect(Object.hasOwn(forgottenSibling, "thread-1")).toBe(true);
		expect(Object.hasOwn(forgottenSibling["thread-1"] ?? {}, "turn-1")).toBe(
			false,
		);
		expect(
			patchChangesFor(forgottenSibling, "thread-1", "turn-2", "call-1"),
		).toEqual([fileChange("c.ts")]);
		const rerecorded = recordPatchChanges(
			forgottenSibling,
			"thread-1",
			"turn-1",
			"call-1",
			[fileChange("a2.ts")],
		);
		expect(patchChangesFor(rerecorded, "thread-1", "turn-1", "call-1")).toEqual(
			[fileChange("a2.ts")],
		);
	});

	test("keepPendingPatchChanges keeps only the delivered request triple", () => {
		const request = approvalRequest(7, "thread-1", "call-1");
		let patches: PatchChanges = {};
		patches = recordPatchChanges(patches, "thread-1", "turn-1", "call-1", [
			fileChange("a.ts"),
		]);
		patches = recordPatchChanges(patches, "thread-1", "turn-2", "call-1", [
			fileChange("b.ts"),
		]);
		const kept = keepPendingPatchChanges(patches, [request]);
		expect(patchChangesFor(kept, "thread-1", "turn-1", "call-1")).toEqual([
			fileChange("a.ts"),
		]);
		expect(patchChangesFor(kept, "thread-1", "turn-2", "call-1")).toBeNull();
		expect(keepPendingPatchChanges(patches, [])).toEqual({});
		const repeated = keepPendingPatchChanges(patches, [request, request]);
		expect(patchChangesFor(repeated, "thread-1", "turn-1", "call-1")).toEqual([
			fileChange("a.ts"),
		]);
		expect(
			patchChangesFor(repeated, "thread-1", "turn-2", "call-1"),
		).toBeNull();
	});
});

describe("family heads", () => {
	test("keeps the oldest receipt per thread root across approval and question kinds in array order", () => {
		const knownChildren = {
			"root-1": ["child-1"],
			"root-2": ["child-2"],
		};
		const first = approvalRequest(99, "child-1", "cmd-99");
		const youngerQuestion = questionRequest(1, "root-1");
		const secondRoot = approvalRequest(2, "child-2", "cmd-2");
		const heads = familyHeads(
			[first, youngerQuestion, secondRoot],
			knownChildren,
			null,
		);
		expect(heads).toEqual([first, secondRoot]);
		expect(heads[0]).toBe(first);
		expect(heads[1]).toBe(secondRoot);
	});

	test("lets a pinned delivered younger request replace the older head of its root", () => {
		const knownChildren = { "thread-1": ["child-1"] };
		const older = approvalRequest(7, "thread-1", "cmd-older");
		const younger = approvalRequest(8, "child-1", "cmd-younger");
		const requests = [older, younger];
		expect(familyHeads(requests, knownChildren, younger)).toEqual([younger]);
		expect(familyHeads(requests, knownChildren, younger)[0]).toBe(younger);
		const clone = { ...younger };
		expect(familyHeads(requests, knownChildren, clone)).toEqual([older]);
		expect(familyHeads(requests, knownChildren, clone)[0]).toBe(older);
		expect(
			familyHeads(requests, knownChildren, { ...younger, id: "8" }),
		).toEqual([older]);
		expect(
			familyHeads(requests, knownChildren, { ...younger, id: 404 }),
		).toEqual([older]);
	});

	test("keeps a redelivered request as head in place and promotes the next receipt when the head is released", () => {
		const first = approvalRequest(7, "thread-1", "cmd-1");
		const second = approvalRequest(8, "thread-1", "cmd-2");
		const redelivered: ApprovalRequest = { ...first, detail: "ls -la" };
		const queue = trackRequest(
			trackRequest(trackRequest([], first), second),
			redelivered,
		);
		expect(queue).toStrictEqual([redelivered, second]);
		const heads = familyHeads(queue, {}, null);
		expect(heads).toEqual([redelivered]);
		expect(heads[0]).toBe(redelivered);
		const remaining = resolveRequest(queue, redelivered.id);
		expect(remaining).toEqual([second]);
		expect(familyHeads(remaining, {}, redelivered)).toEqual([second]);
		expect(familyHeads(remaining, {}, redelivered)[0]).toBe(second);
	});

	test("counts a raw repeated delivery of the same request once", () => {
		const request = approvalRequest(7, "thread-1", "cmd-1");
		const otherRoot = approvalRequest(8, "thread-2", "cmd-2");
		const heads = familyHeads([request, otherRoot, request], {}, null);
		expect(heads).toEqual([request, otherRoot]);
		expect(heads.filter((head) => head === request)).toHaveLength(1);
	});

	test("terminates with one head for a knownChildren cycle", () => {
		const knownChildren = {
			a: ["b"],
			b: ["a"],
		};
		const first = approvalRequest(1, "a", "cmd-a");
		const second = approvalRequest(2, "b", "cmd-b");
		const third = questionRequest(3, "a");
		expect(familyHeads([first, second, third], knownChildren, null)).toEqual([
			first,
		]);
	});

	test("keeps the first receipt per family when a shared child of two roots has overlapping descendants", () => {
		const knownChildren = {
			"root-a": ["shared-1"],
			"root-b": ["shared-1"],
			"shared-1": ["leaf-1"],
		};
		const leaf = approvalRequest(11, "leaf-1", "cmd-leaf");
		const rootB = approvalRequest(12, "root-b", "cmd-root-b");
		const shared = approvalRequest(13, "shared-1", "cmd-shared");
		const heads = familyHeads([leaf, rootB, shared], knownChildren, null);
		expect(heads).toEqual([leaf, rootB]);
		expect(heads[0]).toBe(leaf);
		expect(heads[1]).toBe(rootB);
		const reversed = familyHeads([shared, rootB, leaf], knownChildren, null);
		expect(reversed).toEqual([shared, rootB]);
		expect(reversed[0]).toBe(shared);
	});

	test("groups a tail into the cycle it enters, ties the cycle deterministically and keeps other families separate", () => {
		const knownChildren = {
			"cy-c": ["tail-9", "cy-b"],
			"cy-b": ["cy-c"],
		};
		const tail = approvalRequest(31, "tail-9", "cmd-tail");
		const other = approvalRequest(32, "other-1", "cmd-other");
		const cyB = approvalRequest(33, "cy-b", "cmd-cy-b");
		const cyC = questionRequest(34, "cy-c");
		const heads = familyHeads([tail, other, cyB, cyC], knownChildren, null);
		expect(heads).toEqual([tail, other]);
		expect(heads[0]).toBe(tail);
		expect(heads[1]).toBe(other);
		expect(familyHeads([cyB, tail], knownChildren, null)).toEqual([cyB]);
		expect(familyHeads([cyC, tail], knownChildren, null)).toEqual([cyC]);
		const selfRequest = approvalRequest(35, "self-1", "cmd-self");
		expect(
			familyHeads([selfRequest, other], { "self-1": ["self-1"] }, null),
		).toEqual([selfRequest, other]);
	});

	test("resolves overlapping ancestor paths in a deep chain to one family head regardless of receipt order", () => {
		const knownChildren = {
			"chain-root": ["node-1"],
			"node-1": ["node-2"],
			"node-2": ["node-3"],
			"node-3": ["node-4"],
			"node-4": ["node-5"],
		};
		const rootRequest = approvalRequest(21, "chain-root", "cmd-root");
		const shallow = approvalRequest(22, "node-1", "cmd-shallow");
		const mid = approvalRequest(23, "node-3", "cmd-mid");
		const deep = approvalRequest(24, "node-5", "cmd-deep");
		const reversed = familyHeads(
			[deep, mid, shallow, rootRequest],
			knownChildren,
			null,
		);
		expect(reversed).toEqual([deep]);
		expect(reversed[0]).toBe(deep);
		expect(
			familyHeads([rootRequest, shallow, mid, deep], knownChildren, null),
		).toEqual([rootRequest]);
		const question = questionRequest(25, "node-4");
		expect(familyHeads([question, deep], knownChildren, null)).toEqual([
			question,
		]);
	});

	test("treats numeric 7 and string '7' as distinct deliveries while a repeated numeric id is deduped once", () => {
		const numeric = approvalRequest(7, "thread-1", "cmd-num");
		const numericAgain = approvalRequest(7, "thread-2", "cmd-num-again");
		const numericString = approvalRequest("7", "thread-2", "cmd-str");
		const heads = familyHeads([numeric, numericAgain, numericString], {}, null);
		expect(heads).toEqual([numeric, numericString]);
		expect(heads[0]).toBe(numeric);
		expect(heads[1]).toBe(numericString);
		expect(familyHeads([numericString, numeric], {}, null)).toEqual([
			numericString,
			numeric,
		]);
	});

	test("grants no pinned privilege to an in-array object whose typed id an earlier delivered object already claimed", () => {
		const knownChildren = { "thread-1": ["child-1"] };
		const older = approvalRequest(7, "thread-1", "cmd-older");
		const delivered = approvalRequest(8, "child-1", "cmd-delivered");
		const pinnedDuplicate = approvalRequest(8, "child-1", "cmd-duplicate");
		const requests = [older, delivered, pinnedDuplicate];
		const heads = familyHeads(requests, knownChildren, pinnedDuplicate);
		expect(heads).toEqual([older]);
		expect(heads[0]).toBe(older);
		expect(familyHeads(requests, knownChildren, delivered)).toEqual([
			delivered,
		]);
		expect(familyHeads(requests, knownChildren, delivered)[0]).toBe(delivered);
	});
});

describe("followup queue", () => {
	test("drops the head of the queue after a successful send", () => {
		expect(dropSentFollowup(["first", "second"])).toEqual(["second"]);
	});

	test("keeps an empty queue empty", () => {
		expect(dropSentFollowup([])).toEqual([]);
	});
});

describe("transcript autoscroll state machine", () => {
	test("follows resize while anchored to the bottom on an open thread", () => {
		const following = initialScrollFollow();
		expect(shouldFollowResize(following, true)).toBe(true);
		expect(shouldFollowResize(following, false)).toBe(false);
	});

	test("disengages immediately on upward user input and does not snap back on small scroll delta", () => {
		const start = initialScrollFollow();
		const disengaged = onScrollUpIntent(start, 500, true);
		expect(disengaged.mode).toBe("scrolledBack");
		expect(shouldFollowResize(disengaged, true)).toBe(false);

		const smallUpwardDelta = onScrollPosition(disengaged, 492, 8);
		expect(smallUpwardDelta.mode).toBe("scrolledBack");
		expect(smallUpwardDelta.disengagedByUpwardInput).toBe(true);

		const returnedToFloor = onScrollPosition(smallUpwardDelta, 500, 0);
		expect(returnedToFloor.mode).toBe("following");
		expect(returnedToFloor.disengagedByUpwardInput).toBe(false);
	});

	test("ignores upward intent when the container has no overflow", () => {
		const start = initialScrollFollow();
		expect(onScrollUpIntent(start, 0, false)).toBe(start);
	});

	test("counts unseen items while scrolled back and resets on jump or user submit", () => {
		const away = onScrollPosition(initialScrollFollow(), 100, 400);
		const withNew = onTranscriptItemsAdded(away, 2);
		expect(withNew.unseen).toBe(2);
		expect(shouldFollowResize(withNew, true)).toBe(false);

		const afterUserSubmit = onTranscriptItemsAdded(withNew, 1, true);
		expect(afterUserSubmit.mode).toBe("following");
		expect(afterUserSubmit.unseen).toBe(0);

		const jumped = onJumpToLatest(800);
		expect(jumped.mode).toBe("following");
		expect(jumped.unseen).toBe(0);
	});
});

describe("dalgona candy state machine", () => {
	function runTurn(
		state: ReturnType<typeof emptyTranscript>,
		turnId: string,
		status: "completed" | "failed",
		exitCode: number | null,
	) {
		const started = reduceNotification(state, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { id: turnId, status: "inProgress", items: [], error: null },
		});
		const withCmd =
			exitCode === null
				? started
				: reduceNotification(started, {
						type: "itemCompleted",
						threadId: "thread-1",
						turnId,
						item: {
							id: `cmd-${turnId}`,
							kind: "commandExecution",
							command: "just test",
							output: exitCode === 0 ? "ok" : "fail",
							status: exitCode === 0 ? "completed" : "failed",
							exitCode,
							durationMs: 100,
						},
					});
		return reduceNotification(withCmd, {
			type: "turnCompleted",
			threadId: "thread-1",
			turn: {
				id: turnId,
				status,
				items: [],
				error: status === "failed" ? "boom" : null,
			},
		});
	}

	test("transitions intact -> hairline-crack at 85% context and heals below 85%", () => {
		const base = emptyTranscript("thread-1");
		expect(deriveCandyStatus(base, 84)).toEqual({
			state: "intact",
			label: "Ready",
		});
		expect(deriveCandyStatus(base, 85)).toEqual({
			state: "hairline-crack",
			label: "High context · 85%+",
		});
		expect(deriveCandyStatus(base, 40)).toEqual({
			state: "intact",
			label: "Ready",
		});
	});

	test("cracks after 3 consecutive failing verification turns without double-counting error plus turnCompleted", () => {
		let state = emptyTranscript("thread-1");
		state = runTurn(state, "t1", "completed", 1);
		expect(state.consecutiveVerificationFailures).toBe(1);
		expect(deriveCandyStatus(state, 20)).toEqual({
			state: "intact",
			label: "Ready",
		});

		state = reduceNotification(state, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { id: "t2", status: "inProgress", items: [], error: null },
		});
		state = reduceNotification(state, {
			type: "error",
			threadId: "thread-1",
			turnId: "t2",
			message: "timeout",
			willRetry: false,
		});
		state = reduceNotification(state, {
			type: "turnCompleted",
			threadId: "thread-1",
			turn: { id: "t2", status: "failed", items: [], error: "timeout" },
		});
		expect(state.consecutiveVerificationFailures).toBe(2);
		expect(deriveCandyStatus(state, 20).state).toBe("intact");

		state = runTurn(state, "t3", "completed", 2);
		expect(state.consecutiveVerificationFailures).toBe(3);
		expect(deriveCandyStatus(state, 20)).toEqual({
			state: "hairline-crack",
			label: "Stuck · 3 fails",
		});

		const compacted = reduceNotification(state, {
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "t3",
			item: { id: "compact-1", kind: "contextCompaction" },
		});
		expect(deriveCandyStatus(compacted, 20)).toEqual({
			state: "intact",
			label: "Ready",
		});

		const healedByVerify = runTurn(state, "t4", "completed", 0);
		expect(deriveCandyStatus(healedByVerify, 20)).toEqual({
			state: "stamped-clean",
			label: "Verified",
		});

		const nextSubmit = reduceNotification(healedByVerify, {
			type: "turnStarted",
			threadId: "thread-1",
			turn: { id: "t5", status: "inProgress", items: [], error: null },
		});
		expect(deriveCandyStatus(nextSubmit, 20)).toEqual({
			state: "intact",
			label: "Ready",
		});
	});

	test("reconstructs verified and strained candy states when hydrating thread history", () => {
		const passedCmd: TranscriptItem = {
			id: "c1",
			kind: "commandExecution",
			command: "go test",
			output: "ok",
			status: "completed",
			exitCode: 0,
			durationMs: 12,
		};
		const failedCmd: TranscriptItem = {
			id: "c2",
			kind: "commandExecution",
			command: "go test",
			output: "fail",
			status: "failed",
			exitCode: 1,
			durationMs: 12,
		};
		const verified = transcriptForThread(
			thread([
				{ id: "t1", status: "completed", items: [passedCmd], error: null },
			]),
		);
		expect(deriveCandyStatus(verified, 10)).toEqual({
			state: "stamped-clean",
			label: "Verified",
		});

		const strained = transcriptForThread(
			thread([
				{ id: "t1", status: "completed", items: [failedCmd], error: null },
				{ id: "t2", status: "failed", items: [], error: "err" },
				{ id: "t3", status: "completed", items: [failedCmd], error: null },
			]),
		);
		expect(deriveCandyStatus(strained, 10)).toEqual({
			state: "hairline-crack",
			label: "Stuck · 3 fails",
		});
	});
});

describe("visualViewport mobile keyboard sync", () => {
	test("computes keyboard height and bottom offset for iOS overlays and falls back cleanly", () => {
		expect(computeVisualViewportMetrics(812, null)).toEqual({
			height: "100dvh",
			bottomOffset: "0px",
		});
		expect(
			computeVisualViewportMetrics(812, { height: 480, offsetTop: 0 }),
		).toEqual({
			height: "480px",
			bottomOffset: "332px",
		});
		expect(
			computeVisualViewportMetrics(812, { height: 480, offsetTop: 20 }),
		).toEqual({
			height: "480px",
			bottomOffset: "312px",
		});
		expect(
			computeVisualViewportMetrics(500, { height: 500, offsetTop: 0 }),
		).toEqual({
			height: "500px",
			bottomOffset: "0px",
		});
	});
});

describe("labels", () => {
	test("summarizes advisor state as text", () => {
		expect(advisorLabel({ kind: "unknown" })).toBeNull();
		expect(advisorLabel({ kind: "off" })).toBe("off");
		const advisor = { name: "advisor", model: "gpt", notes: 1 };
		expect(
			advisorLabel({
				kind: "loaded",
				advisors: [{ ...advisor, status: "reviewing" }],
			}),
		).toBe("reviewing · 1 note");
		expect(
			advisorLabel({
				kind: "loaded",
				advisors: [
					{ ...advisor, status: "reviewing" },
					{ ...advisor, name: "b", status: "disabled", notes: 0 },
				],
			}),
		).toBe("2 advisors · 1 reviewing");
	});

	test("names statuses and item kinds in plain words", () => {
		const key = stateKey("inProgress");
		expect(key && stateWords[key]).toBe("Working");
		expect(stateKey("custom")).toBeNull();
		expect(kindLabel("webSearch")).toBe("Web search");
		expect(kindLabel("imageGeneration")).toBe("Image generation");
	});
});

describe("open thread notification", () => {
	test("a completed turn ends the running state and allows the queued follow-up", () => {
		const running = applyOpenThreadNotification(
			{
				transcript: emptyTranscript("thread-1"),
				knownChildren: {},
				activeThreadId: "thread-1",
			},
			{
				type: "turnStarted",
				threadId: "thread-1",
				turn: { id: "turn-1", status: "inProgress", items: [], error: null },
			},
		);
		expect(running.transcript.turnStatus).toBe("inProgress");
		expect(running.sendFollowup).toBe(false);
		const done = applyOpenThreadNotification(
			{
				transcript: running.transcript,
				knownChildren: running.knownChildren,
				activeThreadId: "thread-1",
			},
			{
				type: "turnCompleted",
				threadId: "thread-1",
				turn: { id: "turn-1", status: "completed", items: [], error: null },
			},
		);
		expect(done.transcript.turnStatus).toBe("completed");
		expect(done.sendFollowup).toBe(true);
	});

	test("a spawned child records the link on the open thread", () => {
		const update = applyOpenThreadNotification(
			{
				transcript: emptyTranscript("thread-1"),
				knownChildren: {},
				activeThreadId: "thread-1",
			},
			{ type: "childSpawned", threadId: "thread-1", childId: "child-1" },
		);
		expect(update.knownChildren).toEqual({ "thread-1": ["child-1"] });
		expect(update.transcript.childThreadIds).toEqual(["child-1"]);
		expect(update.sendFollowup).toBe(false);
	});

	test("a notification for another thread changes nothing", () => {
		const transcript = emptyTranscript("thread-1");
		const knownChildren = {};
		const update = applyOpenThreadNotification(
			{ transcript, knownChildren, activeThreadId: "thread-1" },
			{
				type: "delta",
				channel: "agent",
				threadId: "thread-2",
				turnId: "turn-9",
				itemId: "item-9",
				delta: "nope",
			},
		);
		expect(update.transcript).toBe(transcript);
		expect(update.knownChildren).toBe(knownChildren);
		expect(update.sendFollowup).toBe(false);
	});

	test("a failed turn ends the running state without allowing the queued follow-up", () => {
		const running = applyOpenThreadNotification(
			{
				transcript: emptyTranscript("thread-1"),
				knownChildren: {},
				activeThreadId: "thread-1",
			},
			{
				type: "turnStarted",
				threadId: "thread-1",
				turn: { id: "turn-1", status: "inProgress", items: [], error: null },
			},
		);
		const done = applyOpenThreadNotification(
			{
				transcript: running.transcript,
				knownChildren: running.knownChildren,
				activeThreadId: "thread-1",
			},
			{
				type: "turnCompleted",
				threadId: "thread-1",
				turn: { id: "turn-1", status: "failed", items: [], error: "boom" },
			},
		);
		expect(done.transcript.turnStatus).toBe("failed");
		expect(done.transcript.error).toBe("boom");
		expect(done.sendFollowup).toBe(false);
	});

	test("an interrupted turn ends the running state without allowing the queued follow-up", () => {
		const running = applyOpenThreadNotification(
			{
				transcript: emptyTranscript("thread-1"),
				knownChildren: {},
				activeThreadId: "thread-1",
			},
			{
				type: "turnStarted",
				threadId: "thread-1",
				turn: { id: "turn-1", status: "inProgress", items: [], error: null },
			},
		);
		const done = applyOpenThreadNotification(
			{
				transcript: running.transcript,
				knownChildren: running.knownChildren,
				activeThreadId: "thread-1",
			},
			{
				type: "turnCompleted",
				threadId: "thread-1",
				turn: { id: "turn-1", status: "interrupted", items: [], error: null },
			},
		);
		expect(done.transcript.turnStatus).toBe("interrupted");
		expect(done.sendFollowup).toBe(false);
	});

	test("a child spawned on another thread records the link and leaves the open transcript", () => {
		const transcript = emptyTranscript("thread-1");
		const update = applyOpenThreadNotification(
			{ transcript, knownChildren: {}, activeThreadId: "thread-1" },
			{ type: "childSpawned", threadId: "thread-2", childId: "child-9" },
		);
		expect(update.knownChildren).toEqual({ "thread-2": ["child-9"] });
		expect(update.transcript).toBe(transcript);
		expect(update.sendFollowup).toBe(false);
	});
});

describe("thread status order", () => {
	test("applies a status without seq", () => {
		expect(acceptThreadStatus({ "thread-1": 5 }, "thread-1", 0)).toEqual({
			"thread-1": 5,
		});
	});

	test("keeps one seq per thread", () => {
		expect(acceptThreadStatus({ "thread-1": 5 }, "thread-2", 2)).toEqual({
			"thread-1": 5,
			"thread-2": 2,
		});
	});
});

describe("edit review", () => {
	const review = {
		verdict: "flagged" as const,
		summary: "Flagged: removed code",
	};
	const turn = {
		id: "turn-1",
		status: "inProgress" as const,
		items: [],
		error: null,
	};
	const change: TranscriptItem = {
		id: "call-7",
		turnId: "turn-1",
		kind: "fileChange",
		changes: [],
		status: "completed",
		review: null,
	};

	function openWithChange() {
		const started = reduceNotification(emptyTranscript("thread-1"), {
			type: "turnStarted",
			threadId: "thread-1",
			turn,
		});
		return reduceNotification(started, {
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: change,
		});
	}

	test("toolJudged sets the review on its file change and ignores other threads", () => {
		const state = openWithChange();
		const judged = reduceNotification(state, {
			type: "toolJudged",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "call-7",
			review,
		});
		expect(judged.items).toEqual([{ ...change, review }]);
		expect(
			reduceNotification(state, {
				type: "toolJudged",
				threadId: "thread-2",
				turnId: "turn-1",
				itemId: "call-7",
				review,
			}),
		).toBe(state);
		expect(
			reduceNotification(state, {
				type: "toolJudged",
				threadId: "thread-1",
				turnId: "turn-1",
				itemId: "call-9",
				review,
			}),
		).toBe(state);
	});

	test("turnJudged sets turnReview for the open turn only", () => {
		const state = openWithChange();
		const turnReview = {
			verdict: "uncertain" as const,
			summary: "Uncertain: incomplete",
		};
		const judged = reduceNotification(state, {
			type: "turnJudged",
			threadId: "thread-1",
			turnId: "turn-1",
			review: turnReview,
		});
		expect(judged.turnReview).toEqual(turnReview);
		expect(
			reduceNotification(state, {
				type: "turnJudged",
				threadId: "thread-1",
				turnId: "turn-9",
				review: turnReview,
			}),
		).toBe(state);
		expect(
			reduceNotification(state, {
				type: "turnJudged",
				threadId: "thread-2",
				turnId: "turn-1",
				review: turnReview,
			}),
		).toBe(state);
	});

	test("turnStarted of a new turn clears turnReview", () => {
		const judged = reduceNotification(openWithChange(), {
			type: "turnJudged",
			threadId: "thread-1",
			turnId: "turn-1",
			review,
		});
		expect(
			reduceNotification(judged, {
				type: "turnStarted",
				threadId: "thread-1",
				turn,
			}).turnReview,
		).toEqual(review);
		expect(
			reduceNotification(judged, {
				type: "turnStarted",
				threadId: "thread-1",
				turn: { ...turn, id: "turn-2" },
			}).turnReview,
		).toBeNull();
	});

	test("maintains O(1) itemIndex across appends, streaming deltas, and completed replacements", () => {
		const started: TranscriptItem = {
			id: "msg-1",
			kind: "agentMessage",
			text: "hi",
			complete: false,
		};
		const s1 = reduceNotification(emptyTranscript("thread-1"), {
			type: "itemStarted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: started,
		});
		expect(s1.itemIndex?.get(itemKey("turn-1", "msg-1"))).toBe(0);

		const s2 = reduceNotification(s1, {
			type: "delta",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "msg-1",
			channel: "agent",
			delta: " there",
		});
		expect(s2.itemIndex).toBe(s1.itemIndex);
		expect(s2.items[0]).toMatchObject({ id: "msg-1", text: "hi there" });

		const s3 = reduceNotification(s2, {
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: { ...started, text: "hi there!", complete: true },
		});
		expect(s3.itemIndex).toBe(s2.itemIndex);
		expect(s3.items[0]).toMatchObject({ text: "hi there!", complete: true });
	});
});
