import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { type RpcPort, Session } from "./session.svelte";
import type {
	AppNotification,
	ApprovalRequest,
	JsonValue,
	QuestionRequest,
	RequestId,
	RpcHandlers,
} from "./types";
import { parseNotification } from "./validation";

type Answer = (params: JsonValue) => JsonValue;
type OpenMode = "open" | "refuse" | Promise<void>;

const location = {
	hash: "#token=abc",
	host: "localhost:7437",
	pathname: "/",
	protocol: "http:",
	search: "",
};

function asObject<T extends object>(value: unknown): value is T {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function threadIdOf(params: JsonValue): string {
	if (!asObject<{ readonly threadId?: JsonValue }>(params)) return "";
	return typeof params.threadId === "string" ? params.threadId : "";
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

function undoAnswer(params: JsonValue): JsonValue {
	if (!asObject<{ dryRun?: JsonValue; turnId?: JsonValue }>(params)) {
		throw new Error("missing undo parameters");
	}
	const turnId = params.dryRun === true ? "turn-0" : params.turnId;
	if (turnId !== "turn-0") throw new Error("expected the previewed undo turn");
	return {
		turnId,
		files: [{ path: "a.ts", restoredSha: "abc123", mode: "0644" }],
	};
}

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
			sandbox: {
				available: true,
				backend: "linux",
				outerSandbox: false,
				outerSandboxReason: "",
			},
		}),
		"dalgona/settings/read": () => ({
			version: "a".repeat(64),
			settings: [],
		}),
	};
}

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
			return Promise.reject(new Error(`no answer for ${method}`));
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

	respond(_id: RequestId, _result: JsonValue): boolean {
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
			{ ...answers(runningThread), ...overrides },
			mode(ports.length),
		);
		ports.push(port);
		return port;
	};
	return { dial, ports };
}

function portAt(ports: readonly FakePort[], index: number): FakePort {
	const port = ports[index];
	if (!port) throw new Error(`missing port ${index}`);
	return port;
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

function noticeTexts(session: Session): string[] {
	return session.notices.map((notice) => notice.text);
}

function reconnecting(attempt: number): string {
	return `Reconnecting to dalgona (attempt ${attempt} of 3).`;
}

function sentText(params: JsonValue): string {
	if (!asObject<{ readonly input?: JsonValue }>(params)) return "";
	const first = Array.isArray(params.input) ? params.input[0] : undefined;
	if (!asObject<{ readonly text?: JsonValue }>(first)) return "";
	return typeof first.text === "string" ? first.text : "";
}

function retryAction(session: Session, label: string): () => void {
	const notice = session.notices.find((entry) =>
		entry.text.startsWith("Unable to send message"),
	);
	const action = notice?.actions.find((entry) => entry.label === label);
	if (action === undefined) throw new Error(`no ${label} action`);
	return action.run;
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

function retryWaitNotice(
	threadId: string,
	turnId: string,
	remainingMs: number,
): AppNotification {
	const parsed = parseNotification({
		method: "dalgona/retry/wait",
		params: { threadId, turnId, remainingMs },
	});
	if (parsed === null) throw new Error("retry wait did not parse");
	return parsed;
}

function agentDeltaNotice(
	threadId: string,
	turnId: string,
	itemId: string,
	delta: string,
): AppNotification {
	const parsed = parseNotification({
		method: "item/agentMessage/delta",
		params: { threadId, turnId, itemId, delta },
	});
	if (parsed === null) throw new Error("agent delta did not parse");
	return parsed;
}

function terminalTurnNotice(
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
				error: status === "failed" ? "provider error" : null,
			},
		},
	});
	if (parsed === null) throw new Error("terminal turn did not parse");
	return parsed;
}

describe("web stabilization contracts", () => {
	beforeEach(() => {
		const store = new Map<string, string>();
		vi.stubGlobal("localStorage", {
			getItem: (key: string) => store.get(key) ?? null,
			setItem: (key: string, value: string) => {
				store.set(key, value);
			},
			removeItem: (key: string) => {
				store.delete(key);
			},
			clear: () => {
				store.clear();
			},
		});
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		vi.useRealTimers();
	});

	test("clears stale send, save, steer, resume, login, and recipe failures across disconnect while keeping fresh failures", async () => {
		vi.useFakeTimers();
		const sendGate = Promise.withResolvers<void>();
		const saveGate = Promise.withResolvers<void>();
		const steerGate = Promise.withResolvers<void>();
		const resumeGate = Promise.withResolvers<void>();
		const loginGate = Promise.withResolvers<void>();
		const recipeGate = Promise.withResolvers<void>();
		let activePort = 0;
		const { dial, ports } = fakeDial(
			"t1",
			{
				"dalgona/auth/providers": () => ({
					providers: [
						{
							id: "openai",
							name: "OpenAI",
							flows: ["browserCallback"],
							signedIn: false,
						},
					],
				}),
			},
			(index) => {
				activePort = index;
				return "open";
			},
		);
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port0 = portAt(ports, 0);
		const origCall0 = port0.call.bind(port0);
		port0.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => {
			if (method === "turn/steer") {
				return steerGate.promise.then(() => {
					throw new Error("stale steer failed");
				});
			}
			if (method === "turn/start") {
				return sendGate.promise.then(() => {
					throw new Error("stale send failed");
				});
			}
			if (method === "config/batchWrite") {
				return saveGate.promise.then(() => {
					throw new Error("stale save failed");
				});
			}
			if (method === "dalgona/auth/start") {
				return loginGate.promise.then(() => {
					throw new Error("stale login failed");
				});
			}
			if (method === "dalgona/recipe/run") {
				return recipeGate.promise.then(() => {
					throw new Error("stale recipe failed");
				});
			}
			if (method === "thread/resume" && threadIdOf(params) === "t1") {
				return resumeGate.promise.then(() => {
					throw new Error("stale resume failed");
				});
			}
			return origCall0(method, params, parse);
		};

		const steerPending = session.steerMessage("steer across drop");
		await session.selectThread("t2");
		await waitForThread(session, "t2");
		const sendPending = session.sendMessage("keep this draft", {
			texts: ["attached block"],
			images: [],
		});
		const savePending = session.saveSettings([
			{ keyPath: "approval", value: "ask" },
		]);
		const loginPending = session.startLogin("openai", "browserCallback");
		const recipePending = session.runRecipe("boost", "audit");
		const resumePending = session.selectThread("t1");

		port0.drop();
		sendGate.resolve();
		saveGate.resolve();
		steerGate.resolve();
		resumeGate.resolve();
		loginGate.resolve();
		recipeGate.resolve();
		await Promise.allSettled([
			steerPending,
			sendPending,
			savePending,
			loginPending,
			recipePending,
			resumePending,
		]);
		await Promise.resolve();

		expect(noticeTexts(session)).toEqual([reconnecting(1)]);
		expect(session.recoveredDraft("t2")).toMatchObject({
			threadId: "t2",
			text: "keep this draft",
			attachments: { texts: ["attached block"], images: [] },
		});

		await session.connect();
		expect(activePort).toBe(1);
		const port1 = portAt(ports, 1);
		await waitForThread(session, "t2");
		expect(port1.calls.filter((name) => name === "turn/start")).toHaveLength(0);

		const origCall1 = port1.call.bind(port1);
		port1.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> =>
			method === "turn/start"
				? Promise.reject(new Error("fresh send failed"))
				: origCall1(method, params, parse);
		await session.sendMessage("fresh attempt");
		expect(noticeTexts(session)).toContain(
			"Unable to send message: fresh send failed.",
		);
		session.stop();
	});

	test("clears retry waits on disconnect and on live turn progress while accepting a new live wait", async () => {
		vi.useFakeTimers();
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port0 = portAt(ports, 0);

		port0.deliver(retryWaitNotice("t1", "turn-1", 45_000));
		expect(session.retryRemainingMs).toBe(45_000);

		port0.drop();
		expect(session.retryRemainingMs).toBeNull();

		await session.connect();
		await waitForThread(session, "t1");
		const port1 = portAt(ports, 1);
		expect(session.retryRemainingMs).toBeNull();

		port1.deliver(retryWaitNotice("t1", "turn-1", 30_000));
		expect(session.retryRemainingMs).toBe(30_000);

		port1.deliver(agentDeltaNotice("t1", "turn-1", "msg-1", "live chunk"));
		expect(session.retryRemainingMs).toBeNull();

		port1.deliver(retryWaitNotice("t1", "turn-1", 12_000));
		expect(session.retryRemainingMs).toBe(12_000);
		session.stop();
	});

	test.each(["fork", "leaf", "rewind", "undo", "handoff"] as const)(
		"a delayed %s reply on t1 leaves t2 active with its queued follow-up untouched",
		async (kind) => {
			let listIncludeHandoff = false;
			const undoFiles = vi.fn<Answer>(undoAnswer);
			const { dial, ports } = fakeDial("t2", {
				"thread/list": () => ({
					data: [
						thread("t1", []),
						thread("t2", []),
						...(listIncludeHandoff ? [thread("t-handoff", [])] : []),
					],
					nextCursor: null,
				}),
				"thread/fork": () => ({
					thread: thread("t-fork", []),
					model: "gpt-test",
					approvalsReviewer: "user",
					modelProvider: "openai",
					approvalPolicy: "on-request",
					sandbox: "workspace-write",
					cwd: "/work",
				}),
				"dalgona/thread/leaf/set": () => ({}),
				"thread/revert": () => ({}),
				"dalgona/thread/undoFiles": undoFiles,
				"dalgona/thread/handoff": () => {
					listIncludeHandoff = true;
					return { newThreadId: "t-handoff", brief: "handed off" };
				},
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = portAt(ports, 0);
			const methodByKind = {
				fork: "thread/fork",
				leaf: "dalgona/thread/leaf/set",
				rewind: "thread/revert",
				undo: "dalgona/thread/undoFiles",
				handoff: "dalgona/thread/handoff",
			} as const;
			const preview =
				kind === "undo" ? await session.previewUndoFiles() : undefined;
			if (kind === "undo" && !preview?.turnId) {
				throw new Error("missing undo preview turn");
			}
			const gate = Promise.withResolvers<void>();
			holdMethod(port, methodByKind[kind], gate.promise);

			const pending =
				kind === "fork"
					? session.forkThread("turn-0")
					: kind === "leaf"
						? session.setLeaf("turn-0")
						: kind === "rewind"
							? session.rewindTo("turn-0")
							: preview
								? session.restoreUndoFiles(preview.turnId)
								: session.handoffThread("continue work");

			await session.selectThread("t2");
			await waitForThread(session, "t2");
			expect(session.running).toBe(true);
			expect(session.queueFollowup("keep queued on t2")).toBe(true);
			const resumesBeforeRelease = port.calls.filter(
				(name) => name === "thread/resume",
			).length;

			gate.resolve();
			await pending;

			if (kind === "undo") {
				expect(undoFiles).toHaveBeenNthCalledWith(
					2,
					expect.objectContaining({ threadId: "t1", turnId: "turn-0" }),
				);
			}
			expect(session.activeThreadId).toBe("t2");
			expect(session.queuedFollowups).toEqual(["keep queued on t2"]);
			expect(port.calls.filter((name) => name === "turn/start")).toHaveLength(
				0,
			);
			expect(
				port.calls.filter((name) => name === "thread/resume"),
			).toHaveLength(resumesBeforeRelease);
			if (kind === "fork") {
				expect(session.threads.some((entry) => entry.id === "t-fork")).toBe(
					true,
				);
			}
			if (kind === "handoff") {
				expect(session.threads.some((entry) => entry.id === "t-handoff")).toBe(
					true,
				);
			}
			session.stop();
		},
	);

	test.each(["fork", "leaf", "rewind", "undo", "handoff"] as const)(
		"%s refreshes or navigates when selection remains on t1",
		async (kind) => {
			let listIncludeHandoff = false;
			const undoFiles = vi.fn<Answer>(undoAnswer);
			const resumedIds: string[] = [];
			const baseResume = resumeAnswer("none");
			const { dial, ports } = fakeDial("none", {
				"thread/list": () => ({
					data: [
						thread("t1", []),
						thread("t2", []),
						...(listIncludeHandoff ? [thread("t-handoff", [])] : []),
					],
					nextCursor: null,
				}),
				"thread/resume": (params) => {
					resumedIds.push(threadIdOf(params));
					return baseResume(params);
				},
				"thread/fork": () => ({
					thread: thread("t-fork", []),
					model: "gpt-test",
					approvalsReviewer: "user",
					modelProvider: "openai",
					approvalPolicy: "on-request",
					sandbox: "workspace-write",
					cwd: "/work",
				}),
				"dalgona/thread/leaf/set": () => ({}),
				"thread/revert": () => ({}),
				"dalgona/thread/undoFiles": undoFiles,
				"dalgona/thread/handoff": () => {
					listIncludeHandoff = true;
					return { newThreadId: "t-handoff", brief: "handed off" };
				},
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			expect(portAt(ports, 0)).toBeDefined();
			resumedIds.length = 0;

			if (kind === "fork") {
				await session.forkThread("turn-0");
				expect(session.activeThreadId).toBe("t-fork");
				expect(resumedIds).toEqual(["t-fork"]);
			} else if (kind === "handoff") {
				await session.handoffThread("ship wave");
				expect(session.activeThreadId).toBe("t-handoff");
				expect(resumedIds).toEqual(["t-handoff"]);
			} else {
				if (kind === "leaf") await session.setLeaf("turn-0");
				else if (kind === "rewind") await session.rewindTo("turn-0");
				else {
					const preview = await session.previewUndoFiles();
					if (!preview?.turnId) throw new Error("missing undo preview turn");
					await session.restoreUndoFiles(preview.turnId);
					expect(undoFiles).toHaveBeenNthCalledWith(
						2,
						expect.objectContaining({ threadId: "t1", turnId: "turn-0" }),
					);
				}
				expect(session.activeThreadId).toBe("t1");
				expect(resumedIds).toEqual(["t1"]);
			}
			session.stop();
		},
	);

	test("competing selections A->B->A, pending resume, reconnect, and handoff list refresh keep the newer view", async () => {
		vi.useFakeTimers();
		let includeHandoff = false;
		const { dial, ports } = fakeDial("none", {
			"thread/list": () => ({
				data: [
					thread("t1", []),
					thread("t2", []),
					...(includeHandoff ? [thread("t-handoff", [])] : []),
				],
				nextCursor: null,
			}),
			"thread/fork": () => ({
				thread: thread("t-fork", []),
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "/work",
			}),
			"thread/revert": () => ({}),
			"dalgona/thread/handoff": () => {
				includeHandoff = true;
				return { newThreadId: "t-handoff", brief: "goal" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port0 = portAt(ports, 0);

		const forkGate = Promise.withResolvers<void>();
		holdMethod(port0, "thread/fork", forkGate.promise);
		const forking = session.forkThread("turn-0");
		await session.selectThread("t2");
		await session.selectThread("t1");
		forkGate.resolve();
		await forking;
		expect(session.activeThreadId).toBe("t1");
		expect(session.threads.some((entry) => entry.id === "t-fork")).toBe(true);

		const revertGate = Promise.withResolvers<void>();
		const resumeT2Gate = Promise.withResolvers<void>();
		const origCall = port0.call.bind(port0);
		port0.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => {
			if (method === "thread/revert") {
				return revertGate.promise.then(() => origCall(method, params, parse));
			}
			if (method === "thread/resume" && threadIdOf(params) === "t2") {
				return resumeT2Gate.promise.then(() => origCall(method, params, parse));
			}
			return origCall(method, params, parse);
		};
		const rewinding = session.rewindTo("turn-0");
		const selectingT2 = session.selectThread("t2");
		revertGate.resolve();
		await rewinding;
		resumeT2Gate.resolve();
		await selectingT2;
		expect(session.activeThreadId).toBe("t2");

		await session.selectThread("t1");
		const listGate = Promise.withResolvers<void>();
		port0.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> =>
			method === "thread/list"
				? listGate.promise.then(() => origCall(method, params, parse))
				: origCall(method, params, parse);
		const handingOff = session.handoffThread("split");
		await Promise.resolve();
		await session.selectThread("t2");
		listGate.resolve();
		await handingOff;
		expect(session.activeThreadId).toBe("t2");
		expect(session.threads.some((entry) => entry.id === "t-handoff")).toBe(
			true,
		);

		await session.selectThread("t1");
		const dropForkGate = Promise.withResolvers<void>();
		port0.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => {
			if (method === "thread/fork") {
				return dropForkGate.promise.then(() =>
					parse({
						thread: thread("t-stale-conn", []),
						model: "gpt-test",
						approvalsReviewer: "user",
						modelProvider: "openai",
						approvalPolicy: "on-request",
						sandbox: "workspace-write",
						cwd: "/work",
					}),
				);
			}
			return origCall(method, params, parse);
		};
		const oldConnFork = session.forkThread("turn-0");
		port0.drop();
		await session.connect();
		dropForkGate.resolve();
		await oldConnFork;
		expect(session.threads.some((entry) => entry.id === "t-stale-conn")).toBe(
			false,
		);
		session.stop();
	});

	test("keeps delayed send failures and retries scoped to their originating thread and consumes each retry once", async () => {
		const startTargets: string[] = [];
		let failNextSend = true;
		const delayedT1 = Promise.withResolvers<void>();
		let holdFirstT1 = true;
		const { dial } = fakeDial("none", {
			"turn/start": (params) => {
				const target = threadIdOf(params);
				startTargets.push(target);
				if (failNextSend) throw new Error("thread busy");
				return {
					turn: {
						id: `turn-${startTargets.length}`,
						status: "inProgress",
						items: [],
					},
				};
			},
		});
		const session = new Session((url, handlers) => {
			const port = dial(url, handlers);
			const orig = port.call.bind(port);
			port.call = <T>(
				method: string,
				params: JsonValue,
				parse: (value: unknown) => T,
			): Promise<T> => {
				if (method === "turn/start" && holdFirstT1) {
					holdFirstT1 = false;
					return delayedT1.promise.then(() => orig(method, params, parse));
				}
				return orig(method, params, parse);
			};
			return port;
		});
		session.start(location);
		await openThread(session, "t1");

		const image = {
			id: 1,
			kind: "image" as const,
			name: "diagram.png",
			mime: "image/png",
			size: 8,
			dataUrl: "data:image/png;base64,iVBORw0KGgo=",
		};
		const pendingSend = session.sendMessage("draft for t1", {
			texts: [],
			images: [image],
		});
		await session.selectThread("t2");
		await waitForThread(session, "t2");
		localStorage.setItem("dalgona.draft:t2", "existing t2 draft");

		delayedT1.resolve();
		expect(await pendingSend).toBe(false);

		const movedNotice = session.notices.find((entry) =>
			entry.text.startsWith("Unable to send message"),
		);
		expect(movedNotice?.actions).toEqual([]);
		expect(startTargets).toEqual(["t1"]);
		expect(localStorage.getItem("dalgona.draft:t2")).toBe("existing t2 draft");
		expect(session.recoveredDraft("t1")).toMatchObject({
			threadId: "t1",
			text: "draft for t1",
			attachments: { texts: [], images: [image] },
		});

		await session.selectThread("t1");
		await waitForThread(session, "t1");
		startTargets.length = 0;
		expect(await session.sendMessage("retry me")).toBe(false);
		const retained = retryAction(session, "Try again");

		await session.selectThread("t2");
		await waitForThread(session, "t2");
		retained();
		retained();
		expect(startTargets).toEqual(["t1"]);

		await session.selectThread("t1");
		await waitForThread(session, "t1");
		startTargets.length = 0;
		expect(await session.sendMessage("single retry")).toBe(false);
		const retryOnce = retryAction(session, "Try again");
		failNextSend = false;
		retryOnce();
		retryOnce();
		const sendAsNew = await vi.waitFor(() => {
			const notice = session.notices.find((entry) =>
				entry.text.startsWith("Unable to send message"),
			);
			expect(notice?.text).toContain("may already have been sent");
			return retryAction(session, "Send as new message");
		});
		expect(startTargets).toEqual(["t1"]);
		sendAsNew();
		sendAsNew();
		await vi.waitFor(() => {
			expect(startTargets).toEqual(["t1", "t1"]);
			expect(session.running).toBe(true);
		});
		expect(
			session.notices.some((entry) =>
				entry.text.startsWith("Unable to send message"),
			),
		).toBe(false);
		session.stop();
	});

	test("refuses a retained steer retry once the target turn completes and another turn starts", async () => {
		const steeredTurns: string[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/steer": (params) => {
				const turn =
					asObject<{ readonly expectedTurnId?: JsonValue }>(params) &&
					typeof params.expectedTurnId === "string"
						? params.expectedTurnId
						: "";
				steeredTurns.push(turn);
				throw new Error("cannot steer right now");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);

		expect(await session.steerMessage("steer turn 1")).toBe(false);
		const steerNotice = session.notices.find((entry) =>
			entry.text.startsWith("Unable to steer turn"),
		);
		const retry = steerNotice?.actions[0];
		if (!retry) throw new Error("missing steer retry");

		port.deliver(completion("t1", "turn-1"));
		port.deliver(turnStarted("t1", "turn-2"));
		retry.run();
		retry.run();
		expect(steeredTurns).toEqual(["turn-1"]);
		session.stop();
	});

	test("merges live completions, fallback reads, and overlapping deltas against older snapshots", async () => {
		const sentFollowups: string[] = [];
		let resumeMode: "running" | "empty" | "overlap" = "running";
		const { dial, ports } = fakeDial("t1", {
			"thread/resume": (params) => {
				const id = threadIdOf(params);
				if (resumeMode === "empty") {
					return {
						thread: thread(id, []),
						model: "gpt-test",
						approvalsReviewer: "user",
						modelProvider: "openai",
						approvalPolicy: "on-request",
						sandbox: "workspace-write",
						cwd: "/work",
					};
				}
				if (resumeMode === "overlap") {
					return {
						thread: thread(id, [
							{
								id: "turn-0",
								status: "completed",
								items: [{ id: "m0", type: "agentMessage", text: "older turn" }],
							},
							{
								id: "turn-1",
								status: "inProgress",
								items: [{ id: "m1", type: "agentMessage", text: "Hel" }],
							},
						]),
						model: "gpt-test",
						approvalsReviewer: "user",
						modelProvider: "openai",
						approvalPolicy: "on-request",
						sandbox: "workspace-write",
						cwd: "/work",
					};
				}
				return resumeAnswer("t1")(params);
			},
			"thread/read": (params) => ({ thread: thread(threadIdOf(params), []) }),
			"turn/start": (params) => {
				sentFollowups.push(sentText(params));
				return {
					turn: {
						id: `turn-next-${sentFollowups.length}`,
						status: "inProgress",
						items: [],
					},
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);

		session.queueFollowup("first queued");
		session.queueFollowup("second queued");
		const resumeGate = Promise.withResolvers<void>();
		holdMethod(port, "thread/resume", resumeGate.promise);
		const resuming = session.selectThread("t1", "reconnect");
		port.deliver(completion("t1", "turn-1"));
		resumeGate.resolve();
		await resuming;
		await vi.waitFor(() => {
			expect(sentFollowups).toEqual(["first queued"]);
		});
		expect(session.queuedFollowups).toEqual(["second queued"]);

		session.removeFollowup(0);
		resumeMode = "running";
		const plainResumeGate = Promise.withResolvers<void>();
		holdMethod(port, "thread/resume", plainResumeGate.promise);
		const plainResuming = session.selectThread("t1", "reconnect");
		port.deliver(completion("t1", "turn-1"));
		plainResumeGate.resolve();
		await plainResuming;
		expect(session.transcript.turnStatus).toBe("completed");

		resumeMode = "empty";
		const readGate = Promise.withResolvers<void>();
		const origCall = port.call.bind(port);
		port.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> =>
			method === "thread/read"
				? readGate.promise.then(() => origCall(method, params, parse))
				: origCall(method, params, parse);
		const reading = session.selectThread("t1");
		await Promise.resolve();
		port.deliver(turnStarted("t1", "turn-live"));
		port.deliver(agentDeltaNotice("t1", "turn-live", "m-live", "live text"));
		readGate.resolve();
		await reading;
		expect(session.transcript.turnId).toBe("turn-live");
		expect(session.running).toBe(true);
		expect(session.transcript.items).toMatchObject([
			{ id: "m-live", kind: "agentMessage", text: "live text" },
		]);

		resumeMode = "overlap";
		const overlapGate = Promise.withResolvers<void>();
		port.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> =>
			method === "thread/resume"
				? overlapGate.promise.then(() => origCall(method, params, parse))
				: origCall(method, params, parse);
		const overlapping = session.selectThread("t1");
		port.deliver(agentDeltaNotice("t1", "turn-1", "m1", "Hel"));
		port.deliver(agentDeltaNotice("t1", "turn-1", "m1", "lo world"));
		overlapGate.resolve();
		await overlapping;
		expect(session.transcript.items).toMatchObject([
			{ id: "m0", kind: "agentMessage", text: "older turn" },
			{ id: "m1", kind: "agentMessage", text: "Hello world" },
		]);
		session.stop();
	});

	test("releases at most one follow-up per turn completion and ignores duplicate, older, failed, interrupted, and reconnected completions", async () => {
		vi.useFakeTimers();
		const dispatched: string[] = [];
		let resumeCompleted = false;
		const { dial, ports } = fakeDial("t1", {
			"thread/resume": (params) => {
				const id = threadIdOf(params);
				if (resumeCompleted && id === "t1") {
					return {
						thread: thread("t1", [
							{ id: "turn-done", status: "completed", items: [] },
						]),
						model: "gpt-test",
						approvalsReviewer: "user",
						modelProvider: "openai",
						approvalPolicy: "on-request",
						sandbox: "workspace-write",
						cwd: "/work",
					};
				}
				return resumeAnswer("t1")(params);
			},
			"turn/start": (params) => {
				dispatched.push(sentText(params));
				return {
					turn: {
						id: `turn-${dispatched.length + 1}`,
						status: "inProgress",
						items: [],
					},
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port0 = portAt(ports, 0);

		session.queueFollowup("first");
		session.queueFollowup("second");
		port0.deliver(completion("t1", "turn-1"));
		port0.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(dispatched).toEqual(["first"]);
		});
		expect(session.queuedFollowups).toEqual(["second"]);

		port0.deliver(turnStarted("t1", "turn-2"));
		port0.deliver(completion("t1", "turn-1"));
		expect(session.transcript.turnId).toBe("turn-2");
		expect(session.running).toBe(true);
		expect(dispatched).toEqual(["first"]);
		expect(session.queuedFollowups).toEqual(["second"]);

		port0.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(dispatched).toEqual(["first", "second"]);
		});
		expect(session.queuedFollowups).toEqual([]);

		session.queueFollowup("after missed start");
		port0.deliver(completion("t1", "turn-4"));
		await vi.waitFor(() => {
			expect(dispatched).toEqual(["first", "second", "after missed start"]);
		});

		port0.deliver(turnStarted("t1", "turn-5"));
		session.queueFollowup("stay queued");
		port0.deliver(terminalTurnNotice("t1", "turn-5", "failed"));
		expect(dispatched).toHaveLength(3);
		expect(session.queuedFollowups).toEqual(["stay queued"]);

		port0.deliver(turnStarted("t1", "turn-6"));
		port0.deliver(terminalTurnNotice("t1", "turn-6", "interrupted"));
		expect(dispatched).toHaveLength(3);
		expect(session.queuedFollowups).toEqual(["stay queued"]);

		resumeCompleted = true;
		port0.drop();
		await session.connect();
		await waitForThread(session, "t1");
		expect(dispatched).toHaveLength(3);
		expect(session.queuedFollowups).toEqual(["stay queued"]);
		session.stop();
	});

	test("blame session calls send threadId and workspaceRoot instead of cwd", async () => {
		const captured: {
			status?: JsonValue;
			query?: JsonValue;
			change?: JsonValue;
			context?: JsonValue;
		} = {};
		const { dial } = fakeDial("", {
			"dalgona/blame/status": (params) => {
				captured.status = params;
				return {
					schemaVersion: 1,
					workspaceId: "ws-1",
					threadCount: 1,
					damagedThreadCount: 0,
					editCount: 1,
					applicationCount: 1,
					installedApplicationCount: 1,
					legacyApplicationCount: 0,
					versionCount: 1,
					fileCount: 1,
					aliasCount: 0,
					excludedPathCount: 0,
					threads: [],
					aliasWatermark: { status: "verified", verifiedSeq: 0, aliasCount: 0 },
				};
			},
			"dalgona/blame/query": (params) => {
				captured.query = params;
				return {
					schemaVersion: 1,
					workspaceId: "ws-1",
					targetKind: "working_tree",
					path: "src/main.ts",
					totalBytes: 10,
					totalLines: 1,
					validUtf8: true,
					lineEnding: "lf",
					hasFinalNewline: true,
					capturePolicy: "captured",
					spans: [],
				};
			},
			"dalgona/change/read": (params) => {
				captured.change = params;
				return {
					schemaVersion: 1,
					editId: "edit-1",
					applicationId: "app-1",
					workspaceId: "ws-1",
					origin: { threadId: "t1" },
					tool: "edit",
					outcome: "installed",
					commitState: "complete",
					installed: true,
					paths: [],
				};
			},
			"dalgona/blame/context/read": (params) => {
				captured.context = params;
				return {
					schemaVersion: 1,
					editId: "edit-1",
					applicationId: "app-1",
					workspaceId: "ws-1",
					origin: { threadId: "t1" },
					promptRef: { available: false, bytes: 0 },
					planRef: { available: false, itemCount: 0 },
					toolCallRef: { threadId: "t1", tool: "edit", outcome: "installed" },
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		await session.readBlameStatus();
		await session.queryBlame("src/main.ts", { startLine: 2, endLine: 4 });
		await session.readChange("app-1", "src/main.ts");
		await session.readBlameContext({
			applicationId: "app-1",
			path: "src/main.ts",
			includePrompt: true,
		});

		expect(captured.status).toEqual({
			threadId: "t1",
			workspaceRoot: "/work",
		});
		expect(captured.query).toEqual({
			threadId: "t1",
			workspaceRoot: "/work",
			path: "src/main.ts",
			startLine: 2,
			endLine: 4,
		});
		expect(captured.change).toEqual({ applicationId: "app-1" });
		expect(captured.context).toEqual({
			applicationId: "app-1",
			includePrompt: true,
			maxBytes: 65536,
		});
		session.stop();
	});
});
