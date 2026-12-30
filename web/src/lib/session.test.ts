import {
	afterEach,
	beforeEach,
	describe,
	expect,
	type Mock,
	test,
	vi,
} from "vitest";
import batch from "../../../internal/dal/tool/ask/testdata/transitions/client-batch.json";
import type { Attachments } from "./attachments";
import { RpcError } from "./protocol";
import { parseQuestionRequest } from "./question";
import { newOperationId } from "./session/turns";
import { type CapturedOffer, type RpcPort, Session } from "./session.svelte";
import type {
	AppNotification,
	ApprovalRequest,
	JsonValue,
	QuestionRequest,
	RequestId,
	RpcHandlers,
} from "./types";
import { QUESTION_METHOD } from "./types";
import { parseNotification, parseThreadStartResponse } from "./validation";

type Answer = (params: JsonValue) => JsonValue;

const location = {
	hash: "#token=abc",
	host: "localhost:7437",
	pathname: "/",
	protocol: "http:",
	search: "",
};

function turnOutcome(session: Session, threadId: string) {
	return session.threadTurnOutcomes.get(threadId);
}

function threadIdOf(params: JsonValue): string {
	if (
		typeof params !== "object" ||
		params === null ||
		!("threadId" in params)
	) {
		return "";
	}
	const { threadId: id } = params;
	return typeof id === "string" ? id : "";
}

function thread(id: string, turns: JsonValue): Record<string, JsonValue> {
	return {
		id,
		updatedAt: 1,
		status: { type: "idle" },
		turns,
		cwd: "/work",
	};
}

function asObject<T extends object>(value: unknown): value is T {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function threadListPage(
	params: JsonValue,
	rows: readonly JsonValue[],
): JsonValue {
	const offset =
		asObject<{ readonly cursor?: JsonValue }>(params) && "cursor" in params
			? Number(params.cursor)
			: 0;
	const end = offset + 100;
	return {
		data: rows.slice(offset, end),
		nextCursor: end < rows.length ? String(end) : null,
	};
}

function resumeAnswer(
	runningThread: string,
): (params: JsonValue) => Record<string, JsonValue> {
	return (params) => {
		const id = threadIdOf(params);
		const turns: JsonValue =
			id === runningThread
				? [{ id: "turn-1", status: "inProgress", items: [] }]
				: [];
		return {
			thread: thread(id, turns),
			model: "gpt-test",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "workspace-write",
			cwd: "/work",
		};
	};
}

const notificationSetting = {
	key: "notifications",
	value: true,
	defaultValue: true,
	options: [true, false],
};

function answers(runningThread: string): Record<string, Answer> {
	return {
		initialize: () => ({
			userAgent: "dalgona/0.1.0",
			codexHome: "/home/dev/.codex",
			platformFamily: "linux",
			platformOs: "linux",
		}),
		"thread/list": () => ({
			data: [thread("t1", []), thread("t2", [])],
			nextCursor: null,
		}),
		"model/list": () => ({ data: [] }),
		"config/read": () => ({ config: { model: "gpt-test" }, origins: {} }),
		"dalgona/keywords/list": () => [],
		"thread/resume": resumeAnswer(runningThread),
		"thread/read": (params) => ({ thread: thread(threadIdOf(params), []) }),
		"dalgona/advisor/status": () => [],
		"dalgona/capabilities/read": () => ({
			features: { mutationReceipts: 1, nonNativeOperationIds: 1 },
			receiptMethods: ["turn/start", "turn/steer"],
		}),
		"dalgona/settings/read": () => ({
			version: "a".repeat(64),
			settings: [
				{
					key: "theme",
					value: "soft-night",
					defaultValue: "auto",
					options: [
						"auto",
						"auto-soft",
						"night",
						"soft-night",
						"day",
						"soft-day",
					],
				},
				notificationSetting,
			],
		}),
	};
}

type OpenMode = "open" | "refuse" | Promise<void>;

class FakePort implements RpcPort {
	private readonly log: string[] = [];
	private readonly handlers: RpcHandlers;
	private readonly table: Record<string, Answer>;
	private readonly mode: OpenMode;

	constructor(
		handlers: RpcHandlers,
		table: Record<string, Answer>,
		mode: OpenMode = "open",
	) {
		this.handlers = handlers;
		this.table = table;
		this.mode = mode;
	}

	get calls(): readonly string[] {
		return this.log;
	}

	async open(): Promise<void> {
		if (this.mode === "refuse") {
			this.handlers.onStateChange("connecting");
			this.handlers.onError("websocket error");
			this.handlers.onStateChange("disconnected");
			throw new Error("connection closed");
		}
		if (this.mode !== "open") await this.mode;
		this.handlers.onStateChange("connected");
	}

	call<T>(
		method: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> {
		this.log.push(method);
		const answer = this.table[method];
		if (answer === undefined) {
			return Promise.reject(new RpcError(-32020, "not_found"));
		}
		return Promise.resolve(parse(answer(params)));
	}

	notify(_method: string, _params: JsonValue): void {}

	deliver(notification: AppNotification): void {
		this.handlers.onNotification(notification);
	}
	request(request: ApprovalRequest): void {
		this.handlers.onRequest(request);
	}
	question(request: QuestionRequest): void {
		this.handlers.onQuestion(request);
	}
	readonly responses: [RequestId, JsonValue][] = [];

	respond(id: RequestId, result: JsonValue): boolean {
		this.responses.push([id, result]);
		return true;
	}

	close(): void {}

	drop(): void {
		this.handlers.onStateChange("disconnected");
	}
}

function fakeDial(
	runningThread: string,
	overrides: Record<string, Answer> = {},
	mode: (index: number) => OpenMode = () => "open",
): {
	dial: (url: string, handlers: RpcHandlers) => RpcPort;
	ports: FakePort[];
} {
	const ports: FakePort[] = [];
	const dial = (_url: string, handlers: RpcHandlers): RpcPort => {
		const port = new FakePort(
			handlers,
			{
				...answers(runningThread),
				...overrides,
			},
			mode(ports.length),
		);
		ports.push(port);
		return port;
	};
	return { dial, ports };
}

async function waitForThread(
	session: Session,
	threadId: string,
): Promise<void> {
	await vi.waitFor(() => {
		expect(session.activeThreadId).toBe(threadId);
		expect(session.loadingTranscript).toBe(false);
	});
}

async function openThread(session: Session, threadId: string): Promise<void> {
	await vi.waitFor(() => {
		expect(session.loadingThreads).toBe(false);
		expect(session.threads.some((entry) => entry.id === threadId)).toBe(true);
	});
	await session.selectThread(threadId);
	await waitForThread(session, threadId);
}

function configFixture(): { read: Answer; write: Answer } {
	let model = "gpt-config";
	let effort: string | null = "low";
	const read: Answer = () => ({
		config: {
			model,
			approval_policy: "never",
			sandbox_mode: "workspace-write",
			model_reasoning_effort: effort,
		},
		origins: {},
	});
	const write: Answer = (params) => {
		const edits =
			asObject<{ readonly edits?: JsonValue }>(params) && "edits" in params
				? params.edits
				: null;
		if (Array.isArray(edits)) {
			for (const edit of edits) {
				if (typeof edit !== "object" || edit === null) continue;
				if (!("keyPath" in edit) || !("value" in edit)) continue;
				if (edit.keyPath === "model" && typeof edit.value === "string") {
					model = edit.value;
				}
				if (edit.keyPath === "model_reasoning_effort") {
					effort = typeof edit.value === "string" ? edit.value : null;
				}
			}
		}
		return {};
	};
	return { read, write };
}

function effectiveStatusResume(params: JsonValue): JsonValue {
	const id = threadIdOf(params);
	if (id === "t2") {
		return {
			thread: thread("t2", []),
			model: "gpt-t2",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "read-only",
			reasoningEffort: "low",
			cwd: "/work",
		};
	}
	return {
		thread: thread(id, []),
		model: "gpt-thread",
		approvalsReviewer: "user",
		modelProvider: "openai",
		approvalPolicy: "untrusted",
		sandbox: "dangerFullAccess",
		reasoningEffort: "medium",
		cwd: "/work",
	};
}

function statusNotice(seq: number, status: string): AppNotification {
	const parsed = parseNotification({
		method: "thread/status/changed",
		params: { threadId: "t1", seq, status: { type: status } },
	});
	if (parsed === null) throw new Error("status notice did not parse");
	return parsed;
}

function patchNotice(
	threadId: string,
	itemId: string,
	path: string,
): AppNotification {
	const parsed = parseNotification({
		method: "item/fileChange/patchUpdated",
		params: {
			threadId,
			turnId: "turn-1",
			itemId,
			changes: [
				{
					path,
					kind: { type: "update" },
					diff: `--- a/${path}\n+++ b/${path}\n@@ -1 +1 @@\n-old\n+new\n`,
					additions: 1,
					deletions: 1,
				},
			],
		},
	});
	if (parsed === null) throw new Error("patch notice did not parse");
	return parsed;
}

function resolvedNotice(
	threadId: string,
	requestId: string,
	resolution?: string,
): AppNotification {
	const parsed = parseNotification({
		method: "serverRequest/resolved",
		params:
			resolution === undefined
				? { threadId, requestId }
				: { threadId, requestId, resolution },
	});
	if (parsed === null) throw new Error("resolved notice did not parse");
	return parsed;
}

function correctionNotice(
	threadId: string,
	requestId: string,
): AppNotification {
	const parsed = parseNotification({
		method: "warning",
		params: {
			threadId,
			requestId,
			message: "invalid text: answers.q1.answers[1]: disallowed_control",
			reason: "disallowed_control",
			field: "answers.q1.answers[1]",
		},
	});
	if (parsed === null) throw new Error("warning notice did not parse");
	return parsed;
}

function userItem(id: string, text: string): AppNotification {
	const parsed = parseNotification({
		method: "item/completed",
		params: {
			completedAtMs: 1,
			item: { id, type: "userMessage", content: [{ type: "text", text }] },
			threadId: "t1",
			turnId: "turn-1",
		},
	});
	if (parsed === null) throw new Error("user item did not parse");
	return parsed;
}

function fileApproval(
	id: string,
	threadId: string,
	itemId: string,
): ApprovalRequest {
	return {
		id,
		method: "item/fileChange/requestApproval",
		threadId,
		turnId: "turn-1",
		itemId,
		title: "Apply file changes?",
		detail: "",
		reason: null,
	};
}

function paths(changes: readonly { readonly path: string }[]): string[] {
	return changes.map((change) => change.path);
}

describe("session", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("applies the theme the server reports", async () => {
		const applied: string[] = [];
		const { dial } = fakeDial("t1");
		const session = new Session(dial, (setting) => applied.push(setting));
		session.start(location);
		await vi.waitFor(() => {
			expect(applied).toEqual(["soft-night"]);
		});
		session.stop();
	});

	test("discards search results from a connection that changed while the search ran", async () => {
		let dropDuringSearch = false;
		const hit = {
			threadId: "t2",
			name: "Two",
			preview: "two",
			snippet: "two",
			matches: 1,
			seq: 0,
			cwd: "/work",
			kind: "thread",
			updatedAt: 1,
		};
		const { dial, ports } = fakeDial("none", {
			"dalgona/thread/search": () => {
				if (dropDuringSearch) ports[0]?.drop();
				return { data: [hit] };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const signal = new AbortController().signal;
		expect(await session.searchThreads("two", signal)).toEqual([
			{
				threadId: "t2",
				name: "Two",
				preview: "two",
				snippet: "two",
				matches: 1,
				cwd: "/work",
				updatedAt: 1,
			},
		]);
		dropDuringSearch = true;
		await expect(session.searchThreads("two", signal)).rejects.toThrow(
			"Connection changed",
		);
		session.stop();
	});

	test("loads the list and opens no thread", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.threads.map((entry) => entry.id)).toEqual(["t1", "t2"]);
			expect(ports[0]?.calls).toContain("dalgona/settings/read");
		});
		expect(session.activeThreadId).toBeNull();
		expect(session.loadingTranscript).toBe(false);
		expect(ports[0]?.calls).not.toContain("thread/resume");
		expect(ports[0]?.calls).not.toContain("thread/read");
		session.stop();
	});

	test("clearing context keeps the open thread, transcript and settings", async () => {
		const cleared: string[] = [];
		const { dial } = fakeDial("none", {
			"thread/clear": (params) => {
				cleared.push(threadIdOf(params));
				return {};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await expect(session.clearContext()).rejects.toThrow("No thread is open");
		await openThread(session, "t1");
		const transcript = session.transcript;
		const settings = session.settingValues;

		await session.clearContext();
		expect(cleared).toEqual(["t1"]);
		expect(session.notices.at(-1)?.text).toBe(
			"Context cleared; thread history kept",
		);
		expect(session.activeThreadId).toBe("t1");
		expect(session.transcript).toBe(transcript);
		expect(session.settingValues).toBe(settings);
		session.stop();
	});

	test("duplicate starts issue only one thread/start until it settles", async () => {
		const start = vi.fn(() => resumeAnswer("none")({ threadId: "new" }));
		const { dial, ports } = fakeDial("none", { "thread/start": start });
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.threads).toHaveLength(2));
		const gate = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "thread/start", gate.promise);
		const first = session.createThread();
		const duplicate = session.createThread();
		gate.resolve();
		await Promise.all([first, duplicate]);
		session.stop();
		expect(start).toHaveBeenCalledOnce();
	});

	test("a pending start cannot hide the refreshed row of the previous thread", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": () => ({ data: [{ ...thread("t1", []), cwd: "/fresh" }] }),
			"thread/start": () => resumeAnswer("none")({ threadId: "new" }),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const list = Promise.withResolvers<void>();
		const start = Promise.withResolvers<void>();
		const connecting = session.connect();
		const port = portAt(ports, 1);
		holdMethod(port, "thread/list", list.promise);
		holdMethod(port, "thread/start", start.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		const starting = session.createThread();
		list.resolve();
		await connecting;
		start.resolve();
		await starting;
		expect(session.threads.find((row) => row.id === "t1")?.cwd).toBe("/fresh");
		expect(session.activeThreadId).toBe("new");
		session.stop();
	});

	test("a late reconnect page does not repeat a successful manual resume", async () => {
		let first = true;
		const { dial, ports } = fakeDial("t1", {
			"thread/list": () => {
				const data = [thread(first ? "t1" : "t2", [])];
				first = false;
				return { data, nextCursor: "older" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const list = Promise.withResolvers<void>();
		const connecting = session.connect();
		const port = portAt(ports, 1);
		holdMethod(port, "thread/list", list.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		await session.selectThread("t1");
		list.resolve();
		await connecting;
		expect(session.threads.map((row) => row.id)).toContain("t1");
		expect(port.calls.filter((call) => call === "thread/resume")).toHaveLength(
			1,
		);
		session.stop();
	});

	test("a missing model directs the first start to the model picker without RPC diagnostics", async () => {
		const { dial } = fakeDial("none", {
			"thread/start": () => {
				throw new RpcError(
					-32600,
					"agent: no model is configured; pick one with /model",
				);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.connection).toBe("connected"));
		await session.createThread();
		expect(noticeTexts(session)).toContain(
			"Unable to start thread: No model is configured. Choose one with /model or select a preset with /preset.",
		);
		session.stop();
	});

	test("a failed start during reconnect still resumes the open thread", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/start": () => {
				throw new Error("start failed");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const list = Promise.withResolvers<void>();
		const start = Promise.withResolvers<void>();
		const connecting = session.connect();
		const port = portAt(ports, 1);
		holdMethod(port, "thread/list", list.promise);
		holdMethod(port, "thread/start", start.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		const starting = session.createThread();
		list.resolve();
		await connecting;
		start.resolve();
		await starting;
		expect(port.calls).toContain("thread/resume");
		expect(noticeTexts(session)).toContain(
			"Unable to start thread: start failed.",
		);
		expect(session.activeThreadId).toBe("t1");
		session.stop();
	});

	test("a late first page keeps the newly started thread and cursor", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": () => ({ data: [thread("t1", [])], nextCursor: "older" }),
			"thread/start": () => resumeAnswer("none")({ threadId: "new" }),
		});
		const session = new Session(dial);
		const list = Promise.withResolvers<void>();
		session.start(location);
		const port = portAt(ports, 0);
		holdMethod(port, "thread/list", list.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		await session.createThread();
		list.resolve();
		await vi.waitFor(() => expect(session.loadingThreads).toBe(false));
		expect(session.threads.map((entry) => entry.id)).toEqual(["new", "t1"]);
		expect(session.nextThreadCursor).toBe("older");
		expect(port.calls).not.toContain("thread/resume");
		session.stop();
	});

	test.each(["selection", "reconnect"])(
		"%s releases a pending start and its late reply cannot finish a newer start",
		async (replacement) => {
			const { dial, ports } = fakeDial("none", {
				"thread/start": () => resumeAnswer("none")({ threadId: "new" }),
			});
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => expect(session.threads).toHaveLength(2));
			const first = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "thread/start", first.promise);
			const stale = session.createThread();
			expect(session.startingThread).toBe(true);

			const replacing =
				replacement === "selection"
					? session.selectThread("t2")
					: session.connect();
			expect(session.startingThread).toBe(false);
			await replacing;
			const second = Promise.withResolvers<void>();
			const port = portAt(ports, ports.length - 1);
			holdMethod(port, "thread/start", second.promise);
			const current = session.createThread();
			first.resolve();
			await stale;
			expect(session.startingThread).toBe(true);
			expect(session.activeThreadId).toBe(
				replacement === "selection" ? "t2" : null,
			);

			second.resolve();
			await current;
			expect(session.startingThread).toBe(false);
			expect(session.activeThreadId).toBe("new");
			session.stop();
		},
	);

	test("reopens the stored active thread", async () => {
		const resumed: string[] = [];
		const { dial, ports } = fakeDial("none", {
			"thread/resume": (params) => {
				resumed.push(threadIdOf(params));
				return resumeAnswer("none")(params);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t2");
		expect(resumed).toEqual(["t2"]);

		session.start(location);
		await vi.waitFor(() => {
			expect(ports).toHaveLength(2);
			expect(resumed).toEqual(["t2", "t2"]);
		});
		await waitForThread(session, "t2");
		session.stop();
	});

	test("requests the thread list with only its limit", async () => {
		const requests: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/list": (params) => {
				requests.push(params);
				return { data: [thread("t1", [])], nextCursor: null };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.threads).toHaveLength(1);
		});
		expect(requests).toEqual([{ limit: 100 }]);
		expect(requests[0]).not.toHaveProperty("sortKey");
		expect(requests[0]).not.toHaveProperty("sortDirection");
		session.stop();
	});

	test.each(["notice", "sidebar"])(
		"clears the page error after a retry from the %s",
		async (source) => {
			const requests: JsonValue[] = [];
			const { dial, ports } = fakeDial("t1", {
				"thread/list": (params) => {
					requests.push(params);
					if (requests.length === 1)
						return { data: [thread("t1", [])], nextCursor: "older" };
					if (requests.length === 2) throw new Error("temporarily unavailable");
					return { data: [thread("t2", [])], nextCursor: "oldest" };
				},
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			await session.loadMoreThreads();
			expect(session.threads.map((entry) => entry.id)).toEqual(["t1"]);
			const retry = session.notices.find((notice) =>
				notice.text.includes("temporarily unavailable"),
			)?.actions[0];
			expect(retry?.label).toBe("Try again");
			if (source === "notice") retry?.run();
			else await session.loadMoreThreads();
			await vi.waitFor(() => expect(session.nextThreadCursor).toBe("oldest"));
			expect(
				session.notices.some((notice) =>
					notice.text.includes("temporarily unavailable"),
				),
			).toBe(false);
			retry?.run();
			expect(requests).toEqual([
				{ limit: 100 },
				{ limit: 100, cursor: "older" },
				{ limit: 100, cursor: "older" },
			]);
			expect(session.threads.map((entry) => entry.id)).toEqual(["t1", "t2"]);
			expect(
				ports[0]?.calls.filter((method) => method === "thread/resume"),
			).toHaveLength(1);
			expect(session.activeThreadId).toBe("t1");
			session.stop();
		},
	);

	test.each(["overlap", "last page", "updated first page"])(
		"finds a thread promoted ahead of two loaded pages on %s",
		async (boundary) => {
			let ids = Array.from({ length: 302 }, (_, index) => String(index + 1));
			const updated = new Set<string>();
			const { dial } = fakeDial("none", {
				"thread/list": (params) =>
					threadListPage(
						params,
						ids.map((id) => ({
							...thread(id, []),
							updatedAt: updated.has(id) ? 2 : 1,
						})),
					),
			});
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => expect(session.nextThreadCursor).toBe("100"));
			await session.loadMoreThreads();
			if (boundary === "updated first page") {
				const head = ids.slice(0, 100);
				for (const id of head) updated.add(id);
				ids = [...head, "302", ...ids.slice(101, -1)];
			} else {
				ids = ["302", ...ids.slice(0, -1)];
				if (boundary === "last page") ids = ids.filter((id) => id !== "1");
			}
			await session.loadMoreThreads();
			if (boundary === "overlap")
				expect(session.threads.some((entry) => entry.id === "302")).toBe(true);
			expect(session.nextThreadCursor).toBe("300");
			await session.loadMoreThreads();
			const visible = new Set(session.threads.map((entry) => entry.id));
			expect(ids.filter((id) => !visible.has(id))).toEqual([]);
			expect(session.threads).toHaveLength(visible.size);
			expect(session.nextThreadCursor).toBeNull();
			session.stop();
		},
	);

	test("checks only the first page when an unchanged history reaches its last page", async () => {
		const rows = Array.from({ length: 1001 }, (_, index) =>
			thread(String(index + 1), []),
		);
		const requests: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/list": (params) => {
				requests.push(params);
				return threadListPage(params, rows);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.nextThreadCursor).toBe("100"));
		for (let offset = 100; offset < 1000; offset += 100)
			await session.loadMoreThreads();
		expect(requests).toHaveLength(10);
		requests.length = 0;
		await session.loadMoreThreads();
		expect(requests).toEqual([{ limit: 100, cursor: "1000" }, { limit: 100 }]);
		expect(session.threads).toHaveLength(1001);
		expect(session.nextThreadCursor).toBeNull();
		session.stop();
	});

	test("discards an older page that arrives after reconnect", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": (params) => {
				if (
					typeof params === "object" &&
					params !== null &&
					!Array.isArray(params) &&
					"cursor" in params
				) {
					const { cursor } = params;
					if (cursor === "older") {
						return { data: [thread("t-stale", [])], nextCursor: "stale" };
					}
				}
				return { data: [thread("t1", [])], nextCursor: "older" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.loadingThreads).toBe(false);
			expect(session.nextThreadCursor).toBe("older");
		});
		const firstPort = ports[0];
		if (firstPort === undefined) throw new Error("no port");
		const gate = Promise.withResolvers<void>();
		holdMethod(firstPort, "thread/list", gate.promise);
		const loading = session.loadMoreThreads();
		await session.connect();
		await vi.waitFor(() => {
			expect(ports).toHaveLength(2);
			expect(session.loadingThreads).toBe(false);
			expect(session.nextThreadCursor).toBe("older");
		});
		gate.resolve();
		await loading;
		expect(session.nextThreadCursor).toBe("older");
		expect(session.threads.map((entry) => entry.id)).toEqual(["t1"]);
		session.stop();
	});

	test.each(["resolves", "fails"])(
		"a new connection discards a thread resume that %s after it",
		async (outcome) => {
			const { dial, ports } = fakeDial("t2");
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => {
				expect(session.loadingThreads).toBe(false);
				expect(session.threads.map((entry) => entry.id)).toEqual(["t1", "t2"]);
			});
			const port = ports[0];
			if (port === undefined) throw new Error("no port");
			const held = Promise.withResolvers<JsonValue>();
			const answer = port.call.bind(port);
			vi.spyOn(port, "call").mockImplementation((method, params, parse) =>
				method === "thread/resume"
					? held.promise.then(parse)
					: answer(method, params, parse),
			);
			const resuming = session.selectThread("t2");
			await session.connect();
			expect(session.loadingTranscript).toBe(false);
			await vi.waitFor(() => {
				expect(ports).toHaveLength(2);
				expect(ports[1]?.calls).toContain("dalgona/settings/read");
				expect(session.loadingThreads).toBe(false);
			});
			const transcript = session.transcript;
			const notices = session.notices;
			const threads = session.threads;
			if (outcome === "resolves") {
				held.resolve(resumeAnswer("t2")({ threadId: "t2" }));
			} else {
				held.reject(new RpcError(-32602, "unknown thread"));
			}
			await resuming;
			expect(session.activeThreadId).toBeNull();
			expect(session.transcript).toBe(transcript);
			expect(session.notices).toBe(notices);
			expect(session.threads).toBe(threads);
			expect(ports[1]?.calls).not.toContain("thread/resume");
			session.stop();
		},
	);

	test("a model accepts images only when its input modalities list image", async () => {
		const { dial } = fakeDial("none", {
			"model/list": () => ({
				data: [
					{ id: "text-only", model: "text-only", inputModalities: ["text"] },
					{
						id: "vision",
						model: "vision",
						inputModalities: ["text", "image"],
					},
					{ id: "undeclared", model: "undeclared" },
				],
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.models).toHaveLength(3));
		const accepts = (model: string): boolean => {
			session.selectedModel = model;
			return session.modelAcceptsImages;
		};
		expect(accepts("text-only")).toBe(false);
		expect(accepts("vision")).toBe(true);
		expect(accepts("undeclared")).toBe(false);
		expect(accepts("not-listed")).toBe(true);
		session.stop();
	});

	test("lists each sent message once in the history", async () => {
		const { dial, ports } = fakeDial("none", {
			"turn/start": () => ({
				turn: { id: "turn-1", status: "inProgress", items: [] },
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.sendMessage("first");
		await session.sendMessage("second");
		ports[0]?.deliver(userItem("u-1", "first"));
		ports[0]?.deliver(userItem("u-2", "second"));
		expect(session.history).toEqual(["first", "second"]);
		session.stop();
	});

	test("queue refuses a 33rd follow-up without replacing earlier messages", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const messages = Array.from({ length: 32 }, (_, i) => String(i));
		for (const text of messages) session.queueFollowup(text);
		session.queueFollowup("overflow");
		expect(session.queuedFollowups).toEqual(messages);
		expect(session.notices.at(-1)?.text).toBe(
			"Follow-up queue is full (32); wait for the active turn or press Esc",
		);
		session.stop();
	});

	test("failed interrupt names the failure and cause", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.interruptTurn();
		expect(session.notices.at(-1)?.text).toBe(
			"Interrupt failed: rpc error -32020: not_found.",
		);
		session.stop();
	});

	test("editing a follow-up returns its text and drops only that entry", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		for (const text of ["a", "b", "c"]) session.queueFollowup(text);
		expect(session.editFollowup(1)).toBe("b");
		expect(session.queuedFollowups).toEqual(["a", "c"]);
		session.stop();
	});

	test("removing a follow-up drops only that entry", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		for (const text of ["a", "b", "c"]) session.queueFollowup(text);
		session.removeFollowup(1);
		expect(session.queuedFollowups).toEqual(["a", "c"]);
		session.stop();
	});

	test("steering a follow-up removes only that entry and sends its text via turn/steer", async () => {
		const steered: JsonValue[] = [];
		const { dial } = fakeDial("t1", {
			"turn/steer": (params) => {
				steered.push(params);
				return { turnId: "turn-1" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		for (const text of ["first", "urgent", "last"]) session.queueFollowup(text);
		session.steerFollowup(1);
		await vi.waitFor(() => expect(steered).toHaveLength(1));
		expect(session.queuedFollowups).toEqual(["first", "last"]);
		expect(steered).toEqual([
			expect.objectContaining({
				threadId: "t1",
				expectedTurnId: "turn-1",
				dalgonaOperationId: expect.any(String),
				input: [{ type: "text", text: "urgent", text_elements: [] }],
			}),
		]);
		session.stop();
	});

	test("opening another thread keeps each thread's queued follow-ups", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		session.queueFollowup("later");
		expect(session.queuedFollowups).toEqual(["later"]);

		await session.selectThread("t2");
		expect(session.activeThreadId).toBe("t2");
		expect(session.queuedFollowups).toEqual([]);

		await session.selectThread("t1");
		expect(session.queuedFollowups).toEqual(["later"]);
		session.stop();
	});

	test("clears the open thread and transcript when resume finds no thread", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/resume": (params) => {
				if (threadIdOf(params) === "t2")
					throw new RpcError(-32602, "unknown thread t2");
				return {
					...resumeAnswer("none")(params),
					thread: thread("t1", [
						{
							id: "turn-1",
							status: "completed",
							items: [
								{
									id: "i1",
									type: "userMessage",
									content: [{ type: "text", text: "hi" }],
								},
							],
						},
					]),
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(session.transcript.items).toHaveLength(1);
		expect(session.fileSearchRoot).not.toBeNull();
		await session.selectThread("t2");
		await vi.waitFor(() => {
			expect(session.activeThreadId).toBeNull();
			expect(session.transcript.threadId).toBeNull();
			expect(session.transcript.items).toEqual([]);
		});
		expect(session.fileSearchRoot).toBeNull();
		expect(await session.searchFiles("mod")).toEqual([]);
		expect(ports[0]?.calls).not.toContain("fuzzyFileSearch");
		session.stop();
	});

	test("forgets a file change's diff once its approval resolves", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.deliver(patchNotice("t1", "fc-9", "a.txt"));
		port.request(fileApproval("req-1", "t1", "fc-9"));
		expect(paths(session.approvalChanges)).toEqual(["a.txt"]);
		port.deliver(resolvedNotice("t1", "req-1"));
		port.request(fileApproval("req-2", "t1", "fc-9"));
		expect(paths(session.approvalChanges)).toEqual([]);
		session.stop();
	});

	test("shows the file change of the approval's turn when item ids repeat", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		for (const [turnId, path] of [
			["turn-1", "old.txt"],
			["turn-2", "new.txt"],
		]) {
			const parsed = parseNotification({
				method: "item/completed",
				params: {
					completedAtMs: 1,
					item: {
						id: "fc-9",
						type: "fileChange",
						status: "inProgress",
						changes: [{ path, kind: { type: "update" }, diff: "@@\n+x\n" }],
					},
					threadId: "t1",
					turnId,
				},
			});
			if (parsed === null) throw new Error("file change did not parse");
			port.deliver(parsed);
		}
		port.request({ ...fileApproval("req-1", "t1", "fc-9"), turnId: "turn-2" });
		expect(paths(session.approvalChanges)).toEqual(["new.txt"]);
		session.stop();
	});

	test("negotiates structured Ask on every connection and isolates old senders and corrections", async () => {
		const { initialize: handshake } = answers("t1");
		if (!handshake) throw new Error("no initialize handler");
		const initialize = vi.fn(handshake);
		const { dial, ports } = fakeDial("t1", { initialize });
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const first = portAt(ports, 0);
		const old = parseQuestionRequest("ask-id", batch);
		const replay = parseQuestionRequest("ask-id", {
			...batch,
			serverTime: batch.serverTime + 45000,
		});
		if (!old || !replay) throw new Error("missing structured offer");
		first.question(old);
		const choices = [
			{ picked: ["o2"], other: "" },
			{ picked: [], other: "", text: "7" },
			{ picked: [], other: "", skipped: true },
		];
		session.answerQuestion(old, choices);
		first.drop();
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.requests).toEqual([]);
		await session.connect();
		expect(initialize.mock.calls.map(([params]) => params)).toEqual([
			expect.objectContaining({ capabilities: { structuredAsk: true } }),
			expect.objectContaining({ capabilities: { structuredAsk: true } }),
		]);
		const second = portAt(ports, 1);
		second.question(replay);
		session.answerQuestion(old, choices);
		session.cancelQuestion(old);
		expect(second.responses).toEqual([]);
		session.answerQuestion(replay, choices);
		const warning: AppNotification = {
			type: "requestWarning",
			threadId: "t1",
			requestId: "ask-id",
			field: "answers.q2.text",
			reason: "invalid_answer",
			message: "Change this number.",
		};
		first.deliver(warning);
		second.deliver({ ...warning, threadId: "t2" });
		second.deliver({ ...warning, field: "answers.q9.text" });
		session.cancelQuestion(replay);
		expect(second.responses).toEqual([
			[
				"ask-id",
				{ answers: { q1: { picks: ["o2"] }, q2: { text: "7" }, q3: {} } },
			],
		]);
		second.deliver(warning);
		expect(session.questionSubmissions.get("ask-id")?.correction?.field).toBe(
			"answers.q2.text",
		);
		second.deliver(resolvedNotice("t1", "ask-id", "answered"));
		session.answerQuestion(replay, choices);
		expect(second.responses).toHaveLength(1);
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.notices.at(-1)?.text).toBe("Question answered");
		session.stop();
	});

	test("blocks answers and dismissal at and after zero until the host resolves the offer", async () => {
		vi.useFakeTimers();
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		try {
			await startConnected(session);
			await session.selectThread("t1");
			const port = portAt(ports, 0);
			vi.advanceTimersByTime(3000);
			const request = parseQuestionRequest("ask-id", {
				...batch,
				serverTime: batch.expiresAt - 1500,
				questions: batch.questions.slice(0, 1),
			});
			if (!request) throw new Error("invalid offer");
			port.question(request);
			const draft = session.questionDrafts.get(request.id);
			if (!draft) throw new Error("missing question draft");
			const answer = { picked: ["o1"], other: "", note: "unsent" };
			draft.change(answer);

			vi.advanceTimersByTime(1500);
			session.answerQuestion(request, draft.answers);
			session.cancelQuestion(request);
			vi.advanceTimersByTime(1);
			session.cancelQuestion(request);
			session.answerQuestion(request, draft.answers);
			expect(port.responses).toEqual([]);
			expect(session.questionSubmissions.has(request.id)).toBe(false);
			expect(session.questionDrafts.get(request.id)?.answer).toEqual(answer);
			expect(session.currentRequest).toBe(request);

			port.deliver(resolvedNotice("t1", "ask-id", "answered"));
			expect(session.currentRequest).toBeNull();
			expect(session.questionDrafts.has(request.id)).toBe(false);
			expect(session.questionFacts.get('["turn-1","ask-batch"]')).toEqual({
				count: 1,
				resolution: "answered",
			});
		} finally {
			session.stop();
			vi.useRealTimers();
		}
	});

	test("marks the transcript row Timed out when the question times out", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.question(question("req-1"));
		expect(session.requests).toHaveLength(1);
		port.deliver(resolvedNotice("t1", "req-1", "timedOut"));
		expect(session.requests).toHaveLength(0);
		expect(session.questionFacts.get('["turn-1","call-1"]')).toEqual({
			count: 1,
			resolution: "timedOut",
		});
		expect(session.notices.at(-1)?.text).toBe("Question timed out");
		port.question({ ...question("req-2"), turnId: "turn-2" });
		port.deliver(resolvedNotice("t1", "req-2", "answered"));
		expect(session.questionFacts.get('["turn-1","call-1"]')).toEqual({
			count: 1,
			resolution: "timedOut",
		});
		expect(session.questionFacts.get('["turn-2","call-1"]')).toEqual({
			count: 1,
			resolution: "answered",
		});
		session.stop();
	});

	test("question facts stay with the receiving thread and exclude private values", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const key = '["turn-1","call-1"]';
		port.question(question("req-1"));
		port.deliver(resolvedNotice("t2", "req-1", "answered"));
		expect(session.requests.map((r) => r.id)).toEqual(["req-1"]);
		expect(session.questionFacts.get(key)).toStrictEqual({
			count: 1,
			resolution: null,
		});
		port.deliver(resolvedNotice("t1", "req-1", "timedOut"));
		port.question({ ...question("req-2"), threadId: "t2" });
		port.deliver(resolvedNotice("t2", "req-2", "answered"));
		expect(session.questionFacts.get(key)).toStrictEqual({
			count: 1,
			resolution: "timedOut",
		});
		await openThread(session, "t2");
		expect(session.questionFacts.get(key)).toStrictEqual({
			count: 1,
			resolution: "answered",
		});
		session.stop();
	});

	test("keeps a submitted question until it resolves and takes one response per warning", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		const request = question("req-1");
		port.question(request);
		port.question(question("req-2"));
		const typed = [{ picked: ["Postgres"], other: "bad\u0000" }];
		session.answerQuestion(request, typed);
		const conflict = approval("req-1");
		port.request(conflict);
		expect(session.respondApproval(conflict, "accept")).toBe(false);
		expect(session.currentRequest).toBe(request);
		session.answerQuestion(request, [{ picked: [], other: "again" }]);
		session.cancelQuestion(request);
		expect(port.responses).toEqual([
			["req-1", { answers: { q1: { answers: ["Postgres", "bad\u0000"] } } }],
		]);
		expect(session.requests.map((entry) => entry.id)).toEqual([
			"req-1",
			"req-2",
		]);
		port.deliver(correctionNotice("t1", "req-2"));
		port.deliver(correctionNotice("t2", "req-1"));
		expect(session.questionSubmissions.get("req-1")).toEqual({
			selections: typed,
			correction: null,
		});
		expect(session.questionSubmissions.has("req-2")).toBe(false);
		port.deliver(correctionNotice("t1", "req-1"));
		expect(session.questionSubmissions.get("req-1")).toEqual({
			selections: typed,
			correction: {
				field: "answers.q1.answers[1]",
				reason: "disallowed_control",
				message: "invalid text: answers.q1.answers[1]: disallowed_control",
			},
		});
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "good" }]);
		expect(port.responses.at(-1)).toEqual([
			"req-1",
			{ answers: { q1: { answers: ["Postgres", "good"] } } },
		]);
		port.deliver(resolvedNotice("t1", "req-1", "answered"));
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-2"]);
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.notices.at(-1)?.text).toBe("Question answered");
		port.deliver(correctionNotice("t1", "req-1"));
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-2"]);
		expect(session.questionSubmissions.size).toBe(0);
		port.deliver(resolvedNotice("t1", "req-2", "answered"));
		expect(session.notices.at(-1)?.text).toBe(
			"Question answered in another window",
		);
		expect(port.responses).toHaveLength(2);
		session.stop();
	});

	test("keeps a dismissed question until it resolves and reports the outcome", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		const request = question("req-1");
		port.question(request);
		session.cancelQuestion(request);
		session.cancelQuestion(request);
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "" }]);
		expect(port.responses).toEqual([["req-1", { answers: {} }]]);
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-1"]);
		expect(session.questionSubmissions.get("req-1")).toEqual({
			selections: [],
			correction: null,
		});
		const before = session.notices.length;
		port.deliver(resolvedNotice("t1", "req-1", "answered"));
		expect(session.requests).toHaveLength(0);
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.notices).toHaveLength(before + 1);
		expect(session.notices.at(-1)?.text).toBe("Question answered");
		session.stop();
	});

	test("forgets a submitted answer when the connection reopens", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const request = question("req-1");
		ports[0]?.question(request);
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "" }]);
		expect(session.questionSubmissions.size).toBe(1);
		await session.connect();
		await vi.waitFor(() => expect(ports).toHaveLength(2));
		const port = ports[1];
		if (port === undefined) throw new Error("no second port");
		expect(session.questionSubmissions.size).toBe(0);
		port.question(request);
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "" }]);
		expect(port.responses).toEqual([
			["req-1", { answers: { q1: { answers: ["Postgres"] } } }],
		]);
		session.stop();
	});

	test("keeps a pending approval's diff across a thread switch", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.deliver(patchNotice("t1", "fc-9", "a.txt"));
		port.request(fileApproval("req-1", "t1", "fc-9"));
		await session.selectThread("t2");
		await session.selectThread("t1");
		expect(paths(session.approvalChanges)).toEqual(["a.txt"]);
		session.stop();
	});

	test("drops a file change's diff that no pending approval needs on a thread switch", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.deliver(patchNotice("t1", "fc-7", "stale.txt"));
		await session.selectThread("t2");
		await session.selectThread("t1");
		port.request(fileApproval("req-7", "t1", "fc-7"));
		expect(paths(session.approvalChanges)).toEqual([]);
		session.stop();
	});

	test("does not apply a thread status that arrives after a newer one", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		port.deliver(statusNotice(5, "active"));
		port.deliver(statusNotice(3, "idle"));
		expect(session.threads.find((thread) => thread.id === "t1")?.status).toBe(
			"active",
		);
		session.stop();
	});

	test("keeps one notice per text and at most five", () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.notify("error", "Same");
		session.notify("warning", "Same");
		expect(session.notices.map((notice) => notice.tone)).toEqual(["warning"]);
		for (let index = 0; index < 6; index += 1) {
			session.notify("info", `note ${index}`);
		}
		expect(session.notices.map((notice) => notice.text)).toEqual([
			"note 1",
			"note 2",
			"note 3",
			"note 4",
			"note 5",
		]);
	});

	test("keeps the rate-limit wait of the open thread while another thread waits and stops", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const wait = (
			threadId: string,
			turnId: string,
			remainingMs: number,
		): AppNotification => {
			const parsed = parseNotification({
				method: "dalgona/retry/wait",
				params: { threadId, turnId, remainingMs },
			});
			if (parsed === null) throw new Error("retry wait did not parse");
			return parsed;
		};
		ports[0]?.deliver(wait("t1", "turn-1", 90000));
		ports[0]?.deliver(wait("t2", "turn-9", 30000));
		expect(session.retryRemainingMs).toBe(90000);
		ports[0]?.deliver(wait("t2", "turn-9", 0));
		expect(session.retryRemainingMs).toBe(90000);
		ports[0]?.deliver(wait("t1", "turn-1", 89000));
		expect(session.retryRemainingMs).toBe(89000);
		ports[0]?.deliver(wait("t1", "turn-1", 0));
		expect(session.retryRemainingMs).toBeNull();
		session.stop();
	});

	test("saving a model keeps the effective sandbox", async () => {
		{
			const config = configFixture();
			const { dial } = fakeDial("t1", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			await session.saveModel("gpt-saved", "high");
			expect(session.status).toEqual({
				model: "gpt-saved",
				approval: "ask",
				sandbox: "off",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			const { dial } = fakeDial("none", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/list": () => ({ data: [], nextCursor: null }),
			});
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => {
				expect(session.status.model).toBe("gpt-config");
			});
			await session.saveModel("gpt-bare", "high");
			expect(session.status).toEqual({
				model: "gpt-bare",
				approval: "yolo",
				sandbox: "workspace-write",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			let failRead = false;
			const { dial } = fakeDial("t1", {
				"config/read": (params) => {
					if (failRead) {
						failRead = false;
						throw new Error("config read failed");
					}
					return config.read(params);
				},
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			failRead = true;
			await session.saveModel("gpt-retry", "high");
			const notice = session.notices.find((item) =>
				item.text.startsWith("Unable to load configuration"),
			);
			const retry = notice?.actions.find(
				(action) => action.label === "Try again",
			);
			expect(retry).toBeDefined();
			retry?.run();
			await vi.waitFor(() => {
				expect(session.status.model).toBe("gpt-retry");
			});
			expect(session.status).toEqual({
				model: "gpt-retry",
				approval: "ask",
				sandbox: "off",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			const { dial, ports } = fakeDial("t1", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = ports[0];
			if (port === undefined) throw new Error("no port");
			let release = (): void => {};
			const gate = new Promise<void>((resolve) => {
				release = resolve;
			});
			holdMethod(port, "config/read", gate);
			const saving = session.saveModel("gpt-held", "high");
			await session.selectThread("t2");
			release();
			expect(await saving).toBe(true);
			expect(session.status).toEqual({
				model: "gpt-held",
				approval: "auto",
				sandbox: "read-only",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			const { dial, ports } = fakeDial("t1", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = ports[0];
			if (port === undefined) throw new Error("no port");
			let release = (): void => {};
			const gate = new Promise<void>((resolve) => {
				release = resolve;
			});
			holdMethod(port, "config/read", gate);
			const saving = session.saveModel("gpt-again", "high");
			session.start(location);
			await vi.waitFor(() => {
				expect(ports).toHaveLength(2);
				expect(ports[1]?.calls).toContain("thread/read");
				expect(session.loadingTranscript).toBe(false);
			});
			const status = session.status;
			const selected = session.selectedModel;
			release();
			expect(await saving).toBe(true);
			expect(session.status).toEqual(status);
			expect(session.selectedModel).toBe(selected);
			session.stop();
		}
	});
});

describe("recovery actions", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("a rejected write after dismissal reports a retry without the old draft", async () => {
		const { dial, ports } = fakeDial("none", {
			"config/batchWrite": () => {
				throw new RpcError(-32602, "invalid value");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const write = Promise.withResolvers<void>();
		holdMethod(port, "config/batchWrite", write.promise);
		session.openPanel("settings");
		const retry = vi.fn();
		const saving = session.saveSettings(
			[{ keyPath: "notifications", value: true }],
			retry,
		);
		session.closePanel();
		write.resolve();
		await saving;
		const notice = session.notices.at(-1);
		expect(notice?.text).toBe(
			"Could not save settings: rpc error -32602: invalid value.",
		);
		notice?.actions.find((action) => action.label === "Try again")?.run();
		await vi.waitFor(() =>
			expect(
				port.calls.filter((name) => name === "config/batchWrite"),
			).toHaveLength(2),
		);
		expect(retry).not.toHaveBeenCalled();
		expect(session.panel).toBeNull();
		session.stop();
	});

	test("a version conflict reloads settings and retries only through the same open panel", async () => {
		let version = "a".repeat(64);
		const writes: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				settings: [{ ...notificationSetting, value: false }],
				version,
			}),
			"config/batchWrite": (params) => {
				writes.push(params);
				version = "b".repeat(64);
				throw new RpcError(-32600, "version mismatch");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.settingsVersion).toBe(version));
		session.openPanel("settings");
		const retry = vi.fn();
		const edits = [{ keyPath: "notifications", value: true }];
		const saved = await session.saveSettings(
			edits,
			retry,
			session.settingsVersion,
		);
		expect(saved).toBe(false);
		expect(writes).toEqual([
			{
				expectedVersion: "a".repeat(64),
				edits: [
					{ keyPath: "notifications", value: true, mergeStrategy: "replace" },
				],
			},
		]);
		expect(session.settingsVersion).toBe("b".repeat(64));
		expect(session.notificationsEnabled).toBe(false);
		expect(session.panel).toBe("settings");
		const notice = session.notices.at(-1);
		expect(notice?.text).toBe(
			"Could not save settings: Settings changed elsewhere. Review your edits and save again.",
		);
		const again = notice?.actions.find(
			(action) => action.label === "Try again",
		);
		again?.run();
		expect(retry).toHaveBeenCalledOnce();
		session.closePanel();
		expect(session.notices).not.toContain(notice);
		session.openPanel("settings");
		again?.run();
		expect(retry).toHaveBeenCalledOnce();
		session.stop();
	});

	test("offers Try again for a failed request while connected", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		void session.saveModel("gpt-next", null);
		await vi.waitFor(() => {
			expect(session.notices.map((notice) => notice.text)).toContain(
				"Could not save: rpc error -32020: not_found.",
			);
		});
		const notice = session.notices.find((item) =>
			item.text.startsWith("Could not save"),
		);
		const again = notice?.actions.find(
			(action) => action.label === "Try again",
		);
		expect(again).toBeDefined();
		again?.run();
		expect(
			ports[0]?.calls.filter((method) => method === "config/batchWrite"),
		).toHaveLength(2);
		session.stop();
	});
});

function noticeTexts(session: Session): string[] {
	return session.notices.map((notice) => notice.text);
}

function reconnecting(attempt: number): string {
	return `Reconnecting to dalgona (attempt ${attempt} of 3).`;
}

function portAt(ports: readonly FakePort[], index: number): FakePort {
	const port = ports[index];
	if (port === undefined) throw new Error(`no port ${index}`);
	return port;
}

async function startConnected(session: Session): Promise<void> {
	session.start(location);
	await vi.advanceTimersByTimeAsync(0);
	expect(session.connection).toBe("connected");
}

describe("automatic reconnect", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test.each(["settings", "model"])(
		"connection generation keeps only the reconnect warning for a dropped send and %s save",
		async (save) => {
			const sent: string[] = [];
			const { dial, ports } = fakeDial("none", {
				"turn/start": failingOnce(sent),
			});
			const session = new Session(dial);
			await startConnected(session);
			await session.selectThread("t1");
			const first = portAt(ports, 0);
			const closed = Promise.withResolvers<void>();
			holdMethod(first, "turn/start", closed.promise);
			holdMethod(first, "config/batchWrite", closed.promise);
			const requests = vi.spyOn(first, "call");
			const sending = session.sendMessage("keep this draft");
			session.openPanel("settings");
			const retry = vi.fn();
			const saving =
				save === "settings"
					? session.saveSettings(
							[{ keyPath: "notifications", value: false }],
							retry,
						)
					: session.saveModel("gpt-new", "high");
			expect(requests.mock.calls.map(([method]) => method)).toEqual(
				expect.arrayContaining(["turn/start", "config/batchWrite"]),
			);
			first.drop();
			closed.reject(new Error("connection closed"));
			expect(await Promise.all([sending, saving])).toEqual([false, false]);
			expect.soft(session.notices).toMatchObject([
				{
					tone: "warning",
					text: reconnecting(1),
					actions: [{ label: "Reconnect" }],
				},
			]);
			expect(session.panel).toBe("settings");
			expect(session.settingsFailure).toBeUndefined();
			expect(session.history).toEqual([]);

			await vi.advanceTimersByTimeAsync(1000);
			const second = portAt(ports, 1);
			expect(session.connection).toBe("connected");
			expect(second.calls).not.toContain("turn/start");
			expect(second.calls).not.toContain("config/batchWrite");
			expect(retry).not.toHaveBeenCalled();
			expect(session.notices).toEqual([]);
			expect(await session.sendMessage("fresh message")).toBe(false);
			expect(noticeTexts(session)).toEqual([
				"Unable to send message: network down.",
			]);
			retryAction(session, "Try again")();
			await vi.advanceTimersByTimeAsync(0);
			expect(sent).toEqual(["fresh message"]);
			session.stop();
		},
	);

	test("connection generation restores the Escape guard until the resumed turn reports a new wait", async () => {
		const interrupts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/interrupt": (params) => {
				interrupts.push(params);
				return {};
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		const first = portAt(ports, 0);
		const turn = { threadId: "t1", turnId: "turn-1" };
		first.deliver({ type: "retryWait", ...turn, remainingMs: 90000 });
		expect(session.retryRemainingMs).toBe(90000);
		first.drop();
		expect.soft(session.retryRemainingMs).toBeNull();

		await vi.advanceTimersByTimeAsync(1000);
		const second = portAt(ports, 1);
		expect(second.calls).toContain("thread/resume");
		expect(session.activeThreadId).toBe(turn.threadId);
		expect(session.transcript.turnId).toBe(turn.turnId);
		expect(session.running).toBe(true);
		const delta = parseNotification({
			method: "item/agentMessage/delta",
			params: { ...turn, itemId: "answer", delta: "back online" },
		});
		if (delta === null) throw new Error("message delta did not parse");
		second.deliver(delta);
		expect(session.transcript.items.at(-1)).toMatchObject({
			id: "answer",
			text: "back online",
		});
		expect.soft(session.retryRemainingMs).toBeNull();
		expect(interrupts).toEqual([]);

		second.deliver({ type: "retryWait", ...turn, remainingMs: 30000 });
		expect(session.retryRemainingMs).toBe(30000);
		await session.interruptTurn();
		expect(interrupts).toEqual([turn]);
		session.stop();
	});

	test("reconnects with backoff and stops after three", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		expect(session.connection).toBe("disconnected");
		expect(noticeTexts(session)).toEqual([reconnecting(1)]);

		await vi.advanceTimersByTimeAsync(999);
		expect(ports).toHaveLength(1);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(2);
		portAt(ports, 1).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);

		await vi.advanceTimersByTimeAsync(1999);
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(3);
		portAt(ports, 2).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(3)]);

		await vi.advanceTimersByTimeAsync(3999);
		expect(ports).toHaveLength(3);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(4);
		portAt(ports, 3).drop();
		expect(noticeTexts(session)).toEqual(["Disconnected from dalgona."]);
		const notice = session.notices[0];
		expect(notice?.tone).toBe("error");
		expect(notice?.actions.map((action) => action.label)).toEqual([
			"Reconnect",
		]);

		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(4);
		session.stop();
	});

	test("a failed attempt counts and adds no error notice", async () => {
		const { dial, ports } = fakeDial("none", {}, (index) =>
			index === 0 ? "open" : "refuse",
		);
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();

		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);
		await vi.advanceTimersByTimeAsync(2000);
		expect(ports).toHaveLength(3);
		expect(noticeTexts(session)).toEqual([reconnecting(3)]);
		await vi.advanceTimersByTimeAsync(4000);
		expect(ports).toHaveLength(4);
		expect(noticeTexts(session)).toEqual(["Disconnected from dalgona."]);
		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(4);
		session.stop();
	});

	test("an attempt that never opens fails at the 30 second deadline", async () => {
		const opening = Promise.withResolvers<void>();
		const { dial, ports } = fakeDial("none", {}, (index) =>
			index === 1 ? opening.promise : "open",
		);
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();

		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(29999);
		expect(noticeTexts(session)).toEqual([reconnecting(1)]);
		await vi.advanceTimersByTimeAsync(1);
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);
		opening.resolve();
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("disconnected");
		expect(portAt(ports, 1).calls).not.toContain("initialize");
		await vi.advanceTimersByTimeAsync(1999);
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(3);
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("connected");
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});

	test.each([
		["manual", "open"],
		["manual", "initialize"],
		["automatic", "initialize"],
	])(
		"a timed-out %s connect ignores a late %s and keeps its retry budget",
		async (mode, phase) => {
			const pending = Promise.withResolvers<void>();
			const { dial, ports } = fakeDial("none", {}, (index) =>
				index === 1 && phase === "open" ? pending.promise : "open",
			);
			const session = new Session((url, handlers) => {
				const port = dial(url, handlers);
				if (ports.length === 2 && phase === "initialize") {
					holdMethod(portAt(ports, 1), "initialize", pending.promise);
				}
				return port;
			});
			await startConnected(session);
			portAt(ports, 0).drop();
			const manual = mode === "manual" ? session.connect() : undefined;
			if (mode === "automatic") await vi.advanceTimersByTimeAsync(1000);
			const expired = portAt(ports, 1);
			const notify = vi.spyOn(expired, "notify");
			await vi.advanceTimersByTimeAsync(29999);
			expect(session.connection).toBe("disconnected");
			expect(noticeTexts(session)).toEqual(
				mode === "manual" ? [] : [reconnecting(1)],
			);
			await vi.advanceTimersByTimeAsync(1);
			await manual;
			expect(noticeTexts(session)).toEqual(
				mode === "manual"
					? [
							"Unable to connect to dalgona: connection timed out. Check that dalgona web is still running.",
						]
					: [reconnecting(2)],
			);

			pending.resolve();
			await vi.advanceTimersByTimeAsync(0);
			expired.request(approval("late"));
			expect(session.requests).toEqual([]);
			expect(session.connection).toBe("disconnected");
			expect(notify).not.toHaveBeenCalled();
			if (phase === "open") expect(expired.calls).not.toContain("initialize");
			expect(expired.calls).not.toContain("thread/list");
			await vi.advanceTimersByTimeAsync(60000);
			expect(ports).toHaveLength(mode === "manual" ? 2 : 3);
			session.stop();
		},
	);

	test("exit keeps history and reconnects only on request", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		session.queueFollowup("later");
		portAt(ports, 0).deliver(userItem("u-1", "hello"));
		const transcript = session.transcript;
		expect(session.history).toEqual(["hello"]);
		const port = portAt(ports, 0);
		port.request(approval("pending"));
		const close = vi.spyOn(port, "close");
		const calls = [...port.calls];

		session.exit();
		port.drop();
		port.request(approval("late"));
		await vi.advanceTimersByTimeAsync(60000);
		expect(close).toHaveBeenCalled();
		expect(port.calls).toEqual(calls);
		expect(session.connection).toBe("disconnected");
		expect(ports).toHaveLength(1);
		expect(session.transcript).toBe(transcript);
		expect(session.history).toEqual(["hello"]);
		expect(session.requests).toEqual([]);
		expect(session.queuedFollowups).toEqual(["later"]);

		const reconnect = session.notices[0]?.actions.find(
			(action) => action.label === "Reconnect",
		);
		expect(reconnect).toBeDefined();
		reconnect?.run();
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("connected");
		expect(session.activeThreadId).toBe("t1");
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});

	test("resets the budget after 20 seconds", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);
		expect(session.connection).toBe("connected");
		expect(noticeTexts(session)).toEqual([]);

		await vi.advanceTimersByTimeAsync(20000);
		portAt(ports, 1).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(1)]);
		session.stop();
	});

	test("keeps the budget when the connection drops within 20 seconds", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);

		await vi.advanceTimersByTimeAsync(19999);
		portAt(ports, 1).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);

		await vi.advanceTimersByTimeAsync(2000);
		expect(ports).toHaveLength(3);
		portAt(ports, 2).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(3)]);
		session.stop();
	});

	test("a manual reconnect cancels the schedule", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		const notice = session.notices.find(
			(entry) => entry.text === reconnecting(1),
		);
		const action = notice?.actions.find((entry) => entry.label === "Reconnect");
		expect(action).toBeDefined();

		await vi.advanceTimersByTimeAsync(500);
		action?.run();
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("connected");
		expect(noticeTexts(session)).toEqual([]);

		await vi.advanceTimersByTimeAsync(10000);
		expect(ports).toHaveLength(2);
		session.stop();
	});

	test("a failed manual reconnect starts no attempts", async () => {
		const { dial, ports } = fakeDial("none", {}, (index) =>
			index === 0 ? "open" : "refuse",
		);
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		const notice = session.notices.find(
			(entry) => entry.text === reconnecting(1),
		);
		const action = notice?.actions.find((entry) => entry.label === "Reconnect");
		expect(action).toBeDefined();
		action?.run();
		await vi.advanceTimersByTimeAsync(0);
		expect(ports).toHaveLength(2);
		expect(session.connection).toBe("disconnected");
		expect(noticeTexts(session)).toContain(
			"Unable to connect to dalgona: connection closed. Check that dalgona web is still running.",
		);
		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(2);
		expect(
			noticeTexts(session).some((text) => text.startsWith("Reconnecting")),
		).toBe(false);
		session.stop();
	});

	test("ignores approvals and questions from a dropped connection", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		const port = portAt(ports, 0);
		port.drop();
		port.request(approval("req-late"));
		port.question(question("req-late-q"));
		expect(session.requests).toEqual([]);
		session.stop();
	});

	test("the first connect of a page load does not retry", async () => {
		const { dial, ports } = fakeDial("none", {}, () => "refuse");
		const session = new Session(dial);
		session.start(location);
		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(1);
		expect(session.connection).toBe("disconnected");
		expect(noticeTexts(session)).toEqual([
			"Connection error: websocket error.",
			"Unable to connect to dalgona: connection closed. Check that dalgona web is still running.",
		]);
		session.stop();
	});

	test("a reconnect resumes the open thread, keeps queued follow-ups and starts no turn", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		expect(session.running).toBe(true);
		session.queueFollowup("later");
		portAt(ports, 0).drop();

		await vi.advanceTimersByTimeAsync(1000);
		const second = portAt(ports, 1);
		expect(second.calls).toContain("thread/resume");
		expect(second.calls).not.toContain("turn/start");
		expect(second.calls).not.toContain("turn/steer");
		expect(session.activeThreadId).toBe("t1");
		expect(session.loadingTranscript).toBe(false);
		expect(session.queuedFollowups).toEqual(["later"]);
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});
});

function sentText(params: JsonValue): string {
	if (typeof params !== "object" || params === null || !("input" in params)) {
		return "";
	}
	const { input } = params;
	const first = Array.isArray(input) ? input[0] : undefined;
	if (typeof first !== "object" || first === null || !("text" in first)) {
		return "";
	}
	const { text } = first;
	return typeof text === "string" ? text : "";
}

function failingOnce(sent: string[]): Answer {
	let failed = false;
	return (params) => {
		if (!failed) {
			failed = true;
			throw new Error("network down");
		}
		sent.push(sentText(params));
		return { turn: { id: "turn-2", status: "inProgress", items: [] } };
	};
}

function completion(threadId: string, turnId: string): AppNotification {
	const parsed = parseNotification({
		method: "turn/completed",
		params: {
			threadId,
			turn: { id: turnId, status: "completed", items: [] },
		},
	});
	if (parsed === null) throw new Error("completion did not parse");
	return parsed;
}

function retryAction(
	session: Session,
	label: string,
	failure = "Unable to send message",
): () => void {
	const notice = session.notices.find((entry) =>
		entry.text.startsWith(failure),
	);
	const action = notice?.actions.find((entry) => entry.label === label);
	if (action === undefined) throw new Error(`no ${label} action`);
	return action.run;
}

describe("failed follow-up sends", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("a follow-up queued while idle is sent once when Try again succeeds", async () => {
		const sent: string[] = [];
		const { dial, ports } = fakeDial("none", {
			"turn/start": failingOnce(sent),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		session.queueFollowup("later");
		await vi.waitFor(() => {
			expect(retryAction(session, "Try again")).toBeDefined();
		});
		expect(session.queuedFollowups).toEqual([]);

		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			expect(sent).toEqual(["later"]);
		});
		ports[0]?.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(session.running).toBe(false);
		});
		expect(sent).toEqual(["later"]);
		session.stop();
	});

	test("a queued follow-up whose send fails is sent once when Try again succeeds", async () => {
		const sent: string[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": failingOnce(sent),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		session.queueFollowup("next");
		expect(session.queuedFollowups).toEqual(["next"]);
		ports[0]?.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(retryAction(session, "Try again")).toBeDefined();
		});

		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			expect(sent).toEqual(["next"]);
		});
		ports[0]?.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(session.running).toBe(false);
		});
		expect(sent).toEqual(["next"]);
		session.stop();
	});
});

const screenshot: Attachments = {
	texts: [],
	images: [
		{
			kind: "image",
			id: 1,
			name: "shot.png",
			mime: "image/png",
			size: 8,
			dataUrl: "data:image/png;base64,iVBORw0KGgo=",
		},
	],
};

function screenshotInput(text: string): JsonValue {
	return [
		{ type: "text", text, text_elements: [] },
		{
			type: "image",
			url: "data:image/png;base64,iVBORw0KGgo=",
			name: "shot.png",
		},
	];
}

function failingTimes(
	times: number,
	calls: JsonValue[],
	result: JsonValue,
): Answer {
	return (params) => {
		calls.push(params);
		if (calls.length <= times) throw new Error("network down");
		return result;
	};
}

async function settle(): Promise<void> {
	await vi.advanceTimersByTimeAsync(0);
}

function resumeWithTurn(params: JsonValue, status: string): JsonValue {
	const id = threadIdOf(params);
	const turns = id === "t1" ? [{ id: "turn-1", status, items: [] }] : [];
	return { ...resumeAnswer("none")(params), thread: thread(id, turns) };
}

describe("send and steer retries", () => {
	const startedTurn = {
		turn: { id: "turn-2", status: "inProgress", items: [] },
	};
	const steerFailure = "Unable to steer turn";
	const endedTurn = "Message not sent. The turn it was steering has ended.";

	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test.each(["before", "after"])(
		"a send retry stays on its thread when the failure settles %s the switch",
		async (phase) => {
			const starts: JsonValue[] = [];
			const { dial, ports } = fakeDial("none", {
				"thread/resume": effectiveStatusResume,
				"turn/start": failingTimes(1, starts, startedTurn),
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			session.setThreadSandboxMode("read-only");
			const failure = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "turn/start", failure.promise);
			const sending = session.sendMessage("for t1", screenshot);
			if (phase === "after") await session.selectThread("t2");
			failure.resolve();
			expect(await sending).toBe(false);
			const retry = retryAction(session, "Try again");
			if (phase === "before") await session.selectThread("t2");
			await settle();
			expect(session.activeThreadId).toBe("t2");
			expect(starts).toHaveLength(1);

			retry();
			retry();
			await vi.waitFor(() => {
				expect(session.sentTexts).toEqual(["for t1"]);
			});
			await settle();
			expect(starts).toHaveLength(2);
			expect(starts[0]).toMatchObject({
				threadId: "t1",
				input: screenshotInput("for t1"),
				sandboxPolicy: { type: "readOnly" },
			});
			expect(starts[1]).toEqual(starts[0]);
			expect(session.activeThreadId).toBe("t2");
			expect(session.running).toBe(false);
			session.stop();
		},
	);

	test("a send retry runs once and only a new failure offers another", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("none", {
			"turn/start": failingTimes(2, starts, startedTurn),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const failure = "Unable to send message: network down.";
		expect(await session.sendMessage("once", screenshot)).toBe(false);
		const consumed = session.notices.find((entry) => entry.text === failure);
		const first = retryAction(session, "Try again");
		const attempt = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "turn/start", attempt.promise);

		first();
		first();
		expect(noticeTexts(session)).not.toContain(failure);
		attempt.resolve();
		await vi.waitFor(() => {
			expect(noticeTexts(session)).toContain(failure);
		});
		await settle();
		expect(starts).toHaveLength(2);
		const offered = session.notices.filter((entry) => entry.text === failure);
		expect(offered).toHaveLength(1);
		expect(offered[0]?.id).not.toBe(consumed?.id);
		expect(offered[0]?.actions.map((action) => action.label)).toEqual([
			"Try again",
		]);
		const second = retryAction(session, "Try again");
		first();
		await settle();
		expect(starts).toHaveLength(2);
		expect(noticeTexts(session)).toContain(failure);

		second();
		second();
		await vi.waitFor(() => {
			expect(session.sentTexts).toEqual(["once"]);
		});
		first();
		second();
		await settle();
		expect(starts).toHaveLength(3);
		for (const start of starts) {
			expect(start).toMatchObject({
				threadId: "t1",
				input: screenshotInput("once"),
			});
		}
		expect(noticeTexts(session)).not.toContain(failure);
		session.stop();
	});

	test("a steer retry on its running turn sends once", async () => {
		const steers: JsonValue[] = [];
		const { dial } = fakeDial("t1", {
			"turn/steer": failingTimes(1, steers, { turnId: "turn-1" }),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.steerMessage("go left", screenshot);
		const retry = retryAction(session, "Try again", steerFailure);
		retry();
		retry();
		await vi.waitFor(() => {
			expect(session.sentTexts).toEqual(["go left"]);
		});
		const steer = {
			threadId: "t1",
			expectedTurnId: "turn-1",
			input: screenshotInput("go left"),
		};
		expect(steers).toHaveLength(2);
		expect(steers[1]).toEqual(steers[0]);
		expect(steers[0]).toMatchObject(steer);
		expect(
			noticeTexts(session).some((text) => text.startsWith(steerFailure)),
		).toBe(false);
		session.stop();
	});

	test.each(["no turn", "a new turn"])(
		"a steer retry sends nothing when its turn ended and %s runs",
		async (next) => {
			const steers: JsonValue[] = [];
			const { dial, ports } = fakeDial("t1", {
				"turn/steer": failingTimes(1, steers, { turnId: "turn-2" }),
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			await session.steerMessage("go left");
			const retry = retryAction(session, "Try again", steerFailure);
			const port = portAt(ports, 0);
			port.deliver(completion("t1", "turn-1"));
			if (next === "a new turn") port.deliver(turnStarted("t1", "turn-2"));
			expect(session.running).toBe(next === "a new turn");

			retry();
			retry();
			await settle();
			expect(steers).toHaveLength(1);
			expect(noticeTexts(session)).toContain(endedTurn);
			expect(
				noticeTexts(session).some((text) => text.startsWith(steerFailure)),
			).toBe(false);
			session.stop();
		},
	);

	test.each(["running", "ended", "replaced"])(
		"a steer retry from another thread never reaches the open thread when its turn is %s",
		async (state) => {
			const steers: JsonValue[] = [];
			const { dial, ports } = fakeDial("t1", {
				"turn/steer": failingTimes(1, steers, { turnId: "turn-1" }),
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = portAt(ports, 0);
			const failure = Promise.withResolvers<void>();
			holdMethod(port, "turn/steer", failure.promise);
			const steering = session.steerMessage("go left");
			await session.selectThread("t2");
			port.deliver(turnStarted("t2", "turn-9"));
			if (state !== "running") port.deliver(completion("t1", "turn-1"));
			if (state === "replaced") port.deliver(turnStarted("t1", "turn-2"));
			failure.resolve();
			await steering;
			expect(session.transcript.turnId).toBe("turn-9");
			expect(session.running).toBe(true);

			const retry = retryAction(session, "Try again", steerFailure);
			retry();
			retry();
			await settle();
			const steer = { threadId: "t1", expectedTurnId: "turn-1" };
			expect(steers).toMatchObject(
				state === "running" ? [steer, steer] : [steer],
			);
			expect(noticeTexts(session).includes(endedTurn)).toBe(
				state !== "running",
			);
			session.stop();
		},
	);

	test("a steer that fails before the resume shows its turn ended offers no send from another thread", async () => {
		const steers: JsonValue[] = [];
		let status = "inProgress";
		const opening = Promise.withResolvers<void>();
		const { dial, ports } = fakeDial(
			"none",
			{
				"thread/resume": (params) => resumeWithTurn(params, status),
				"turn/steer": failingTimes(1, steers, { turnId: "turn-1" }),
			},
			(index) => (index === 1 ? opening.promise : "open"),
		);
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		expect(session.running).toBe(true);
		portAt(ports, 0).drop();
		status = "completed";
		await vi.advanceTimersByTimeAsync(1000);
		const resumed = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 1), "thread/resume", resumed.promise);
		opening.resolve();
		await settle();
		expect(session.connection).toBe("connected");
		expect(session.running).toBe(true);
		await session.steerMessage("go left");
		expect(steers).toHaveLength(1);
		const retry = retryAction(session, "Try again", steerFailure);
		resumed.resolve();
		await settle();
		expect(session.transcript.turnStatus).toBe("completed");

		await session.selectThread("t2");
		retry();
		retry();
		await settle();
		expect(steers).toHaveLength(1);
		expect(noticeTexts(session)).toContain(endedTurn);
		session.stop();
	});

	test.each(["completed", "inProgress"])(
		"a steer retry kept from before a drop follows the resumed turn when it is %s",
		async (resumedStatus) => {
			const steers: JsonValue[] = [];
			let status = "inProgress";
			const { dial, ports } = fakeDial("none", {
				"thread/resume": (params) => resumeWithTurn(params, status),
				"turn/steer": failingTimes(1, steers, { turnId: "turn-1" }),
			});
			const session = new Session(dial);
			await startConnected(session);
			await session.selectThread("t1");
			await session.steerMessage("go left");
			const retry = retryAction(session, "Try again", steerFailure);
			portAt(ports, 0).drop();
			status = resumedStatus;
			await vi.advanceTimersByTimeAsync(1000);
			await settle();
			expect(session.connection).toBe("connected");
			expect(session.transcript.turnStatus).toBe(resumedStatus);

			await session.selectThread("t2");
			retry();
			retry();
			await settle();
			const steer = { threadId: "t1", expectedTurnId: "turn-1" };
			const running = resumedStatus === "inProgress";
			expect(steers).toMatchObject(running ? [steer, steer] : [steer]);
			expect(noticeTexts(session).includes(endedTurn)).toBe(!running);
			session.stop();
		},
	);

	test.each([
		["thread/resume", "no turn"],
		["thread/resume", "a new turn"],
		["thread/read", "no turn"],
		["thread/read", "a new turn"],
	])(
		"a late %s reply cannot revive a turn that ended before %s started",
		async (method, next) => {
			const steers: JsonValue[] = [];
			const { dial, ports } = fakeDial("none", {
				[method]: (params: JsonValue) => resumeWithTurn(params, "inProgress"),
				"turn/steer": failingTimes(1, steers, { turnId: "turn-1" }),
			});
			const session = new Session(dial);
			await startConnected(session);
			await session.selectThread("t1");
			expect(session.running).toBe(true);
			await session.steerMessage("go left");
			const retry = retryAction(session, "Try again", steerFailure);
			const port = portAt(ports, 0);
			const reply = Promise.withResolvers<void>();
			holdMethod(port, method, reply.promise);
			const selecting = session.selectThread("t1");
			await settle();
			expect(session.loadingTranscript).toBe(true);
			port.deliver(completion("t1", "turn-1"));
			if (next === "a new turn") port.deliver(turnStarted("t1", "turn-2"));
			reply.resolve();
			await selecting;

			await session.selectThread("t2");
			retry();
			retry();
			await settle();
			expect(steers).toHaveLength(1);
			expect(noticeTexts(session)).toContain(endedTurn);
			session.stop();
		},
	);
});

function turnNotice(
	method: "turn/started" | "turn/completed",
	threadId: string,
	turnId: string,
	status: string,
): AppNotification {
	const parsed = parseNotification({
		method,
		params: {
			threadId,
			turn: { id: turnId, status, items: [], error: null },
		},
	});
	if (parsed === null) throw new Error("turn notice did not parse");
	return parsed;
}

describe("terminal turn outcomes", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("tracks a completed turn and clears the outcome when the next turn starts", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		port.deliver(turnNotice("turn/completed", "t2", "turn-2", "completed"));
		expect(turnOutcome(session, "t2")).toBe("completed");
		port.deliver(turnNotice("turn/started", "t2", "turn-3", "inProgress"));
		expect(turnOutcome(session, "t2")).toBeUndefined();
		session.stop();
	});

	test("replaces the outcome when the last turn ends in another state", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		port.deliver(turnNotice("turn/completed", "t2", "turn-2", "completed"));
		port.deliver(turnNotice("turn/completed", "t2", "turn-3", "interrupted"));
		expect(turnOutcome(session, "t2")).toBe("interrupted");
		session.stop();
	});

	test("reads the outcome from the last turn of a loaded thread", async () => {
		const completedResume: Answer = (params) => ({
			thread: thread(threadIdOf(params), [
				{ id: "turn-1", status: "completed", items: [] },
			]),
			model: "gpt-test",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "workspace-write",
			cwd: "/work",
		});
		const { dial } = fakeDial("none", { "thread/resume": completedResume });
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await session.selectThread("t2");
		expect(turnOutcome(session, "t2")).toBe("completed");
		session.stop();
	});

	test("keeps the token usage a resumed thread reports", async () => {
		const breakdown = {
			totalTokens: 27,
			inputTokens: 20,
			cachedInputTokens: 0,
			cacheWriteInputTokens: 0,
			outputTokens: 7,
			reasoningOutputTokens: 0,
		};
		const resumeWithUsage: Answer = (params) => ({
			thread: thread(threadIdOf(params), []),
			model: "gpt-test",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "workspace-write",
			cwd: "/work",
			tokenUsage: {
				last: breakdown,
				total: breakdown,
				modelContextWindow: 200000,
			},
		});
		const { dial } = fakeDial("none", { "thread/resume": resumeWithUsage });
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await session.selectThread("t2");
		expect(session.usage).toHaveProperty(["t2", "contextWindow"], 200000);
		expect(session.usage).toHaveProperty(["t2", "total", "totalTokens"], 27);
		session.stop();
	});
});

describe("file search", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("searches under the open thread's cwd when the thread is missing from the list", async () => {
		const searches: JsonValue[] = [];
		const { dial, ports } = fakeDial("none", {
			"thread/resume": () => ({
				thread: {
					id: "t1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "/work",
			}),
			fuzzyFileSearch: (params) => {
				searches.push(params);
				return { files: [] };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		session.threads = [];

		await session.searchFiles("mod");

		expect(searches).toEqual([
			{ query: "mod", roots: ["/work"], cancellationToken: "composer" },
		]);
		expect(ports[0]?.calls).toContain("fuzzyFileSearch");
		session.stop();
	});

	test("rejects a null response cwd", () => {
		const response = resumeAnswer("none")({ threadId: "t1" });
		expect(() =>
			parseThreadStartResponse({ ...(response as object), cwd: null }),
		).toThrow("invalid thread/start");
	});

	test("file search uses the cwd of the thread/start response", async () => {
		const searches: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/start": () => ({
				thread: { ...thread("new-thread", []), cwd: "/other" },
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "/repo",
			}),
			fuzzyFileSearch: (params) => {
				searches.push(params);
				return { files: [] };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.createThread();
		session.threads = [];

		await session.searchFiles("mod");

		expect(searches).toEqual([
			{ query: "mod", roots: ["/repo"], cancellationToken: "composer" },
		]);
		session.stop();
	});
});

function holdMethod(port: FakePort, method: string, gate: Promise<void>): void {
	const call = port.call.bind(port);
	port.call = <T>(
		name: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> =>
		name === method
			? gate.then(() => call(name, params, parse))
			: call(name, params, parse);
}

function agentMessageNotice(
	method: "item/started" | "item/completed",
	text: string,
): AppNotification {
	const parsed = parseNotification({
		method,
		params: {
			threadId: "t1",
			turnId: "turn-1",
			startedAtMs: 1,
			completedAtMs: 1,
			item: { id: "answer", type: "agentMessage", text },
		},
	});
	if (parsed === null) throw new Error("agent message did not parse");
	return parsed;
}

function documentSnapshotRecord(
	itemId: string,
	revision: string,
	text: string,
	final: boolean,
): JsonValue {
	return {
		schemaVersion: 1,
		threadId: "t1",
		itemId,
		generation: itemId,
		dialectRevision: 1,
		revision,
		through: String(text.length),
		final,
		sealed: [],
		tail: [
			{
				id: `${itemId}#0`,
				kind: "paragraph",
				span: { start: 0, end: text.length },
				runs: [
					{
						kind: "text",
						span: { start: 0, end: text.length },
						text,
					},
				],
			},
		],
	};
}

function documentFragmentsFor(
	itemId: string,
	revision: string,
	record: JsonValue,
	method: "dalgona/document/patch" | "dalgona/document/snapshot",
	parts: number,
): JsonValue[] {
	const encoded = Buffer.from(JSON.stringify(record), "utf8");
	const size = Math.ceil(encoded.length / parts);
	const fragments: JsonValue[] = [];
	for (let index = 0; index < parts; index += 1) {
		const slice = encoded.subarray(index * size, (index + 1) * size);
		fragments.push({
			schemaVersion: 1,
			threadId: "t1",
			itemId,
			generation: itemId,
			dialectRevision: 1,
			transaction: `${itemId}:${revision}`,
			method,
			index,
			count: parts,
			total: encoded.length,
			payload: slice.toString("base64"),
		});
	}
	return fragments;
}

function documentFragmentNotice(fragment: JsonValue): AppNotification {
	const parsed = parseNotification({
		method: "dalgona/document/fragment",
		params: fragment,
	});
	if (parsed === null) throw new Error("document fragment did not parse");
	return parsed;
}

function turnStarted(threadId: string, turnId: string): AppNotification {
	const parsed = parseNotification({
		method: "turn/started",
		params: {
			threadId,
			turn: { id: turnId, status: "inProgress", items: [], error: null },
		},
	});
	if (parsed === null) throw new Error("turn start did not parse");
	return parsed;
}

function fileChangeCompleted(
	threadId: string,
	turnId: string,
	itemId: string,
): AppNotification {
	const parsed = parseNotification({
		method: "item/completed",
		params: {
			completedAtMs: 1,
			item: {
				id: itemId,
				type: "fileChange",
				status: "completed",
				changes: [],
			},
			threadId,
			turnId,
		},
	});
	if (parsed === null) throw new Error("file change did not parse");
	return parsed;
}

function toolJudged(verdict: string, summary: string): AppNotification {
	const parsed = parseNotification({
		method: "dalgona/tool/judged",
		params: {
			threadId: "t1",
			turnId: "turn-1",
			itemId: "call-7",
			verdict,
			summary,
			paths: ["a.go"],
			by: "gpt-test",
		},
	});
	if (parsed === null) throw new Error("tool judged did not parse");
	return parsed;
}

function turnJudged(verdict: string, summary: string): AppNotification {
	const parsed = parseNotification({
		method: "dalgona/turn/judged",
		params: {
			threadId: "t1",
			turnId: "turn-1",
			verdict,
			summary,
			paths: [],
			by: "gpt-test",
		},
	});
	if (parsed === null) throw new Error("turn judged did not parse");
	return parsed;
}

describe("review note", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	async function openedSession(): Promise<{
		session: Session;
		port: FakePort;
	}> {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		return { session, port };
	}

	test("a clean tool verdict sets no review note", async () => {
		const { session, port } = await openedSession();
		port.deliver(turnStarted("t1", "turn-1"));
		port.deliver(fileChangeCompleted("t1", "turn-1", "call-7"));
		port.deliver(toolJudged("clean", "No problems found"));
		expect(session.reviewNote).toBeNull();
		session.stop();
	});

	test("an error turn verdict sets the review note", async () => {
		const { session, port } = await openedSession();
		port.deliver(turnStarted("t1", "turn-1"));
		port.deliver(fileChangeCompleted("t1", "turn-1", "call-7"));
		port.deliver(turnJudged("error", "Failed: judge unreachable"));
		expect(session.reviewNote).toBe("Failed: judge unreachable");
		session.stop();
	});

	test("a turnStatus change clears the review note", async () => {
		const { session, port } = await openedSession();
		port.deliver(turnStarted("t1", "turn-1"));
		port.deliver(fileChangeCompleted("t1", "turn-1", "call-7"));
		port.deliver(toolJudged("flagged", "Flagged: removed code"));
		expect(session.reviewNote).toBe("Flagged: removed code");

		port.deliver(completion("t1", "turn-1"));

		expect(session.reviewNote).toBeNull();
		session.stop();
	});
});

describe("recall history", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("an image-only message adds no empty entry to the recall history", async () => {
		const { dial } = fakeDial("none", {
			"turn/start": () => ({
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.sendMessage("first");
		await session.sendMessage("", {
			texts: [],
			images: [
				{
					kind: "image",
					id: 1,
					name: "shot.png",
					mime: "image/png",
					size: 8,
					dataUrl: "data:image/png;base64,iVBORw0KGgo=",
				},
			],
		});
		expect(session.history).toEqual(["first"]);
		session.stop();
	});
});

describe("shell mode", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	function withCwd(): Answer {
		return () => ({
			data: [
				{
					id: "t1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
					cwd: "/work",
				},
			],
			nextCursor: null,
		});
	}

	function withCwdOnBoth(): Answer {
		return () => ({
			data: [
				{
					id: "t1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
					cwd: "/work",
				},
				{
					id: "t2",
					updatedAt: 2,
					status: { type: "idle" },
					turns: [],
					cwd: "/work",
				},
			],
			nextCursor: null,
		});
	}

	test("shell mode calls command/exec with the platform argv and shows the result", async () => {
		const sent: JsonValue[] = [];
		const { dial, ports } = fakeDial("none", {
			"thread/list": withCwd(),
			"command/exec": (params) => {
				sent.push(params);
				return { exitCode: 0, stdout: "hi\n", stderr: "" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		const run = await session.runShell("echo hi");

		expect(sent).toEqual([
			{
				command: ["sh", "-c", "echo hi"],
				cwd: "/work",
				timeoutMs: 120000,
				outputBytesCap: 65536,
			},
		]);
		expect(run).toEqual({
			n: 1,
			exitCode: 0,
			lines: 1,
			text: "Output of `echo hi` (exit 0):\n```\nhi\n```",
		});
		expect(ports[0]?.calls).not.toContain("turn/start");
		expect(session.transcript.items.at(-1)).toMatchObject({
			kind: "commandExecution",
			command: "echo hi",
			output: "hi",
			status: "completed",
			exitCode: 0,
		});
		session.stop();
	});

	test("shell mode runs cmd on windows", async () => {
		const sent: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			initialize: () => ({
				userAgent: "dalgona/0.1.0",
				codexHome: "/home/dev/.codex",
				platformFamily: "windows",
				platformOs: "windows",
			}),
			"thread/list": withCwd(),
			"command/exec": (params) => {
				sent.push(params);
				return { exitCode: 0, stdout: "", stderr: "" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		await session.runShell("dir");

		expect(sent[0]).toMatchObject({ command: ["cmd", "/C", "dir"] });
		session.stop();
	});

	test("a command that finishes after another thread opened shows no row or chip there", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": withCwdOnBoth(),
			"command/exec": () => ({ exitCode: 0, stdout: "late\n", stderr: "" }),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		let release = (): void => {};
		const gate = new Promise<void>((resolve) => {
			release = resolve;
		});
		holdMethod(port, "command/exec", gate);

		const run = session.runShell("ls");
		if (run === null) throw new Error("the command did not start");
		await session.selectThread("t2");
		release();

		expect(await run).toBeNull();
		expect(session.transcript.threadId).toBe("t2");
		expect(
			session.transcript.items.some((item) => item.kind === "commandExecution"),
		).toBe(false);
		session.stop();
	});

	test("a shell command with no open thread shows a notice, runs nothing and keeps no chip", () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);

		expect(session.runShell("ls")).toBeNull();
		expect(session.notices.map((notice) => notice.text)).toContain(
			"Open a thread before running a shell command",
		);
		expect(ports).toHaveLength(0);
	});

	test("a shell command in a thread with no working directory shows the same notice", async () => {
		const bare = {
			id: "t1",
			updatedAt: 1,
			status: { type: "idle" },
			turns: [],
		};
		const { dial, ports } = fakeDial("none", {
			"thread/list": () => ({ data: [bare], nextCursor: null }),
			"thread/read": () => ({ thread: bare }),
			"thread/resume": () => ({
				thread: bare,
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "",
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		expect(session.runShell("ls")).toBeNull();
		expect(session.notices.map((notice) => notice.text)).toContain(
			"Open a thread before running a shell command",
		);
		expect(ports[0]?.calls).not.toContain("command/exec");
		session.stop();
	});

	test("a shell command whose call fails shows a failed row and makes no chip", async () => {
		const { dial } = fakeDial("none", {
			"thread/list": withCwd(),
			"command/exec": () => {
				throw new Error("sandbox refused");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		expect(await session.runShell("rm x")).toBeNull();
		expect(session.transcript.items.at(-1)).toMatchObject({
			kind: "commandExecution",
			command: "rm x",
			output: "sandbox refused",
			status: "failed",
			exitCode: null,
		});
		session.stop();
	});
});

describe("desktop notifications", () => {
	let permission: string;
	let visibility: string;
	let shown: { text: string; body: string; tag: string }[];
	let requestPermission: Mock;

	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
		permission = "granted";
		visibility = "hidden";
		shown = [];
		requestPermission = vi.fn(() => {
			permission = "granted";
			return Promise.resolve("granted");
		});
		class FakeNotification {
			static get permission(): string {
				return permission;
			}
			static requestPermission = requestPermission;
			constructor(text: string, options: { body: string; tag: string }) {
				shown.push({ text, body: options.body, tag: options.tag });
			}
		}
		vi.stubGlobal("Notification", FakeNotification);
		vi.stubGlobal("document", {
			get visibilityState(): string {
				return visibility;
			},
		});
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("uses persisted notifications before the panel opens and never applies a rejected write", async () => {
		let enabled = false;
		let reject = true;
		const { dial, ports } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				version: (enabled ? "b" : "a").repeat(64),
				settings: [{ ...notificationSetting, value: enabled }],
			}),
			"config/batchWrite": () => {
				if (reject) throw new RpcError(-32602, "rejected edit");
				enabled = true;
				return {
					filePath: "/home/settings.toml",
					status: "ok",
					version: "b".repeat(64),
				};
			},
		});
		const session = new Session(dial, () => {});
		session.start(location);
		const port = portAt(ports, 0);
		const loading = Promise.withResolvers<void>();
		holdMethod(port, "dalgona/settings/read", loading.promise);
		await vi.waitFor(() => expect(session.threads).toHaveLength(2));
		port.request(approval("before-settings"));
		expect(shown).toEqual([]);
		loading.resolve();
		await vi.waitFor(() => expect(session.settingValues).toHaveLength(1));
		port.deliver(turnNotice("turn/completed", "t2", "turn-2", "completed"));
		expect(shown).toEqual([]);

		const edits = [{ keyPath: "notifications", value: true }];
		expect(await session.saveSettings(edits)).toBe(false);
		port.question(question("rejected"));
		expect(shown).toEqual([]);
		reject = false;
		expect(await session.saveSettings(edits)).toBe(true);
		port.request(approval("saved"));
		expect(shown.map((entry) => entry.text)).toEqual([
			"Waiting for your reply",
		]);
		enabled = false;
		await session.connect();
		portAt(ports, 1).question(question("after-reconnect"));
		expect(shown).toHaveLength(1);
		session.stop();
	});

	test("a late settings write from a previous connection cannot re-enable notifications", async () => {
		const { dial, ports } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				version: "a".repeat(64),
				settings: [{ ...notificationSetting, value: false }],
			}),
			"config/batchWrite": () => ({
				filePath: "/home/settings.toml",
				status: "ok",
				version: "b".repeat(64),
			}),
		});
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => expect(session.settingValues).toHaveLength(1));
		const pending = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "config/batchWrite", pending.promise);
		const saving = session.saveSettings([
			{ keyPath: "notifications", value: true },
		]);
		await session.connect();
		pending.resolve();
		await saving;
		portAt(ports, 1).request(approval("current"));
		expect(shown).toEqual([]);
		session.stop();
	});

	test("notifies on a waiting approval only when hidden and granted", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await vi.waitFor(() => {
			expect(session.threads).toHaveLength(2);
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		visibility = "visible";
		port.request(approval("req-1"));
		expect(shown).toEqual([]);

		visibility = "hidden";
		permission = "default";
		port.request(approval("req-2"));
		expect(shown).toEqual([]);

		permission = "granted";
		port.request(approval("req-3"));
		expect(shown).toEqual([
			{ text: "Waiting for your reply", body: "Untitled thread", tag: "t1" },
		]);
		session.stop();
	});

	test("notifies on a waiting question only when hidden and granted", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.threads).toHaveLength(2);
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		visibility = "visible";
		port.question(question("req-1"));
		expect(shown).toEqual([]);

		visibility = "hidden";
		permission = "default";
		port.question(question("req-2"));
		expect(shown).toEqual([]);

		permission = "granted";
		port.question(question("req-3"));
		expect(shown).toEqual([
			{ text: "Waiting for your reply", body: "Untitled thread", tag: "t1" },
		]);
		session.stop();
	});

	test("never asks for permission without a click", async () => {
		permission = "default";
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		port.request(approval("req-1"));
		port.deliver(turnNotice("turn/completed", "t1", "turn-2", "completed"));
		expect(requestPermission).not.toHaveBeenCalled();
		expect(session.desktopNotifications).toBe("off");

		await session.requestDesktopNotifications();
		expect(requestPermission).toHaveBeenCalledTimes(1);
		expect(session.desktopNotifications).toBe("on");
		session.stop();
	});

	test("tags finished turn notifications with the notification thread id even when another thread is open", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		port.deliver(turnNotice("turn/completed", "t2", "turn-2", "interrupted"));
		port.deliver(turnNotice("turn/completed", "t2", "turn-3", "completed"));
		port.deliver(turnNotice("turn/completed", "t2", "turn-4", "failed"));
		expect(shown).toEqual([
			{ text: "Stopped", body: "Untitled thread", tag: "t2" },
			{ text: "Done", body: "Untitled thread", tag: "t2" },
			{ text: "Failed", body: "Untitled thread", tag: "t2" },
		]);
		session.stop();
	});

	test("a throwing Notification constructor does not skip the queued follow-up", async () => {
		vi.stubGlobal(
			"Notification",
			class ThrowingNotification {
				static get permission(): string {
					return "granted";
				}
				static requestPermission = requestPermission;
				constructor() {
					throw new Error("illegal constructor");
				}
			},
		);
		const sent: string[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": (params) => {
				sent.push(sentText(params));
				return { turn: { id: "turn-2", status: "inProgress", items: [] } };
			},
		});
		const session = new Session(dial, () => {});
		session.start(location);
		await openThread(session, "t1");

		session.queueFollowup("next");
		ports[0]?.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(sent).toEqual(["next"]);
		});
		session.stop();
	});

	test("names a finished turn by its state word", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.settingValues).toContainEqual({
				key: "notifications",
				value: true,
			});
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		port.deliver(turnNotice("turn/completed", "t2", "turn-2", "completed"));
		port.deliver(turnNotice("turn/completed", "t2", "turn-3", "failed"));
		port.deliver(turnNotice("turn/completed", "t2", "turn-4", "interrupted"));
		expect(shown.map((entry) => entry.text)).toEqual([
			"Done",
			"Failed",
			"Stopped",
		]);
		session.stop();
	});
});

describe("sandbox selection", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test.each(["read-only", "off"] as const)(
		"reports the server's effective off mode after accepting a %s turn without changing the picker",
		async (mode) => {
			const reads: JsonValue[] = [];
			let accepted = false;
			const { dial } = fakeDial("none", {
				"turn/start": () => {
					accepted = true;
					return {
						turn: { id: "turn-sbx", items: [], status: "inProgress" },
					};
				},
				"thread/read": (params) => {
					const detail = thread(threadIdOf(params), []);
					if (!accepted) return { thread: detail };
					reads.push(params);
					return { thread: detail, effectiveSandbox: { mode: "off" } };
				},
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			session.setThreadSandboxMode(mode);
			expect(session.status.sandbox).toBe("workspace-write");

			expect(await session.sendMessage("check files")).toBe(true);
			await vi.waitFor(() => {
				expect(session.status.sandbox).toBe("off");
			});
			expect(reads).toContainEqual({ threadId: "t1", includeTurns: false });
			expect(session.requestedSandboxMode).toBe(mode);
			session.stop();
		},
	);

	test("sends turn/start sandboxPolicy without calling config/batchWrite and scopes overrides per thread", async () => {
		const turnStarts: JsonValue[] = [];
		const batchWrites: JsonValue[] = [];
		const { dial } = fakeDial("t1", {
			"dalgona/capabilities/read": () => ({
				version: 1,
				daemonInstanceId: "daemon-1",
				backendBuild: "dev",
				platform: { os: "linux", arch: "amd64", pathStyle: "posix" },
				features: {},
				receiptMethods: [],
				limits: {
					frameBytes: 1024,
					resultBytes: 1024,
					subscriptions: 8,
					snapshotHandles: 8,
					workspaceHandles: 8,
					terminalSessions: 4,
				},
				sandbox: {
					backend: "landlock",
					available: true,
					modes: ["read-only", "workspace-write", "off"],
					networkEnforcement: "none",
					socketIsolation: "peerpidfd",
					outerSandbox: true,
					outerSandboxReason: "docker container",
				},
			}),
			"config/batchWrite": (params) => {
				batchWrites.push(params);
				return { filePath: "/home/settings.toml", status: "ok", version: "v2" };
			},
			"turn/start": (params) => {
				turnStarts.push(params);
				return {
					turn: { id: "turn-sbx", items: [], status: "inProgress" },
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await vi.waitFor(() => {
			expect(session.sandboxCapabilities?.outerSandbox).toBe(true);
		});
		expect(session.sandboxCapabilities?.outerSandboxReason).toBe(
			"docker container",
		);
		expect(session.sandboxCapabilities?.socketIsolation).toBe("peerpidfd");

		session.setThreadSandboxMode("read-only");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(session.status.sandbox).toBe("workspace-write");
		expect(batchWrites).toHaveLength(0);

		expect(await session.sendMessage("check files")).toBe(true);
		expect(turnStarts[0]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "readOnly" },
		});
		expect(session.status.sandbox).toBe("workspace-write");
		expect(batchWrites).toHaveLength(0);

		session.setThreadSandboxMode("off");
		expect(session.requestedSandboxMode).toBe("off");
		expect(session.status.sandbox).toBe("workspace-write");
		expect(await session.sendMessage("run build")).toBe(true);
		expect(turnStarts[1]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "dangerFullAccess" },
		});
		expect(batchWrites).toHaveLength(0);

		await session.selectThread("t2");
		expect(session.requestedSandboxMode).toBeNull();
		expect(session.status.sandbox).toBe("workspace-write");
		expect(await session.sendMessage("other thread")).toBe(true);
		expect(turnStarts[2]).not.toHaveProperty("sandboxPolicy");

		await session.selectThread("t1");
		expect(session.status.sandbox).toBe("workspace-write");
		expect(session.requestedSandboxMode).toBe("off");
		expect(await session.sendMessage("back on t1")).toBe(true);
		expect(turnStarts[3]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "dangerFullAccess" },
		});
		expect(batchWrites).toHaveLength(0);
		session.stop();
	});

	test("keeps the read-only turn override when resume reports off without a sandbox backend", async () => {
		const turnStarts: JsonValue[] = [];
		let sandbox = "workspace-write";
		const { dial } = fakeDial("none", {
			"dalgona/capabilities/read": () => ({}),
			"thread/resume": (params) => ({
				...resumeAnswer("none")(params),
				sandbox,
			}),
			"turn/start": (params) => {
				turnStarts.push(params);
				return {
					turn: { id: "turn-resumed", items: [], status: "inProgress" },
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(session.status.sandbox).toBe("workspace-write");
		session.setThreadSandboxMode("read-only");

		sandbox = "dangerFullAccess";
		await session.selectThread("t1");
		expect(session.sandboxCapabilities).toBeNull();
		expect(session.status.sandbox).toBe("off");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(await session.sendMessage("resumed turn")).toBe(true);
		expect(turnStarts[0]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "readOnly" },
		});
		session.stop();
	});

	test("retains draft sandbox mode before createThread and applies it on first turn/start", async () => {
		const turnStarts: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/list": () => ({ data: [] }),
			"thread/start": () => ({
				thread: { ...thread("t-new", []), cwd: "/repo" },
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "/repo",
			}),
			"turn/start": (params) => {
				turnStarts.push(params);
				return {
					turn: { id: "turn-draft", items: [], status: "inProgress" },
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		expect(session.activeThreadId).toBeNull();

		const draftStatus = session.status.sandbox;
		session.setThreadSandboxMode("read-only");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(session.status.sandbox).toBe(draftStatus);

		await session.createThread();
		expect(session.activeThreadId).toBe("t-new");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(session.status.sandbox).toBe("workspace-write");

		expect(await session.sendMessage("first draft turn")).toBe(true);
		expect(turnStarts[0]).toMatchObject({
			threadId: "t-new",
			sandboxPolicy: { type: "readOnly" },
		});
		session.stop();
	});
});

describe("request pinning", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("a queue snapshot replaces numeric 7 in place without displacing string 7", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		try {
			await openThread(session, "t1");
			const first = { ...approval("7"), id: 7 };
			const second = { ...approval("7"), itemId: "call-2" };
			const replacement = { ...first, detail: "ls -la" };
			const port = portAt(ports, 0);
			port.request(first);
			port.request(second);
			expect(session.requests).toEqual([first, second]);
			expect(session.awaitingApproval.size).toBe(2);
			session.requests = [first, second, replacement];
			expect(session.requests).toStrictEqual([replacement, second]);
			expect(session.requests[0]).toBe(replacement);
			expect(session.requests[1]).toBe(second);
			expect(session.decisionHeads).toEqual([replacement]);
			expect(session.currentRequest).toBe(replacement);
			expect(session.shownRequestId).toBe(7);
			port.deliver({
				type: "requestResolved",
				threadId: "t1",
				requestId: 7,
				resolution: "responded",
			});
			expect(session.requests).toEqual([second]);
			expect(session.awaitingApproval.size).toBe(1);
			expect(session.decisionHeads).toEqual([second]);
			expect(session.currentRequest).toBe(second);
			expect(session.shownRequestId).toBe("7");
		} finally {
			session.stop();
		}
	});

	test("keeps a zero ID pinned across a prepended question and selects by active thread", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		try {
			await openThread(session, "t1");
			const other = { ...approval("other"), threadId: "t2" };
			const zero = { ...approval("zero"), id: 0 };
			const next = question("next");
			session.requests = [other];
			expect(session.currentRequest).toBeNull();
			expect(session.shownRequestId).toBeNull();
			session.requests = [other, zero];
			session.requests = [next, other, zero];
			expect(session.currentRequest).toBe(zero);
			expect(session.shownRequestId).toBe(0);
			portAt(ports, 0).deliver({
				type: "requestResolved",
				threadId: "t1",
				requestId: 0,
				resolution: "responded",
			});
			expect(session.currentRequest).toBe(next);
			expect(session.shownRequestId).toBe(next.id);
			await session.selectThread("t2");
			expect(session.currentRequest).toBe(other);
			expect(session.shownRequestId).toBe(other.id);
			session.activeThreadId = null;
			expect(session.currentRequest).toBeNull();
		} finally {
			session.stop();
		}
	});

	test("pins shownRequestId at runtime so newly visible child or arriving requests never hijack currentRequest", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial, () => undefined);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await session.selectThread("t1");
		const client = ports[0];
		if (client === undefined) throw new Error("missing client");

		client.request({
			...approval("req-child"),
			threadId: "child-1",
			itemId: "call-child",
		});
		expect(session.currentRequest).toBeNull();

		client.request(approval("req-parent"));
		expect(session.currentRequest?.id).toBe("req-parent");

		client.deliver({
			type: "childSpawned",
			threadId: "t1",
			childId: "child-1",
		});
		expect(session.shownRequestId).toBe("req-parent");
		expect(session.currentRequest?.id).toBe("req-parent");

		client.question(question("req-question"));
		expect(session.currentRequest?.id).toBe("req-parent");

		client.deliver({
			type: "requestResolved",
			threadId: "t1",
			requestId: "req-parent",
			resolution: "responded",
		});
		expect(session.currentRequest?.id).toBe("req-child");
		expect(session.shownRequestId).toBe("req-child");

		client.deliver({
			type: "requestResolved",
			threadId: "child-1",
			requestId: "req-child",
			resolution: "responded",
		});
		expect(session.currentRequest?.id).toBe("req-question");

		client.deliver({
			type: "requestResolved",
			threadId: "t1",
			requestId: "req-question",
			resolution: "responded",
		});
		expect(session.currentRequest).toBeNull();

		session.stop();
	});
});

describe("offer dispatch", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("a reviewed grandchild stays foreground through parent and child arrivals", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		port.deliver({ type: "childSpawned", threadId: "t1", childId: "child" });
		port.deliver({ type: "childSpawned", threadId: "child", childId: "leaf" });
		const leaf = { ...approval("first"), threadId: "leaf" };
		port.request(leaf);
		expect(session.currentRequest).toBe(leaf);
		session.pinReview(leaf);
		const offer = session.captureOffer(leaf);
		if (!offer) throw new Error("missing leaf offer");
		const parent = approval("second");
		port.request(parent);
		const child = { ...approval("third"), threadId: "child" };
		port.request(child);
		expect(session.waitingElsewhere).toEqual({ count: 0, threadId: null });
		expect(session.openRequests).toEqual([leaf, parent, child]);
		expect(session.decisionHeads).toEqual([leaf]);
		expect(session.currentRequest).toBe(leaf);
		expect(session.respondToOffer(offer, "accept")).toBe(true);
		expect(session.currentRequest).toBe(parent);
		session.stop();
	});

	test.each([true, false])(
		"review after a family merge, back before resolution: %s",
		async (back) => {
			const { dial, ports } = fakeDial("t1");
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = portAt(ports, 0);
			const parent = approval("parent");
			const child = { ...approval("child"), threadId: "t2" };
			port.request(parent);
			port.request(child);
			session.pinReview(child);
			expect(session.currentRequest).toBe(parent);
			port.deliver({ type: "childSpawned", threadId: "t1", childId: "t2" });
			expect(session.currentRequest).toBe(child);
			expect(session.decisionHeads).toEqual([child]);
			if (back) {
				session.pinReview(null);
				expect(session.currentRequest).toBe(parent);
			}
			port.deliver(resolvedNotice("t2", "child", "responded"));
			expect(session.currentRequest).toBe(parent);
			session.stop();
		},
	);

	test("a basic question keeps its answer target when a same-thread approval reuses its ID", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const first = question("shared");
		port.question(first);
		const conflict = approval("shared");
		port.request(conflict);
		expect(session.currentRequest).toBe(first);
		expect(session.respondApproval(conflict, "accept")).toBe(false);
		session.answerQuestion(first, [{ picked: ["Postgres"], other: "" }]);
		expect(port.responses).toEqual([
			["shared", { answers: { q1: { answers: ["Postgres"] } } }],
		]);
		session.stop();
	});

	test("a live typed ID keeps its first thread and captured offer", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const first = { ...approval("first"), id: 7 };
		const duplicate = { ...first, threadId: "t2" };
		port.request(first);
		const offer = session.captureOffer(first);
		if (!offer) throw new Error("missing first offer");
		port.request(duplicate);
		expect(session.requests).toEqual([first]);
		expect(session.captureOffer(duplicate)).toBeNull();
		expect(session.respondToOffer(offer, "accept")).toBe(true);
		expect(port.responses).toEqual([[7, { decision: "accept" }]]);
		session.stop();
	});

	test("a dispatched approval reserves its ID against questions until resolution", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const request = approval("reserved");
		port.request(request);
		session.respondApproval(request, "accept");
		const next = question("reserved");
		port.question(next);
		expect(session.currentRequest).toBeNull();
		port.deliver(resolvedNotice("t1", "reserved", "responded"));
		port.question(next);
		expect(session.currentRequest).toBe(next);
		session.stop();
	});

	test("a refused reply leaves the same approval available for retry", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const request = approval("retry");
		port.request(request);
		const offer = session.captureOffer(request);
		if (!offer) throw new Error("missing retry offer");
		vi.spyOn(port, "respond").mockReturnValueOnce(false);
		expect(session.respondToOffer(offer, "accept")).toBe(false);
		expect(session.currentRequest).toBe(request);
		expect(session.respondToOffer(offer, "accept")).toBe(true);
		expect(port.responses).toEqual([["retry", { decision: "accept" }]]);
		session.stop();
	});

	test("heads keep a numeric active A and a string-ID child B on another family, and B answers exactly once with its own ID", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const active = { ...approval("7"), id: 7 };
		const child = {
			...approval("7"),
			threadId: "child-b",
			itemId: "call-b",
			detail: "touch b",
		};
		port.deliver({
			type: "childSpawned",
			threadId: "t2",
			childId: "child-b",
		});
		port.request(active);
		port.request(child);
		expect(session.requests.map((entry) => entry.id)).toEqual([7, "7"]);
		expect(session.decisionHeads.map((entry) => entry.id)).toEqual([7, "7"]);
		expect(session.currentRequest?.id).toBe(7);
		expect(session.captureOffer(approval("ghost"))).toBeNull();
		const offer = session.captureOffer(child);
		if (offer === null) throw new Error("child offer was not captured");
		expect(offer.request).toBe(child);
		expect(offer.changes).toBeNull();
		expect(Object.isFrozen(offer)).toBe(true);
		const forged: CapturedOffer = {
			request: child,
			generation: offer.generation,
			changes: null,
		};
		expect(session.respondToOffer(forged, "accept")).toBe(false);
		expect(port.responses).toEqual([]);
		expect(session.respondToOffer(offer, "accept")).toBe(true);
		expect(session.respondToOffer(offer, "accept")).toBe(false);
		session.respondApproval(child, "accept");
		expect(port.responses).toEqual([["7", { decision: "accept" }]]);
		expect(session.activeThreadId).toBe("t1");
		expect(session.requests.map((entry) => entry.id)).toEqual([7]);
		expect(session.decisionHeads.map((entry) => entry.id)).toEqual([7]);
		expect(session.currentRequest?.id).toBe(7);
		session.stop();
	});

	test("a request resolved after capture cannot be answered and does not grant its same-family successor", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const active = approval("req-a");
		const successor = {
			...approval("req-b"),
			itemId: "call-2",
			detail: "ls b",
		};
		port.request(active);
		port.request(successor);
		expect(session.decisionHeads.map((entry) => entry.id)).toEqual(["req-a"]);
		const stale = session.captureOffer(active);
		if (stale === null) throw new Error("active offer was not captured");
		port.deliver(resolvedNotice("t1", "req-a", "responded"));
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-b"]);
		expect(session.decisionHeads.map((entry) => entry.id)).toEqual(["req-b"]);
		expect(session.respondToOffer(stale, "accept")).toBe(false);
		expect(port.responses).toEqual([]);
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-b"]);
		const fresh = session.captureOffer(successor);
		if (fresh === null) throw new Error("successor offer was not captured");
		expect(session.respondToOffer(fresh, "decline")).toBe(true);
		expect(session.respondToOffer(fresh, "decline")).toBe(false);
		expect(port.responses).toEqual([["req-b", { decision: "decline" }]]);
		expect(session.requests).toEqual([]);
		session.stop();
	});

	test("a captured offer from a previous connection cannot answer a same-ID redelivery, but a fresh capture can", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const request = approval("req-conn");
		port.request(request);
		const stale = session.captureOffer(request);
		if (stale === null) throw new Error("offer was not captured");
		port.drop();
		expect(session.captureOffer(request)).toBeNull();
		expect(session.respondToOffer(stale, "accept")).toBe(false);
		expect(port.responses).toEqual([]);
		await session.connect();
		const reconnected = portAt(ports, 1);
		expect(session.requests).toEqual([]);
		expect(session.respondToOffer(stale, "accept")).toBe(false);
		reconnected.request(request);
		expect(session.requests).toEqual([request]);
		expect(session.respondToOffer(stale, "accept")).toBe(false);
		expect(reconnected.responses).toEqual([]);
		const fresh = session.captureOffer(request);
		if (fresh === null) {
			throw new Error("redelivered offer was not captured");
		}
		expect(fresh.generation).not.toBe(stale.generation);
		expect(session.respondToOffer(fresh, "accept")).toBe(true);
		expect(session.respondToOffer(fresh, "accept")).toBe(false);
		expect(reconnected.responses).toEqual([
			["req-conn", { decision: "accept" }],
		]);
		expect(port.responses).toEqual([]);
		expect(session.activeThreadId).toBe("t1");
		session.stop();
	});

	test("a remote resolution for the wrong thread does not settle a captured child offer", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const active = approval("req-a");
		const child = {
			...approval("req-b"),
			threadId: "child-b",
			itemId: "call-b",
			detail: "touch b",
		};
		port.deliver({
			type: "childSpawned",
			threadId: "t2",
			childId: "child-b",
		});
		port.request(active);
		port.request(child);
		const offer = session.captureOffer(child);
		if (offer === null) throw new Error("child offer was not captured");
		port.deliver(resolvedNotice("t1", "req-b", "responded"));
		expect(session.requests.map((entry) => entry.id)).toEqual([
			"req-a",
			"req-b",
		]);
		expect(session.decisionHeads.map((entry) => entry.id)).toEqual([
			"req-a",
			"req-b",
		]);
		expect(session.respondToOffer(offer, "accept")).toBe(true);
		expect(session.respondToOffer(offer, "accept")).toBe(false);
		expect(port.responses).toEqual([["req-b", { decision: "accept" }]]);
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-a"]);
		session.stop();
	});

	test("a missing command blocks positive grants but permits decline", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const missing = { ...approval("req-nocmd"), detail: "   " };
		port.request(missing);
		const missingOffer = session.captureOffer(missing);
		if (missingOffer === null) {
			throw new Error("missing-command offer was not captured");
		}
		expect(session.respondToOffer(missingOffer, "accept")).toBe(false);
		expect(session.respondToOffer(missingOffer, "acceptForSession")).toBe(
			false,
		);
		expect(port.responses).toEqual([]);
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-nocmd"]);
		expect(session.respondToOffer(missingOffer, "decline")).toBe(true);
		expect(port.responses).toEqual([["req-nocmd", { decision: "decline" }]]);
		expect(session.requests).toEqual([]);
		session.stop();
	});

	test("a raw command detail can be accepted while its transcript item shows the masked command", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const parsed = parseNotification({
			method: "item/completed",
			params: {
				completedAtMs: 1,
				item: {
					id: "call-1",
					type: "commandExecution",
					command: "curl -H 'Authorization: [redacted]'",
					aggregatedOutput: "",
					status: "completed",
					exitCode: 0,
				},
				threadId: "t1",
				turnId: "turn-1",
			},
		});
		if (parsed === null) throw new Error("command item did not parse");
		port.deliver(parsed);
		const raw = {
			...approval("req-secret"),
			detail: "curl -H 'Authorization: Bearer sk-live-0123456789'",
		};
		port.request(raw);
		expect(session.respondApproval(raw, "accept")).toBe(true);
		expect(port.responses).toEqual([["req-secret", { decision: "accept" }]]);
		expect(session.requests).toEqual([]);
		session.stop();
	});

	test("a missing matching patch blocks positive grants but permits decline", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const request = fileApproval("req-nopatch", "t1", "fc-9");
		port.request(request);
		const offer = session.captureOffer(request);
		if (offer === null) throw new Error("patch offer was not captured");
		expect(offer.changes).toBeNull();
		expect(session.respondToOffer(offer, "accept")).toBe(false);
		expect(session.respondToOffer(offer, "acceptForSession")).toBe(false);
		expect(port.responses).toEqual([]);
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-nopatch"]);
		expect(session.respondToOffer(offer, "decline")).toBe(true);
		expect(port.responses).toEqual([["req-nopatch", { decision: "decline" }]]);
		expect(session.requests).toEqual([]);
		session.stop();
	});

	test("patch evidence from another thread or turn does not fill a capture, and later matching evidence needs a fresh capture", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		port.deliver(patchNotice("t2", "fc-9", "wrong-thread.txt"));
		port.deliver(patchNotice("t1", "fc-9", "old-turn.txt"));
		const request = {
			...fileApproval("req-patch", "t1", "fc-9"),
			turnId: "turn-2",
		};
		port.request(request);
		const stale = session.captureOffer(request);
		if (stale === null) throw new Error("patch offer was not captured");
		expect(stale.changes).toBeNull();
		expect(session.respondToOffer(stale, "accept")).toBe(false);
		const parsed = parseNotification({
			method: "item/completed",
			params: {
				completedAtMs: 1,
				item: {
					id: "fc-9",
					type: "fileChange",
					status: "inProgress",
					changes: [
						{
							path: "new.txt",
							kind: { type: "update" },
							diff: "@@\n+x\n",
						},
					],
				},
				threadId: "t1",
				turnId: "turn-2",
			},
		});
		if (parsed === null) throw new Error("file change did not parse");
		port.deliver(parsed);
		expect(session.respondToOffer(stale, "accept")).toBe(false);
		expect(port.responses).toEqual([]);
		const fresh = session.captureOffer(request);
		if (fresh === null) {
			throw new Error("fresh patch offer was not captured");
		}
		expect(paths(fresh.changes ?? [])).toEqual(["new.txt"]);
		expect(session.respondToOffer(fresh, "accept")).toBe(true);
		expect(session.respondToOffer(fresh, "accept")).toBe(false);
		expect(port.responses).toEqual([["req-patch", { decision: "accept" }]]);
		session.stop();
	});

	test.each([false, true])(
		"resume pins only the current snapshot before dock activation (reconnect: %s)",
		async (reconnect) => {
			const request = fileApproval("snapshot", "t1", "fc-9");
			const { dial, ports } = fakeDial("t1", {
				"thread/resume": (params) => {
					const previous = reconnect && ports.length === 1;
					if (!previous) portAt(ports, ports.length - 1).request(request);
					const item = {
						id: "fc-9",
						type: "fileChange",
						status: "inProgress",
						changes: [
							{
								path: previous ? "previous.txt" : "current.txt",
								kind: { type: "update" },
								diff: "@@\n+x\n",
							},
						],
					};
					return {
						...resumeAnswer("t1")(params),
						thread: thread("t1", [
							{
								id: "turn-1",
								status: "inProgress",
								items: [
									{ id: item.id, type: "agentMessage", text: "Preparing" },
									{ ...item, changes: [] },
									item,
								],
							},
						]),
					};
				},
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			if (reconnect) {
				portAt(ports, 0).drop();
				await session.connect();
				await waitForThread(session, "t1");
			}
			expect(paths(session.approvalChanges)).toEqual(["current.txt"]);
			const port = portAt(ports, reconnect ? 1 : 0);
			port.deliver(patchNotice("t1", "fc-9", "replacement.txt"));
			expect(paths(session.approvalChanges)).toEqual(["current.txt"]);
			expect(paths(session.captureOffer(request)?.changes ?? [])).toEqual([
				"current.txt",
			]);
			session.stop();
		},
	);

	test("later patch edits do not replace evidence frozen in a captured offer", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		port.deliver(patchNotice("t1", "fc-9", "a.txt"));
		const request = fileApproval("req-frozen", "t1", "fc-9");
		port.request(request);
		const offer = session.captureOffer(request);
		if (offer === null) throw new Error("patch offer was not captured");
		expect(paths(offer.changes ?? [])).toEqual(["a.txt"]);
		port.deliver(patchNotice("t1", "fc-9", "b.txt"));
		expect(paths(offer.changes ?? [])).toEqual(["a.txt"]);
		expect(paths(session.approvalChanges)).toEqual(["a.txt"]);
		expect(session.respondToOffer(offer, "accept")).toBe(true);
		expect(session.respondToOffer(offer, "accept")).toBe(false);
		expect(port.responses).toEqual([["req-frozen", { decision: "accept" }]]);
		session.stop();
	});

	test("late matching patch for a request on another thread, after no evidence or an empty patch update, needs a fresh capture and answers without opening that thread", async () => {
		for (const initiallyEmpty of [false, true]) {
			const { dial, ports } = fakeDial("t1");
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = portAt(ports, 0);
			const countResumes = (): number =>
				port.calls.filter((call) => call === "thread/resume").length;
			const resumesBefore = countResumes();
			if (initiallyEmpty) {
				const parsed = parseNotification({
					method: "item/fileChange/patchUpdated",
					params: {
						threadId: "t2",
						turnId: "turn-1",
						itemId: "fc-9",
						changes: [],
					},
				});
				if (parsed === null) {
					throw new Error("empty patch notice did not parse");
				}
				port.deliver(parsed);
			}
			const request = fileApproval("req-other-thread", "t2", "fc-9");
			port.request(request);
			expect(session.decisionHeads.map((entry) => entry.id)).toEqual([
				"req-other-thread",
			]);
			expect(session.currentRequest).toBeNull();
			expect(session.activeThreadId).toBe("t1");
			const stale = session.captureOffer(request);
			if (stale === null) {
				throw new Error("other-thread offer was not captured");
			}
			expect(stale.changes).toBeNull();
			expect(session.respondToOffer(stale, "accept")).toBe(false);
			expect(session.respondToOffer(stale, "acceptForSession")).toBe(false);
			expect(port.responses).toEqual([]);
			port.deliver(patchNotice("t2", "fc-9", "other-thread.txt"));
			expect(session.respondToOffer(stale, "accept")).toBe(false);
			expect(port.responses).toEqual([]);
			const fresh = session.captureOffer(request);
			if (fresh === null) {
				throw new Error("fresh other-thread offer was not captured");
			}
			expect(paths(fresh.changes ?? [])).toEqual(["other-thread.txt"]);
			expect(countResumes()).toBe(resumesBefore);
			expect(session.activeThreadId).toBe("t1");
			expect(session.respondToOffer(fresh, "accept")).toBe(true);
			expect(session.respondToOffer(fresh, "accept")).toBe(false);
			session.respondApproval(request, "accept");
			expect(port.responses).toEqual([
				["req-other-thread", { decision: "accept" }],
			]);
			expect(countResumes()).toBe(resumesBefore);
			expect(session.activeThreadId).toBe("t1");
			session.stop();
		}
	});

	test.each(["item/started", "item/completed"])(
		"%s pins the first displayed patch before dock activation",
		async (method) => {
			const { dial, ports } = fakeDial("t1");
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = portAt(ports, 0);
			const request = fileApproval("late", "t1", "fc-9");
			port.request(request);
			const notice = parseNotification({
				method,
				params: {
					threadId: "t1",
					turnId: "turn-1",
					startedAtMs: 1,
					completedAtMs: 2,
					item: {
						id: "fc-9",
						type: "fileChange",
						status: "inProgress",
						changes: [
							{ path: "first.txt", kind: { type: "update" }, diff: "@@\n+x\n" },
						],
					},
				},
			});
			if (notice === null) throw new Error("file change did not parse");
			port.deliver(notice);
			expect(paths(session.approvalChanges)).toEqual(["first.txt"]);
			port.deliver(patchNotice("t1", "fc-9", "replacement.txt"));
			expect(paths(session.approvalChanges)).toEqual(["first.txt"]);
			expect(session.respondApproval(request, "accept")).toBe(true);
			session.stop();
		},
	);

	test("approvalChanges keeps the displayed patch when a later patch updates the same triple", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		port.deliver(patchNotice("t1", "fc-9", "displayed.txt"));
		const request = fileApproval("req-display", "t1", "fc-9");
		port.request(request);
		expect(session.currentRequest?.id).toBe("req-display");
		expect(paths(session.approvalChanges)).toEqual(["displayed.txt"]);
		const offer = session.captureOffer(request);
		if (offer === null) throw new Error("display offer was not captured");
		expect(paths(offer.changes ?? [])).toEqual(["displayed.txt"]);
		port.deliver(patchNotice("t1", "fc-9", "replaced.txt"));
		expect(paths(session.approvalChanges)).toEqual(["displayed.txt"]);
		expect(paths(offer.changes ?? [])).toEqual(["displayed.txt"]);
		expect(session.respondToOffer(offer, "accept")).toBe(true);
		expect(session.respondToOffer(offer, "accept")).toBe(false);
		expect(port.responses).toEqual([["req-display", { decision: "accept" }]]);
		session.stop();
	});

	test("a completion snapshot request during an open flight repeats once after it settles", async () => {
		const firstText = Array.from(
			{ length: 385 },
			(_, index) => `line ${index + 1}`,
		).join("\n");
		const secondText = Array.from(
			{ length: 400 },
			(_, index) => `line ${index + 1}`,
		).join("\n");
		let snapshotCount = 0;
		const { dial, ports } = fakeDial("t1", {
			"dalgona/document/snapshot": () => {
				snapshotCount += 1;
				return snapshotCount === 1
					? documentSnapshotRecord("answer", "1", firstText, false)
					: documentSnapshotRecord("answer", "2", secondText, true);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const gate = Promise.withResolvers<void>();
		holdMethod(port, "dalgona/document/snapshot", gate.promise);
		port.deliver(agentMessageNotice("item/started", firstText));
		port.deliver(agentMessageNotice("item/completed", firstText));
		port.deliver(agentMessageNotice("item/completed", secondText));

		gate.resolve();
		await vi.waitFor(() => {
			expect(session.documents.get("t1", "answer")?.final).toBe(true);
		});
		expect(
			port.calls.filter((call) => call === "dalgona/document/snapshot"),
		).toHaveLength(2);
		expect(snapshotCount).toBe(2);
		expect(session.documents.get("t1", "answer")?.through).toBe(
			String(secondText.length),
		);
		session.stop();
	});

	test("snapshot paging survives an interleaved live patch fragment", async () => {
		const snapshot = documentSnapshotRecord(
			"answer",
			"1",
			"paged snapshot",
			true,
		);
		const pages = documentFragmentsFor(
			"answer",
			"1",
			snapshot,
			"dalgona/document/snapshot",
			2,
		);
		const live = {
			schemaVersion: 1,
			threadId: "t1",
			itemId: "answer",
			generation: "answer",
			dialectRevision: 1,
			transaction: "answer:2",
			method: "dalgona/document/patch",
			index: 0,
			count: 2,
			total: 2,
			payload: "QQ==",
		};
		let injected = false;
		const { dial, ports } = fakeDial("t1", {
			"dalgona/document/snapshot": (params) => {
				const index =
					asObject<{ readonly index?: JsonValue }>(params) &&
					typeof params.index === "number"
						? params.index
						: 0;
				if (index === 1 && !injected) {
					injected = true;
					ports[0]?.deliver(documentFragmentNotice(live));
				}
				return pages[index] ?? {};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		await session.requestDocumentSnapshot("t1", "answer");

		expect(injected).toBe(true);
		expect(session.documents.get("t1", "answer")?.revision).toBe("1");
		expect(
			ports[0]?.calls.filter((call) => call === "dalgona/document/snapshot"),
		).toHaveLength(2);
		session.stop();
	});

	test("switching threads discards a pending snapshot repeat", async () => {
		const firstText = Array.from(
			{ length: 385 },
			(_, index) => `line ${index + 1}`,
		).join("\n");
		const secondText = Array.from(
			{ length: 400 },
			(_, index) => `line ${index + 1}`,
		).join("\n");
		let snapshotCount = 0;
		const { dial, ports } = fakeDial("t1", {
			"dalgona/document/snapshot": () => {
				snapshotCount += 1;
				return snapshotCount === 1
					? documentSnapshotRecord("answer", "1", firstText, false)
					: documentSnapshotRecord("answer", "2", secondText, true);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const gate = Promise.withResolvers<void>();
		holdMethod(port, "dalgona/document/snapshot", gate.promise);
		port.deliver(agentMessageNotice("item/started", firstText));
		port.deliver(agentMessageNotice("item/completed", firstText));
		port.deliver(agentMessageNotice("item/completed", secondText));

		await session.selectThread("t2");
		gate.resolve();
		await vi.waitFor(() => {
			expect(
				port.calls.filter((call) => call === "dalgona/document/snapshot"),
			).toHaveLength(1);
		});
		await Promise.resolve();
		await Promise.resolve();
		await Promise.resolve();
		expect(
			port.calls.filter((call) => call === "dalgona/document/snapshot"),
		).toHaveLength(1);
		expect(snapshotCount).toBe(1);
		expect(session.documents.get("t1", "answer")).toBeNull();
		session.stop();
	});
});

function approval(id: string): ApprovalRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId: "t1",
		turnId: "turn-1",
		itemId: "call-1",
		title: "Run this command?",
		detail: "ls",
		reason: null,
	};
}

function question(id: string): QuestionRequest {
	return {
		id,
		method: QUESTION_METHOD,
		threadId: "t1",
		turnId: "turn-1",
		itemId: "call-1",
		questions: [
			{
				id: "q1",
				header: "Database",
				question: "Which database should the service use?",
				options: [
					{
						label: "Postgres",
						description: "Managed Postgres.",
						preview: null,
					},
				],
				multiSelect: false,
				isOther: false,
			},
		],
	};
}

const uuidV7Pattern =
	/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("newOperationId", () => {
	test("produces canonical RFC 9562 UUIDv7 encoding the millisecond timestamp", () => {
		const when = 1_760_000_123_456;
		const id = newOperationId(when);
		expect(id).toMatch(uuidV7Pattern);
		const compact = id.replaceAll("-", "");
		const decodedMs = Number.parseInt(compact.slice(0, 12), 16);
		expect(decodedMs).toBe(when);
	});

	test("produces distinct values across consecutive calls", () => {
		const seen = new Set<string>();
		for (let i = 0; i < 64; i += 1) {
			const id = newOperationId();
			expect(id).toMatch(uuidV7Pattern);
			seen.add(id);
		}
		expect(seen.size).toBe(64);
	});
});

describe("Stage 2B session RPCs and live topology", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("runRecipe refuses when active thread is running and calls dalgona/recipe/run when idle", async () => {
		const calls: { method: string; params: JsonValue }[] = [];
		const { dial, ports } = fakeDial("t1", {
			"dalgona/recipe/run": (params) => {
				calls.push({ method: "dalgona/recipe/run", params });
				return {
					runId: "run-1",
					threadId: "t2",
					target: "review",
					status: "started",
				};
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		expect(session.running).toBe(true);

		expect(await session.runRecipe("review", "audit auth")).toBe(false);
		expect(calls).toHaveLength(0);
		expect(
			session.notices.some(
				(entry) =>
					entry.tone === "warning" &&
					entry.text.includes("/run is unavailable"),
			),
		).toBe(true);

		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		expect(session.running).toBe(false);

		expect(await session.runRecipe("review", "  audit auth  ")).toBe(true);
		expect(calls).toHaveLength(1);
		expect(calls[0]?.params).toMatchObject({
			target: "review",
			prompt: "audit auth",
			threadId: "t1",
			cwd: "/work",
		});
		expect(
			session.notices.some(
				(entry) =>
					entry.tone === "info" &&
					entry.text.includes("Started review (started)"),
			),
		).toBe(true);
		session.stop();
	});

	test("runRecipe reports a resolved failed run and keeps the draft eligible for retry", async () => {
		const { dial } = fakeDial("none", {
			"dalgona/recipe/run": () => ({
				runId: "run-1",
				threadId: "t2",
				target: "review",
				status: "failed",
			}),
		});
		const session = new Session(dial);
		await startConnected(session);
		try {
			await expect(session.runRecipe("review", "audit")).resolves.toBe(false);
			expect(session.notices.at(-1)).toMatchObject({
				tone: "error",
				text: expect.stringMatching(/review failed/i),
			});
		} finally {
			session.stop();
		}
	});

	test("runRecipe catches RPC failures and reports an error notice without rejecting", async () => {
		const { dial, ports } = fakeDial("t1", {
			"dalgona/recipe/run": () => {
				throw new Error("recipe syntax error");
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		expect(session.running).toBe(false);

		await expect(
			session.runRecipe("workflows/check.star", "audit"),
		).resolves.toBe(false);
		expect(
			session.notices.some(
				(entry) =>
					entry.tone === "error" &&
					entry.text.includes("workflows/check.star") &&
					entry.text.includes("recipe syntax error"),
			),
		).toBe(true);
		session.stop();
	});

	test("setPreset and setRole send scoped params and reset payloads", async () => {
		const sent: { method: string; params: JsonValue }[] = [];
		let version = "a".repeat(64);
		const { dial } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				settings: [notificationSetting],
				version,
			}),
			"dalgona/preset/set": (params) => {
				sent.push({ method: "dalgona/preset/set", params });
				return {};
			},
			"dalgona/role/set": (params) => {
				sent.push({ method: "dalgona/role/set", params });
				return {
					scope:
						asObject<{ scope?: JsonValue }>(params) && params.scope === "global"
							? "global"
							: "thread",
					role: "advisor",
					model: "gpt-5-pro",
					effort: "high",
					inherited: false,
				};
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t2");

		version = "b".repeat(64);
		await session.setPreset("fast", "global");
		expect(session.settingsVersion).toBe(version);
		await session.setPreset("", "thread", true);
		await session.setRole("advisor", "gpt-5-pro", "high", "thread");
		version = "c".repeat(64);
		await session.setRole("advisor", "", "", "global", true);
		expect(session.settingsVersion).toBe(version);

		expect(sent).toEqual([
			{
				method: "dalgona/preset/set",
				params: { name: "fast", scope: "global" },
			},
			{
				method: "dalgona/preset/set",
				params: { threadId: "t2", scope: "thread", reset: true },
			},
			{
				method: "dalgona/role/set",
				params: {
					threadId: "t2",
					scope: "thread",
					role: "advisor",
					model: "gpt-5-pro",
					effort: "high",
				},
			},
			{
				method: "dalgona/role/set",
				params: { scope: "global", role: "advisor", reset: true },
			},
		]);
		session.stop();
	});

	test("flat dalgona/topology/updated updates live session topology state", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t2");
		expect(session.topology).toBeNull();

		const notice = parseNotification({
			method: "dalgona/topology/updated",
			params: {
				threadId: "t2",
				recipe: "fanout",
				activeCount: 1,
				doneCount: 1,
				failedCount: 0,
				d2Source: "a -> b",
				nodes: [{ id: "a", label: "Worker", state: "working" }],
				edges: [],
			},
		});
		expect(notice).not.toBeNull();
		if (notice !== null) portAt(ports, 0).deliver(notice);

		const threadKey = "t2";
		expect(session.topologies[threadKey]?.recipe).toBe("fanout");
		expect(session.topology?.activeCount).toBe(1);
		expect(session.topology?.nodes[0]?.id).toBe("a");
		session.stop();
	});

	test("logoutProvider targets optional slotId via target.name", async () => {
		const sent: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/auth/logout": (params) => {
				sent.push(params);
				return { signedIn: true };
			},
			"dalgona/auth/providers": () => ({ targets: [] }),
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.logoutProvider("openai", "slot-2");
		expect(sent[0]).toMatchObject({
			target: { kind: "provider", id: "openai", name: "slot-2" },
		});
		session.stop();
	});

	test("startLogin and logoutProvider preserve mcp and reporter auth targets", async () => {
		const started: JsonValue[] = [];
		const loggedOut: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/auth/providers": () => ({
				targets: [
					{
						target: { kind: "mcp", name: "linear", threadId: "t-9" },
						displayName: "Linear MCP",
						signedIn: false,
						flows: ["browserCallback"],
					},
					{
						target: { kind: "reporter", id: "sentry" },
						displayName: "Sentry",
						signedIn: false,
						flows: ["apiKey"],
					},
				],
			}),
			"dalgona/auth/start": (params) => {
				started.push(params);
				const req = params as {
					target: {
						kind: string;
						id?: string;
						name?: string;
						threadId?: string;
					};
					flow: string;
				};
				return {
					transactionId: `tx-${req.target.kind}`,
					target: req.target,
					state: req.flow === "apiKey" ? "awaitingInput" : "waiting",
					challenge: {
						kind: req.flow,
						expiresAt: "2027-01-15T08:01:00.000Z",
					},
					expiresAt: "2027-01-15T08:01:00.000Z",
				};
			},
			"dalgona/auth/submit": () => ({
				transactionId: "tx-reporter",
				target: { kind: "reporter", id: "sentry" },
				state: "succeeded",
				expiresAt: "2027-01-15T08:01:00.000Z",
			}),
			"dalgona/auth/cancel": () => ({ status: "cancelled" }),
			"dalgona/auth/logout": (params) => {
				loggedOut.push(params);
				return { signedIn: false };
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.loadLoginProviders();

		await session.startLogin("linear", "browserCallback");
		await session.startLogin("sentry", "apiKey", "sk-reporter");
		await session.logoutProvider("linear");
		await session.logoutProvider("sentry");

		expect(started[0]).toMatchObject({
			target: { kind: "mcp", name: "linear", threadId: "t-9" },
			flow: "browserCallback",
		});
		expect(started[1]).toMatchObject({
			target: { kind: "reporter", id: "sentry" },
			flow: "apiKey",
		});
		expect(loggedOut[0]).toMatchObject({
			target: { kind: "mcp", name: "linear", threadId: "t-9" },
		});
		expect(loggedOut[1]).toMatchObject({
			target: { kind: "reporter", id: "sentry" },
		});
		session.stop();
	});
});

describe("auto effort display", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	function effortNotice(
		threadId: string,
		turnId: string,
		effort: string,
		auto?: boolean,
	): AppNotification {
		const parsed = parseNotification({
			method: "dalgona/turn/effort",
			params: {
				threadId,
				turnId,
				effort,
				...(auto === undefined ? {} : { auto }),
			},
		});
		if (parsed === null) throw new Error("turn effort did not parse");
		return parsed;
	}

	async function resumed(
		extra: Record<string, JsonValue> = {},
	): Promise<{ session: Session; port: FakePort }> {
		const base = resumeAnswer("t1");
		const { dial, ports } = fakeDial("t1", {
			"thread/resume": (params) => ({
				...base(params),
				reasoningEffort: "auto",
				...extra,
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		return { session, port };
	}

	test("thread default auto overrides the global low effort", async () => {
		const { dial } = fakeDial("none", {
			"config/read": () => ({
				config: { model: "gpt-test", model_reasoning_effort: "low" },
				origins: {},
			}),
			"dalgona/role/set": () => ({
				scope: "thread",
				role: "default",
				effort: "auto",
				inherited: false,
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.setRole("default", "", "auto", "thread");
		expect(session.status.effort).toBe("auto");
		session.stop();
	});

	test.each(["before resume", "during read", "after read"])(
		"read cannot replace a live effort pick delivered %s",
		async (phase) => {
			vi.useFakeTimers();
			const { dial, ports } = fakeDial("none", {
				"thread/resume": (params) => ({
					...resumeAnswer("none")(params),
					turnEffort: "low",
					turnEffortAuto: true,
				}),
				"thread/read": resumeAnswer("t1"),
			});
			const session = new Session(dial);
			try {
				await startConnected(session);
				const port = ports[0];
				if (!port) throw new Error("missing port");
				const read = Promise.withResolvers<void>();
				holdMethod(port, "thread/read", read.promise);
				const selecting = session.selectThread("t1");
				if (phase !== "before resume") await vi.advanceTimersByTimeAsync(0);
				if (phase === "after read") {
					read.resolve();
					await selecting;
				}
				port.deliver(effortNotice("t1", "turn-1", "high", true));
				port.deliver(effortNotice("t1", "other", "low", true));
				read.resolve();
				await selecting;
				expect(session.effortPick).toEqual({ effort: "high", auto: true });
			} finally {
				session.stop();
				vi.useRealTimers();
			}
		},
	);

	test.each(["selection", "next turn", "retry"])(
		"a refused command never interrupts a replacement target after %s",
		async (change) => {
			vi.useFakeTimers();
			const { dial, ports } = fakeDial("t1");
			const session = new Session(dial);
			try {
				await startConnected(session);
				await session.selectThread("t1");
				const port = ports[0];
				if (!port) throw new Error("missing port");
				session.refuseCommandWhileRunning("new");
				const interrupt = session.notices.at(-1)?.actions[0];
				if (!interrupt) throw new Error("missing interrupt");
				if (change === "retry") {
					interrupt.run();
					await vi.advanceTimersByTimeAsync(0);
				}
				const action = session.notices.at(-1)?.actions[0];
				if (!action) throw new Error("missing action");
				expect(action.label).toBe(
					change === "retry" ? "Try again" : "Interrupt",
				);
				if (change === "selection") await session.selectThread("t2");
				port.deliver(turnStarted(session.activeThreadId ?? "", "turn-2"));
				expect(session.running).toBe(true);
				action.run();
				expect(
					port.calls.filter((name) => name === "turn/interrupt"),
				).toHaveLength(change === "retry" ? 1 : 0);
				expect(
					session.notices.some((notice) => notice.text.startsWith("/new ")),
				).toBe(false);
			} finally {
				session.stop();
				vi.useRealTimers();
			}
		},
	);

	test.each(["t1", "t2"])(
		"a live pick during resume from %s outranks the older snapshot",
		async (from) => {
			const { session, port } = await resumed({
				turnEffort: "low",
				turnEffortAuto: true,
			});
			if (from !== "t1") await session.selectThread(from);
			const snapshot = Promise.withResolvers<void>();
			holdMethod(port, "thread/resume", snapshot.promise);
			const selecting = session.selectThread("t1");
			port.deliver(effortNotice("t1", "turn-1", "high", true));
			port.deliver(effortNotice("t1", "other", "low", true));
			snapshot.resolve();
			await selecting;
			expect(session.effortPick).toEqual({ effort: "high", auto: true });
			session.stop();
		},
	);

	test("a completed turn cannot leak a pick into a later resume", async () => {
		const { session, port } = await resumed();
		port.deliver(effortNotice("t1", "turn-1", "high", true));
		expect(session.effortPick?.effort).toBe("high");
		const done = parseNotification({
			method: "turn/completed",
			params: {
				threadId: "t1",
				turn: { id: "turn-1", status: "completed", items: [], error: null },
			},
		});
		if (done === null) throw new Error("completion did not parse");
		port.deliver(done);
		await session.selectThread("t1");
		expect(session.running).toBe(true);
		expect(session.effortPick).toBeNull();
		session.stop();
	});

	test("resume keeps auto and its seeded pick expires when a new turn starts", async () => {
		const { session, port } = await resumed({
			turnEffort: "high",
			turnEffortAuto: true,
		});
		expect(session.status.effort).toBe("auto");
		expect(session.effortPick).toEqual({ effort: "high", auto: true });
		port.deliver(turnStarted("t1", "turn-2"));
		expect(session.effortPick).toBeNull();
		session.stop();
	});

	test("a pick for another thread or an older turn does not change the display", async () => {
		const { session, port } = await resumed();
		expect(session.effortPick).toBeNull();
		port.deliver(effortNotice("t2", "turn-1", "xhigh", true));
		expect(session.effortPick).toBeNull();
		port.deliver(effortNotice("t1", "turn-1", "high", true));
		expect(session.effortPick).toEqual({ effort: "high", auto: true });
		port.deliver(turnStarted("t1", "turn-2"));
		expect(session.effortPick).toBeNull();
		port.deliver(effortNotice("t1", "turn-2", "low", true));
		port.deliver(effortNotice("t1", "turn-1", "xhigh", true));
		expect(session.effortPick).toEqual({ effort: "low", auto: true });
		expect(session.status.effort).toBe("auto");
		session.stop();
	});

	test("a missing auto flag parses as a plain level", async () => {
		const { session, port } = await resumed();
		port.deliver(effortNotice("t1", "turn-1", "medium"));
		expect(session.effortPick).toEqual({ effort: "medium", auto: false });
		session.stop();
	});
});

interface LateAction {
	readonly name: string;
	readonly method: string;
	readonly run: (session: Session) => Promise<void>;
	readonly opens: string;
	readonly shows: string;
}

const lateActions: readonly LateAction[] = [
	{
		name: "rewind",
		method: "thread/revert",
		run: (session) => session.rewindTo("turn-1"),
		opens: "t1",
		shows: "changed prompt",
	},
	{
		name: "leaf switch",
		method: "dalgona/thread/leaf/set",
		run: (session) => session.setLeaf("turn-1"),
		opens: "t1",
		shows: "changed prompt",
	},
	{
		name: "file undo",
		method: "dalgona/thread/undoFiles",
		run: async (session) => {
			await session.restoreUndoFiles("turn-1");
		},
		opens: "t1",
		shows: "changed prompt",
	},
	{
		name: "fork",
		method: "thread/fork",
		run: (session) => session.forkThread("turn-1"),
		opens: "t3",
		shows: "new thread prompt",
	},
	{
		name: "handoff",
		method: "dalgona/thread/handoff",
		run: async (session) => {
			await session.handoffThread("finish");
		},
		opens: "t3",
		shows: "new thread prompt",
	},
];

function promptTurn(text: string): JsonValue {
	return {
		id: "turn-1",
		status: "completed",
		error: null,
		items: [
			{ type: "userMessage", id: "u-1", content: [{ type: "text", text }] },
		],
	};
}

async function openForAction(
	mode: (index: number) => OpenMode = () => "open",
): Promise<{
	session: Session;
	ports: FakePort[];
	resumed: string[];
	failLists: (fail: boolean) => void;
	failOpens: (id: string, error?: Error) => void;
	serveList: (ids: readonly string[]) => void;
}> {
	const resumed: string[] = [];
	let firstPrompt = "original prompt";
	let created = false;
	let listsFail = false;
	let failedOpen = "";
	let openError = new Error("open failed");
	let served: readonly string[] | null = null;
	const change = (): void => {
		firstPrompt = "changed prompt";
	};
	const turnsOf = (id: string): JsonValue => {
		if (id === "t2") {
			return [{ id: "turn-2", status: "inProgress", items: [] }];
		}
		return [promptTurn(id === "t1" ? firstPrompt : "new thread prompt")];
	};
	const resume = (params: JsonValue): JsonValue => ({
		...resumeAnswer("none")(params),
		thread: thread(threadIdOf(params), turnsOf(threadIdOf(params))),
	});
	const { dial, ports } = fakeDial(
		"none",
		{
			"thread/list": () => {
				if (listsFail) throw new Error("list failed");
				if (served !== null) {
					return {
						data: served.map((id) => ({ ...thread(id, []), updatedAt: 2 })),
						nextCursor: null,
					};
				}
				const ids = created ? ["t3", "t4", "t1", "t2"] : ["t4", "t1", "t2"];
				return { data: ids.map((id) => thread(id, [])), nextCursor: null };
			},
			"thread/resume": (params) => {
				resumed.push(threadIdOf(params));
				if (threadIdOf(params) === failedOpen) throw openError;
				return resume(params);
			},
			"thread/revert": () => {
				change();
				return {};
			},
			"dalgona/thread/leaf/set": () => {
				change();
				return {};
			},
			"dalgona/thread/undoFiles": () => {
				change();
				return {
					turnId: "turn-1",
					files: [{ path: "a.go", restoredSha: "abc123" }],
				};
			},
			"thread/fork": () => {
				created = true;
				return resume({ threadId: "t3" });
			},
			"dalgona/thread/handoff": () => {
				const newThreadId = created ? "t5" : "t3";
				created = true;
				return { newThreadId, brief: "Continue" };
			},
		},
		mode,
	);
	const session = new Session(dial);
	await startConnected(session);
	await session.selectThread("t1");
	expect(session.history).toEqual(["original prompt"]);
	return {
		session,
		ports,
		resumed,
		failLists: (fail) => {
			listsFail = fail;
		},
		failOpens: (id, error = openError) => {
			failedOpen = id;
			openError = error;
		},
		serveList: (ids) => {
			served = ids;
		},
	};
}

function threadIds(session: Session): string[] {
	return session.threads.map((entry) => entry.id);
}

function expectNothingSent(ports: readonly FakePort[]): void {
	expect(ports.flatMap((port) => port.calls)).not.toContain("turn/start");
}

describe("late thread action replies", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	describe.each(lateActions)("$name", ({ method, run, opens, shows }) => {
		test("leaves a newer thread and its queue alone", async () => {
			const { session, ports, resumed } = await openForAction();
			const reply = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), method, reply.promise);
			const acting = run(session);
			await session.selectThread("t2");
			session.queueFollowup("mine");

			reply.resolve();
			await acting;
			await settle();
			expect(session.activeThreadId).toBe("t2");
			expect(session.queuedFollowups).toEqual(["mine"]);
			expect(resumed).toEqual(["t1", "t2"]);
			expect(threadIds(session)).toContain(opens);
			expectNothingSent(ports);
			session.stop();
		});

		test("shows its result when nothing newer was selected", async () => {
			const { session, ports, resumed } = await openForAction();
			const reply = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), method, reply.promise);
			const acting = run(session);
			await settle();
			expect(session.history).toEqual(["original prompt"]);

			reply.resolve();
			await acting;
			expect(session.activeThreadId).toBe(opens);
			expect(session.history).toEqual([shows]);
			expect(session.loadingTranscript).toBe(false);
			expect(resumed).toEqual(["t1", opens]);
			expect(threadIds(session)).toContain(opens);
			session.stop();
		});

		test("leaves the first thread alone after a switch away and back", async () => {
			const { session, ports, resumed } = await openForAction();
			const reply = Promise.withResolvers<void>();
			const port = portAt(ports, 0);
			holdMethod(port, method, reply.promise);
			const acting = run(session);
			await session.selectThread("t2");
			await session.selectThread("t1");
			port.deliver(turnStarted("t1", "turn-9"));
			session.queueFollowup("mine");

			reply.resolve();
			await acting;
			await settle();
			expect(session.activeThreadId).toBe("t1");
			expect(session.running).toBe(true);
			expect(session.queuedFollowups).toEqual(["mine"]);
			expect(resumed).toEqual(["t1", "t2", "t1"]);
			expect(threadIds(session)).toContain(opens);
			expectNothingSent(ports);
			session.stop();
		});

		test("does not replace a newer selection that is still loading", async () => {
			const { session, ports, resumed } = await openForAction();
			const port = portAt(ports, 0);
			const reply = Promise.withResolvers<void>();
			const opening = Promise.withResolvers<void>();
			holdMethod(port, method, reply.promise);
			holdMethod(port, "thread/resume", opening.promise);
			const acting = run(session);
			const selecting = session.selectThread("t2");

			reply.resolve();
			await settle();
			expect(session.activeThreadId).toBe("t1");
			expect(session.loadingTranscript).toBe(true);
			opening.resolve();
			await Promise.all([acting, selecting]);
			expect(session.activeThreadId).toBe("t2");
			expect(resumed).toEqual(["t1", "t2"]);
			expect(threadIds(session)).toContain(opens);
			session.stop();
		});

		test("leaves a thread alone that was already loading when it started", async () => {
			const { session, ports, resumed } = await openForAction();
			const port = portAt(ports, 0);
			const reply = Promise.withResolvers<void>();
			const opening = Promise.withResolvers<void>();
			holdMethod(port, method, reply.promise);
			holdMethod(port, "thread/resume", opening.promise);
			const selecting = session.selectThread("t2");
			const acting = run(session);
			opening.resolve();
			await selecting;
			session.queueFollowup("mine");

			reply.resolve();
			await acting;
			await settle();
			expect(session.activeThreadId).toBe("t2");
			expect(session.queuedFollowups).toEqual(["mine"]);
			expect(resumed).toEqual(["t1", "t2"]);
			expect(threadIds(session)).toContain(opens);
			session.stop();
		});

		test("shows its result when the older loading selection fails", async () => {
			const { session, ports, resumed, failOpens } = await openForAction();
			const opening = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "thread/resume", opening.promise);
			failOpens("t2");
			const selecting = session.selectThread("t2");
			await run(session);
			expect(session.activeThreadId).toBe("t1");
			expect(session.history).toEqual(["original prompt"]);

			opening.resolve();
			await selecting;
			expect(session.activeThreadId).toBe(opens);
			expect(session.history).toEqual([shows]);
			expect(session.loadingTranscript).toBe(false);
			expect(resumed).toEqual(["t1", "t2", opens]);
			expect(noticeTexts(session)).toEqual([
				"Unable to open thread: open failed.",
			]);
			session.stop();
		});

		test("shows its result when the older thread start fails", async () => {
			const { session, ports, resumed } = await openForAction();
			const starting = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "thread/start", starting.promise);
			const creating = session.createThread();
			await run(session);
			expect(session.activeThreadId).toBe("t1");
			expect(session.startingThread).toBe(true);
			expect(resumed).toEqual(["t1"]);

			starting.resolve();
			await creating;
			expect(session.activeThreadId).toBe(opens);
			expect(session.history).toEqual([shows]);
			expect(session.startingThread).toBe(false);
			expect(resumed).toEqual(["t1", opens]);
			expect(noticeTexts(session)).toEqual([
				expect.stringContaining("Unable to start thread"),
			]);
			session.stop();
		});

		test("opens only a new thread when the older selection leaves none open", async () => {
			const { session, ports, resumed, failOpens } = await openForAction();
			const opening = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "thread/resume", opening.promise);
			failOpens("t2", new RpcError(-32602, "unknown thread t2"));
			const selecting = session.selectThread("t2");
			await run(session);

			opening.resolve();
			await selecting;
			const created = opens === "t3";
			expect(session.activeThreadId).toBe(created ? "t3" : null);
			expect(session.history).toEqual(created ? [shows] : []);
			expect(resumed).toEqual(created ? ["t1", "t2", "t3"] : ["t1", "t2"]);
			expect(noticeTexts(session)).toEqual([
				expect.stringContaining("Unable to open thread"),
			]);
			session.stop();
		});

		test("does not replace the view after a connection change", async () => {
			const { session, ports, resumed } = await openForAction();
			const reply = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), method, reply.promise);
			const acting = run(session);
			portAt(ports, 0).drop();
			await vi.advanceTimersByTimeAsync(1000);
			expect(session.connection).toBe("connected");
			expect(resumed).toEqual(["t1", "t1"]);
			portAt(ports, 1).deliver(turnStarted("t1", "turn-9"));
			session.queueFollowup("mine");

			reply.resolve();
			await acting;
			await settle();
			expect(session.activeThreadId).toBe("t1");
			expect(session.running).toBe(true);
			expect(session.queuedFollowups).toEqual(["mine"]);
			expect(resumed).toEqual(["t1", "t1"]);
			expect(threadIds(session)).toContain(opens);
			expectNothingSent(ports);
			session.stop();
		});

		test("shows its result after an automatic resume of its own thread", async () => {
			const opening = Promise.withResolvers<void>();
			const { session, ports, resumed } = await openForAction((index) =>
				index === 1 ? opening.promise : "open",
			);
			portAt(ports, 0).drop();
			await vi.advanceTimersByTimeAsync(1000);
			const port = portAt(ports, 1);
			const listing = Promise.withResolvers<void>();
			const reply = Promise.withResolvers<void>();
			holdMethod(port, "thread/list", listing.promise);
			holdMethod(port, method, reply.promise);
			opening.resolve();
			await settle();
			expect(session.connection).toBe("connected");
			const acting = run(session);
			listing.resolve();
			await settle();
			expect(resumed).toEqual(["t1", "t1"]);

			reply.resolve();
			await acting;
			expect(session.activeThreadId).toBe(opens);
			expect(session.history).toEqual([shows]);
			expect(resumed).toEqual(["t1", "t1", opens]);
			session.stop();
		});
	});

	test.each([new Error("open failed"), new RpcError(-32602, "open failed")])(
		"a waiting rewind still refreshes its thread when the fork does not open: %o",
		async (error) => {
			const { session, ports, resumed, failOpens } = await openForAction();
			const starting = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "thread/start", starting.promise);
			failOpens("t3", error);
			const creating = session.createThread();
			await session.rewindTo("turn-1");
			await session.forkThread("turn-1");

			starting.resolve();
			await creating;
			await settle();
			expect(session.activeThreadId).toBe("t1");
			expect(session.history).toEqual(["changed prompt"]);
			expect(resumed).toEqual(["t1", "t3", "t1"]);
			expect(noticeTexts(session)).toContainEqual(
				expect.stringContaining("Unable to open thread"),
			);
			session.stop();
		},
	);

	test("a rewind refresh replaced by a fork that does not open runs again", async () => {
		const { session, ports, resumed, failOpens } = await openForAction();
		const opening = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "thread/resume", opening.promise);
		failOpens("t3");
		const rewinding = session.rewindTo("turn-1");
		await settle();
		const forking = session.forkThread("turn-1");
		await settle();

		opening.resolve();
		await Promise.all([rewinding, forking]);
		expect(session.activeThreadId).toBe("t1");
		expect(session.history).toEqual(["changed prompt"]);
		expect(resumed).toEqual(["t1", "t1", "t3", "t1"]);
		expect(noticeTexts(session)).toEqual([
			"Unable to open thread: open failed.",
		]);
		session.stop();
	});

	test("a failed refresh of the same thread is not repeated", async () => {
		const { session, resumed, failOpens } = await openForAction();
		failOpens("t1", new RpcError(-32602, "unknown thread t1"));

		await session.rewindTo("turn-1");
		await settle();

		expect(resumed).toEqual(["t1", "t1"]);
		expect(noticeTexts(session)).toEqual([
			expect.stringContaining("Unable to open thread"),
		]);
		session.stop();
	});

	test.each([
		[
			"a newer selection",
			(session: Session) => session.selectThread("t2"),
			["t1", "t2"],
		],
		[
			"a connection drop",
			async (_session: Session, port: FakePort) => port.drop(),
			["t1"],
		],
	])(
		"a failed fork open after %s refreshes nothing",
		async (_name, supersede, opened) => {
			const { session, ports, resumed } = await openForAction();
			const port = portAt(ports, 0);
			const forked = Promise.withResolvers<void>();
			const call = port.call.bind(port);
			port.call = <T>(
				method: string,
				params: JsonValue,
				parse: (value: unknown) => T,
			): Promise<T> =>
				method === "thread/resume" && threadIdOf(params) === "t3"
					? forked.promise.then(() => call(method, params, parse))
					: call(method, params, parse);
			const forking = session.forkThread("turn-1");
			await settle();

			await supersede(session, port);
			forked.reject(new Error("connection closed"));
			await forking;
			await settle();

			expect(resumed).toEqual(opened);
			session.stop();
		},
	);

	test("a switch during the handoff list refresh keeps the newer thread", async () => {
		const { session, ports, resumed } = await openForAction();
		const port = portAt(ports, 0);
		const listing = Promise.withResolvers<void>();
		holdMethod(port, "thread/list", listing.promise);
		const acting = session.handoffThread("finish");
		await settle();
		expect(port.calls).toContain("dalgona/thread/handoff");
		expect(session.loadingThreads).toBe(true);
		await session.selectThread("t2");
		session.queueFollowup("mine");

		listing.resolve();
		await acting;
		await settle();
		expect(session.activeThreadId).toBe("t2");
		expect(session.queuedFollowups).toEqual(["mine"]);
		expect(resumed).toEqual(["t1", "t2"]);
		expect(threadIds(session)).toContain("t3");
		expectNothingSent(ports);
		session.stop();
	});

	test.each([
		{ newer: null, active: "t3", resumes: ["t1", "t3"] },
		{ newer: "t2", active: "t2", resumes: ["t1", "t2"] },
	])(
		"a handoff keeps the server order with newer selection $newer",
		async ({ newer, active, resumes }) => {
			const { session, ports, resumed, serveList } = await openForAction();
			expect(threadIds(session)).toEqual(["t4", "t1", "t2"]);
			const reply = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "dalgona/thread/handoff", reply.promise);
			const acting = session.handoffThread("finish");
			if (newer !== null) await session.selectThread(newer);
			serveList(["t3", "t2", "t4", "t1"]);

			reply.resolve();
			await acting;
			expect(threadIds(session)).toEqual(["t3", "t2", "t4", "t1"]);
			expect(
				session.threads
					.filter((entry) => entry.id !== "t3")
					.map((entry) => entry.updatedAt),
			).toEqual([2, 2, 2]);
			expect(session.activeThreadId).toBe(active);
			expect(resumed).toEqual(resumes);
			session.stop();
		},
	);

	test.each([{ switches: ["t2"] }, { switches: ["t2", "t1"] }])(
		"a switch to $switches during the handoff list refresh keeps the server order",
		async ({ switches }) => {
			const { session, ports, resumed, serveList } = await openForAction();
			const listing = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "thread/list", listing.promise);
			serveList(["t3", "t2", "t4", "t1"]);
			const acting = session.handoffThread("finish");
			await settle();
			expect(session.loadingThreads).toBe(true);
			for (const id of switches) await session.selectThread(id);

			listing.resolve();
			await acting;
			expect(threadIds(session)).toEqual(["t3", "t2", "t4", "t1"]);
			expect(session.activeThreadId).toBe(switches.at(-1));
			expect(resumed).toEqual(["t1", ...switches]);
			session.stop();
		},
	);

	test.each([
		{ newer: null, order: ["t1", "t3", "t4", "t5"] },
		{ newer: "t2", order: ["t2", "t3", "t4", "t5"] },
	])(
		"a handoff keeps an open thread the server page omits with newer selection $newer",
		async ({ newer, order }) => {
			const { session, ports, serveList } = await openForAction();
			const reply = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "dalgona/thread/handoff", reply.promise);
			const acting = session.handoffThread("finish");
			if (newer !== null) await session.selectThread(newer);
			serveList(["t3", "t4", "t5"]);

			reply.resolve();
			await acting;
			expect(threadIds(session)).toEqual(order);
			session.stop();
		},
	);

	test("a failed handoff list refresh offers a retry that lists the new thread", async () => {
		const { session, ports, resumed, failLists } = await openForAction();
		const reply = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "dalgona/thread/handoff", reply.promise);
		const acting = session.handoffThread("finish");
		await session.selectThread("t2");
		failLists(true);
		reply.resolve();
		await acting;
		expect(threadIds(session)).not.toContain("t3");

		failLists(false);
		retryAction(session, "Try again", "Unable to refresh threads")();
		await settle();
		expect(threadIds(session)).toContain("t3");
		expect(session.activeThreadId).toBe("t2");
		expect(resumed).toEqual(["t1", "t2"]);
		session.stop();
	});

	test("a failed handoff list refresh stays visible when a loading selection opens", async () => {
		const { session, ports, failLists } = await openForAction();
		const opening = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "thread/resume", opening.promise);
		const acting = session.handoffThread("finish");
		const selecting = session.selectThread("t2");
		failLists(true);
		await acting;
		expect(session.loadingTranscript).toBe(true);
		const listFailure = "Unable to refresh threads: list failed";
		session.reportFailure("Other failure", new Error("gone"), () => {});
		expect(noticeTexts(session)).toEqual([
			expect.stringContaining(listFailure),
			expect.stringContaining("Other failure"),
		]);

		opening.resolve();
		await selecting;
		expect(session.activeThreadId).toBe("t2");
		expect(noticeTexts(session)).toEqual([
			expect.stringContaining(listFailure),
		]);

		failLists(false);
		retryAction(session, "Try again", "Unable to refresh threads")();
		await settle();
		expect(threadIds(session)).toContain("t3");
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});

	test("failed list refreshes keep every unlisted handoff until a list contains it", async () => {
		const { session, ports, failLists, serveList } = await openForAction();
		const listFailure = "Unable to refresh threads: list failed.";
		const retry = () =>
			retryAction(session, "Try again", "Unable to refresh threads")();
		const listCalls = () =>
			portAt(ports, 0).calls.filter((name) => name === "thread/list").length;
		failLists(true);
		const first = session.handoffThread("one");
		await session.selectThread("t2");
		await first;
		await session.handoffThread("two");
		expect(session.activeThreadId).toBe("t5");
		expect(threadIds(session)).not.toContain("t3");
		expect(noticeTexts(session)).toEqual([listFailure]);

		retry();
		await settle();
		expect(noticeTexts(session)).toEqual([listFailure]);

		failLists(false);
		serveList(["t5", "t4", "t1", "t2"]);
		retry();
		await settle();
		expect(noticeTexts(session)).toEqual([listFailure]);

		serveList(["t5", "t3", "t4", "t1", "t2"]);
		const before = listCalls();
		retry();
		retry();
		await settle();
		expect(listCalls()).toBe(before + 1);
		expect(threadIds(session)).toEqual(["t5", "t3", "t4", "t1", "t2"]);
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});

	test("opening the new thread clears a failed handoff list refresh", async () => {
		const { session, failLists } = await openForAction();
		failLists(true);
		await session.handoffThread("finish");
		expect(session.activeThreadId).toBe("t3");
		expect(threadIds(session)).toContain("t3");
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});

	test("two late actions on one thread each refresh it", async () => {
		const { session, ports, resumed } = await openForAction();
		const port = portAt(ports, 0);
		const rewound = Promise.withResolvers<void>();
		const restored = Promise.withResolvers<void>();
		holdMethod(port, "thread/revert", rewound.promise);
		holdMethod(port, "dalgona/thread/undoFiles", restored.promise);
		const rewinding = session.rewindTo("turn-1");
		const restoring = session.restoreUndoFiles("turn-1");
		rewound.resolve();
		await rewinding;
		expect(resumed).toEqual(["t1", "t1"]);
		restored.resolve();
		await restoring;
		expect(resumed).toEqual(["t1", "t1", "t1"]);
		expect(session.history).toEqual(["changed prompt"]);
		session.stop();
	});
});

function live(
	method: string,
	params: Record<string, JsonValue>,
): AppNotification {
	const parsed = parseNotification({ method, params });
	if (parsed === null) throw new Error(`${method} did not parse`);
	return parsed;
}

function liveItem(
	phase: "started" | "completed",
	item: JsonValue,
): AppNotification {
	return live(`item/${phase}`, {
		threadId: "t1",
		turnId: "turn-1",
		item,
		startedAtMs: 1,
		completedAtMs: 1,
	});
}

function textDelta(
	turnId: string,
	itemId: string,
	delta: string,
	threadId = "t1",
): AppNotification {
	return live("item/agentMessage/delta", { threadId, turnId, itemId, delta });
}

function outputDelta(itemId: string, delta: string): AppNotification {
	return live("item/commandExecution/outputDelta", {
		threadId: "t1",
		turnId: "turn-1",
		itemId,
		delta,
	});
}

function agentText(id: string, text: string): JsonValue {
	return { type: "agentMessage", id, text };
}

function commandItem(status: string, output: string): JsonValue {
	return {
		type: "commandExecution",
		id: "c1",
		command: "ls",
		status,
		aggregatedOutput: output,
	};
}

function resumeWithTurns(
	turnsOf: (threadId: string) => JsonValue,
): (params: JsonValue) => Record<string, JsonValue> {
	return (params) => ({
		...resumeAnswer("none")(params),
		thread: thread(threadIdOf(params), turnsOf(threadIdOf(params))),
	});
}

function usageOf(tokens: number): JsonValue {
	const breakdown = {
		totalTokens: tokens,
		inputTokens: tokens,
		cachedInputTokens: 0,
		cacheWriteInputTokens: 0,
		outputTokens: 0,
		reasoningOutputTokens: 0,
	};
	return { last: breakdown, total: breakdown };
}

function contents(session: Session): string[][] {
	return session.transcript.items.map((item) => [
		item.id,
		"text" in item ? item.text : "output" in item ? item.output : "",
	]);
}

function startsTurns(sent: JsonValue[]): Answer {
	return (params) => {
		sent.push(params);
		return {
			turn: {
				id: `turn-${sent.length + 1}`,
				status: "inProgress",
				items: [],
			},
		};
	};
}

describe("replies older than live events", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("a resume reply keeps a completion that arrived first and sends one follow-up", async () => {
		const starts: JsonValue[] = [];
		const resume = resumeWithTurns(() => [
			{
				id: "turn-1",
				status: "inProgress",
				items: [commandItem("inProgress", "")],
			},
		]);
		const { dial, ports } = fakeDial("none", {
			"thread/resume": (params) => ({
				...resume(params),
				turnEffort: "low",
				turnEffortAuto: true,
			}),
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		const port = portAt(ports, 0);
		const reply = Promise.withResolvers<void>();
		holdMethod(port, "thread/resume", reply.promise);
		const selecting = session.selectThread("t1");
		port.deliver(liveItem("completed", commandItem("completed", "done")));
		port.deliver(completion("t1", "turn-1"));
		await settle();

		reply.resolve();
		await selecting;
		await settle();
		expect(session.transcript.items).toEqual([
			expect.objectContaining({ status: "completed", output: "done" }),
		]);
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.running).toBe(true);
		expect(session.effortPick).toBeNull();
		expect(session.queuedFollowups).toEqual(["second"]);
		expect(starts).toHaveLength(1);
		session.stop();
	});

	test("a resume reply keeps the name, status, usage and outcome reported first", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/resume": (params) => ({
				...resumeAnswer("none")(params),
				thread: {
					...thread("t1", [{ id: "turn-1", status: "inProgress", items: [] }]),
					name: "Old name",
					status: { type: "active" },
				},
				tokenUsage: usageOf(1),
			}),
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		const port = portAt(ports, 0);
		const reply = Promise.withResolvers<void>();
		holdMethod(port, "thread/resume", reply.promise);
		const selecting = session.selectThread("t1");
		port.deliver(completion("t1", "turn-1"));
		port.deliver(statusNotice(5, "idle"));
		port.deliver(
			live("thread/name/updated", { threadId: "t1", threadName: "New name" }),
		);
		port.deliver(
			live("thread/tokenUsage/updated", {
				threadId: "t1",
				turnId: "turn-1",
				tokenUsage: usageOf(9),
			}),
		);

		reply.resolve();
		await selecting;
		expect(session.threads.find((entry) => entry.id === "t1")).toMatchObject({
			title: "New name",
			status: "idle",
		});
		expect(session.usage).toHaveProperty(["t1", "total", "totalTokens"], 9);
		expect(turnOutcome(session, "t1")).toBe("completed");
		session.stop();
	});

	test.each([
		["is still running", false],
		["has completed", true],
	])(
		"an empty fallback read keeps a new turn and its text when the turn %s",
		async (_, completed) => {
			const { dial, ports } = fakeDial("none");
			const session = new Session(dial);
			await startConnected(session);
			const port = portAt(ports, 0);
			const read = Promise.withResolvers<void>();
			holdMethod(port, "thread/read", read.promise);
			const selecting = session.selectThread("t1");
			await settle();
			port.deliver(turnStarted("t1", "turn-2"));
			port.deliver(textDelta("turn-2", "a1", "Hello"));
			if (completed) port.deliver(completion("t1", "turn-2"));

			read.resolve();
			await selecting;
			expect(contents(session)).toEqual([["a1", "Hello"]]);
			expect(session.transcript.turnId).toBe("turn-2");
			expect(session.running).toBe(!completed);
			expect(turnOutcome(session, "t1")).toBe(
				completed ? "completed" : undefined,
			);
			session.stop();
		},
	);

	test("history and live items that overlap keep one copy each, in order", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/resume": resumeWithTurns((id) =>
				id === "t1"
					? [
							{ id: "turn-0", status: "failed", items: [] },
							{
								id: "turn-1",
								status: "inProgress",
								items: [
									agentText("a1", "Hello"),
									commandItem("inProgress", ""),
								],
							},
						]
					: [],
			),
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t2");
		const port = portAt(ports, 0);
		const reply = Promise.withResolvers<void>();
		holdMethod(port, "thread/resume", reply.promise);
		const selecting = session.selectThread("t1");
		port.deliver(turnStarted("t1", "turn-0"));
		port.deliver(
			live("error", {
				threadId: "t1",
				turnId: "turn-0",
				error: { message: "boom" },
				willRetry: false,
			}),
		);
		port.deliver(completion("t1", "turn-0"));
		port.deliver(liveItem("started", agentText("a1", "")));
		port.deliver(textDelta("turn-1", "a1", "Hel"));
		port.deliver(textDelta("turn-1", "a1", "lo"));
		port.deliver(liveItem("started", commandItem("inProgress", "")));
		port.deliver(outputDelta("c1", "ok\n"));
		port.deliver(textDelta("turn-1", "a2", "Next"));

		reply.resolve();
		await selecting;
		expect(contents(session)).toEqual([
			["a1", "Hello"],
			["c1", "ok\n"],
			["a2", "Next"],
		]);
		expect(session.transcript.turnId).toBe("turn-1");
		expect(session.running).toBe(true);
		expect(session.transcript.error).toBeNull();
		session.stop();
	});

	test("a switch while a reply is pending keeps the newest thread's live turn", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		const port = portAt(ports, 0);
		const reply = Promise.withResolvers<void>();
		holdMethod(port, "thread/resume", reply.promise);
		const first = session.selectThread("t1");
		const second = session.selectThread("t2");
		port.deliver(turnStarted("t1", "turn-2"));
		port.deliver(textDelta("turn-2", "a1", "one"));
		port.deliver(turnStarted("t2", "turn-9"));
		port.deliver(textDelta("turn-9", "b1", "two", "t2"));

		reply.resolve();
		await Promise.all([first, second]);
		expect(session.activeThreadId).toBe("t2");
		expect(contents(session)).toEqual([["b1", "two"]]);
		expect(session.transcript.turnId).toBe("turn-9");
		expect(session.running).toBe(true);
		session.stop();
	});

	test("a reconnect keeps order and adds no text twice", async () => {
		let turns: JsonValue = [{ id: "turn-1", status: "inProgress", items: [] }];
		const opening = Promise.withResolvers<void>();
		const { dial, ports } = fakeDial(
			"none",
			{ "thread/resume": resumeWithTurns(() => turns) },
			(index) => (index === 1 ? opening.promise : "open"),
		);
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		portAt(ports, 0).deliver(textDelta("turn-1", "a1", "Hel"));
		portAt(ports, 0).drop();
		const connecting = session.connect();
		const port = portAt(ports, 1);
		const reply = Promise.withResolvers<void>();
		holdMethod(port, "thread/resume", reply.promise);
		turns = [
			{
				id: "turn-1",
				status: "inProgress",
				items: [agentText("a1", "Hello"), commandItem("inProgress", "")],
			},
		];
		opening.resolve();
		await settle();
		expect(session.loadingTranscript).toBe(true);
		port.deliver(textDelta("turn-1", "a1", "lo"));
		port.deliver(outputDelta("c1", "two\n"));
		port.deliver(textDelta("turn-1", "a2", "Next"));

		reply.resolve();
		await connecting;
		await settle();
		expect(contents(session)).toEqual([
			["a1", "Hello"],
			["c1", "two\n"],
			["a2", "Next"],
		]);
		session.stop();
	});

	test.each([
		["is running", false],
		["has also completed", true],
	])(
		"a late turn/start reply does not revive its turn once a newer turn %s",
		async (_, completed) => {
			const starts: JsonValue[] = [];
			const { dial, ports } = fakeDial("none", {
				"turn/start": startsTurns(starts),
			});
			const session = new Session(dial);
			await startConnected(session);
			await session.selectThread("t1");
			const port = portAt(ports, 0);
			const first = Promise.withResolvers<void>();
			holdMethod(port, "turn/start", first.promise);
			const sendingFirst = session.sendMessage("one");
			port.deliver(turnStarted("t1", "turn-2"));
			port.deliver(completion("t1", "turn-2"));
			first.resolve();
			await sendingFirst;
			expect(session.running).toBe(false);

			const second = Promise.withResolvers<void>();
			holdMethod(port, "turn/start", second.promise);
			const sendingSecond = session.sendMessage("two");
			port.deliver(turnStarted("t1", "turn-3"));
			port.deliver(completion("t1", "turn-3"));
			port.deliver(turnStarted("t1", "turn-4"));
			if (completed) port.deliver(completion("t1", "turn-4"));

			second.resolve();
			await sendingSecond;
			expect(starts).toHaveLength(2);
			expect(session.transcript.turnId).toBe("turn-4");
			expect(session.running).toBe(!completed);
			session.stop();
		},
	);
});

function endedTurn(
	threadId: string,
	turnId: string,
	status: "completed" | "failed" | "interrupted",
): AppNotification {
	const parsed = parseNotification({
		method: "turn/completed",
		params: {
			threadId,
			turn: {
				id: turnId,
				status,
				items: [],
				error: status === "failed" ? { message: "boom" } : null,
			},
		},
	});
	if (parsed === null) throw new Error("completion did not parse");
	return parsed;
}

function operationIdOf(params: JsonValue): string {
	if (typeof params !== "object" || params === null || Array.isArray(params))
		return "";
	const value = Reflect.get(params, "dalgonaOperationId");
	return typeof value === "string" ? value : "";
}

const UUID_V7 =
	/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("follow-up release", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("a repeated completion sends one follow-up and keeps the next queued", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		const port = portAt(ports, 0);
		port.deliver(completion("t1", "turn-1"));
		port.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(starts.map(sentText)).toEqual(["first"]);
		});
		expect(operationIdOf(starts[0] ?? null)).toMatch(UUID_V7);
		expect(session.queuedFollowups).toEqual(["second"]);
		session.stop();
	});

	test("a follow-up released while a steer is in flight is re-held when another turn is running", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("held-one");
		const port = portAt(ports, 0);
		const gate = Promise.withResolvers<void>();
		holdMethod(port, "turn/steer", gate.promise);
		const steering = session.steerMessage("urgent");
		await settle();
		port.deliver(completion("t1", "turn-1"));
		port.deliver(turnStarted("t1", "turn-9"));
		gate.resolve();
		await steering;
		await settle();
		expect(starts).toEqual([]);
		expect(session.queuedFollowups).toEqual(["held-one"]);
		session.stop();
	});

	test("a second sendNextHeld while the first released follow-up is sending releases nothing", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": (params) => {
				starts.push(params);
				return {
					turn: { id: "turn-2", status: "completed", items: [] },
				};
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		portAt(ports, 0).deliver(endedTurn("t1", "turn-1", "failed"));
		await settle();
		expect(session.running).toBe(false);
		const gate = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "turn/start", gate.promise);
		session.sendNextHeld();
		session.sendNextHeld();
		gate.resolve();
		await vi.waitFor(() => {
			expect(starts).toHaveLength(1);
		});
		expect(starts.map(sentText)).toEqual(["first"]);
		expect(session.queuedFollowups).toEqual(["second"]);
		session.stop();
	});

	test("an older completion while the follow-up turn runs releases nothing and keeps it active", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		const port = portAt(ports, 0);
		port.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(session.transcript.turnId).toBe("turn-2");
		});
		expect(session.running).toBe(true);
		port.deliver(completion("t1", "turn-1"));
		await settle();
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.running).toBe(true);
		expect(session.queuedFollowups).toEqual(["second"]);
		expect(starts).toHaveLength(1);
		port.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(starts).toHaveLength(2);
		});
		expect(session.queuedFollowups).toEqual([]);
		port.deliver(completion("t1", "turn-2"));
		await settle();
		expect(starts).toHaveLength(2);
		session.stop();
	});

	test("a failed turn keeps the queued follow-ups and starts no turn", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		portAt(ports, 0).deliver(endedTurn("t1", "turn-1", "failed"));
		await settle();
		expect(session.running).toBe(false);
		expect(session.transcript.turnStatus).toBe("failed");
		expect(session.transcript.error).toBe("boom");
		expect(session.queuedFollowups).toEqual(["first", "second"]);
		expect(starts).toEqual([]);
		session.sendNextHeld();
		await vi.waitFor(() => {
			expect(starts.map(sentText)).toEqual(["first"]);
		});
		expect(session.queuedFollowups).toEqual(["second"]);
		session.stop();
	});

	test("an interrupted turn keeps the queued follow-ups and starts no turn", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		portAt(ports, 0).deliver(endedTurn("t1", "turn-1", "interrupted"));
		await settle();
		expect(session.running).toBe(false);
		expect(session.transcript.turnStatus).toBe("interrupted");
		expect(session.transcript.error).toBeNull();
		expect(session.queuedFollowups).toEqual(["first", "second"]);
		expect(starts).toEqual([]);
		session.stop();
	});

	test("an idle follow-up sends immediately instead of queueing", async () => {
		const starts: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		expect(session.queueFollowup("now")).toBe(true);
		await vi.waitFor(() => {
			expect(starts.map(sentText)).toEqual(["now"]);
		});
		expect(operationIdOf(starts[0] ?? null)).toMatch(UUID_V7);
		expect(session.queuedFollowups).toEqual([]);
		session.stop();
	});

	test("the first completion after a reconnect sends one follow-up and a repeat sends none", async () => {
		const turns: JsonValue = [
			{ id: "turn-1", status: "inProgress", items: [] },
		];
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"thread/resume": resumeWithTurns((id) => (id === "t1" ? turns : [])),
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		portAt(ports, 0).drop();
		await vi.advanceTimersByTimeAsync(1000);
		const second = portAt(ports, 1);
		await vi.waitFor(() => {
			expect(session.activeThreadId).toBe("t1");
			expect(session.loadingTranscript).toBe(false);
		});
		second.deliver(completion("t1", "turn-1"));
		second.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(starts.map(sentText)).toEqual(["first"]);
		});
		expect(session.queuedFollowups).toEqual(["second"]);
		session.stop();
	});

	test("a reconnect snapshot that already ended the turn does not replay its release", async () => {
		let turns: JsonValue = [{ id: "turn-1", status: "inProgress", items: [] }];
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"thread/resume": resumeWithTurns((id) => (id === "t1" ? turns : [])),
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		portAt(ports, 0).drop();
		turns = [{ id: "turn-1", status: "completed", items: [] }];
		await vi.advanceTimersByTimeAsync(1000);
		const second = portAt(ports, 1);
		await vi.waitFor(() => {
			expect(session.activeThreadId).toBe("t1");
			expect(session.loadingTranscript).toBe(false);
		});
		second.deliver(completion("t1", "turn-1"));
		second.deliver(completion("t1", "turn-1"));
		await settle();
		expect(starts).toEqual([]);
		expect(session.queuedFollowups).toEqual(["first", "second"]);
		session.sendNextHeld();
		await vi.waitFor(() => {
			expect(starts.map(sentText)).toEqual(["first"]);
		});
		session.stop();
	});

	test("a reconnect never replays the release of an older completion", async () => {
		let turns: JsonValue = [{ id: "turn-1", status: "inProgress", items: [] }];
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"thread/resume": resumeWithTurns((id) => (id === "t1" ? turns : [])),
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		const first = portAt(ports, 0);
		first.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(session.transcript.turnId).toBe("turn-2");
		});
		turns = [
			{ id: "turn-1", status: "completed", items: [] },
			{ id: "turn-2", status: "inProgress", items: [] },
		];
		first.drop();
		await vi.advanceTimersByTimeAsync(1000);
		const second = portAt(ports, 1);
		await vi.waitFor(() => {
			expect(session.activeThreadId).toBe("t1");
			expect(session.loadingTranscript).toBe(false);
		});
		second.deliver(completion("t1", "turn-1"));
		await settle();
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.running).toBe(true);
		expect(session.queuedFollowups).toEqual(["second"]);
		expect(starts).toHaveLength(1);
		second.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(starts).toHaveLength(2);
		});
		expect(session.queuedFollowups).toEqual([]);
		session.stop();
	});

	test("an older completion that was never counted does not end the running turn", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		port.deliver(turnStarted("t1", "turn-2"));
		expect(session.running).toBe(true);
		session.queueFollowup("second");
		port.deliver(completion("t1", "turn-1"));
		await settle();
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.running).toBe(true);
		expect(session.queuedFollowups).toEqual(["second"]);
		expect(starts).toEqual([]);
		port.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(starts.map(sentText)).toEqual(["second"]);
		});
		expect(session.queuedFollowups).toEqual([]);
		session.stop();
	});

	test("a completion releases the queued follow-up of its own thread while another thread is open", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		session.queueFollowup("first");
		await session.selectThread("t2");
		expect(session.queuedFollowups).toEqual([]);
		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(starts.map(sentText)).toEqual(["first"]);
		});
		expect(starts[0]).toMatchObject({ threadId: "t1" });
		expect(session.activeThreadId).toBe("t2");
		session.stop();
	});

	test("releasing one held follow-up frees a queue slot under the cap of 32", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
		});
		const session = new Session(dial);
		await startConnected(session);
		await openThread(session, "t1");
		for (let i = 0; i < 32; i++) session.queueFollowup(`queued ${i}`);
		expect(session.queueFollowup("overflow")).toBe(false);
		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(session.queuedFollowups).toHaveLength(31);
		});
		expect(session.queueFollowup("extra")).toBe(true);
		expect(session.queuedFollowups).toHaveLength(32);
		expect(session.queuedFollowups.at(-1)).toBe("extra");
		session.stop();
	});
});

describe("outbox unknown outcomes", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("an unknown send resolved as succeeded by operation read is not resent", async () => {
		const starts: JsonValue[] = [];
		const reads: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				throw new Error("network down");
			},
			"dalgona/operation/read": (params) => {
				reads.push(params);
				return {
					state: "succeeded",
					method: "turn/start",
					result: {
						turn: { id: "turn-9", status: "inProgress", items: [] },
					},
					expiresAt: "2099-01-01T00:00:00Z",
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("lost reply")).toBe(false);
		await vi.waitFor(() => {
			expect(session.unsentEntries).toEqual([]);
		});
		expect(starts).toHaveLength(1);
		expect(reads).toHaveLength(1);
		expect(reads[0]).toMatchObject({
			operationId: operationIdOf(starts[0] ?? null),
		});
		expect(session.sentTexts).toEqual(["lost reply"]);
		expect(session.transcript.turnId).toBe("turn-9");
		session.stop();
	});

	test("an unknown send still pending offers Check again and a failed outcome offers Send as new message", async () => {
		const starts: JsonValue[] = [];
		let readState = "running";
		const { dial } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				if (starts.length === 1) throw new Error("network down");
				return { turn: { id: "turn-3", status: "inProgress", items: [] } };
			},
			"dalgona/operation/read": () =>
				readState === "running"
					? {
							state: "running",
							method: "turn/start",
							expiresAt: "2099-01-01T00:00:00Z",
						}
					: {
							state: "failed",
							method: "turn/start",
							error: { code: -32602, message: "boom" },
							expiresAt: "2099-01-01T00:00:00Z",
						},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("check me")).toBe(false);
		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			const labels = session.notices
				.flatMap((notice) => notice.actions)
				.map((action) => action.label);
			expect(labels).toContain("Check again");
		});
		expect(starts).toHaveLength(1);
		expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
			"unknown",
		]);
		readState = "failed";
		session.checkOutboxEntry(session.unsentEntries[0]?.operationId ?? "");
		await vi.waitFor(() => {
			expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
				"refused",
			]);
		});
		expect(starts).toHaveLength(1);
		retryAction(session, "Send as new message", "Unable to send message")();
		await vi.waitFor(() => {
			expect(starts).toHaveLength(2);
		});
		expect(sentText(starts[1] ?? null)).toBe("check me");
		expect(operationIdOf(starts[1] ?? null)).not.toBe(
			operationIdOf(starts[0] ?? null),
		);
		expect(session.unsentEntries).toEqual([]);
		session.stop();
	});

	test("an unknown send with no receipt is resent with the same operation id only after a read", async () => {
		const starts: JsonValue[] = [];
		const reads: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"turn/start": failingTimes(1, starts, {
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
			"dalgona/operation/read": (params) => {
				reads.push(params);
				throw new RpcError(-32020, "not_found");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("retry me")).toBe(false);
		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			expect(starts).toHaveLength(2);
		});
		expect(reads.length).toBeGreaterThanOrEqual(1);
		expect(operationIdOf(starts[1] ?? null)).toBe(
			operationIdOf(starts[0] ?? null),
		);
		expect(session.unsentEntries).toEqual([]);
		session.stop();
	});

	test("a resolved older send does not overwrite the newer running turn", async () => {
		const starts: JsonValue[] = [];
		let resolved = false;
		const { dial } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				if (starts.length === 1) throw new Error("network down");
				return { turn: { id: "turn-2", status: "inProgress", items: [] } };
			},
			"dalgona/operation/read": () =>
				resolved
					? {
							state: "succeeded",
							method: "turn/start",
							result: {
								turn: { id: "turn-9", status: "inProgress", items: [] },
							},
							expiresAt: "2099-01-01T00:00:00Z",
						}
					: {
							state: "running",
							method: "turn/start",
							expiresAt: "2099-01-01T00:00:00Z",
						},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("first")).toBe(false);
		expect(await session.sendMessage("second")).toBe(true);
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.running).toBe(true);
		resolved = true;
		session.checkOutboxEntry(session.unsentEntries[0]?.operationId ?? "");
		await vi.waitFor(() => {
			expect(session.unsentEntries).toEqual([]);
		});
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.running).toBe(true);
		expect(session.sentTexts).toContain("first");
		session.stop();
	});

	test("a resolved older send does not overwrite a newer completed turn", async () => {
		const starts: JsonValue[] = [];
		let resolved = false;
		const { dial, ports } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				if (starts.length === 1) throw new Error("network down");
				return { turn: { id: "turn-2", status: "inProgress", items: [] } };
			},
			"dalgona/operation/read": () =>
				resolved
					? {
							state: "succeeded",
							method: "turn/start",
							result: {
								turn: { id: "turn-9", status: "inProgress", items: [] },
							},
							expiresAt: "2099-01-01T00:00:00Z",
						}
					: {
							state: "running",
							method: "turn/start",
							expiresAt: "2099-01-01T00:00:00Z",
						},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("first")).toBe(false);
		expect(await session.sendMessage("second")).toBe(true);
		portAt(ports, 0).deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(session.running).toBe(false);
		});
		resolved = true;
		session.checkOutboxEntry(session.unsentEntries[0]?.operationId ?? "");
		await vi.waitFor(() => {
			expect(session.unsentEntries).toEqual([]);
		});
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.transcript.turnStatus).toBe("completed");
		expect(session.running).toBe(false);
		session.stop();
	});

	test("a steer goes ahead of the queued follow-ups", async () => {
		const starts: JsonValue[] = [];
		const steers: JsonValue[] = [];
		const { dial } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
			"turn/steer": (params) => {
				steers.push(params);
				return { turnId: "turn-1" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		await session.steerMessage("urgent");
		expect(steers).toHaveLength(1);
		expect(starts).toEqual([]);
		expect(session.queuedFollowups).toEqual(["first", "second"]);
		session.stop();
	});

	test("a refused steer is offered as a new message and is not resent as a steer", async () => {
		const starts: JsonValue[] = [];
		const steers: JsonValue[] = [];
		const { dial } = fakeDial("t1", {
			"turn/start": (params) => {
				starts.push(params);
				return { turn: { id: "turn-2", status: "inProgress", items: [] } };
			},
			"turn/steer": (params) => {
				steers.push(params);
				throw new RpcError(-32600, "turn turn-1 is not running");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.steerMessage("go left");
		expect(steers).toHaveLength(1);
		expect(starts).toEqual([]);
		expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
			"refused",
		]);
		expect(session.unsentEntries[0]?.kind).toBe("steer");
		retryAction(session, "Send as new message", "Unable to steer turn")();
		await vi.waitFor(() => {
			expect(starts).toHaveLength(1);
		});
		expect(sentText(starts[0] ?? null)).toBe("go left");
		expect(steers).toHaveLength(1);
		expect(session.unsentEntries).toEqual([]);
		session.stop();
	});

	test("a failed operation read for a steer whose turn ended keeps the entry unknown and offers retry", async () => {
		const starts: JsonValue[] = [];
		const steers: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": (params) => {
				starts.push(params);
				return { turn: { id: "turn-2", status: "inProgress", items: [] } };
			},
			"turn/steer": (params) => {
				steers.push(params);
				throw new Error("connection closed");
			},
			"dalgona/operation/read": () => {
				throw new Error("not open");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.steerMessage("go left");
		await vi.waitFor(() => {
			expect(session.unsentEntries[0]?.state).toBe("unknown");
		});
		expect(session.unsentEntries[0]?.kind).toBe("steer");
		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		session.checkOutboxEntry(session.unsentEntries[0]?.operationId ?? "");
		await vi.waitFor(() => {
			const labels = session.notices
				.flatMap((notice) => notice.actions)
				.map((action) => action.label);
			expect(labels).toContain("Try again");
		});
		expect(steers).toHaveLength(1);
		expect(starts).toEqual([]);
		expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
			"unknown",
		]);
		expect(noticeTexts(session)).not.toContain(
			"Message not sent. The turn it was steering has ended.",
		);
		session.stop();
	});

	test("an operation read whose method does not match the entry stays unknown", async () => {
		const starts: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				throw new Error("network down");
			},
			"dalgona/operation/read": () => ({
				state: "succeeded",
				method: "turn/steer",
				result: {
					turn: { id: "turn-9", status: "inProgress", items: [] },
				},
				expiresAt: "2099-01-01T00:00:00Z",
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("check me")).toBe(false);
		await vi.waitFor(() => {
			expect(session.unsentEntries[0]?.state).toBe("unknown");
		});
		session.checkOutboxEntry(session.unsentEntries[0]?.operationId ?? "");
		await vi.waitFor(() => {
			expect(
				noticeTexts(session).some((text) =>
					text.includes("could not read the send outcome"),
				),
			).toBe(true);
		});
		expect(starts).toHaveLength(1);
		expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
			"unknown",
		]);
		expect(session.transcript.turnId).toBeNull();
		session.stop();
	});

	test("a reply overtaken by a newer running turn does not overwrite it", async () => {
		const { dial, ports } = fakeDial("none", {
			"turn/start": () => ({
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const gate = Promise.withResolvers<void>();
		holdMethod(port, "turn/start", gate.promise);
		const sending = session.sendMessage("first");
		await vi.waitFor(() => {
			expect(session.outbox[0]?.state).toBe("sending");
		});
		port.deliver(turnStarted("t1", "turn-9"));
		gate.resolve();
		expect(await sending).toBe(true);
		expect(session.transcript.turnId).toBe("turn-9");
		expect(session.running).toBe(true);
		session.stop();
	});

	test("a steer is inserted ahead of held follow-ups in outbox order", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": startsTurns(starts),
			"turn/steer": () => ({ turnId: "turn-1" }),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		session.queueFollowup("first");
		session.queueFollowup("second");
		const gate = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "turn/steer", gate.promise);
		const steering = session.steerMessage("urgent");
		await vi.waitFor(() =>
			expect(session.outbox.map((entry) => entry.text)).toContain("urgent"),
		);
		expect(session.outbox.map((entry) => entry.text)).toEqual([
			"urgent",
			"first",
			"second",
		]);
		gate.resolve();
		await steering;
		session.stop();
	});

	test("discarding an unknown entry while its read is in flight raises no refused notice", async () => {
		const starts: JsonValue[] = [];
		const reads: JsonValue[] = [];
		let readState = "running";
		const { dial, ports } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				throw new Error("network down");
			},
			"dalgona/operation/read": (params) => {
				reads.push(params);
				return readState === "running"
					? {
							state: readState,
							method: "turn/start",
							expiresAt: "2099-01-01T00:00:00Z",
						}
					: {
							state: readState,
							method: "turn/start",
							error: { code: -32602, message: "boom" },
							expiresAt: "2099-01-01T00:00:00Z",
						};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("check me")).toBe(false);
		expect(starts).toHaveLength(1);
		await vi.waitFor(() => {
			expect(reads.length).toBeGreaterThanOrEqual(1);
			expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
				"unknown",
			]);
		});
		readState = "failed";
		const gate = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "dalgona/operation/read", gate.promise);
		const id = session.unsentEntries[0]?.operationId ?? "";
		session.checkOutboxEntry(id);
		session.discardOutboxEntry(id);
		expect(session.unsentEntries).toEqual([]);
		gate.resolve();
		await vi.waitFor(() => {
			expect(reads.length).toBeGreaterThanOrEqual(2);
		});
		await Promise.resolve();
		await Promise.resolve();
		expect(
			noticeTexts(session).some((text) =>
				text.includes("the server refused it"),
			),
		).toBe(false);
		expect(
			session.notices
				.flatMap((notice) => notice.actions)
				.map((action) => action.label),
		).not.toContain("Send as new message");
		expect(session.unsentEntries).toEqual([]);
		session.stop();
	});

	test("sends no operation id when the daemon does not advertise mutation receipts", async () => {
		const starts: JsonValue[] = [];
		const steers: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/capabilities/read": () => ({
				features: {},
				receiptMethods: [],
			}),
			"turn/start": (params) => {
				starts.push(params);
				return {
					turn: { id: "turn-2", status: "inProgress", items: [] },
				};
			},
			"turn/steer": (params) => {
				steers.push(params);
				return { turnId: "turn-2" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("first")).toBe(true);
		expect(starts[0]).not.toHaveProperty("dalgonaOperationId");
		await session.steerMessage("urgent");
		expect(steers[0]).not.toHaveProperty("dalgonaOperationId");
		session.stop();
	});

	test("sends no operation id for a method missing from receiptMethods", async () => {
		const starts: JsonValue[] = [];
		const steers: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/capabilities/read": () => ({
				features: { mutationReceipts: 1, nonNativeOperationIds: 1 },
				receiptMethods: ["turn/steer"],
			}),
			"turn/start": (params) => {
				starts.push(params);
				return {
					turn: { id: "turn-2", status: "inProgress", items: [] },
				};
			},
			"turn/steer": (params) => {
				steers.push(params);
				return { turnId: "turn-2" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("first")).toBe(true);
		expect(starts[0]).not.toHaveProperty("dalgonaOperationId");
		await session.steerMessage("urgent");
		expect(steers[0]).toMatchObject({
			dalgonaOperationId: expect.any(String),
		});
		session.stop();
	});

	test("sends no operation id without nonNativeOperationIds", async () => {
		const starts: JsonValue[] = [];
		const steers: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/capabilities/read": () => ({
				features: { mutationReceipts: 1 },
				receiptMethods: ["turn/start", "turn/steer"],
			}),
			"turn/start": (params) => {
				starts.push(params);
				return {
					turn: { id: "turn-2", status: "inProgress", items: [] },
				};
			},
			"turn/steer": (params) => {
				steers.push(params);
				return { turnId: "turn-2" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("first")).toBe(true);
		expect(starts[0]).not.toHaveProperty("dalgonaOperationId");
		await session.steerMessage("urgent");
		expect(steers[0]).not.toHaveProperty("dalgonaOperationId");
		session.stop();
	});

	test("an id-less unknown send is not resent on a missing receipt while capabilities are still loading", async () => {
		const starts: JsonValue[] = [];
		const gate = Promise.withResolvers<void>();
		const { dial: baseDial, ports } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				throw new Error("connection closed");
			},
			"dalgona/operation/read": () => {
				throw new RpcError(-32020, "not_found");
			},
		});
		const dial = (url: string, handlers: RpcHandlers): RpcPort => {
			const port = baseDial(url, handlers);
			holdMethod(
				ports.length > 0 ? portAt(ports, ports.length - 1) : (port as FakePort),
				"dalgona/capabilities/read",
				gate.promise,
			);
			return port;
		};
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(await session.sendMessage("maybe sent")).toBe(false);
		expect(starts).toHaveLength(1);
		expect(starts[0]).not.toHaveProperty("dalgonaOperationId");
		expect(session.unsentEntries[0]?.operationIdSent).toBe(false);
		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			expect(
				noticeTexts(session).some((text) =>
					text.includes("may already have been sent"),
				),
			).toBe(true);
		});
		await Promise.resolve();
		await Promise.resolve();
		expect(starts).toHaveLength(1);
		expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
			"unknown",
		]);
		gate.resolve();
		session.stop();
	});

	test("an id-less unknown send is not resent on a missing receipt when the capabilities read failed", async () => {
		const starts: JsonValue[] = [];
		const { dial, ports } = fakeDial("none", {
			"dalgona/capabilities/read": () => {
				throw new Error("no such method");
			},
			"turn/start": (params) => {
				starts.push(params);
				throw new Error("connection closed");
			},
			"dalgona/operation/read": () => {
				throw new RpcError(-32020, "not_found");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await vi.waitFor(() => {
			expect(portAt(ports, 0).calls).toContain("dalgona/capabilities/read");
		});
		await Promise.resolve();
		await Promise.resolve();
		expect(await session.sendMessage("maybe sent")).toBe(false);
		expect(starts).toHaveLength(1);
		expect(starts[0]).not.toHaveProperty("dalgonaOperationId");
		expect(session.unsentEntries[0]?.operationIdSent).toBe(false);
		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			expect(
				noticeTexts(session).some((text) =>
					text.includes("may already have been sent"),
				),
			).toBe(true);
		});
		await Promise.resolve();
		await Promise.resolve();
		expect(starts).toHaveLength(1);
		expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
			"unknown",
		]);
		session.stop();
	});

	test("an id-less unknown steer whose turn ended is not reported as not sent", async () => {
		const starts: JsonValue[] = [];
		const steers: JsonValue[] = [];
		const { dial, ports } = fakeDial("t1", {
			"dalgona/capabilities/read": () => {
				throw new Error("no such method");
			},
			"turn/start": (params) => {
				starts.push(params);
				return { turn: { id: "turn-2", status: "inProgress", items: [] } };
			},
			"turn/steer": (params) => {
				steers.push(params);
				throw new Error("connection closed");
			},
			"dalgona/operation/read": () => {
				throw new RpcError(-32020, "not_found");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.steerMessage("go left");
		await vi.waitFor(() => {
			expect(session.unsentEntries[0]?.state).toBe("unknown");
		});
		expect(steers).toHaveLength(1);
		expect(steers[0]).not.toHaveProperty("dalgonaOperationId");
		expect(session.unsentEntries[0]?.operationIdSent).toBe(false);
		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		session.checkOutboxEntry(session.unsentEntries[0]?.operationId ?? "");
		await vi.waitFor(() => {
			expect(
				noticeTexts(session).some((text) =>
					text.includes("may already have applied"),
				),
			).toBe(true);
		});
		expect(steers).toHaveLength(1);
		expect(starts).toEqual([]);
		expect(session.unsentEntries.map((entry) => entry.state)).toEqual([
			"unknown",
		]);
		expect(noticeTexts(session)).not.toContain(
			"Message not sent. The turn it was steering has ended.",
		);
		session.stop();
	});

	test("discarding during the automatic resolve read raises no refused notice", async () => {
		const starts: JsonValue[] = [];
		const reads: JsonValue[] = [];
		const { dial, ports } = fakeDial("none", {
			"turn/start": (params) => {
				starts.push(params);
				throw new Error("network down");
			},
			"dalgona/operation/read": (params) => {
				reads.push(params);
				return {
					state: "failed",
					method: "turn/start",
					expiresAt: "2099-01-01T00:00:00Z",
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const gate = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "dalgona/operation/read", gate.promise);
		expect(await session.sendMessage("check me")).toBe(false);
		await vi.waitFor(() => {
			expect(session.unsentEntries[0]?.state).toBe("unknown");
		});
		const id = session.unsentEntries[0]?.operationId ?? "";
		session.discardOutboxEntry(id);
		expect(session.unsentEntries).toEqual([]);
		gate.resolve();
		await vi.waitFor(() => {
			expect(reads.length).toBeGreaterThanOrEqual(1);
		});
		await Promise.resolve();
		await Promise.resolve();
		expect(
			noticeTexts(session).some((text) =>
				text.includes("the server refused it"),
			),
		).toBe(false);
		expect(
			session.notices
				.flatMap((notice) => notice.actions)
				.map((action) => action.label),
		).not.toContain("Send as new message");
		session.stop();
	});
});
