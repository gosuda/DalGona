import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import { type PanelKind, slashCommands } from "#lib/commands.ts";
import App from "#lib/components/App.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type {
	ApprovalRequest,
	JsonValue,
	QuestionRequest,
	RpcHandlers,
	ThreadActivity,
	ThreadSummary,
} from "#lib/types.ts";
import { parseNotification } from "#lib/validation.ts";

function idlePort(): RpcPort {
	return {
		call: () => Promise.reject(new Error("no call in this test")),
		notify: (): void => undefined,
		respond: () => true,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
}
function pendingPort(): RpcPort {
	return { ...idlePort(), open: () => new Promise<void>(() => undefined) };
}

function sessionWithRequestElsewhere(): Session {
	const dial = (_url: string, _handlers: RpcHandlers): RpcPort => idlePort();
	const session = new Session(dial);
	const request: ApprovalRequest = {
		id: "req-1",
		method: "item/commandExecution/requestApproval",
		threadId: "thread-other",
		turnId: "turn-1",
		itemId: "item-1",
		title: "Run command",
		detail: "ls",
		reason: null,
	};
	session.requests = [request];
	return session;
}

describe("focus and comfort integration", () => {
	afterEach(() => {
		cleanup();
		localStorage.clear();
		document.documentElement.removeAttribute("data-high-contrast");
		document.documentElement.removeAttribute("data-reading-scale");
	});

	test("mounts the comfort controls and applies sensory root attributes", async () => {
		render(App, { props: { session: sessionWithRequestElsewhere() } });
		expect(
			screen.getByRole("button", { name: "Focus & comfort" }),
		).toBeDefined();
		expect(document.documentElement.getAttribute("data-reading-scale")).toBe(
			"standard",
		);
		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: "High contrast" }));
		expect(document.documentElement.getAttribute("data-high-contrast")).toBe(
			"true",
		);
	});
});

describe("requests elsewhere", () => {
	afterEach(() => {
		cleanup();
	});

	test("shows the waiting note inside main and opens that thread", async () => {
		const session = sessionWithRequestElsewhere();
		const select = vi
			.spyOn(session, "selectThread")
			.mockResolvedValue(undefined);
		render(App, { props: { session } });
		const note = screen.getByText("1 request waiting on another thread.");
		expect(note.closest("main")).not.toBeNull();
		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: "Open thread" }));
		expect(select).toHaveBeenCalledWith("thread-other");
	});
});

function sessionWithHandler(
	port: (handlers: RpcHandlers) => RpcPort = idlePort,
): {
	session: Session;
	handlers: RpcHandlers;
} {
	let handlers: RpcHandlers | undefined;
	const session = new Session((_url, incoming) => {
		handlers = incoming;
		return port(incoming);
	});
	session.start({
		hash: "#token=abc",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	if (handlers === undefined) throw new Error("the session did not dial");
	return { session, handlers };
}

describe("held follow-up composer wiring", () => {
	afterEach(() => {
		cleanup();
	});

	test("empty Enter releases the oldest held follow-up in the production composer", async () => {
		const starts: JsonValue[] = [];
		const { session } = sessionWithHandler(() => ({
			...idlePort(),
			call: <T>(
				method: string,
				params: JsonValue,
				parse: (value: unknown) => T,
			): Promise<T> => {
				if (method !== "turn/start") {
					return Promise.reject(new Error(`unexpected call ${method}`));
				}
				starts.push(params);
				return Promise.resolve(
					parse({ turn: { id: "turn-held", items: [], status: "inProgress" } }),
				);
			},
		}));
		session.activeThreadId = "thread-1";
		session.connection = "connected";
		session.outbox = [
			{
				operationId: "held-operation",
				threadId: "thread-1",
				kind: "turn",
				expectedTurnId: null,
				text: "held text",
				attachments: { texts: [], images: [] },
				model: "",
				state: "waiting",
				released: false,
				held: true,
			},
		];
		render(App, { props: { session } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.keyDown(field, { key: "Enter" });
		await vi.waitFor(() => expect(starts).toHaveLength(1));
		expect(starts[0]).toMatchObject({
			threadId: "thread-1",
			input: [{ type: "text", text: "held text" }],
		});
		expect(session.queuedFollowups).toEqual([]);
		session.stop();
	});
});

function parsed(method: string, params: JsonValue) {
	const notification = parseNotification({ method, params });
	if (notification === null) throw new Error(`${method} did not parse`);
	return notification;
}

function threadSummary(
	status: ThreadActivity,
	activeFlags: readonly string[],
): ThreadSummary {
	return {
		id: "thread-1",
		title: "hello",
		preview: "hello",
		status,
		activeFlags: [...activeFlags],
		updatedAt: 1,
		model: null,
		cwd: "/work/app",
	};
}

describe("file completion across threads", () => {
	afterEach(cleanup);

	test("reopens an escaped completion under a different workspace root", async () => {
		const threads = [
			{ id: "old", name: "Old thread", root: "/old" },
			{ id: "same", name: "Same workspace", root: "/old" },
			{ id: "new", name: "New workspace", root: "/new" },
		].map((entry) => ({
			...entry,
			cwd: "/sidebar-only",
			updatedAt: 1,
			status: { type: "idle" },
			turns: [{ id: "turn-1", status: "completed", items: [] }],
		}));
		const searches: JsonValue[] = [];
		const submitted: JsonValue[] = [];
		const newReply = Promise.withResolvers<unknown>();
		const { session } = sessionWithHandler((handlers) => ({
			...idlePort(),
			open: () => {
				handlers.onStateChange("connected");
				return Promise.resolve();
			},
			call: async <T>(
				method: string,
				params: JsonValue,
				parse: (value: unknown) => T,
			): Promise<T> => {
				switch (method) {
					case "initialize":
						return parse({
							userAgent: "dalgona/test",
							codexHome: "/home/dev/.codex",
							platformFamily: "unix",
							platformOs: "linux",
						});
					case "model/list":
						return parse({ data: [] });
					case "config/read":
						return parse({ config: { model: "gpt-test" }, origins: {} });
					case "dalgona/keywords/match":
						return parse({ matches: [] });
					case "dalgona/keywords/list":
					case "dalgona/advisor/status":
						return parse([]);
					case "dalgona/settings/read":
						return parse({ version: "a".repeat(64), settings: [] });

					case "thread/list":
						return parse({ data: threads, nextCursor: null });
					case "thread/resume": {
						const thread = threads.find(
							({ id }) =>
								typeof params === "object" &&
								params !== null &&
								!Array.isArray(params) &&
								"threadId" in params &&
								(params as { readonly threadId?: unknown }).threadId === id,
						);
						if (!thread) throw new Error("unknown thread");
						return parse({
							thread,
							cwd: thread.root,
							model: "gpt-test",
							approvalsReviewer: "user",
							modelProvider: "openai",
							approvalPolicy: "on-request",
							sandbox: "workspace-write",
						});
					}
					case "fuzzyFileSearch":
						searches.push(params);
						if (searches.length === 3) return parse(await newReply.promise);
						return parse({
							files: [{ file_name: "old.go", path: "old.go", root: "/old" }],
						});
					case "turn/start":
						submitted.push(params);
						throw new Error("unexpected turn");
					default:
						throw new Error(`unexpected call ${method}`);
				}
			},
		}));
		localStorage.setItem("dalgona.draft:same", "@mod");
		localStorage.setItem("dalgona.draft:new", "@mod");
		try {
			render(App, { props: { session } });
			const sidebar = within(
				await screen.findByRole("navigation", { name: "Conversation threads" }),
			);
			await fireEvent.click(
				sidebar.getByRole("button", { name: /^Old thread/ }),
			);
			await vi.waitFor(() => expect(session.activeThreadId).toBe("old"));
			const field = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(field, { target: { value: "@mod" } });
			await screen.findByRole("listbox", { name: "Files" });
			await fireEvent.keyDown(field, { key: "Escape" });
			expect(screen.queryByRole("listbox", { name: "Files" })).toBeNull();

			await fireEvent.click(
				sidebar.getByRole("button", { name: /^Same workspace/ }),
			);
			await vi.waitFor(() => expect(searches).toHaveLength(2));
			expect(screen.queryByRole("listbox", { name: "Files" })).toBeNull();

			await fireEvent.click(
				sidebar.getByRole("button", { name: /^New workspace/ }),
			);
			await vi.waitFor(() => expect(searches).toHaveLength(3));
			expect(searches).toEqual(
				["/old", "/old", "/new"].map((root) => ({
					query: "mod",
					roots: [root],
					cancellationToken: "composer",
				})),
			);
			expect(await fireEvent.keyDown(field, { key: "Tab" })).toBe(true);
			expect(submitted).toEqual([]);
			expect(field.value).toBe("@mod");

			newReply.resolve({
				files: [{ file_name: "new.go", path: "new.go", root: "/new" }],
			});
			expect((await screen.findByRole("option")).textContent).toContain(
				"new.go",
			);
			await fireEvent.keyDown(field, { key: "Tab" });
			expect(field.value).toBe("@new.go ");
			expect(submitted).toEqual([]);

			await fireEvent.click(
				sidebar.getByRole("button", { name: /^Old thread/ }),
			);
			await vi.waitFor(() => expect(session.activeThreadId).toBe("old"));
			await fireEvent.input(field, { target: { value: "@mod" } });
			expect((await screen.findByRole("option")).textContent).toContain(
				"old.go",
			);
			expect(searches).toHaveLength(4);
			expect(searches[3]).toEqual({
				query: "mod",
				roots: ["/old"],
				cancellationToken: "composer",
			});
		} finally {
			localStorage.clear();
			session.stop();
		}
	});
});

describe("elapsed counter under reduced motion", () => {
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("keeps the turn start when the turn/start response follows the turn/started notification", async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date(1_700_000_000_000));
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: query.includes("reduce"),
			media: query,
			addEventListener: () => {},
			removeEventListener: () => {},
		}));
		let responseTurn = "turn-2";
		let beforeResponse: () => void = () => undefined;
		const { session, handlers } = sessionWithHandler(() => ({
			...pendingPort(),
			call: <T>(
				method: string,
				_params: JsonValue,
				parse: (value: unknown) => T,
			): Promise<T> => {
				if (method !== "turn/start") {
					return Promise.reject(new Error(`unexpected call ${method}`));
				}
				beforeResponse();
				return Promise.resolve(
					parse({
						turn: { id: responseTurn, items: [], status: "inProgress" },
					}),
				);
			},
		}));
		session.activeThreadId = "thread-1";
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
			}),
		);
		beforeResponse = () => {
			handlers.onNotification(
				parsed("turn/started", {
					threadId: "thread-1",
					turn: {
						id: "turn-2",
						items: [],
						status: "inProgress",
						startedAt: 1_700_000_000,
					},
				}),
			);
			vi.setSystemTime(new Date(1_700_000_002_000));
		};
		await session.sendMessage("hello");
		const { container } = render(App, { props: { session } });
		await tick();
		const elapsed = () =>
			container.querySelector(".thread-head .tag.live .elapsed")?.textContent;
		expect(elapsed()).toBe("2s");

		vi.setSystemTime(new Date(1_700_000_003_000));
		handlers.onNotification(
			parsed("item/agentMessage/delta", {
				threadId: "thread-1",
				turnId: "turn-2",
				itemId: "message-1",
				delta: "working",
			}),
		);
		await tick();
		expect(elapsed()).toBe("3s");

		handlers.onNotification(
			parsed("turn/completed", {
				threadId: "thread-1",
				turn: {
					id: "turn-2",
					items: [],
					status: "completed",
					startedAt: 1_700_000_000,
					completedAt: 1_700_000_004,
					durationMs: 4000,
				},
			}),
		);
		await tick();
		vi.setSystemTime(new Date(1_700_000_010_000));
		responseTurn = "turn-3";
		beforeResponse = () => undefined;
		await session.sendMessage("again");
		await tick();
		expect(elapsed()).toBeUndefined();

		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: {
					id: "turn-3",
					items: [],
					status: "inProgress",
					startedAt: 1_700_000_010,
				},
			}),
		);
		await tick();
		expect(elapsed()).toBe("0 ms");
		session.stop();
	});
});

describe("thread header state", () => {
	afterEach(() => {
		cleanup();
	});

	function openTurnWithHandlers(flags: readonly string[]) {
		const { session, handlers } = sessionWithHandler();
		session.activeThreadId = "thread-1";
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					name: "hello",
					updatedAt: 1,
					status: { type: "active", activeFlags: [...flags] },
					turns: [],
				},
			}),
		);
		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		);
		return { session, handlers };
	}

	function openTurn(flags: readonly string[]) {
		return openTurnWithHandlers(flags).session;
	}

	function startCall(handlers: RpcHandlers, id: string) {
		handlers.onNotification(
			parsed("item/started", {
				threadId: "thread-1",
				turnId: "turn-2",
				startedAtMs: 1000,
				item: {
					id,
					type: "commandExecution",
					command: "pwd",
					cwd: "/work",
					commandActions: [],
					status: "inProgress",
				},
			}),
		);
	}

	test("keeps the open header and sidebar on the same delivered causes", () => {
		const { session, handlers } = connectedSession();
		session.threads = [threadSummary("active", ["waitingOnUserInput"])];
		handlers.onRequest(commandApproval("first", "cmd-1"));
		handlers.onRequest(commandApproval("second", "cmd-2"));
		const { container } = render(App, { props: { session } });
		for (const selector of [".thread-head", ".sidebar .thread"]) {
			const text = container.querySelector(selector)?.textContent;
			expect(text).toContain("needs approval");
			expect(text).toContain("2 more reasons");
		}
		session.stop();
	});

	test.each([
		["Review approval", commandApproval("approval", "cmd"), "ls"],
		[
			"Answer question",
			sandboxQuestion("question", "ask"),
			"How should commands in this thread run?",
		],
	] as const)(
		"opens %s without switching threads or replying",
		async (label, request, detail) => {
			const { session, handlers } = connectedSession();
			session.activeThreadId = "reading";
			if (request.method === "item/tool/requestUserInput") {
				handlers.onQuestion(request);
			} else {
				handlers.onRequest(request);
			}
			const select = vi.spyOn(session, "selectThread");
			render(App, { props: { session } });
			await fireEvent.click(screen.getByRole("button", { name: label }));
			expect(dialog().textContent).toContain(detail);
			expect(select).not.toHaveBeenCalled();
			expect(session.requests).toEqual([request]);
			await userEvent
				.setup()
				.click(within(dialog()).getByRole("button", { name: /Back/ }));
			expect(openDialogs()).toBe(0);
			expect(session.activeThreadId).toBe("reading");
			session.stop();
		},
	);

	function askApproval(handlers: RpcHandlers, threadId: string) {
		handlers.onRequest({
			id: "approval-1",
			method: "item/commandExecution/requestApproval",
			threadId,
			turnId: "turn-2",
			itemId: "call-1",
			title: "pwd",
			detail: "/work",
			reason: null,
		});
	}

	const liveRow = (container: HTMLElement) =>
		container.querySelector(".turn-outcome")?.textContent?.trim() ?? "";

	test("says the agent waits for this user until the answer is sent", async () => {
		const { session, handlers } = openTurnWithHandlers([]);
		const { container } = render(App, { props: { session } });
		startCall(handlers, "call-1");
		askApproval(handlers, "thread-1");
		await tick();
		expect(liveRow(container)).toContain("Waiting");
		expect(liveRow(container)).toContain("for your reply");
		expect(liveRow(container)).not.toContain("new output appears here");

		const [request] = session.requests;
		if (
			request === undefined ||
			request.method === "item/tool/requestUserInput"
		)
			throw new Error("no approval is open");
		session.respondApproval(request, "accept");
		await tick();
		expect(liveRow(container)).toBe("Working · new output appears here");
	});

	test("returns to Working once the question is dismissed and still open", async () => {
		const { session, handlers } = openTurnWithHandlers([]);
		const { container } = render(App, { props: { session } });
		handlers.onQuestion({
			id: "question-1",
			method: "item/tool/requestUserInput",
			threadId: "thread-1",
			turnId: "turn-2",
			itemId: "call-1",
			questions: [
				{
					id: "q1",
					header: "Target",
					question: "Which one?",
					options: [],
					isOther: true,
					multiSelect: false,
				},
			],
		});
		await tick();
		expect(liveRow(container)).toContain("for your reply");

		const [request] = session.requests;
		if (request?.method !== "item/tool/requestUserInput")
			throw new Error("no question is open");
		session.cancelQuestion(request);
		await tick();
		expect(session.requests).toHaveLength(1);
		expect(liveRow(container)).toBe("Working · new output appears here");
	});

	test("keeps Working while another call of the turn still runs", async () => {
		const { session, handlers } = openTurnWithHandlers([]);
		const { container } = render(App, { props: { session } });
		startCall(handlers, "call-1");
		startCall(handlers, "call-2");
		askApproval(handlers, "thread-1");
		await tick();
		expect(liveRow(container)).toBe("Working · new output appears here");
	});

	test.each([
		["another thread", "thread-other"],
		["a subagent", "child-1"],
	])("keeps Working for a request of %s", async (_, threadId) => {
		const { session, handlers } = openTurnWithHandlers([]);
		const { container } = render(App, { props: { session } });
		handlers.onNotification({
			type: "childSpawned",
			threadId: "thread-1",
			childId: "child-1",
		});
		askApproval(handlers, threadId);
		await tick();
		expect(liveRow(container)).toBe("Working · new output appears here");
	});

	test("shows Waiting while the open thread waits on an approval", () => {
		const { container } = render(App, {
			props: { session: openTurn(["waitingOnApproval"]) },
		});
		expect(container.querySelector(".thread-head")?.textContent).toContain(
			"Waiting",
		);
	});

	test("shows Waiting while the open thread waits on a user answer", () => {
		const { container } = render(App, {
			props: { session: openTurn(["waitingOnUserInput"]) },
		});
		expect(container.querySelector(".thread-head")?.textContent).toContain(
			"Waiting",
		);
	});

	test("shows Working while the open thread runs with no waiting flag", () => {
		const { container } = render(App, { props: { session: openTurn([]) } });
		const header = container.querySelector(".thread-head")?.textContent ?? "";
		expect(header).toContain("Working");
		expect(header).not.toContain("Waiting");
	});

	test("Status reveals the complete thread title when the heading is clamped", async () => {
		const { session } = sessionWithHandler();
		const title = "Wide task title ".repeat(7).trim();
		session.threads = [{ ...threadSummary("idle", []), title }];
		session.activeThreadId = "thread-1";
		const { container } = render(App, { props: { session } });
		await fireEvent.click(screen.getByText("Status", { selector: "summary" }));
		expect(container.querySelector("details[open]")?.textContent).toContain(
			title,
		);
	});

	test("the document title carries the state word", () => {
		const session = openTurn([]);
		render(App, { props: { session } });
		expect(document.title).toBe("dalgona · hello · Working");
	});

	test("the document title names Ready for an idle open thread", () => {
		const { session } = sessionWithHandler();
		session.threads = [threadSummary("idle", [])];
		session.activeThreadId = "thread-1";
		render(App, { props: { session } });
		expect(document.title).toBe("dalgona · hello · Ready");
	});

	test("the document title names Offline when the connection is down", () => {
		const { session } = sessionWithHandler();
		session.threads = [threadSummary("idle", [])];
		session.activeThreadId = "thread-1";
		session.connection = "disconnected";
		const { container } = render(App, { props: { session } });
		expect(document.title).toBe("dalgona · hello · Offline");
		expect(container.querySelector(".candy-word")?.textContent).toBe("Offline");
	});
});

describe("status announcement", () => {
	afterEach(() => {
		cleanup();
	});

	function announcement(container: HTMLElement): string | null {
		return (
			container.querySelector(".notices[role=status] .sr-only")?.textContent ??
			null
		);
	}

	test("the status region follows the open turn", async () => {
		const { session, handlers } = sessionWithHandler();
		session.activeThreadId = "thread-1";
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
			}),
		);
		const { container } = render(App, { props: { session } });
		await tick();
		expect(announcement(container)).toBe("");

		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		);
		await tick();
		expect(announcement(container)).toBe("Working");

		handlers.onNotification(
			parsed("turn/completed", {
				threadId: "thread-1",
				turn: {
					id: "turn-2",
					items: [],
					status: "completed",
					startedAt: 1_700_000_000,
					completedAt: 1_700_000_004,
					durationMs: 4000,
				},
			}),
		);
		await tick();
		expect(announcement(container)).toBe("Done");
	});

	test("the status region carries the session review note while the turn runs", async () => {
		const { session, handlers } = sessionWithHandler();
		session.activeThreadId = "thread-1";
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
			}),
		);
		const { container } = render(App, { props: { session } });
		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		);
		await tick();
		expect(announcement(container)).toBe("Working");

		session.reviewNote = "Flagged: removed code";
		await tick();
		expect(announcement(container)).toBe("Flagged: removed code");

		session.reviewNote = null;
		await tick();
		expect(announcement(container)).toBe("Working");
	});
});

describe("open thread hue", () => {
	afterEach(() => {
		cleanup();
	});

	function twoThreads(): Session {
		const { session } = sessionWithHandler();
		session.connection = "connected";
		session.threads = [
			{
				...threadSummary("idle", []),
				id: "thread-1",
				title: "first",
				preview: "first",
			},
			{
				...threadSummary("idle", []),
				id: "thread-2",
				title: "second",
				preview: "second",
			},
		];
		return session;
	}

	function rowHue(container: HTMLElement, title: string): string | null {
		for (const row of container.querySelectorAll("button.thread")) {
			if (row.querySelector(".title")?.textContent === title) {
				return row.querySelector(".hue-dot")?.getAttribute("data-hue") ?? null;
			}
		}
		throw new Error(`no thread row ${title}`);
	}

	function viewHue(container: HTMLElement, selector = "main"): string | null {
		const view = container.querySelector(selector);
		if (view === null) throw new Error(`no ${selector} in open view`);
		return view.closest("[data-hue]")?.getAttribute("data-hue") ?? null;
	}

	test("the open view and panel action follow the active thread hue", async () => {
		const session = twoThreads();
		const { container } = render(App, { props: { session } });
		const first = rowHue(container, "first");
		const second = rowHue(container, "second");
		expect(first).not.toBeNull();
		expect(second).not.toBeNull();
		expect(first).not.toBe(second);

		session.activeThreadId = "thread-1";
		await tick();
		expect(viewHue(container)).toBe(first);
		session.openPanel("model");
		await tick();
		expect(viewHue(container, "dialog[open] .point")).toBe(first);

		session.activeThreadId = "thread-2";
		await tick();
		expect(viewHue(container)).toBe(second);
		expect(viewHue(container, "dialog[open] .point")).toBe(second);
		session.stop();
	});

	test("a view with no thread open carries no hue", async () => {
		const session = twoThreads();
		const { container } = render(App, { props: { session } });
		expect(viewHue(container)).toBeNull();

		session.activeThreadId = "thread-1";
		await tick();
		expect(viewHue(container)).not.toBeNull();

		session.activeThreadId = null;
		await tick();
		expect(viewHue(container)).toBeNull();
	});
});

describe("file-change approval diff", () => {
	afterEach(() => {
		cleanup();
	});

	test("shows the diff of a live file-change approval before item/completed", async () => {
		const { session, handlers } = sessionWithHandler();
		session.activeThreadId = "thread-1";
		handlers.onNotification(
			parsed("item/fileChange/patchUpdated", {
				threadId: "thread-1",
				turnId: "turn-2",
				itemId: "fc-9",
				changes: [
					{
						path: "b.txt",
						kind: { type: "update" },
						diff: "--- a/b.txt\n+++ b/b.txt\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+gamma\n",
						additions: 1,
						deletions: 1,
					},
				],
			}),
		);
		handlers.onRequest({
			id: "req-9",
			method: "item/fileChange/requestApproval",
			threadId: "thread-1",
			turnId: "turn-2",
			itemId: "fc-9",
			title: "Apply file changes?",
			detail: "",
			reason: null,
		});
		render(App, { props: { session } });
		await tick();
		expect(
			screen.getByText(
				(_, element) =>
					element?.tagName === "INS" && element.textContent === "+gamma",
			),
		).toBeTruthy();
		expect(screen.getByText("b.txt")).toBeTruthy();
		session.stop();
	});

	test("keeps the pending approval's diff when another thread sends the same item", async () => {
		const { session, handlers } = sessionWithHandler();
		session.activeThreadId = "thread-1";
		handlers.onNotification(
			parsed("item/fileChange/patchUpdated", {
				threadId: "thread-1",
				turnId: "turn-2",
				itemId: "fc-9",
				changes: [
					{
						path: "b.txt",
						kind: { type: "update" },
						diff: "--- a/b.txt\n+++ b/b.txt\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+gamma\n",
						additions: 1,
						deletions: 1,
					},
				],
			}),
		);
		handlers.onRequest({
			id: "req-9",
			method: "item/fileChange/requestApproval",
			threadId: "thread-1",
			turnId: "turn-2",
			itemId: "fc-9",
			title: "Apply file changes?",
			detail: "",
			reason: null,
		});
		handlers.onNotification(
			parsed("item/fileChange/patchUpdated", {
				threadId: "thread-2",
				turnId: "turn-9",
				itemId: "fc-9",
				changes: [
					{
						path: "c.txt",
						kind: { type: "update" },
						diff: "--- a/c.txt\n+++ b/c.txt\n@@ -1 +1 @@\n-one\n+delta\n",
						additions: 1,
						deletions: 1,
					},
				],
			}),
		);
		render(App, { props: { session } });
		await tick();
		expect(
			screen.getByText(
				(_, element) =>
					element?.tagName === "INS" && element.textContent === "+gamma",
			),
		).toBeTruthy();
		expect(screen.queryByText("+delta")).toBeNull();
		session.stop();
	});
});
function commandApproval(id: string, itemId: string): ApprovalRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId,
		title: "Run command?",
		detail: "ls",
		reason: null,
	};
}

function fileApproval(id: string, itemId: string): ApprovalRequest {
	return {
		id,
		method: "item/fileChange/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId,
		title: "Apply file changes?",
		detail: "",
		reason: null,
	};
}

function sandboxQuestion(id: string, itemId: string) {
	return {
		id,
		method: "item/tool/requestUserInput",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId,
		questions: [
			{
				id: "sandbox",
				header: "Sandbox",
				question: "How should commands in this thread run?",
				isOther: false,
				multiSelect: false,
				options: [
					{
						label: "Accept",
						description: "Run without a sandbox.",
						preview: null,
					},
					{
						label: "Dangerously accept",
						description: "Run without a sandbox under approval mode auto.",
						preview: null,
					},
				],
			},
		],
	} satisfies QuestionRequest;
}

describe("request queue", () => {
	afterEach(() => {
		cleanup();
	});

	test("shows the oldest request and holds the next until it resolves", async () => {
		const { session, handlers } = sessionWithHandler();
		session.activeThreadId = "thread-1";
		handlers.onRequest(commandApproval("req-1", "cmd-1"));
		handlers.onRequest(fileApproval("req-2", "file-1"));
		render(App, { props: { session } });
		await tick();
		expect(
			screen.getByRole("heading", { name: "Run this command?" }),
		).toBeTruthy();
		expect(
			screen.queryByRole("heading", { name: "Apply these changes?" }),
		).toBeNull();
		expect(screen.getByText("Approval required · 1 of 2")).toBeTruthy();

		handlers.onNotification(
			parsed("serverRequest/resolved", {
				threadId: "thread-1",
				requestId: "req-1",
			}),
		);
		await tick();
		expect(
			screen.getByRole("heading", { name: "Apply these changes?" }),
		).toBeTruthy();
	});

	test("a sandbox choice waits behind an approval", async () => {
		const { session, handlers } = sessionWithHandler();
		session.activeThreadId = "thread-1";
		handlers.onRequest(fileApproval("req-1", "file-1"));
		handlers.onQuestion(sandboxQuestion("req-2", "sandbox-1"));
		render(App, { props: { session } });
		await tick();
		expect(
			screen.getByRole("heading", { name: "Apply these changes?" }),
		).toBeTruthy();
		expect(
			screen.queryByRole("heading", { name: "Answer this question" }),
		).toBeNull();

		handlers.onNotification(
			parsed("serverRequest/resolved", {
				threadId: "thread-1",
				requestId: "req-1",
			}),
		);
		await tick();
		expect(
			screen.getByRole("heading", { name: "Answer this question" }),
		).toBeTruthy();
	});
});

describe("keyboard paths", () => {
	afterEach(() => {
		cleanup();
		vi.restoreAllMocks();
	});

	test("reaches each control in order with Tab", async () => {
		const { session, handlers } = connectedSession();
		render(App, { props: { session } });
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
			}),
		);
		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		);
		handlers.onNotification(
			parsed("item/completed", {
				threadId: "thread-1",
				turnId: "turn-2",
				completedAtMs: 2,
				item: {
					type: "commandExecution",
					id: "run-1",
					command: "seq 3",
					aggregatedOutput: "1\n2\n3",
					status: "completed",
					exitCode: 0,
				},
			}),
		);
		handlers.onRequest(commandApproval("req-1", "cmd-1"));
		await tick();
		const newThread = within(
			screen.getByRole("complementary", { name: "Thread navigation" }),
		).getByRole("button", { name: "New thread" });
		const threadRow = within(
			screen.getByRole("navigation", { name: "Conversation threads" }),
		).getByRole("button", { name: /^Untitled thread\b/ });
		await fireEvent.scroll(stubTranscriptScroll());
		await tick();
		const user = userEvent.setup();
		const stops: HTMLElement[] = [];
		for (let index = 0; index < 40; index++) {
			await user.tab();
			if (document.activeElement instanceof HTMLElement) {
				stops.push(document.activeElement);
			}
		}
		const expected: readonly [string, (el: HTMLElement) => boolean][] = [
			["skip link", (el) => el.classList.contains("skip-link")],
			["New thread", (el) => el === newThread],
			["thread", (el) => el === threadRow],
			[
				"transcript",
				(el) =>
					el.closest("#transcript") !== null &&
					el.tagName === "BUTTON" &&
					!el.classList.contains("jump"),
			],
			["Jump to latest", (el) => el.classList.contains("jump")],
			[
				"Accept",
				(el) =>
					el.textContent?.trim() === "Accept" &&
					el.closest(".request-card") !== null,
			],
			["prompt", (el) => el.id === "prompt"],
			[
				"send",
				(el) =>
					el.closest(".composer") !== null &&
					el.getAttribute("type") === "submit",
			],
		];
		let cursor = -1;
		for (const [name, matches] of expected) {
			const index = stops.findIndex((el, at) => at > cursor && matches(el));
			expect(index, name).toBeGreaterThan(cursor);
			cursor = index;
		}
	});

	test("the skip link names the transcript and targets it", () => {
		const { session } = connectedSession();
		render(App, { props: { session } });
		const link = screen.getByRole("link", { name: /transcript/i });
		expect(link.classList.contains("skip-link")).toBe(true);
		expect(link.getAttribute("href")).toBe("#transcript");
		expect(document.getElementById("transcript")).not.toBeNull();
	});

	test("sends a message with Enter", () => {
		const { session } = connectedSession();
		const send = vi.spyOn(session, "sendMessage").mockResolvedValue(true);
		render(App, { props: { session } });
		typeInPrompt("ship it");
		fireEvent.keyDown(promptField(), { key: "Enter" });
		expect(send.mock.calls[0]?.[0]).toBe("ship it");
	});

	test("declining a foreground approval restores focus to Commands", async () => {
		const { session, handlers } = connectedSession();
		render(App, { props: { session } });
		const opener = screen.getByRole("button", { name: "Commands" });
		opener.focus();
		handlers.onRequest(commandApproval("req-1", "cmd-1"));
		await tick();
		expect(document.activeElement).toBe(
			screen.getByRole("heading", { name: "Run this command?" }),
		);
		await userEvent.setup().keyboard("n");
		await tick();
		expect(session.currentRequest).toBeNull();
		expect(document.activeElement).toBe(opener);
		session.stop();
	});

	test("declining queued approvals restores focus to Commands", async () => {
		const { session, handlers } = connectedSession();
		render(App, { props: { session } });
		const opener = screen.getByRole("button", { name: "Commands" });
		opener.focus();
		handlers.onRequest(commandApproval("req-1", "cmd-1"));
		handlers.onRequest(commandApproval("req-2", "cmd-2"));
		await tick();
		const user = userEvent.setup();
		await user.keyboard("n");
		expect(session.currentRequest?.id).toBe("req-2");
		await user.keyboard("n");
		await tick();
		expect(session.currentRequest).toBeNull();
		expect(document.activeElement).toBe(opener);
		session.stop();
	});

	test("accepts an approval with Tab and Enter", async () => {
		const { session, handlers } = connectedSession();
		const respond = vi.spyOn(session, "respondApproval").mockReturnValue(true);
		render(App, { props: { session } });
		const request = commandApproval("req-1", "cmd-1");
		handlers.onRequest(request);
		await tick();
		const user = userEvent.setup();
		for (let index = 0; index < 40; index++) {
			await user.tab();
			const el = document.activeElement;
			if (
				el instanceof HTMLElement &&
				el.textContent?.trim() === "Accept" &&
				el.closest(".request-card") !== null
			) {
				break;
			}
		}
		await user.keyboard("{Enter}");
		expect(respond).toHaveBeenCalledWith(request, "accept");
	});

	test("only the status band carries a moon mark before and after choosing a thread", async () => {
		const { session } = connectedSession();
		session.activeThreadId = null;
		render(App, { props: { session } });
		expect(document.querySelectorAll("img.mark")).toHaveLength(1);
		session.activeThreadId = "thread-1";
		await tick();
		expect(document.querySelectorAll("img.mark")).toHaveLength(1);
	});

	test.each([
		["/keys", "Keys"],
		["/keywords", "Prompt keywords"],
		["/help", "Keys"],
	] as const)("opens %s from the composer", (command, title) => {
		const { session } = connectedSession();
		render(App, { props: { session } });
		promptField().focus();
		typeInPrompt(command);
		fireEvent.keyDown(promptField(), { key: "Enter" });
		expect(dialog().querySelector(".panel-head h2")?.textContent?.trim()).toBe(
			title,
		);
	});

	test("opens and closes every panel from the keyboard", () => {
		const { session } = connectedSession();
		render(App, { props: { session } });
		fireEvent.keyDown(document.body, { key: "?" });
		expect(dialog().querySelectorAll("img.mark")).toHaveLength(0);
		expect(openDialogs()).toBe(1);
		fireEvent.keyDown(dialog(), { key: "Escape" });
		expect(openDialogs()).toBe(0);
		for (const command of slashCommands) {
			if (command.panel === null) continue;
			promptField().focus();
			typeInPrompt(`/${command.name}`);
			fireEvent.keyDown(promptField(), { key: "Enter" });
			expect(openDialogs(), command.name).toBe(1);
			expect(dialog().querySelectorAll("img.mark"), command.name).toHaveLength(
				0,
			);
			fireEvent.keyDown(dialog(), { key: "Escape" });
			expect(openDialogs(), command.name).toBe(0);
		}
	});

	test.each([
		{ connection: "connected", thread: "thread-1", running: true },
		{ connection: "connected", thread: null, running: false },
		{ connection: "disconnected", thread: "thread-1", running: false },
	] as const)(
		"/exit disconnects locally without a panel ($connection, thread=$thread, running=$running)",
		async ({ connection, thread, running }) => {
			const { session } = connectedSession();
			session.connection = connection;
			session.activeThreadId = thread;
			if (running) {
				session.transcript = {
					...session.transcript,
					turnStatus: "inProgress",
					turnId: "turn-1",
				};
			}
			vi.spyOn(window, "close").mockImplementation(() => {});
			const exit = vi.spyOn(session, "exit");
			render(App, { props: { session } });
			const field = screen.getByRole("textbox", {
				name: running ? "Message" : "Local command",
			});
			await userEvent.setup().type(field, "/exit{Enter}");
			if (running) {
				expect(localStorage.getItem("dalgona.draft:thread-1")).toBeNull();
			}
			expect(exit).toHaveBeenCalledOnce();
			expect(session.connection).toBe("disconnected");
			expect(session.activeThreadId).toBe(thread);
			expect(session.queuedFollowups).toEqual([]);
			expect(openDialogs()).toBe(0);
			session.stop();
		},
	);

	test.each(["answer", "search", "handoff"])(
		"keeps /exit literal in the %s field on Enter",
		async (mode) => {
			const { session, handlers } = connectedSession();
			vi.spyOn(window, "close").mockImplementation(() => {});
			render(App, { props: { session } });
			if (mode === "answer") {
				const request = sandboxQuestion("req-q", "sandbox-1");
				handlers.onQuestion({
					...request,
					questions: request.questions.map((q) => ({ ...q, options: [] })),
				});
			} else if (mode === "search") {
				await fireEvent.keyDown(window, { key: "f", ctrlKey: true });
			} else {
				session.openPanel("handoff");
			}
			await tick();
			const role = mode === "search" ? "searchbox" : "textbox";
			const field = screen.getByRole<HTMLInputElement | HTMLTextAreaElement>(
				role,
				{ name: /^(Sandbox|Search transcript|Next goal)/ },
			);
			await userEvent.setup().type(field, "/exit{Enter}");
			expect(session.connection).toBe("connected");
			expect(field.value).toBe(mode === "handoff" ? "/exit\n" : "/exit");
			session.stop();
		},
	);

	test.each(["title", "body", "shifted"])(
		"typing /exit from %s prevents browser find and disconnects",
		async (mode) => {
			const { session, handlers } = connectedSession();
			handlers.onRequest(commandApproval("req-1", "cmd-1"));
			vi.spyOn(window, "close").mockImplementation(() => {});
			render(App, { props: { session } });
			await tick();
			const title = screen.getByRole("heading", { name: "Run this command?" });
			const target = mode === "body" ? document.body : title;
			const slash = new KeyboardEvent("keydown", {
				key: "/",
				code: mode === "shifted" ? "Digit7" : "Slash",
				shiftKey: mode === "shifted",
				bubbles: true,
				cancelable: true,
			});
			target.dispatchEvent(slash);
			expect(slash.defaultPrevented).toBe(true);
			for (const key of ["e", "x", "i", "t", "Enter"]) {
				await fireEvent.keyDown(target, { key });
			}
			expect(session.connection).toBe("disconnected");
			session.stop();
		},
	);

	test.each(["approval", "panel"])(
		"/exit closes the client from %s and offers explicit reconnect",
		async (mode) => {
			const { session, handlers } = connectedSession();
			handlers.onRequest(commandApproval("req-1", "cmd-1"));
			const exit = vi.spyOn(session, "exit");
			const close = vi.spyOn(window, "close").mockImplementation(() => {});
			render(App, { props: { session } });
			const user = userEvent.setup();
			if (mode === "panel") {
				session.openPanel("keys");
				await tick();
				expect(openDialogs()).toBe(1);
				await user.keyboard("/exit{Enter}");
			} else {
				await user.type(promptField(), "/exit{Enter}");
			}
			expect(exit).toHaveBeenCalledOnce();
			expect(session.requests).toEqual([]);
			expect(session.connection).toBe("disconnected");
			expect(close).toHaveBeenCalledOnce();
			expect(openDialogs()).toBe(0);
			expect(screen.queryByRole("textbox")).toBeNull();
			await user.keyboard("{Control>}k{/Control}");
			expect(openDialogs()).toBe(0);
			const connect = vi.spyOn(session, "connect");
			await user.click(screen.getByRole("button", { name: "Reconnect" }));
			expect(connect).toHaveBeenCalledOnce();
			session.stop();
		},
	);

	test("the command palette can exit offline with no thread", async () => {
		const session = new Session(vi.fn());
		session.connection = "disconnected";
		vi.spyOn(window, "close").mockImplementation(() => {});
		const exit = vi.spyOn(session, "exit");
		render(App, { props: { session } });
		await fireEvent.keyDown(window, { key: "k", ctrlKey: true });
		const input = screen.getByRole("combobox", { name: "Command palette" });
		await fireEvent.input(input, { target: { value: "/exit" } });
		await fireEvent.pointerDown(screen.getByRole("option", { name: /exit/i }));
		expect(exit).toHaveBeenCalledOnce();
		expect(openDialogs()).toBe(0);
		session.stop();
	});

	test("opens the review with Ctrl+O and closes it with Escape", async () => {
		const { session, handlers } = connectedSession();
		render(App, { props: { session } });
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
			}),
		);
		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		);
		handlers.onNotification(
			parsed("item/completed", {
				threadId: "thread-1",
				turnId: "turn-2",
				completedAtMs: 2,
				item: {
					type: "commandExecution",
					id: "run-1",
					command: "seq 30",
					aggregatedOutput: "line 1\nline 2",
					status: "completed",
					exitCode: 0,
				},
			}),
		);
		await tick();
		promptField().focus();
		fireEvent.keyDown(promptField(), { key: "o", ctrlKey: true });
		expect(openDialogs()).toBe(1);
		expect(dialog().textContent).toContain("seq 30");
		fireEvent.keyDown(dialog(), { key: "Escape" });
		expect(openDialogs()).toBe(0);
	});
});

describe("point of regard and tab stops", () => {
	afterEach(() => {
		cleanup();
	});

	function sidebarStart(container: HTMLElement): HTMLElement {
		const button = container.querySelector<HTMLElement>(
			".sidebar header button",
		);
		if (button === null) throw new Error("no sidebar start button");
		return button;
	}

	function shownPoints(container: HTMLElement): HTMLElement[] {
		return [...container.querySelectorAll<HTMLElement>(".point")].filter(
			(element) => element.closest("dialog:not([open])") === null,
		);
	}

	function runningSession(): { session: Session; handlers: RpcHandlers } {
		const { session, handlers } = connectedSession();
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
			}),
		);
		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		);
		return { session, handlers };
	}

	describe("refused composer actions", () => {
		afterEach(() => localStorage.removeItem("dalgona.draft:thread-1"));

		test("a refused follow-up keeps the message and recovery copy", async () => {
			const { session } = runningSession();
			for (let i = 0; i < 32; i++) session.queueFollowup(`queued ${i}`);
			render(App, { props: { session } });
			const field = screen.getByRole("textbox", { name: "Message" });
			await fireEvent.input(field, { target: { value: "keep this" } });
			await fireEvent.keyDown(field, { key: "Enter", altKey: true });
			expect(screen.getByText(/Follow-up queue is full/)).toBeTruthy();
			expect(field).toHaveProperty("value", "keep this");
			expect(localStorage.getItem("dalgona.draft:thread-1")).toBe("keep this");
		});

		test.each(["Enter", "Tab", "option", "Steer"])(
			"busy clear via %s offers refusal actions and retains the draft",
			async (activation) => {
				const { session } = runningSession();
				render(App, { props: { session } });
				const field = screen.getByRole("textbox", { name: "Message" });
				await fireEvent.input(field, { target: { value: "/clear" } });
				if (activation === "option") {
					await fireEvent.pointerDown(
						screen.getByRole("option", { name: /\/clear/ }),
					);
				} else if (activation === "Steer") {
					await fireEvent.click(screen.getByRole("button", { name: "Steer" }));
				} else await fireEvent.keyDown(field, { key: activation });
				expect(field).toHaveProperty("value", "/clear");
				expect(session.panel).toBeNull();
				expect(
					screen.queryByText(/\/clear is unavailable while a turn is working/),
				).not.toBeNull();
				expect(
					session.notices.at(-1)?.actions?.map((action) => action.label),
				).toEqual(["Interrupt", "Close"]);
			},
		);
	});

	test("exactly one point per view", async () => {
		const empty = sessionWithHandler();
		empty.session.connection = "connected";
		const emptyView = render(App, { props: { session: empty.session } });
		await tick();
		const emptyPoints = shownPoints(emptyView.container);
		expect(emptyPoints).toHaveLength(1);
		expect(emptyPoints[0]?.textContent?.trim()).toBe("Start thread");
		expect(emptyPoints[0]?.closest(".empty-state")).not.toBeNull();
		expect(sidebarStart(emptyView.container).classList.contains("point")).toBe(
			false,
		);
		empty.session.stop();

		const idle = connectedSession();
		const idleView = render(App, { props: { session: idle.session } });
		await tick();
		const idlePoints = shownPoints(idleView.container);
		expect(idlePoints).toHaveLength(1);
		expect(idlePoints[0]?.closest(".composer")).not.toBeNull();
		expect(idlePoints[0]?.getAttribute("type")).toBe("submit");
		expect(sidebarStart(idleView.container).classList.contains("point")).toBe(
			false,
		);

		const running = runningSession();
		const runningView = render(App, { props: { session: running.session } });
		await tick();
		const runningPoints = shownPoints(runningView.container);
		expect(runningPoints).toHaveLength(1);
		expect(runningPoints[0]?.classList.contains("live")).toBe(true);
		expect(runningPoints[0]?.closest(".thread-head")).not.toBeNull();
		expect(
			sidebarStart(runningView.container).classList.contains("point"),
		).toBe(false);

		const deciding = connectedSession();
		deciding.handlers.onRequest(commandApproval("req-1", "cmd-1"));
		const decidingView = render(App, { props: { session: deciding.session } });
		await tick();
		const decidingPoints = shownPoints(decidingView.container);
		expect(decidingPoints).toHaveLength(1);
		expect(decidingPoints[0]?.textContent?.trim()).toBe("Accept");
		expect(decidingPoints[0]?.closest(".request-card")).not.toBeNull();
		expect(
			sidebarStart(decidingView.container).classList.contains("point"),
		).toBe(false);
	});

	test.each(["empty", "idle", "running"] as const)(
		"an open panel holds the only point in the %s view",
		async (view) => {
			const made =
				view === "empty"
					? sessionWithHandler()
					: view === "idle"
						? connectedSession()
						: runningSession();
			made.session.connection = "connected";
			render(App, { props: { session: made.session } });
			made.session.openPanel("model");
			await tick();
			const points = shownPoints(document.body);
			expect(points).toHaveLength(1);
			expect(points[0]?.closest("dialog[open]")).not.toBeNull();
			made.session.closePanel();
			await tick();
			const after = shownPoints(document.body);
			expect(after).toHaveLength(1);
			expect(after[0]?.closest("dialog")).toBeNull();
			made.session.stop();
		},
	);

	test("no scroll box takes a tab stop", async () => {
		const { session, handlers } = runningSession();
		session.threads = Array.from({ length: 40 }, (_, index) => ({
			...threadSummary("idle", []),
			id: `thread-${index + 1}`,
			title: `thread ${index + 1}`,
			preview: `thread ${index + 1}`,
		}));
		for (const at of [1, 2, 3, 4, 5]) {
			handlers.onNotification(
				parsed("item/completed", {
					threadId: "thread-1",
					turnId: "turn-2",
					completedAtMs: at,
					item: {
						type: "commandExecution",
						id: `run-${at}`,
						command: `seq ${at}`,
						aggregatedOutput: Array.from(
							{ length: 12 },
							(_, line) => `line ${line + 1}`,
						).join("\n"),
						status: "completed",
						exitCode: 0,
					},
				}),
			);
		}
		handlers.onRequest({
			...commandApproval("req-1", "cmd-1"),
			detail:
				"git log --oneline --decorate --graph --all --stat --summary --follow",
		});
		const { container } = render(App, { props: { session } });
		await tick();
		const stops: HTMLElement[] = [];
		const user = userEvent.setup();
		if (document.activeElement instanceof HTMLElement) {
			document.activeElement.blur();
		}
		for (let attempt = 0; attempt < 200; attempt++) {
			await user.tab();
			const active = document.activeElement;
			if (!(active instanceof HTMLElement) || active === document.body) break;
			if (stops.length > 0 && active === stops[0]) break;
			stops.push(active);
		}
		expect(stops.length).toBeGreaterThan(0);
		const stopSelector = "a[href], button, input, select, textarea, summary";
		const boxes = [
			container.querySelector("nav"),
			container.querySelector("#transcript"),
			...container.querySelectorAll('[role="region"], .dock'),
		];
		const threadButtons = [
			...container.querySelectorAll<HTMLElement>("nav button.thread"),
		];
		expect(threadButtons).toHaveLength(40);
		const reached = new Set(stops);
		for (const button of threadButtons) {
			expect(reached.has(button), button.textContent ?? "").toBe(true);
		}
		for (const stop of stops) {
			expect(stop.matches(stopSelector), stop.className).toBe(true);
			for (const box of boxes) {
				expect(stop === box).toBe(false);
			}
		}
	});
});

function connectedSession(): { session: Session; handlers: RpcHandlers } {
	const { session, handlers } = sessionWithHandler(pendingPort);
	session.connection = "connected";
	session.activeThreadId = "thread-1";
	session.threads = [threadSummary("idle", [])];
	return { session, handlers };
}

function promptField(): HTMLTextAreaElement {
	const field = document.getElementById("prompt");
	if (!(field instanceof HTMLTextAreaElement)) {
		throw new Error("no prompt field");
	}
	return field;
}

function typeInPrompt(text: string): void {
	const field = promptField();
	field.focus();
	fireEvent.input(field, { target: { value: text } });
}

function dialog(): HTMLDialogElement {
	const found = document.querySelector("dialog[open]");
	if (!(found instanceof HTMLDialogElement)) {
		throw new Error("no open dialog");
	}
	return found;
}

function openDialogs(): number {
	return document.querySelectorAll("dialog[open]").length;
}

function stubTranscriptScroll(): HTMLElement {
	const transcript = document.getElementById("transcript");
	if (transcript === null) throw new Error("transcript section missing");
	transcript.style.overflowY = "auto";
	Object.defineProperty(transcript, "scrollHeight", {
		configurable: true,
		value: 2000,
	});
	Object.defineProperty(transcript, "clientHeight", {
		configurable: true,
		value: 500,
	});
	Object.defineProperty(transcript, "scrollTop", {
		configurable: true,
		writable: true,
		value: 0,
	});
	Object.defineProperty(transcript, "scrollTo", {
		configurable: true,
		value: vi.fn(),
	});
	return transcript;
}

describe("return to reading", () => {
	afterEach(() => {
		cleanup();
		vi.unstubAllGlobals();
		localStorage.clear();
	});

	test.each(["Back", "Escape", "Accept"])(
		"%s restores the detached parent and its file hunk",
		async (action) => {
			vi.stubGlobal("matchMedia", (media: string) => ({
				media,
				matches: false,
				addEventListener: () => undefined,
				removeEventListener: () => undefined,
			}));
			const respond = vi.fn<RpcPort["respond"]>(() => true);
			const { session, handlers } = sessionWithHandler(() => ({
				...pendingPort(),
				respond,
			}));
			session.connection = "connected";
			session.activeThreadId = "thread-1";
			session.threads = Array.from({ length: 10 }, (_, index) => ({
				...threadSummary("idle", []),
				id: `thread-${index + 1}`,
				title: `Reader ${index + 1}`,
			}));
			session.knownChildren = { "thread-1": ["thread-2"] };
			session.transcript = {
				...session.transcript,
				threadId: "thread-1",
				childThreadIds: ["thread-2"],
				items: [
					{
						kind: "agentMessage",
						id: "line",
						text: "Read this sentence.",
						complete: true,
					},
					{
						kind: "fileChange",
						id: "edit",
						turnId: "turn-1",
						status: "completed",
						review: null,
						changes: [
							{
								path: "src/a.ts",
								kind: "update",
								diffOmitted: false,
								diff: "@@ -1 +1 @@\n-old\n+one\n@@ -9 +9 @@\n-old\n+two\n",
							},
						],
					},
				],
			};
			const select = vi.spyOn(session, "selectThread");
			render(App, { props: { session } });
			typeInPrompt("remember my draft");
			await tick();
			const field = promptField();
			field.setSelectionRange(2, 8, "backward");
			const viewport = stubTranscriptScroll();
			viewport.scrollTop = 300;
			const sentence = within(viewport).getAllByRole("listitem")[0];
			if (!sentence) throw new Error("missing sentence");
			let line = 320;
			vi.spyOn(sentence, "getBoundingClientRect").mockImplementation(
				() => new DOMRect(0, line - viewport.scrollTop, 300, 64),
			);
			await fireEvent.wheel(viewport, { deltaY: -90 });
			expect(
				screen.getByRole("button", { name: /Jump to latest/ }),
			).toBeTruthy();
			await fireEvent.click(screen.getByRole("button", { name: "Files · 1" }));
			const files = screen.getByRole("complementary", {
				name: "Changed files",
			});
			await fireEvent.click(
				within(files).getByRole("button", { name: "Next hunk" }),
			);
			const filter = within(files).getByRole("searchbox");
			await fireEvent.input(filter, { target: { value: "a.ts" } });
			filter.focus();
			handlers.onRequest({
				...commandApproval("child-request", "run"),
				threadId: "thread-2",
			});
			await tick();
			expect(document.activeElement).toBe(filter);
			expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
			await fireEvent.click(
				screen.getByRole("button", { name: "Hide sidebar" }),
			);
			await fireEvent.keyDown(filter, { key: "b", ctrlKey: true });
			await tick();
			const review = dialog();
			expect(review.textContent).toContain("Reader 2");
			expect(respond).not.toHaveBeenCalled();
			line += 75;
			field.setSelectionRange(0, 0);
			if (action === "Escape")
				await fireEvent.keyDown(review, { key: "Escape" });
			else
				await userEvent
					.setup()
					.click(within(review).getByRole("button", { name: action }));
			await tick();
			if (action === "Accept") {
				expect(respond).toHaveBeenCalledExactlyOnceWith("child-request", {
					decision: "accept",
				});
			} else {
				expect(respond).not.toHaveBeenCalled();
				expect(session.requests.map((entry) => entry.id)).toEqual([
					"child-request",
				]);
			}
			expect(openDialogs()).toBe(0);
			expect(select).not.toHaveBeenCalled();
			expect(session.activeThreadId).toBe("thread-1");
			expect(sentence.getBoundingClientRect().top).toBe(20);
			expect(field.value).toBe("remember my draft");
			expect([
				field.selectionStart,
				field.selectionEnd,
				field.selectionDirection,
			]).toEqual([2, 8, "backward"]);
			expect(files.textContent).toContain("Hunk 2 of 2");
			expect(document.activeElement).toBe(filter);
			expect(within(files).getByDisplayValue("a.ts")).toBe(filter);
			session.stop();
		},
	);

	test.each(["Threads", "Ctrl+B"])(
		"%s leaves a choice of waiting decisions open",
		async (action) => {
			vi.stubGlobal("matchMedia", (media: string) => ({
				media,
				matches: media.includes("max-width: 52rem"),
				addEventListener: () => undefined,
				removeEventListener: () => undefined,
			}));
			const { session, handlers } = connectedSession();
			session.threads = ["thread-1", "thread-2"].map((id) => ({
				...threadSummary("idle", []),
				id,
				title: id,
			}));
			for (const threadId of ["thread-1", "thread-2"])
				handlers.onRequest({
					...commandApproval(threadId, threadId),
					threadId,
				});
			render(App, { props: { session } });
			const threads = screen.getByRole("button", {
				name: "Threads · Waiting 2",
			});
			if (action === "Threads") await userEvent.setup().click(threads);
			else await fireEvent.keyDown(window, { key: "b", ctrlKey: true });
			await tick();
			expect(threads.getAttribute("aria-expanded")).toBe("true");
			expect(document.activeElement).toBe(
				within(
					screen.getByRole("dialog", { name: "Thread navigation" }),
				).getByText("Close", { selector: "button" }),
			);
			expect(
				screen.queryByRole("dialog", { name: "Review request" }),
			).toBeNull();
			const child = document.querySelector<HTMLElement>(
				'li[data-thread-id="thread-2"]',
			);
			if (!child) throw new Error("Missing waiting child");
			await fireEvent.click(
				within(child).getByRole("button", { name: /Review approval/ }),
			);
			session.knownChildren = { "thread-1": ["thread-2"] };
			await tick();
			expect(session.decisionHeads.map((head) => head.id)).toEqual([
				"thread-2",
			]);
			await fireEvent.click(
				within(dialog()).getByRole("button", { name: "Back" }),
			);
			await tick();
			expect(session.decisionHeads.map((head) => head.id)).toEqual([
				"thread-1",
			]);
			expect(document.querySelector(".dock .request-card")).not.toBeNull();
			session.stop();
		},
	);

	test("reviewing a string ID does not clear a numeric dock answer", async () => {
		const { session, handlers } = connectedSession();
		session.activeThreadId = "reading";
		handlers.onQuestion({
			...sandboxQuestion("7", "dock"),
			id: 7,
			threadId: "reading",
		});
		handlers.onQuestion(sandboxQuestion("7", "review"));
		render(App, { props: { session } });
		await fireEvent.click(screen.getByRole("radio", { name: /^Accept/ }));
		const open = screen
			.getAllByRole("button", { name: "Answer question" })
			.find(
				(button) =>
					button.closest("li")?.getAttribute("data-thread-id") === "thread-1",
			);
		if (!open) throw new Error("No review action for thread-1");
		await fireEvent.click(open);
		const review = within(dialog());
		await fireEvent.click(review.getByRole("radio", { name: /^Dangerously/ }));
		await fireEvent.click(
			review.getByRole("button", { name: "Back to reading" }),
		);
		expect(
			screen.getByRole("radio", { name: /^Accept/, checked: true }),
		).toBeTruthy();
		session.stop();
	});

	test("ending composition in Message does not reactivate approval shortcuts", async () => {
		const { session, handlers } = connectedSession();
		const respond = vi.spyOn(session, "respondApproval").mockReturnValue(true);
		handlers.onRequest(commandApproval("one", "command"));
		render(App, { props: { session } });
		await tick();
		expect(document.activeElement).toBe(
			screen.getByRole("heading", { name: "Run this command?" }),
		);
		const field = screen.getByRole("textbox", { name: "Message" });
		field.focus();
		await fireEvent.compositionStart(field);
		await fireEvent.compositionEnd(field);
		await fireEvent.keyDown(document.activeElement ?? document.body, {
			key: "y",
		});
		expect(respond).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(field);
		session.stop();
	});

	test.each(["Run this command?", "Answer this question"])(
		"resolving a composing dock question releases focus for %s",
		async (name) => {
			const { session, handlers } = connectedSession();
			const request = sandboxQuestion("question", "ask");
			handlers.onQuestion({
				...request,
				questions: request.questions.map((q) => ({ ...q, options: [] })),
			});
			render(App, { props: { session } });
			const field = screen.getByRole("textbox", { name: /^Sandbox/ });
			field.focus();
			await fireEvent.compositionStart(field);
			handlers.onNotification(
				parsed("serverRequest/resolved", {
					threadId: request.threadId,
					requestId: request.id,
				}),
			);
			if (name === "Run this command?") {
				handlers.onRequest(commandApproval("one", "command"));
			} else {
				handlers.onQuestion(sandboxQuestion("next", "choice"));
			}
			await tick();
			const title = screen.getByRole("heading", { name });
			await vi.waitFor(() => expect(document.activeElement).toBe(title));
			session.stop();
		},
	);

	test("a resolved review waits for the composing field to leave before focusing the outcome", async () => {
		const { session, handlers } = connectedSession();
		session.activeThreadId = "reading";
		const request = sandboxQuestion("question", "ask");
		handlers.onQuestion({
			...request,
			questions: request.questions.map((q) => ({ ...q, options: [] })),
		});
		render(App, { props: { session } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Answer question" }),
		);
		const review = within(dialog());
		const field = review.getByRole("textbox", { name: /^Sandbox/ });
		field.focus();
		await fireEvent.compositionStart(field);
		handlers.onNotification(
			parsed("serverRequest/resolved", {
				threadId: request.threadId,
				requestId: request.id,
			}),
		);
		await tick();
		await tick();
		const outcome = review.getByRole("heading", { name: "Already resolved" });
		expect(document.activeElement).not.toBe(outcome);
		await vi.waitFor(() => expect(document.activeElement).toBe(outcome));
		session.stop();
	});

	test("reviewed editors own Escape and held Escape cannot close review", async () => {
		const { session, handlers } = connectedSession();
		session.activeThreadId = "reading";
		const request = sandboxQuestion("question", "ask");
		const serverTime = Date.now();
		handlers.onQuestion({
			...request,
			serverTime,
			expiresAt: serverTime + 60_000,
			receivedAt: performance.now(),
			questions: request.questions.map((q) => ({
				...q,
				id: "q1",
				options: [],
				input: "text" as const,
				context: "",
				placeholder: "",
				min: undefined,
				max: undefined,
				default: { picks: [], text: "" },
			})),
		});
		render(App, { props: { session } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Answer question" }),
		);
		const review = within(dialog());
		const field = review.getByRole("textbox", { name: "Sandbox" });
		field.focus();
		await fireEvent.input(field, { target: { value: "keep this" } });
		await fireEvent.keyDown(field, { key: "Escape" });
		const heading = review.getByRole("heading", { name: "Sandbox" });
		expect(document.activeElement).toBe(heading);
		await fireEvent.keyDown(heading, { key: "Escape", repeat: true });
		expect(document.activeElement).toBe(heading);
		await fireEvent.click(review.getByRole("button", { name: "Review" }));
		await fireEvent.keyDown(review.getByRole("button", { name: "Submit" }), {
			key: "Escape",
		});
		expect(review.getByDisplayValue("keep this")).toBeTruthy();
		session.stop();
	});

	test("a held Dismiss cannot answer the next sibling question", async () => {
		const { session, handlers } = connectedSession();
		session.activeThreadId = "child";
		session.knownChildren = { "thread-1": ["child", "sibling"] };
		for (const threadId of ["child", "sibling"]) {
			const request = sandboxQuestion(threadId, threadId);
			handlers.onQuestion({
				...request,
				threadId,
				questions: request.questions.map((q) => ({ ...q, options: [] })),
			});
		}
		const dismiss = vi.spyOn(session, "cancelQuestion");
		render(App, { props: { session } });
		const user = userEvent.setup();
		const target = screen.getByRole("button", { name: "Dismiss" });
		await user.pointer({ target, keys: "[MouseLeft>]" });
		handlers.onNotification(
			parsed("serverRequest/resolved", {
				threadId: "child",
				requestId: "child",
			}),
		);
		await tick();
		expect(session.currentRequest?.id).toBe("sibling");
		await user.pointer({
			target: screen.getByRole("button", { name: "Dismiss" }),
			keys: "[/MouseLeft]",
		});
		expect(dismiss).not.toHaveBeenCalled();
		session.stop();
	});

	test("basic question edits survive entering review and returning to the dock", async () => {
		const { session, handlers } = connectedSession();
		const request = sandboxQuestion("question", "ask");
		handlers.onQuestion({
			...request,
			questions: request.questions.map((q) => ({ ...q, options: [] })),
		});
		render(App, { props: { session } });
		const field = screen.getByRole("textbox", { name: /^Sandbox/ });
		await fireEvent.input(field, { target: { value: "draft" } });
		await fireEvent.click(screen.getByRole("button", { name: "Hide sidebar" }));
		await fireEvent.keyDown(window, { key: "b", ctrlKey: true });
		await tick();
		const review = dialog();
		await fireEvent.input(within(review).getByDisplayValue("draft"), {
			target: { value: "revised" },
		});
		await fireEvent.click(
			within(review).getByRole("button", { name: "Back to reading" }),
		);
		await tick();
		expect(screen.getByRole("textbox", { name: /^Sandbox/ })).toBe(
			screen.getByDisplayValue("revised"),
		);
		session.stop();
	});

	test("closed Threads names one waiting child and opens the only eligible decision", async () => {
		vi.stubGlobal("matchMedia", (media: string) => ({
			media,
			matches: media.includes("max-width: 52rem"),
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session, handlers } = connectedSession();
		session.knownChildren = { "thread-1": ["child"] };
		handlers.onRequest({
			...commandApproval("child-req", "child-run"),
			threadId: "child",
		});
		render(App, { props: { session } });
		const threads = screen.getByRole("button", { name: "Threads · Waiting 1" });
		await userEvent.setup().click(threads);
		expect(
			within(dialog()).getByRole("button", { name: "Accept" }),
		).toBeTruthy();
		await fireEvent.click(
			within(dialog()).getByRole("button", { name: "Back" }),
		);
		await tick();
		expect(document.activeElement).toBe(threads);
		expect(threads.getAttribute("aria-expanded")).toBe("false");
		expect(session.requests.map((entry) => entry.id)).toEqual(["child-req"]);
		await userEvent.setup().click(threads);
		await userEvent
			.setup()
			.click(within(dialog()).getByRole("button", { name: "Show threads" }));
		expect(
			screen.getByRole("dialog", { name: "Thread navigation" }),
		).toBeTruthy();
		expect(threads.getAttribute("aria-expanded")).toBe("true");
		expect(session.requests.map((entry) => entry.id)).toEqual(["child-req"]);
		session.stop();
	});

	function renderFileChanges(
		width: number,
		variant?: "collapsed" | "duplicate",
	) {
		vi.stubGlobal("matchMedia", (media: string) => ({
			media,
			matches:
				(width <= 70 && media.includes("max-width: 70rem")) ||
				(width <= 52 && media.includes("max-width: 52rem")),
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session, handlers } = connectedSession();
		session.transcript = {
			...session.transcript,
			threadId: "thread-1",
			items: ["first", "second"].map((turnId) => ({
				kind: "fileChange" as const,
				id: "edit",
				turnId,
				status: "completed",
				review: null,
				changes: [
					...(variant === "duplicate"
						? [
								{
									path: `${turnId}.ts`,
									kind: "update",
									diffOmitted: false,
									diff: "@@ -1 +1 @@\n-old\n+earlier\n",
								},
							]
						: []),
					{
						path: `${turnId}.ts`,
						kind: "update",
						diffOmitted: false,
						...(variant === "collapsed"
							? {
									astSummary: {
										path: `${turnId}.ts`,
										language: "typescript",
										changedLines: 44,
										collapseBody: true,
										symbols: [],
										importsAdded: ["fs"],
										importsRemoved: [],
										callsChanged: [],
									},
								}
							: {}),
						diff: "@@ -1 +1 @@\n-old\n+one\n@@ -9 +9 @@\n-old\n+two\n",
					},
				],
			})),
		};
		render(App, { props: { session } });
		return { session, handlers };
	}

	async function openFileSheet(
		width: number,
		variant?: "collapsed" | "duplicate",
	) {
		const app = renderFileChanges(width, variant);
		await fireEvent.click(screen.getByRole("button", { name: "Files · 2" }));
		return { ...app, sheet: dialog() };
	}

	test("Escape from Changed Files restores More at 768px", async () => {
		const { session } = renderFileChanges(48);
		const user = userEvent.setup();
		const more = screen.getByRole("button", { name: "More" });
		more.focus();
		await user.keyboard("{Enter}");
		await user.tab();
		await user.tab();
		await user.tab();
		const files = screen.getByRole("button", { name: "Files · 2" });
		expect(document.activeElement).toBe(files);
		await user.keyboard("{Enter}");
		vi.spyOn(files, "focus").mockImplementation(() => undefined);
		within(dialog()).getByRole("searchbox").focus();
		await user.keyboard("{Escape}");
		expect(document.activeElement).toBe(more);
		session.stop();
	});

	test.each([
		[48, "More"],
		[60, "Files · 2"],
		[80, "Files · 2"],
	] as const)(
		"Ctrl+Shift+D inside Changed Files at %irem returns focus to %s",
		async (width, name) => {
			const { session } = renderFileChanges(width);
			const target = screen.getByRole("button", { name });
			if (name === "More") {
				vi.spyOn(
					screen.getByRole("button", { name: "Files · 2" }),
					"focus",
				).mockImplementation(() => undefined);
			}
			const shortcut = { key: "D", ctrlKey: true, shiftKey: true };
			const message = screen.getByRole("textbox", { name: "Message" });
			message.focus();
			await fireEvent.keyDown(message, shortcut);
			await tick();
			const filter = screen.getByRole("searchbox", {
				name: "Filter changed files",
			});
			filter.focus();
			expect(document.activeElement).toBe(filter);

			await fireEvent.keyDown(filter, shortcut);
			await tick();
			expect(filter.isConnected).toBe(false);
			expect(document.activeElement).toBe(target);
			session.stop();
		},
	);

	test.each(["collapsed", "duplicate"] as const)(
		"Open source centers the selected raw hunk for a %s change",
		async (variant) => {
			const { session, sheet } = await openFileSheet(48, variant);
			await fireEvent.input(within(sheet).getByRole("searchbox"), {
				target: { value: "second" },
			});
			await fireEvent.click(
				within(sheet).getByRole("button", { name: "Next hunk" }),
			);
			const center = vi
				.spyOn(Element.prototype, "scrollIntoView")
				.mockImplementation(() => {});
			await userEvent
				.setup()
				.click(within(sheet).getByRole("button", { name: "Open source" }));
			await tick();
			const row = within(
				screen.getByRole("region", { name: "Transcript" }),
			).getAllByRole("listitem")[1];
			const hunk = row?.querySelector('details[open] [data-hunk="1"]');
			expect(hunk?.textContent).toContain("@@ -9 +9 @@");
			expect(
				center.mock.contexts[
					center.mock.calls.findIndex(
						([options]) =>
							typeof options === "object" && options.block === "center",
					)
				],
			).toBe(hunk);
			const file = hunk?.closest("details");
			if (!file) throw new Error("Missing source file");
			file.open = false;
			await fireEvent(file, new Event("toggle"));
			expect(file.querySelector("[data-hunk]")).toBeNull();
			await fireEvent.click(
				screen.getByRole("button", { name: "Back to changed files" }),
			);
			center.mockClear();
			await userEvent
				.setup()
				.click(within(sheet).getByRole("button", { name: "Open source" }));
			await tick();
			expect(file.open).toBe(true);
			expect(center.mock.contexts).toContain(
				file.querySelector('[data-hunk="1"]'),
			);
			session.stop();
		},
	);

	test("exit clears suspended Files navigation on reconnect", async () => {
		vi.spyOn(window, "close").mockImplementation(() => {});
		const { session, sheet } = await openFileSheet(48);
		const user = userEvent.setup();
		await user.type(within(sheet).getByRole("searchbox"), "second");
		await user.click(
			within(sheet).getByRole("button", { name: "Open source" }),
		);
		expect(
			screen.getByRole("button", { name: "Back to changed files" }),
		).toBeTruthy();
		await user.type(promptField(), "/exit{Enter}");
		await user.click(screen.getByRole("button", { name: "Reconnect" }));
		expect(
			screen.queryByRole("button", { name: "Back to changed files" }),
		).toBeNull();
		session.stop();
	});

	test.each([48, 60])(
		"Open source suspends the file sheet and restores its selected hunk at %irem",
		async (width) => {
			const { session, handlers, sheet } = await openFileSheet(width);
			const filter = within(sheet).getByRole("searchbox");
			await fireEvent.input(filter, { target: { value: "second" } });
			await fireEvent.click(
				within(sheet).getByRole("button", { name: "Next hunk" }),
			);
			const previous = session.transcript.items[1];
			if (previous?.kind !== "fileChange")
				throw new Error("Missing file change");
			session.transcript = {
				...session.transcript,
				items: [
					...session.transcript.items,
					{
						...previous,
						changes: previous.changes.map((change) => ({
							...change,
							diff: "@@ -1 +1 @@\n-old\n+newer\n",
						})),
					},
				],
			};
			await tick();
			const source = within(sheet).getByRole("button", { name: "Open source" });
			await userEvent.setup().click(source);
			expect(sheet.open).toBe(false);
			const transcript = screen.getByRole("region", { name: "Transcript" });
			expect(document.activeElement).toBe(
				within(transcript).getAllByRole("listitem")[1],
			);
			const selected = within(transcript).getByText("second.ts", {
				selector: "summary span",
			});
			expect(selected.closest("details")?.open).toBe(true);
			expect(selected.closest("details")?.textContent).toContain("+two");
			await fireEvent.click(
				screen.getByRole("button", { name: "Back to changed files" }),
			);
			await tick();
			expect(sheet.open).toBe(true);
			expect(document.activeElement).toBe(source);
			expect(within(sheet).getByDisplayValue("second")).toBe(filter);
			expect(sheet.textContent).toContain("Hunk 2 of 2");
			await userEvent.setup().click(source);
			handlers.onRequest(commandApproval("one", "command"));
			await tick();
			expect(document.activeElement).toBe(
				screen.getByRole("heading", { name: "Run this command?" }),
			);
			await userEvent.setup().keyboard(width === 48 ? "{Escape}" : "n");
			await tick();
			if (width === 48)
				await fireEvent.keyDown(document.activeElement ?? document.body, {
					key: "Escape",
					repeat: true,
				});
			expect(sheet.open).toBe(false);
			const files = screen.getByRole("button", { name: "Files · 2" });
			expect(files.getAttribute("aria-expanded")).toBe("false");
			await fireEvent.click(files);
			await tick();
			expect(sheet.open).toBe(true);
			expect(document.activeElement).toBe(source);
			expect(within(sheet).getByDisplayValue("second")).toBe(filter);
			expect(sheet.textContent).toContain("Hunk 2 of 2");
			session.transcript = {
				...session.transcript,
				items: session.transcript.items.filter((item) => item !== previous),
			};
			await tick();
			await userEvent.setup().click(source);
			expect(sheet.open).toBe(true);
			expect(
				within(sheet).getByText("Source unavailable for second.ts."),
			).toBeTruthy();
			await fireEvent.click(
				within(sheet).getByRole("button", { name: "View newer changes" }),
			);
			await userEvent
				.setup()
				.click(within(sheet).getByRole("button", { name: "Open source" }));
			expect(document.activeElement).toBe(
				within(transcript).getAllByRole("listitem")[1],
			);
			session.stop();
		},
	);

	test("dismissing a notice leaves the foreground approval focused", async () => {
		const { session, handlers } = connectedSession();
		session.notify("info", "Check your changes");
		render(App, { props: { session } });
		handlers.onRequest(commandApproval("one", "command"));
		await tick();
		const title = document.activeElement;
		expect(title?.closest(".request-card")).toBeTruthy();
		promptField().focus();
		expect(document.activeElement).toBe(promptField());
		await userEvent
			.setup()
			.click(screen.getByRole("button", { name: "Dismiss" }));
		await tick();
		expect(document.activeElement).toBe(title);
		expect(screen.queryByText("Check your changes")).toBeNull();
		session.stop();
	});

	test("Dismiss returns to the notice opener before falling back to Message or transcript", async () => {
		const { session } = connectedSession();
		render(App, { props: { session } });
		const opener = screen.getByRole("button", { name: "Commands" });
		opener.focus();
		for (const target of [
			opener,
			promptField(),
			document.getElementById("transcript"),
		]) {
			session.notify("info", "Check your changes");
			await tick();
			const dismiss = screen.getByRole("button", { name: "Dismiss" });
			dismiss.focus();
			if (target !== opener) opener.setAttribute("disabled", "");
			if (target?.id === "transcript") promptField().disabled = true;
			await fireEvent.click(dismiss);
			await tick();
			expect(screen.queryByText("Check your changes")).toBeNull();
			expect(document.activeElement).toBe(target);
		}
		session.stop();
	});
});

describe("dock height", () => {
	afterEach(() => {
		Reflect.deleteProperty(HTMLElement.prototype, "clientHeight");
		cleanup();
	});

	test("publishes the dock's height so Jump to latest sits above it", async () => {
		Object.defineProperty(HTMLElement.prototype, "clientHeight", {
			configurable: true,
			get(this: HTMLElement) {
				return this.classList.contains("dock") ? 240 : 0;
			},
		});
		const dial = (_url: string, _handlers: RpcHandlers): RpcPort => idlePort();
		render(App, { props: { session: new Session(dial) } });
		await tick();
		const shell = document.querySelector<HTMLElement>(".shell");
		expect(shell?.style.getPropertyValue("--dock-height")).toBe("240px");
	});
});

describe("page live regions", () => {
	afterEach(() => {
		cleanup();
	});

	const liveSelector =
		"[role=alert], [role=status], [role=log], [role=timer], [aria-live]:not([aria-live=off]), output";
	const composerSelector = '[aria-label="Message composer"]';

	function liveNodes(): HTMLElement[] {
		return [...document.querySelectorAll<HTMLElement>(liveSelector)];
	}

	function pageRegions(): HTMLElement[] {
		return liveNodes().filter(
			(node) =>
				node.closest("dialog") === null &&
				node.closest(composerSelector) === null,
		);
	}

	function spokenPanelNodes(): HTMLElement[] {
		return liveNodes().filter(
			(node) => node.closest("dialog") !== null && node.textContent !== "",
		);
	}

	function panelRegions(): (string | null)[][] {
		return spokenPanelNodes().map((node) => [
			node.getAttribute("role"),
			node.textContent,
		]);
	}

	function requireMountedBefore(mounted: ReadonlySet<HTMLElement>): void {
		const spoken = spokenPanelNodes();
		expect(spoken.length).toBeGreaterThan(0);
		for (const node of spoken) expect(mounted.has(node)).toBe(true);
	}

	function requireNoticeRegionsOnly(): HTMLElement[] {
		const page = pageRegions();
		expect(page.map((node) => node.getAttribute("role"))).toEqual([
			"alert",
			"status",
		]);
		expect(page.every((node) => node.classList.contains("notices"))).toBe(true);
		return page;
	}

	test("expanded commands and Full text announce copy results only on the active surface", async () => {
		const { session } = connectedSession();
		session.transcript = {
			...session.transcript,
			threadId: "thread-1",
			items: ["pwd", "date"].map((command) => ({
				id: command,
				turnId: "turn",
				kind: "commandExecution" as const,
				command,
				status: "completed",
				output: "",
				exitCode: 0,
				durationMs: null,
			})),
		};
		const copy = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValueOnce(undefined)
			.mockRejectedValue(new Error("blocked"));
		try {
			render(App, { props: { session } });
			const status = requireNoticeRegionsOnly()[1];
			const transcript = screen.getByRole("region", { name: "Transcript" });
			const rows = within(transcript).getAllByRole("listitem");
			for (const row of rows) {
				await fireEvent.click(
					within(row).getByRole("button", { expanded: false }),
				);
			}
			expect(requireNoticeRegionsOnly()[1]).toBe(status);
			const [first, second] = rows;
			if (!first || !second) throw new Error("Missing command rows");
			const copyButton = { name: "Copy command" };
			await fireEvent.click(within(first).getByRole("button", copyButton));
			expect(first.textContent).toContain("Command copied");
			expect(status?.textContent).toContain("Command copied");
			await fireEvent.click(
				within(second).getByRole("button", { name: "Open full text" }),
			);
			const review = screen.getByRole("dialog", { name: "Full text" });
			const reviewStatus = within(review).getByRole("status");
			expect(reviewStatus.textContent).toBe("");
			const pageText = status?.textContent;
			await fireEvent.click(within(review).getByRole("button", copyButton));
			expect(copy.mock.calls).toEqual([["pwd"], ["date"]]);
			expect(review.textContent).toContain(
				"Select the command to copy it manually.",
			);
			expect(reviewStatus.textContent).toBe(
				"Unable to copy. Select the command to copy it manually.",
			);
			expect(review.querySelectorAll(liveSelector)).toHaveLength(1);
			expect(status?.textContent).toBe(pageText);
			await fireEvent.click(
				within(review).getByRole("button", { name: "Close" }),
			);
			await fireEvent.click(within(second).getByRole("button", copyButton));
			expect(copy.mock.calls).toEqual([["pwd"], ["date"], ["date"]]);
			expect(second.textContent).toContain(
				"Select the command to copy it manually.",
			);
			expect(status?.textContent).toContain(
				"Select the command to copy it manually.",
			);
			expect(review.querySelector(liveSelector)).toBeNull();
			expect(requireNoticeRegionsOnly()[1]).toBe(status);
		} finally {
			copy.mockRestore();
			session.stop();
		}
	});

	test("the page has one status region and one alert region while a panel and the composer show their own errors", async () => {
		const { session } = connectedSession();
		vi.spyOn(session, "compactThread").mockRejectedValue(
			new Error("compact refused"),
		);
		render(App, { props: { session } });
		await tick();
		const mounted = new Set(liveNodes());
		fireEvent.keyDown(promptField(), { key: "Enter" });
		await tick();
		session.openPanel("compact");
		await tick();
		fireEvent.click(screen.getByRole("button", { name: "Compact" }));
		await screen.findByText("compact refused");
		expect(screen.getByText("Enter a message before sending.")).toBeTruthy();

		const page = requireNoticeRegionsOnly();
		expect(page[0]?.querySelectorAll(".notice")).toHaveLength(0);
		expect(session.notices).toHaveLength(0);
		expect(panelRegions()).toEqual([["alert", "compact refused"]]);
		requireMountedBefore(mounted);

		const composer = liveNodes().filter(
			(node) => node.closest(composerSelector) !== null,
		);
		expect(
			composer.map((node) => [node.getAttribute("role"), node.textContent]),
		).toEqual([
			["alert", "Enter a message before sending."],
			["status", ""],
		]);
		expect(promptField().getAttribute("aria-describedby")).toContain(
			"composer-error",
		);

		const transcript = document.getElementById("transcript");
		expect(transcript).not.toBeNull();
		expect(transcript?.matches(liveSelector)).toBe(false);
		expect(transcript?.querySelector(liveSelector)).toBeNull();
		session.stop();
	});

	test("an unresolved model mention shows one thread notice", async () => {
		const { session, handlers } = connectedSession();
		session.activeThreadId = "thread-1";
		render(App, { props: { session } });
		const message = "@local/missing is not in the model catalog";
		handlers.onNotification(
			parsed("warning", { threadId: "thread-1", message }),
		);
		await tick();
		expect(
			[...document.querySelectorAll(".notice")].filter((node) =>
				node.textContent?.includes(message),
			),
		).toHaveLength(1);
		session.stop();
	});

	test("a question card speaks its sent status through the notice status region and keeps only its field alerts", async () => {
		const { session, handlers } = connectedSession();
		handlers.onQuestion(sandboxQuestion("req-q", "sandbox-1"));
		render(App, { props: { session } });
		await tick();
		fireEvent.click(screen.getByRole("radio", { name: /^Accept/ }));
		fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		await tick();

		const card = document.querySelector(".question-card");
		expect(card).not.toBeNull();
		expect(card?.querySelector(".sent")?.textContent).toBe(
			"Answer sent. Waiting for the question to close.",
		);
		const inCard = liveNodes().filter((node) => card?.contains(node));
		expect(inCard.length).toBeGreaterThan(0);
		expect(inCard.every((node) => node.getAttribute("role") === "alert")).toBe(
			true,
		);
		const page = pageRegions().filter((node) => !card?.contains(node));
		expect(page.map((node) => node.getAttribute("role"))).toEqual([
			"alert",
			"status",
		]);
		expect(page.every((node) => node.classList.contains("notices"))).toBe(true);
		expect(page[1]?.textContent).toContain(
			"Answer sent. Waiting for the question to close.",
		);
		session.stop();
	});

	const panelErrors: readonly {
		readonly kind: PanelKind;
		readonly turnId: string | null;
		readonly button: string | null;
		readonly shown: string;
	}[] = [
		{
			kind: "clear",
			turnId: null,
			button: "Clear context",
			shown: "no call in this test",
		},
		{
			kind: "compact",
			turnId: null,
			button: "Compact",
			shown: "no call in this test",
		},
		{ kind: "fork", turnId: null, button: null, shown: "no call in this test" },
		{ kind: "tree", turnId: null, button: null, shown: "no call in this test" },
		{
			kind: "rewind",
			turnId: "turn-1",
			button: null,
			shown: "no call in this test",
		},
		{
			kind: "advisor",
			turnId: null,
			button: "Turn advisor on",
			shown: "no call in this test",
		},
		{
			kind: "review",
			turnId: null,
			button: "Start review",
			shown: "no call in this test",
		},
		{
			kind: "resume",
			turnId: null,
			button: null,
			shown: "Unable to list threads: no call in this test",
		},
		{
			kind: "usage",
			turnId: null,
			button: null,
			shown: "no call in this test",
		},
		{
			kind: "flow",
			turnId: null,
			button: null,
			shown: "no call in this test",
		},
		{
			kind: "blame",
			turnId: null,
			button: null,
			shown: "no call in this test",
		},
		{
			kind: "agents",
			turnId: null,
			button: null,
			shown: "no call in this test",
		},
		{
			kind: "undo-files",
			turnId: null,
			button: null,
			shown: "Unable to preview file edits: no call in this test",
		},
		{
			kind: "bug",
			turnId: null,
			button: "Build redacted preview",
			shown: "no call in this test",
		},
		{
			kind: "handoff",
			turnId: null,
			button: "Create handoff thread",
			shown: "no call in this test",
		},
		{
			kind: "mcp",
			turnId: null,
			button: null,
			shown: "no call in this test",
		},
	];

	test("the preset panel shows its own error as an alert in its dialog and adds no notice", async () => {
		const { session } = connectedSession();
		const list = vi
			.spyOn(session, "listPresets")
			.mockRejectedValueOnce(new Error("catalog offline"))
			.mockResolvedValueOnce({ active: "", presets: [] });
		vi.spyOn(session, "listDeciders").mockResolvedValue({
			selected: "",
			resolved: "",
			candidates: [],
		});
		for (let i = 1; i <= 5; i++) session.notify("info", `Update ${i}`);
		const notices = [...session.notices];
		render(App, { props: { session } });
		await tick();
		const mounted = new Set(liveNodes());
		session.openPanel("preset");
		await tick();
		const panel = within(dialog());
		const shown = "Unable to load presets: catalog offline.";
		expect(await panel.findByText(shown)).toBe(panel.getByRole("alert"));
		expect(panelRegions()).toEqual([["alert", shown]]);
		requireMountedBefore(mounted);
		requireNoticeRegionsOnly();
		expect(session.notices).toEqual(notices);
		await fireEvent.click(panel.getByRole("button", { name: "Try again" }));
		await panel.findByText(
			"No presets yet. Add a model preset in config.toml.",
		);
		expect(list).toHaveBeenCalledTimes(2);
		expect(panelRegions()).toEqual([]);
		expect(session.notices).toEqual(notices);
		session.stop();
	});

	test.each(panelErrors)(
		"the $kind panel shows its own error as an alert in its dialog and adds no notice",
		async ({ kind, turnId, button, shown }) => {
			const { session } = connectedSession();
			render(App, { props: { session } });
			await tick();
			const mounted = new Set(liveNodes());
			session.openPanel(kind, turnId);
			await tick();
			if (button !== null) {
				fireEvent.click(screen.getByRole("button", { name: button }));
			}
			await screen.findByText(shown);

			expect(panelRegions()).toEqual([["alert", shown]]);
			requireMountedBefore(mounted);
			expect(session.notices).toHaveLength(0);
			const page = requireNoticeRegionsOnly();
			expect(
				page.flatMap((node) => [...node.querySelectorAll(".notice")]),
			).toEqual([]);
			session.stop();
		},
	);

	test("the resume panel shows its search progress as status text in its dialog and adds no notice", async () => {
		const { session } = connectedSession();
		vi.spyOn(session, "listThreads").mockResolvedValue({
			threads: [],
			nextCursor: null,
		});
		vi.spyOn(session, "searchThreads").mockReturnValue(
			new Promise(() => undefined),
		);
		render(App, { props: { session } });
		await tick();
		session.openPanel("resume");
		await tick();
		const mounted = new Set(liveNodes());
		fireEvent.input(screen.getByLabelText("Filter threads"), {
			target: { value: "needle" },
		});
		await screen.findByText("Searching conversations…");

		expect(panelRegions()).toEqual([["status", "Searching conversations…"]]);
		requireMountedBefore(mounted);
		expect(session.notices).toHaveLength(0);
		requireNoticeRegionsOnly();
		session.stop();
	});

	test("the login panel keeps its alert region mounted before opening or switching flows", async () => {
		const { session } = connectedSession();
		vi.spyOn(session, "loadLoginProviders").mockResolvedValue(undefined);
		session.loginProviders = [
			{
				id: "openai",
				displayName: "OpenAI",
				signedIn: false,
				accountLabel: null,
				flows: ["apiKey", "manualCode"],
				unavailableReason: null,
			},
		];
		render(App, { props: { session } });
		await tick();
		const mounted = new Set(liveNodes());

		session.openPanel("login");
		await tick();
		await fireEvent.click(screen.getByLabelText(/openai/));
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		await screen.findByText("Enter the API key.");

		expect(panelRegions()).toEqual([["alert", "Enter the API key."]]);
		requireMountedBefore(mounted);
		expect(session.notices).toHaveLength(0);
		requireNoticeRegionsOnly();
		session.stop();
	});

	const failedSaves: readonly {
		readonly kind: PanelKind;
		readonly save: (session: Session) => Promise<boolean>;
		readonly notice: string;
	}[] = [
		{
			kind: "model",
			save: (session) => session.saveModel("local/x", null),
			notice: "Could not save: no call in this test.",
		},
		{
			kind: "settings",
			save: (session) =>
				session.saveSettings([{ keyPath: "theme", value: "dark" }]),
			notice: "Could not save settings: no call in this test.",
		},
	];

	test.each(failedSaves)(
		"a failed save in the $kind panel shows a notice",
		async ({ kind, save, notice }) => {
			const { session } = connectedSession();
			render(App, { props: { session } });
			await tick();
			session.openPanel(kind);
			await tick();
			expect(await save(session)).toBe(false);
			await tick();

			expect(session.notices.map((item) => item.text)).toEqual([notice]);
			const page = requireNoticeRegionsOnly();
			expect(page[0]?.textContent).toContain(notice);
			session.stop();
		},
	);
});

describe("collapsible sidebar, mobile drawer, and subagent attention bubbling", () => {
	const desktopWidth = window.innerWidth;

	afterEach(() => {
		cleanup();
		vi.unstubAllGlobals();
		window.innerWidth = desktopWidth;
	});

	test("Cmd/Ctrl+B collapses and restores the desktop sidebar", async () => {
		const { session } = connectedSession();
		const { container } = render(App, { props: { session } });
		const shell = container.querySelector(".shell");
		expect(shell?.classList.contains("sidebar-collapsed")).toBe(false);

		await fireEvent.keyDown(window, { key: "b", ctrlKey: true });
		await tick();
		expect(shell?.classList.contains("sidebar-collapsed")).toBe(true);

		await fireEvent.keyDown(window, { key: "b", metaKey: true });
		await tick();
		expect(shell?.classList.contains("sidebar-collapsed")).toBe(false);
		session.stop();
	});

	test("keeps compact notice actions in More and only live text in the dock", async () => {
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: query === "(max-width: 52rem)",
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session } = connectedSession();
		const { container } = render(App, { props: { session } });
		const dock = container.querySelector(".dock");
		const alert = dock?.querySelector(".notices[role=alert]");
		const status = dock?.querySelector(".notices[role=status]");
		const retry = vi.fn();
		session.notices = [
			{ id: 1, tone: "info", text: "Online.", actions: [] },
			{
				id: 2,
				tone: "error",
				text: "Save failed.",
				actions: [{ label: "Try again", run: retry }],
			},
		];
		await tick();
		expect(alert?.textContent).toContain("Save failed.");
		expect(status?.textContent).toContain("Online.");
		expect(
			dock?.querySelector(".notice:not(.sr-only), .notice button"),
		).toBeNull();
		const more = screen.getByRole("button", { name: "More" });
		const actions = document.getElementById(
			more.getAttribute("popovertarget") ?? "",
		);
		if (!actions) throw new Error("Missing More popover");
		expect(actions.querySelector(".notice p")?.textContent).toBe(
			"Save failed.",
		);
		await fireEvent.click(within(actions).getByText("Try again"));
		expect(retry).toHaveBeenCalledOnce();
		const [dismiss] = within(actions).getAllByText("Dismiss");
		if (!dismiss) throw new Error("Missing error dismissal");
		await fireEvent.click(dismiss);
		await vi.waitFor(() =>
			expect(alert?.textContent).not.toContain("Save failed."),
		);
		expect(actions.textContent).toContain("Online.");
		expect(dock?.querySelector(".notices[role=alert]")).toBe(alert);
		expect(dock?.querySelector(".notices[role=status]")).toBe(status);
		session.stop();
	});

	test("keeps compact focus controls inside More and out of reading flow", async () => {
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: query === "(max-width: 52rem)",
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session } = connectedSession();
		const { container } = render(App, { props: { session } });
		const more = screen.getByRole("button", { name: "More" });
		const actions = document.getElementById(
			more.getAttribute("popovertarget") ?? "",
		);
		if (!actions) throw new Error("Missing More popover");
		expect(
			within(actions).getByRole("button", { name: "Focus & comfort" }),
		).toBeDefined();
		const docks = [...container.querySelectorAll(".focus-dock")];
		expect(docks).toHaveLength(1);
		expect(actions.contains(docks[0] ?? null)).toBe(true);
		expect(container.querySelector("main > .focus-dock")).toBeNull();
		session.stop();
	});

	test("keeps compact agent activity and parent navigation inside More", async () => {
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: query === "(max-width: 52rem)",
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session } = connectedSession();
		session.threads = [
			...session.threads,
			{ ...threadSummary("idle", []), id: "root", title: "Root" },
			{ ...threadSummary("active", []), id: "worker", title: "Worker" },
		];
		session.knownChildren = { root: ["thread-1"], "thread-1": ["worker"] };
		session.transcript = { ...session.transcript, childThreadIds: ["worker"] };
		const { container } = render(App, { props: { session } });
		const more = screen.getByRole("button", { name: "More" });
		const actions = document.getElementById(
			more.getAttribute("popovertarget") ?? "",
		);
		expect(actions?.textContent).toContain("Back to Root");
		expect(actions?.textContent).toContain("1 working");
		expect(container.querySelector(".dock .subagent-dock")).toBeNull();
		expect(container.querySelector(".workspace > .parent-bar")).toBeNull();
		session.stop();
	});

	test("toggles a slide-over drawer on narrow viewports and closes on Escape or thread select", async () => {
		window.innerWidth = 375;
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: query.includes("max-width: 52rem"),
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session } = connectedSession();
		const select = vi
			.spyOn(session, "selectThread")
			.mockResolvedValue(undefined);
		const { container } = render(App, { props: { session } });
		const shell = container.querySelector(".shell");
		const toggle = screen.getByRole("button", { name: "Threads · Waiting 0" });
		expect(shell?.classList.contains("drawer-open")).toBe(false);
		expect(toggle.getAttribute("aria-expanded")).toBe("false");

		await fireEvent.click(toggle);
		await tick();
		expect(shell?.classList.contains("drawer-open")).toBe(true);
		expect(toggle.getAttribute("aria-expanded")).toBe("true");
		expect(document.activeElement).toBe(
			screen.getByRole("button", { name: "Close" }),
		);
		expect(container.querySelector("main")?.hasAttribute("inert")).toBe(true);
		expect(container.querySelector(".skip-link")?.hasAttribute("inert")).toBe(
			true,
		);

		await fireEvent.keyDown(window, { key: "Escape" });
		await tick();
		expect(shell?.classList.contains("drawer-open")).toBe(false);
		expect(document.activeElement).toBe(toggle);
		expect(container.querySelector("main")?.hasAttribute("inert")).toBe(false);

		await fireEvent.click(toggle);
		await tick();
		await fireEvent.click(
			container.querySelector("nav button.thread") as HTMLElement,
		);
		await tick();
		expect(select).toHaveBeenCalledWith("thread-1");
		expect(document.activeElement).toBe(promptField());
		expect(shell?.classList.contains("drawer-open")).toBe(false);
		session.stop();
	});

	test("bubbles subagent waiting attention to its root thread in the sidebar", async () => {
		const { session, handlers } = connectedSession();
		session.threads = [
			{
				...threadSummary("idle", []),
				id: "root-1",
				title: "Root thread",
			},
		];
		session.knownChildren = { "root-1": ["child-1"] };
		handlers.onRequest({
			...commandApproval("req-child", "cmd-child"),
			threadId: "child-1",
		});
		render(App, { props: { session } });
		await tick();
		const row = within(
			screen.getByRole("navigation", { name: "Conversation threads" }),
		).getByRole("button", { name: /Root thread.*Subagent waiting/ });
		expect(row.textContent).toContain("Root thread");
		expect(row.textContent).toContain("Subagent waiting");
		expect(row.hasAttribute("data-attention")).toBe(false);
		expect(screen.getByRole("button", { name: "Waiting 1" })).toBeTruthy();
		const review = screen.getByRole("button", { name: "Review approval" });
		expect(review.closest("li")?.getAttribute("data-thread-id")).toBe(
			"child-1",
		);
		expect(review.closest("li")?.textContent).toContain("needs approval");
		session.stop();
	});

	test("Cmd/Ctrl+K toggles the global command palette and executes commands and thread switches", async () => {
		const { session } = connectedSession();
		session.threads = [
			{ ...threadSummary("idle", []), id: "thread-1", title: "Current task" },
			{ ...threadSummary("idle", []), id: "thread-2", title: "Target task" },
		];
		const select = vi
			.spyOn(session, "selectThread")
			.mockResolvedValue(undefined);
		render(App, { props: { session } });

		await fireEvent.keyDown(window, { key: "k", ctrlKey: true });
		await tick();
		expect(openDialogs()).toBe(1);
		expect(dialog().querySelectorAll("img.mark")).toHaveLength(0);
		const input = screen.getByRole("combobox", { name: "Command palette" });
		await fireEvent.input(input, { target: { value: "target task" } });
		await tick();
		await fireEvent.keyDown(input, { key: "Enter" });
		await tick();

		expect(openDialogs()).toBe(0);
		expect(select).toHaveBeenCalledWith("thread-2");

		await fireEvent.keyDown(window, { key: "k", metaKey: true });
		await tick();
		expect(openDialogs()).toBe(1);
		await fireEvent.keyDown(window, { key: "k", metaKey: true });
		await tick();
		expect(openDialogs()).toBe(0);
		session.stop();
	});

	test("a palette command run from the app appears under Recent when the palette reopens", async () => {
		const { session } = connectedSession();
		render(App, { props: { session } });

		await fireEvent.keyDown(window, { key: "k", ctrlKey: true });
		await tick();
		const input = screen.getByRole("combobox", { name: "Command palette" });
		await fireEvent.input(input, { target: { value: "toggle sidebar" } });
		await tick();
		await fireEvent.keyDown(input, { key: "Enter" });
		await tick();
		expect(openDialogs()).toBe(0);

		await fireEvent.keyDown(window, { key: "k", ctrlKey: true });
		await tick();
		await fireEvent.input(
			screen.getByRole("combobox", { name: "Command palette" }),
			{ target: { value: "" } },
		);
		await tick();
		const recent = screen.getByRole("group", { name: "Recent" });
		expect(
			[...recent.querySelectorAll('[role="option"]')].map(
				(option) =>
					option.querySelector(".option-title")?.textContent?.trim() ?? "",
			),
		).toEqual(["Toggle sidebar"]);
		session.stop();
	});

	test("toggles the Changed Files drawer via header trigger and Cmd/Ctrl+Shift+D without adding live regions or extra points", async () => {
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: false,
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session, handlers } = connectedSession();
		render(App, { props: { session } });
		handlers.onNotification(
			parsed("thread/started", {
				thread: {
					id: "thread-1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
			}),
		);
		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-1", status: "inProgress", items: [] },
			}),
		);
		handlers.onNotification(
			parsed("item/completed", {
				threadId: "thread-1",
				turnId: "turn-1",
				completedAtMs: 10,
				item: {
					type: "fileChange",
					id: "fc-1",
					status: "completed",
					changes: [
						{
							path: "web/src/app.css",
							kind: { type: "update" },
							diff: "@@ -1 +1 @@\n-old\n+new\n",
							additions: 1,
							deletions: 1,
						},
					],
				},
			}),
		);
		handlers.onNotification(
			parsed("turn/completed", {
				threadId: "thread-1",
				turn: { id: "turn-1", status: "completed", items: [] },
			}),
		);
		await tick();

		const filesBtn = screen.getByRole("button", { name: "Files · 1" });
		expect(filesBtn.getAttribute("aria-expanded")).toBe("false");
		await fireEvent.click(filesBtn);
		await tick();
		expect(filesBtn.getAttribute("aria-expanded")).toBe("true");
		const drawer = screen.getByRole("complementary", {
			name: "Changed files",
		});
		expect(drawer.textContent).toContain("web/src/app.css");
		expect(
			drawer.querySelector(
				"[role=alert],[role=status],[role=log],[aria-live],output",
			),
		).toBeNull();
		expect(drawer.querySelector(".point")).toBeNull();
		await userEvent
			.setup()
			.click(within(drawer).getByRole("button", { name: "Open source" }));
		expect(
			screen.getByRole("button", { name: "Back to changed files" }),
		).toBeTruthy();

		await fireEvent.keyDown(window, {
			key: "D",
			ctrlKey: true,
			shiftKey: true,
		});
		await tick();
		expect(
			screen.queryByRole("complementary", { name: "Changed files" }),
		).toBeNull();
		expect(
			screen.queryByRole("button", { name: "Back to changed files" }),
		).toBeNull();
		session.stop();
	});

	test.each(["Escape", "Close"])(
		"More → Search transcript returns keyboard focus to More on %s",
		async (dismiss) => {
			const { session } = connectedSession();
			const user = userEvent.setup();
			render(App, { props: { session } });
			const more = screen.getByRole("button", { name: "More" });
			more.focus();
			await user.keyboard("{Enter}");
			await user.tab();
			const item = screen.getByRole("button", { name: "Search transcript" });
			expect(document.activeElement).toBe(item);
			await user.keyboard("{Enter}");
			vi.spyOn(item, "focus").mockImplementation(() => undefined);
			const search = screen.getByRole("searchbox", {
				name: "Search transcript",
			});
			expect(document.activeElement).toBe(search);

			if (dismiss === "Escape") {
				await user.keyboard("{Escape}");
			} else {
				await user.tab();
				expect(document.activeElement).toBe(
					within(screen.getByRole("search")).getByRole("button", {
						name: "Close",
					}),
				);
				await user.keyboard("{Enter}");
			}
			expect(search.isConnected).toBe(false);
			expect(document.activeElement).toBe(more);
			session.stop();
		},
	);

	test("Cmd/Ctrl+K Search transcript opens search and Escape restores focus to the prompt instead of the closed palette", async () => {
		const { session } = connectedSession();
		render(App, { props: { session } });

		await fireEvent.keyDown(window, { key: "k", ctrlKey: true });
		await tick();
		const paletteInput = screen.getByRole("combobox", {
			name: "Command palette",
		});
		await fireEvent.input(paletteInput, {
			target: { value: "Search transcript" },
		});
		await tick();
		await fireEvent.keyDown(paletteInput, { key: "Enter" });
		await tick();

		expect(openDialogs()).toBe(0);
		const searchInput = screen.getByRole("searchbox", {
			name: "Search transcript",
		});
		expect(document.activeElement).toBe(searchInput);

		await fireEvent.keyDown(searchInput, { key: "Escape" });
		await tick();
		expect(
			screen.queryByRole("searchbox", { name: "Search transcript" }),
		).toBeNull();
		expect(document.activeElement).toBe(promptField());
		session.stop();
	});

	test("Cmd/Ctrl+Shift+D requires an active thread, closes when thread clears, and restores focus when empty drawer closes", async () => {
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: false,
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const { session } = connectedSession();
		session.activeThreadId = null;
		render(App, { props: { session } });

		await fireEvent.keyDown(window, {
			key: "D",
			ctrlKey: true,
			shiftKey: true,
		});
		await tick();
		expect(
			screen.queryByRole("complementary", { name: "Changed files" }),
		).toBeNull();
		expect(screen.queryByRole("button", { name: /^Files/ })).toBeNull();

		session.activeThreadId = "thread-1";
		await tick();
		await fireEvent.keyDown(window, {
			key: "D",
			ctrlKey: true,
			shiftKey: true,
		});
		await tick();
		const drawer = screen.getByRole("complementary", {
			name: "Changed files",
		});
		const closeBtn = within(drawer).getByRole("button", { name: "Close" });
		closeBtn.focus();
		await fireEvent.click(closeBtn);
		await tick();
		await tick();
		expect(
			screen.queryByRole("complementary", { name: "Changed files" }),
		).toBeNull();
		expect(document.activeElement).toBe(promptField());

		await fireEvent.keyDown(window, {
			key: "D",
			ctrlKey: true,
			shiftKey: true,
		});
		await tick();
		expect(
			screen.getByRole("complementary", { name: "Changed files" }),
		).toBeTruthy();
		session.activeThreadId = null;
		await tick();
		expect(
			screen.queryByRole("complementary", { name: "Changed files" }),
		).toBeNull();
		session.stop();
	});
});

describe("settings trigger and shortcut", () => {
	afterEach(() => {
		cleanup();
		document.body.replaceChildren();
	});

	test("closing Settings reveals the pending foreground approval in the dock", async () => {
		const { session, handlers } = connectedSession();
		const { container } = render(App, { props: { session } });
		await fireEvent.click(screen.getByRole("button", { name: "Settings" }));
		const dialog = screen.getByRole("dialog");
		handlers.onRequest(commandApproval("one", "command"));
		await tick();
		expect(dialog.contains(document.activeElement)).toBe(true);
		expect(container.querySelector(".dock .request-card")).toBeNull();
		await fireEvent.keyDown(dialog, { key: "Escape" });
		await tick();
		expect(session.panel).toBeNull();
		expect(
			container.querySelector(".dock .request-card")?.textContent,
		).toContain("ls");
		session.stop();
	});

	test("header Settings button opens settings and Escape restores focus", async () => {
		const { session } = connectedSession();
		render(App, { props: { session } });
		const button = screen.getByRole("button", { name: "Settings" });
		button.focus();
		await fireEvent.click(button);
		await tick();
		expect(session.panel).toBe("settings");
		const dialog = document.querySelector<HTMLElement>("dialog[open]");
		expect(dialog?.textContent).toContain("/settings");
		await fireEvent.keyDown(dialog as HTMLElement, { key: "Escape" });
		await tick();
		expect(session.panel).toBeNull();
		expect(document.activeElement).toBe(button);
		session.stop();
	});

	test("Cmd/Ctrl+, opens and toggles the settings panel", async () => {
		const { session } = connectedSession();
		render(App, { props: { session } });

		await fireEvent.keyDown(window, { key: ",", ctrlKey: true });
		await tick();
		expect(session.panel).toBe("settings");

		await fireEvent.keyDown(window, { key: ",", ctrlKey: true });
		await tick();
		expect(session.panel).toBeNull();

		await fireEvent.keyDown(window, { key: ",", metaKey: true });
		await tick();
		expect(session.panel).toBe("settings");
		session.stop();
	});
});

describe("/run recipe wiring, fixed-slot dock capsule, and child back-bar", () => {
	afterEach(() => {
		cleanup();
		document.body.replaceChildren();
	});

	test("submits /run arguments to session.runRecipe when idle and refuses when busy", async () => {
		const { session, handlers } = connectedSession();
		session.threads = [threadSummary("idle", [])];
		session.activeThreadId = "thread-1";
		session.transcript = { ...session.transcript, threadId: "thread-1" };
		const runRecipe = vi.spyOn(session, "runRecipe").mockResolvedValue(true);

		render(App, { props: { session } });
		const input = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(input, {
			target: { value: "/run teamwork audit auth" },
		});
		await fireEvent.keyDown(input, { key: "Enter" });
		expect(runRecipe).toHaveBeenCalledExactlyOnceWith("teamwork", "audit auth");

		handlers.onNotification(
			parsed("turn/started", {
				threadId: "thread-1",
				turn: { id: "turn-9", status: "inProgress", items: [] },
			}),
		);
		await tick();
		expect(session.running).toBe(true);
		await fireEvent.input(input, {
			target: { value: "/run boost fix tests" },
		});
		await fireEvent.keyDown(input, { key: "Enter" });
		expect(runRecipe).toHaveBeenCalledTimes(1);
		expect(document.getElementById("composer-error")?.textContent).toContain(
			"/run is unavailable while a turn is working; wait for it to finish or interrupt it first",
		);
		session.stop();
	});

	test("catches rejected dalgona/recipe/run RPC without unhandled rejection and surfaces error notice", async () => {
		const unhandled: unknown[] = [];
		const onUnhandled = (reason: unknown) => {
			unhandled.push(reason);
		};
		process.on("unhandledRejection", onUnhandled);
		try {
			const { session } = sessionWithHandler(() => ({
				open: () => Promise.resolve(),
				call: (method) => {
					if (method === "dalgona/recipe/run") {
						return Promise.reject(new Error("recipe file missing"));
					}
					return new Promise(() => {});
				},
				notify: () => {},
				respond: () => true,
				close: () => {},
			}));
			session.connection = "connected";
			session.threads = [threadSummary("idle", [])];
			session.activeThreadId = "thread-1";
			session.transcript = { ...session.transcript, threadId: "thread-1" };

			render(App, { props: { session } });
			const input = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(input, {
				target: { value: "/run workflows/check.star audit" },
			});
			await fireEvent.keyDown(input, { key: "Enter" });

			await vi.waitFor(() => {
				expect(
					session.notices.some(
						(entry) =>
							entry.tone === "error" &&
							entry.text.includes("workflows/check.star") &&
							entry.text.includes("recipe file missing"),
					),
				).toBe(true);
			});
			expect(
				screen.getByText(/workflows\/check\.star.*recipe file missing/),
			).toBeTruthy();
			expect(unhandled).toEqual([]);
			session.stop();
		} finally {
			process.off("unhandledRejection", onUnhandled);
		}
	});

	test("renders parent-resolved Back to <parent> bar only on child threads and navigates back", async () => {
		const { session } = sessionWithHandler();
		session.connection = "connected";
		session.threads = [
			{
				...threadSummary("idle", []),
				id: "parent-1",
				title: "Auth refactor",
				preview: "Auth refactor",
			},
			{
				...threadSummary("active", []),
				id: "child-1",
				title: "Worker lane",
				preview: "Worker lane",
			},
		];
		session.knownChildren = { "parent-1": ["child-1"] };
		session.activeThreadId = "parent-1";
		const select = vi
			.spyOn(session, "selectThread")
			.mockResolvedValue(undefined);

		render(App, { props: { session } });
		expect(
			screen.queryByRole("navigation", { name: "Parent thread" }),
		).toBeNull();

		session.activeThreadId = "child-1";
		await tick();
		const nav = screen.getByRole("navigation", { name: "Parent thread" });
		const backBtn = within(nav).getByRole("button", {
			name: "Back to Auth refactor",
		});
		await fireEvent.click(backBtn);
		expect(select).toHaveBeenCalledExactlyOnceWith("parent-1");
		session.stop();
	});

	test("shows the Agents capsule only while subagents are active and opens the agents panel", async () => {
		const { session } = sessionWithHandler();
		session.connection = "connected";
		session.threads = [
			{
				...threadSummary("idle", []),
				id: "thread-1",
				title: "Root",
				preview: "Root",
			},
			{
				...threadSummary("active", []),
				id: "child-1",
				title: "Worker",
				preview: "Worker",
			},
		];
		session.activeThreadId = "thread-1";
		const openPanel = vi.spyOn(session, "openPanel");

		render(App, { props: { session } });
		await tick();
		expect(
			screen.queryByRole("button", {
				name: /Agents.*0 waiting.*0 working/,
			}),
		).toBeNull();

		session.transcript = {
			...session.transcript,
			childThreadIds: ["child-1"],
		};
		await tick();
		const capsule = screen.getByRole("button", {
			name: /Agents.*0 waiting.*1 working/,
		});
		expect(
			screen.getAllByRole("button", {
				name: /Agents.*0 waiting.*1 working/,
			}),
		).toHaveLength(1);
		expect(capsule.textContent).toContain("1 working");

		await fireEvent.click(capsule);
		expect(openPanel).toHaveBeenCalledWith("agents");
		expect(session.panel).toBe("agents");

		session.transcript = {
			...session.transcript,
			childThreadIds: [],
		};
		await tick();
		expect(screen.queryByRole("button", { name: /Agents/ })).toBeNull();
		session.stop();
	});
});
