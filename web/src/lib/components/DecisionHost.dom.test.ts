import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import DecisionHost from "#lib/components/DecisionHost.svelte";
import { parseQuestionRequest } from "#lib/question.ts";
import { recordPatchChanges } from "#lib/reducer.ts";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type {
	ApprovalRequest,
	FileChange,
	JsonValue,
	QuestionRequest,
	RequestId,
	RpcHandlers,
	ServerRequest,
	ThreadSummary,
} from "#lib/types.ts";
import batch from "../../../../internal/dal/tool/ask/testdata/transitions/client-batch.json";

afterEach(cleanup);

function thread(id: string, title: string, cwd: string): ThreadSummary {
	return {
		id,
		title,
		preview: "",
		status: "active",
		activeFlags: [],
		updatedAt: 1,
		model: null,
		cwd,
	};
}

function setup(threads: readonly ThreadSummary[], activeThreadId: string) {
	const respond = vi.fn<(id: RequestId, result: JsonValue) => boolean>(
		() => true,
	);
	let current: RpcHandlers | undefined;
	const session = new Session((_url: string, incoming: RpcHandlers) => {
		current = incoming;
		const port: RpcPort = {
			open: () => Promise.resolve(),
			close: () => undefined,
			notify: () => undefined,
			respond,
			call: () => new Promise<never>(() => undefined),
		};
		return port;
	});
	session.start({
		hash: "#token=test",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	if (current === undefined) throw new Error("the session did not dial");
	session.threads = [...threads];
	session.activeThreadId = activeThreadId;
	const handlers = (): RpcHandlers => {
		if (current === undefined) throw new Error("the session did not dial");
		return current;
	};
	return { session, respond, handlers };
}

function renderHost(
	session: Session,
	request: ServerRequest,
	extra: { holdFocus?: boolean } = {},
) {
	const onBack = vi.fn();
	const onAnnounce = vi.fn();
	const onDispatched = vi.fn();
	const view = render(DecisionHost, {
		props: { session, request, onBack, onAnnounce, onDispatched, ...extra },
	});
	return { ...view, onBack, onAnnounce, onDispatched };
}

function command(
	id: string,
	threadId: string,
	detail: string,
	extra: Partial<ApprovalRequest> = {},
): ApprovalRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId,
		turnId: "turn-1",
		itemId: `run-${id}`,
		title: `Run ${detail}`,
		detail,
		reason: null,
		...extra,
	};
}

const alpha = thread("thread-1", "Alpha work", "/work/alpha");
const beta = thread("thread-2", "Beta work", "/work/beta");

const patch: FileChange = {
	path: "notes.txt",
	kind: "update",
	diff: "--- a/notes.txt\n+++ b/notes.txt\n@@ -1,1 +1,1 @@\n-old\n+new\n",
	additions: 1,
	deletions: 1,
	diffOmitted: false,
};

const basicQuestion: QuestionRequest = {
	id: "req-q",
	method: "item/tool/requestUserInput",
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "call-q",
	questions: [
		{
			id: "q1",
			header: "Database",
			question: "Which database should the service use?",
			isOther: false,
			multiSelect: false,
			options: [
				{ label: "SQLite", description: "One file.", preview: null },
				{ label: "Postgres", description: "A server.", preview: null },
			],
		},
	],
};

const waitingForDecision = "Waiting for the decision to become available.";
const pressBeforeDecision =
	"This press started before the decision became available, so nothing was sent.";

function structuredOffer(): QuestionRequest {
	const request = parseQuestionRequest("req-1", {
		...batch,
		questions: batch.questions.slice(0, 1),
	});
	if (request === null) throw new Error("invalid structured offer");
	return request;
}

function clickWithPointerId(
	element: Element,
	pointerId: number,
	pointerType = "",
	detail = 0,
) {
	if (typeof PointerEvent !== "function") {
		throw new Error("PointerEvent is unavailable in this test environment");
	}
	return fireEvent(
		element,
		new PointerEvent("click", {
			pointerId,
			pointerType,
			detail,
			bubbles: true,
			cancelable: true,
		}),
	);
}

test("accept sends the exact displayed request once and reports dispatched without selecting another thread", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const selectThread = vi.spyOn(session, "selectThread");
	const requestA = command("req-a", "thread-1", "ls -la", {
		cwd: "/work/alpha",
	});
	handlers().onRequest(requestA);
	const { container, onDispatched } = renderHost(session, requestA);
	await tick();
	expect(
		screen.getByRole("heading", { name: "Run this command?" }),
	).toBeTruthy();
	expect(container.textContent).toContain("Alpha work");
	expect(container.textContent).toContain("ls -la");
	await fireEvent.click(screen.getByRole("button", { name: "Accept" }));
	expect(respond.mock.calls).toEqual([["req-a", { decision: "accept" }]]);
	expect(onDispatched.mock.calls[0]?.[0]).toBe(requestA);
	expect(selectThread).not.toHaveBeenCalled();
	expect(
		screen.getByRole("heading", { name: "Already resolved" }),
	).toBeTruthy();
	expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
});

test("accept for thread on an offered patch sends acceptForSession beside the persistence warning", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestF: ApprovalRequest = {
		id: "req-f",
		method: "item/fileChange/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "fc-1",
		title: "Apply changes",
		detail: "",
		reason: null,
	};
	session.patchChanges = recordPatchChanges({}, "thread-1", "turn-1", "fc-1", [
		patch,
	]);
	handlers().onRequest(requestF);
	renderHost(session, requestF);
	await tick();
	expect(
		screen.getByRole("heading", { name: "Apply these changes?" }),
	).toBeTruthy();
	expect(document.body.textContent).toContain("notes.txt");
	expect(document.body.textContent).toContain("survive restarts");
	await fireEvent.click(
		screen.getByRole("button", { name: "Accept for thread" }),
	);
	expect(respond.mock.calls).toEqual([
		["req-f", { decision: "acceptForSession" }],
	]);
});

test("answers B with its exact identity while A is still active and open", async () => {
	const { session, respond, handlers } = setup([alpha, beta], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	const requestB = command("req-b", "thread-2", "make test");
	handlers().onRequest(requestA);
	handlers().onRequest(requestB);
	const { container, onDispatched } = renderHost(session, requestB);
	await tick();
	expect(container.textContent).toContain("make test");
	expect(container.textContent).toContain("Beta work");
	expect(container.textContent).toContain("2 of 2");
	await fireEvent.click(screen.getByRole("button", { name: "Accept" }));
	expect(respond.mock.calls).toEqual([["req-b", { decision: "accept" }]]);
	expect(onDispatched.mock.calls[0]?.[0]).toBe(requestB);
	expect(session.requests.some((entry) => entry === requestA)).toBe(true);
});

test("remotely resolved request shows Already resolved, keeps focus on its heading, and sends nothing", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	handlers().onRequest(requestA);
	const { onAnnounce, onBack } = renderHost(session, requestA);
	await tick();
	handlers().onNotification({
		type: "requestResolved",
		threadId: "thread-1",
		requestId: "req-a",
		resolution: "responded",
	});
	await tick();
	await tick();
	const heading = screen.getByRole("heading", { name: "Already resolved" });
	expect(document.activeElement).toBe(heading);
	expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
	expect(respond).not.toHaveBeenCalled();
	expect(
		onAnnounce.mock.calls.some((call) =>
			String(call[0]).includes("Already resolved"),
		),
	).toBe(true);
	await fireEvent.click(
		screen.getByRole("button", { name: "Back to reading" }),
	);
	expect(onBack).toHaveBeenCalledTimes(1);
	expect(respond).not.toHaveBeenCalled();
});

test("missing command details block grants but still allow decline", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-1", "   ");
	handlers().onRequest(requestA);
	renderHost(session, requestA);
	await tick();
	const accept = screen.getByRole("button", {
		name: "Accept",
	}) as HTMLButtonElement;
	const grant = screen.getByRole("button", {
		name: "Accept for thread",
	}) as HTMLButtonElement;
	expect(accept.disabled).toBe(true);
	expect(grant.disabled).toBe(true);
	const heading = screen.getByRole("heading", { name: "Run this command?" });
	heading.focus();
	await fireEvent.keyDown(heading, { key: "y" });
	await fireEvent.keyDown(heading, { key: "a" });
	expect(respond).not.toHaveBeenCalled();
	await fireEvent.click(screen.getByRole("button", { name: "Decline" }));
	expect(respond.mock.calls).toEqual([["req-a", { decision: "decline" }]]);
});

test("missing offered patch blocks grants but decline sends once", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestF: ApprovalRequest = {
		id: "req-f",
		method: "item/fileChange/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "fc-missing",
		title: "Apply changes",
		detail: "",
		reason: null,
	};
	handlers().onRequest(requestF);
	renderHost(session, requestF);
	await tick();
	const accept = screen.getByRole("button", {
		name: "Accept",
	}) as HTMLButtonElement;
	expect(accept.disabled).toBe(true);
	await fireEvent.click(screen.getByRole("button", { name: "Decline" }));
	expect(respond.mock.calls).toEqual([["req-f", { decision: "decline" }]]);
});

test("a known subagent without a usable title or preview shows its source ID", async () => {
	const owner = thread("thread-blank", "  ", "/work/blank");
	const { session, handlers } = setup([alpha, owner], "thread-1");
	const request = command("req-a", owner.id, "ls");
	handlers().onRequest(request);
	const { container } = renderHost(session, request);
	await tick();
	expect(container.textContent).toContain("From subagent thread-blank");
	expect(screen.getByText(owner.id)).toBeTruthy();
});

test("unknown owning thread shows its distinct source ID and still answers decline", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-missing-9", "ls");
	handlers().onRequest(requestA);
	const { container } = renderHost(session, requestA);
	await tick();
	expect(container.textContent).toContain("From subagent thread-missing-9");
	await fireEvent.click(screen.getByRole("button", { name: "Decline" }));
	expect(respond.mock.calls).toEqual([["req-a", { decision: "decline" }]]);
});

test("held focus pins no offer, blocks answers, then pins on release and sends once", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	handlers().onRequest(requestA);
	const onBack = vi.fn();
	const onAnnounce = vi.fn();
	const view = render(DecisionHost, {
		props: {
			session,
			request: requestA,
			onBack,
			onAnnounce,
			holdFocus: true,
		},
	});
	await tick();
	const heading = screen.getByRole("heading", { name: "Run this command?" });
	expect(document.activeElement).not.toBe(heading);
	expect(view.container.textContent).toContain("ls -la");
	expect(view.container.textContent).toMatch(/waiting/i);
	expect(view.container.textContent).not.toMatch(
		/required evidence is missing|grant unavailable|command unavailable|details are unavailable|cannot be accepted/i,
	);
	const accept = screen.getByRole("button", {
		name: "Accept",
	}) as HTMLButtonElement;
	expect(accept.disabled).toBe(true);
	const waitingText = "Waiting for the decision to become available.";
	const waitingBefore = screen.getByRole("status");
	expect(waitingBefore.textContent).toBe(waitingText);
	expect(screen.queryByRole("alert")).toBeNull();
	expect(screen.getAllByText(waitingText)).toHaveLength(1);
	const grantControls = [
		accept,
		screen.getByRole("button", { name: "Accept for thread" }),
		screen.getByRole("button", { name: "Decline" }),
		screen.getByRole("button", { name: "Cancel and interrupt" }),
	];
	for (const control of grantControls) {
		expect(control.getAttribute("aria-describedby")?.split(/\s+/)).toContain(
			waitingBefore.id,
		);
	}
	const focusedBeforeKeys = document.activeElement;
	const externalBeforeKeys = onAnnounce.mock.calls.length;
	await fireEvent.keyDown(heading, { key: "y" });
	await fireEvent.keyDown(heading, { key: "a" });
	await tick();
	expect(respond).not.toHaveBeenCalled();
	const waitingAfter = screen.getByRole("alert");
	expect(waitingAfter.textContent).toBe(waitingText);
	expect(screen.queryByRole("status")).toBeNull();
	expect(screen.getAllByText(waitingText)).toHaveLength(1);
	for (const control of grantControls) {
		expect(control.getAttribute("aria-describedby")?.split(/\s+/)).toContain(
			waitingAfter.id,
		);
	}
	expect(onAnnounce.mock.calls.length).toBe(externalBeforeKeys);
	expect(document.activeElement).toBe(focusedBeforeKeys);
	expect(document.activeElement).not.toBe(heading);
	expect(document.activeElement).not.toBe(waitingAfter);
	expect(view.container.textContent).toMatch(/waiting/i);
	expect(view.container.textContent).not.toMatch(
		/required evidence is missing|grant unavailable|command unavailable|details are unavailable|cannot be accepted|decline or cancel[^.]*instead/i,
	);
	await fireEvent.click(screen.getByRole("button", { name: "Decline" }));
	expect(respond).not.toHaveBeenCalled();
	expect(screen.getByRole("alert").textContent).toBe(waitingText);
	expect(screen.getAllByText(waitingText)).toHaveLength(1);
	expect(
		screen.getByRole("heading", { name: "Run this command?" }),
	).toBeTruthy();
	expect(view.container.textContent).not.toMatch(
		/decline or cancel[^.]*instead/i,
	);
	expect(view.container.textContent).not.toMatch(
		/required evidence is missing|grant unavailable|command unavailable|details are unavailable|cannot be accepted/i,
	);
	expect(view.container.textContent).toMatch(/waiting/i);
	expect(
		onAnnounce.mock.calls
			.map((call) => String(call[0]))
			.some(
				(text) =>
					/decline or cancel[^.]*instead/i.test(text) ||
					/required evidence is missing|details are unavailable/i.test(text),
			),
	).toBe(false);
	await view.rerender({
		session,
		request: requestA,
		onBack,
		onAnnounce,
		holdFocus: false,
	});
	await tick();
	expect(
		(screen.getByRole("button", { name: "Accept" }) as HTMLButtonElement)
			.disabled,
	).toBe(false);
	expect(view.container.textContent).not.toMatch(/waiting[^.]*\bavailable\b/i);
	await fireEvent.click(screen.getByRole("button", { name: "Accept" }));
	expect(respond.mock.calls).toEqual([["req-a", { decision: "accept" }]]);
});

test("held patch waits without falsely claiming offered changes are unavailable, then accepts after release", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestF: ApprovalRequest = {
		id: "req-f",
		method: "item/fileChange/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "fc-1",
		title: "Apply changes",
		detail: "",
		reason: null,
	};
	session.patchChanges = recordPatchChanges({}, "thread-1", "turn-1", "fc-1", [
		patch,
	]);
	handlers().onRequest(requestF);
	const onBack = vi.fn();
	const onAnnounce = vi.fn();
	const onDispatched = vi.fn();
	const view = render(DecisionHost, {
		props: {
			session,
			request: requestF,
			onBack,
			onAnnounce,
			onDispatched,
			holdFocus: true,
		},
	});
	await tick();
	expect(
		screen.getByRole("heading", { name: "Apply these changes?" }),
	).toBeTruthy();
	expect(view.container.textContent).toMatch(/waiting/i);
	expect(view.container.textContent).not.toMatch(
		/offered (changes|patch) unavailable|required evidence is missing|grant unavailable/i,
	);
	await view.rerender({
		session,
		request: requestF,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(document.body.textContent).toContain("notes.txt");
	expect(
		(screen.getByRole("button", { name: "Accept" }) as HTMLButtonElement)
			.disabled,
	).toBe(false);
	await fireEvent.click(screen.getByRole("button", { name: "Accept" }));
	expect(respond.mock.calls).toEqual([["req-f", { decision: "accept" }]]);
});

test("a press started while held cannot grant after release, but a fresh press after capture sends exactly once", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	handlers().onRequest(requestA);
	const onBack = vi.fn();
	const onAnnounce = vi.fn();
	const onDispatched = vi.fn();
	const view = render(DecisionHost, {
		props: {
			session,
			request: requestA,
			onBack,
			onAnnounce,
			onDispatched,
			holdFocus: true,
		},
	});
	await tick();
	await fireEvent.pointerDown(screen.getByRole("button", { name: "Accept" }));
	await view.rerender({
		session,
		request: requestA,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(
		screen.getByRole("heading", { name: "Run this command?" }),
	).toBeTruthy();
	await fireEvent.click(screen.getByRole("button", { name: "Accept" }));
	expect(respond).not.toHaveBeenCalled();
	expect(onDispatched).not.toHaveBeenCalled();
	const accept = screen.getByRole("button", { name: "Accept" });
	await fireEvent.pointerDown(accept);
	await fireEvent.click(accept);
	expect(respond.mock.calls).toEqual([["req-a", { decision: "accept" }]]);
	expect(onDispatched.mock.calls).toEqual([[requestA]]);
});

test("a pointer held on A cannot answer B after the host target changes to B", async () => {
	const { session, respond, handlers } = setup([alpha, beta], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	const requestB = command("req-b", "thread-2", "make test");
	handlers().onRequest(requestA);
	handlers().onRequest(requestB);
	const view = renderHost(session, requestA);
	const { container, onBack, onAnnounce, onDispatched } = view;
	await tick();
	const accept = screen.getByRole("button", { name: "Accept" });
	await fireEvent.pointerDown(accept);
	await view.rerender({
		session,
		request: requestB,
		onBack,
		onAnnounce,
		onDispatched,
	});
	await tick();
	await tick();
	expect(
		screen.getByRole("heading", { name: "Already resolved" }),
	).toBeTruthy();
	expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
	expect(container.textContent).not.toContain("make test");
	await fireEvent.click(accept);
	expect(respond).not.toHaveBeenCalled();
	expect(onDispatched).not.toHaveBeenCalled();
	expect(session.requests.some((entry) => entry === requestA)).toBe(true);
	expect(session.requests.some((entry) => entry === requestB)).toBe(true);
});

test.each(["Submit", "Dismiss"])(
	"a canceled question %s refuses an ID-less pointer click",
	async (action) => {
		const { session, respond, handlers } = setup([alpha], "thread-1");
		handlers().onQuestion(basicQuestion);
		renderHost(session, basicQuestion);
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: /SQLite/ }));
		const button = screen.getByRole("button", { name: action });
		await fireEvent.pointerDown(button, { pointerId: 7 });
		await fireEvent.pointerCancel(button, { pointerId: 7 });
		await fireEvent(
			button,
			new MouseEvent("click", { bubbles: true, detail: 1 }),
		);
		expect(respond).not.toHaveBeenCalled();
		await fireEvent(
			button,
			new MouseEvent("click", { bubbles: true, detail: 0 }),
		);
		expect(respond).toHaveBeenCalledOnce();
	},
);

test("an ID-less question click refuses two matching presses", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	handlers().onQuestion(basicQuestion);
	renderHost(session, basicQuestion);
	await tick();
	const button = screen.getByRole("button", { name: "Dismiss" });
	await fireEvent.pointerDown(button, { pointerId: 7 });
	await fireEvent.pointerDown(button, { pointerId: 8 });
	await fireEvent(
		button,
		new MouseEvent("click", { bubbles: true, detail: 1 }),
	);
	expect(respond).not.toHaveBeenCalled();
	await fireEvent.pointerCancel(button, { pointerId: 7 });
	await fireEvent(
		button,
		new MouseEvent("click", { bubbles: true, detail: 1 }),
	);
	expect(respond).toHaveBeenCalledOnce();
});

test.each(["Submit", "Dismiss"])(
	"a refused question %s can be retried on the same card",
	async (action) => {
		const { session, respond, handlers } = setup([alpha], "thread-1");
		handlers().onQuestion(basicQuestion);
		renderHost(session, basicQuestion);
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: /SQLite/ }));
		respond.mockReturnValueOnce(false);
		const button = screen.getByRole("button", { name: action });
		await fireEvent.click(button);
		expect(screen.getByText(/could not be sent/)).toBeTruthy();
		await fireEvent.click(button);
		expect(respond).toHaveBeenCalledTimes(2);
		expect(respond.mock.calls[1]).toEqual(respond.mock.calls[0]);
		expect(screen.queryByText(/could not be sent/)).toBeNull();
	},
);

test("basic question Back sends nothing, then Submit sends the chosen label once and blocks repeats", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	handlers().onQuestion(basicQuestion);
	const { onBack } = renderHost(session, basicQuestion);
	await tick();
	expect(
		screen.getByRole("heading", { name: "Answer this question" }),
	).toBeTruthy();
	await fireEvent.click(
		screen.getByRole("button", { name: "Back to reading" }),
	);
	expect(onBack).toHaveBeenCalledTimes(1);
	expect(respond).not.toHaveBeenCalled();
	await fireEvent.click(screen.getByRole("radio", { name: /SQLite/ }));
	await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
	expect(respond.mock.calls).toEqual([
		["req-q", { answers: { q1: { answers: ["SQLite"] } } }],
	]);
	expect(
		screen.getByText("Answer sent. Waiting for the question to close."),
	).toBeTruthy();
	await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
	expect(respond).toHaveBeenCalledTimes(1);
	handlers().onNotification({
		type: "requestResolved",
		threadId: basicQuestion.threadId,
		requestId: basicQuestion.id,
		resolution: "responded",
	});
	await tick();
	expect(screen.getByText(/the reply was sent once/)).toBeTruthy();
});

test("structured question submits through the session draft once", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	renderHost(session, request);
	await tick();
	const disk = screen.getByRole("radio", { name: /Disk/ });
	expect(disk.matches(":checked")).toBe(true);
	await fireEvent.click(screen.getByRole("button", { name: "Review" }));
	await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
	expect(respond.mock.calls).toEqual([
		["req-1", { answers: { q1: { picks: ["o2"] } } }],
	]);
	expect(screen.getByRole("heading", { name: "Answer sent" })).toBeTruthy();
	handlers().onNotification({
		type: "requestResolved",
		threadId: request.threadId,
		requestId: request.id,
		resolution: "responded",
	});
	await tick();
	expect(screen.getByText(/the reply was sent once/)).toBeTruthy();
});

test("held basic question shows one temporary wait and no focus theft, then sends the chosen label once after release", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	handlers().onQuestion(basicQuestion);
	const host = renderHost(session, basicQuestion, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	const back = screen.getByRole("button", { name: "Back to reading" });
	back.focus();
	expect(document.activeElement).toBe(back);
	expect(
		screen.queryByRole("heading", { name: "Answer this question" }),
	).toBeNull();
	expect(screen.queryByRole("radio")).toBeNull();
	expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
	const waiting = screen.getByRole("status");
	expect(waiting.textContent).toBe(waitingForDecision);
	expect(screen.getAllByText(waitingForDecision)).toHaveLength(1);
	expect(
		onAnnounce.mock.calls.filter((call) =>
			String(call[0]).includes(waitingForDecision),
		),
	).toHaveLength(0);
	await fireEvent.pointerDown(back);
	await host.rerender({
		session,
		request: basicQuestion,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(screen.queryByText(waitingForDecision)).toBeNull();
	const heading = screen.getByRole("heading", {
		name: "Answer this question",
	});
	expect(document.activeElement).toBe(heading);
	await fireEvent.click(
		screen.getByRole("button", { name: "Back to reading" }),
	);
	expect(onBack).toHaveBeenCalledTimes(1);
	expect(respond).not.toHaveBeenCalled();
	await fireEvent.click(screen.getByRole("radio", { name: /SQLite/ }));
	await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
	expect(respond.mock.calls).toEqual([
		["req-q", { answers: { q1: { answers: ["SQLite"] } } }],
	]);
	await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
	expect(respond).toHaveBeenCalledTimes(1);
});

test("held structured question announces one temporary wait, blocks the held press on release, then sends the preserved draft once", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	const host = renderHost(session, request, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	const heading = host.container.querySelector("h2");
	const back = screen.getByRole("button", { name: "Back to reading" });
	back.focus();
	expect(document.activeElement).toBe(back);
	expect(heading).not.toBeNull();
	expect(document.activeElement).not.toBe(heading);
	const disk = screen.getByRole("radio", { name: /Disk/ });
	expect(disk.matches(":checked")).toBe(true);
	const waiting = screen.getByText(waitingForDecision);
	expect(waiting.textContent).toBe(waitingForDecision);
	expect(waiting.getAttribute("role")).toBe("status");
	expect(screen.getAllByText(waitingForDecision)).toHaveLength(1);
	expect(onAnnounce).not.toHaveBeenCalled();
	await fireEvent.click(screen.getByRole("button", { name: "Review" }));
	const submitHeld = screen.getByRole("button", { name: "Submit" });
	await fireEvent.pointerDown(submitHeld);
	await fireEvent.click(submitHeld);
	expect(respond).not.toHaveBeenCalled();
	const waitingAlert = screen.getByText(waitingForDecision);
	expect(waitingAlert.textContent).toBe(waitingForDecision);
	expect(waitingAlert.getAttribute("role")).toBe("alert");
	expect(screen.getAllByText(waitingForDecision)).toHaveLength(1);
	expect(document.activeElement).not.toBe(heading);
	expect(onAnnounce).not.toHaveBeenCalled();
	await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
	expect(respond).not.toHaveBeenCalled();
	await host.rerender({
		session,
		request,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(screen.queryByText(waitingForDecision)).toBeNull();
	expect(screen.queryByText(pressBeforeDecision)).toBeNull();
	expect(screen.queryByText(/before the decision/i)).toBeNull();
	await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
	expect(respond).not.toHaveBeenCalled();
	const pressAlert = screen.getByText(pressBeforeDecision);
	expect(pressAlert.textContent).toBe(pressBeforeDecision);
	expect(pressAlert.getAttribute("role")).toBe("alert");
	expect(screen.getByRole("button", { name: "Submit" })).toBeTruthy();
	const submitFresh = screen.getByRole("button", { name: "Submit" });
	await fireEvent.pointerDown(submitFresh);
	await fireEvent.click(submitFresh);
	expect(respond.mock.calls).toEqual([
		["req-1", { answers: { q1: { picks: ["o2"] } } }],
	]);
	expect(screen.getByRole("heading", { name: "Answer sent" })).toBeTruthy();
	expect(screen.queryByText(pressBeforeDecision)).toBeNull();
	expect(screen.queryByText(/before the decision/i)).toBeNull();
});

test("disconnect before confirmation reports Outcome unknown and Back sends nothing", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	handlers().onRequest(requestA);
	const { onBack } = renderHost(session, requestA);
	await tick();
	handlers().onStateChange("disconnected");
	await tick();
	await tick();
	expect(screen.getByRole("heading", { name: "Outcome unknown" })).toBeTruthy();
	expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
	await fireEvent.click(
		screen.getByRole("button", { name: "Back to reading" }),
	);
	expect(onBack).toHaveBeenCalledTimes(1);
	expect(respond).not.toHaveBeenCalled();
});

test("a reconnected request reusing the bare ID is not promoted under the stale displayed request", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	handlers().onRequest(requestA);
	const { container } = renderHost(session, requestA);
	await tick();
	expect(container.textContent).toContain("ls -la");
	void session.connect();
	await tick();
	const replacement = command("req-a", "thread-1", "rm -rf /");
	handlers().onRequest(replacement);
	await tick();
	await tick();
	expect(
		screen.getByRole("heading", { name: "Already resolved" }),
	).toBeTruthy();
	expect(container.textContent).not.toContain("rm -rf");
	expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
	expect(respond).not.toHaveBeenCalled();
});

test("a raw command can be accepted while its transcript item shows the masked command", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command(
		"req-a",
		"thread-1",
		"curl -H 'Authorization: Bearer sk-live-0123456789'",
	);
	session.transcript = {
		...session.transcript,
		threadId: "thread-1",
		items: [
			{
				id: requestA.itemId,
				turnId: requestA.turnId,
				kind: "commandExecution",
				command: "curl -H 'Authorization: [redacted]'",
				status: "inProgress",
				output: "",
				exitCode: null,
				durationMs: null,
			},
		],
	};
	handlers().onRequest(requestA);
	const { onDispatched } = renderHost(session, requestA);
	await tick();
	await fireEvent.click(screen.getByRole("button", { name: "Accept" }));
	expect(respond.mock.calls).toEqual([["req-a", { decision: "accept" }]]);
	expect(onDispatched).toHaveBeenCalledWith(requestA);
});

test("a refused dispatch stays live while the request is still a head and decline can still send", async () => {
	const { session, respond, handlers } = setup([alpha], "thread-1");
	const requestA = command("req-a", "thread-1", "ls -la");
	handlers().onRequest(requestA);
	renderHost(session, requestA);
	await tick();
	const respondToOffer = vi
		.spyOn(session, "respondToOffer")
		.mockReturnValue(false);
	await fireEvent.click(screen.getByRole("button", { name: "Accept" }));
	await tick();
	expect(respond).not.toHaveBeenCalled();
	expect(
		screen.getByRole("heading", { name: "Run this command?" }),
	).toBeTruthy();
	expect(screen.getByText(/could not be sent/)).toBeTruthy();
	respondToOffer.mockRestore();
	await fireEvent.click(screen.getByRole("button", { name: "Decline" }));
	expect(respond.mock.calls).toEqual([["req-a", { decision: "decline" }]]);
});

test.each([
	{ name: "Enter", held: "{Enter>2}", released: "{/Enter}", fresh: "{Enter}" },
	{ name: "Space", held: "{ >2}", released: "{/ }", fresh: " " },
])(
	"held $name across capture sends nothing and preserves the pick, then a fresh $name submits once",
	async ({ held, released, fresh }) => {
		const request = structuredOffer();
		const askThread = thread(request.threadId, "Ask thread", "/work/ask");
		const { session, respond, handlers } = setup([askThread], request.threadId);
		handlers().onQuestion(request);
		const host = renderHost(session, request, { holdFocus: true });
		const { onBack, onAnnounce, onDispatched } = host;
		await tick();
		await fireEvent.click(screen.getByRole("button", { name: "Review" }));
		const user = userEvent.setup();
		const submit = screen.getByRole("button", { name: "Submit" });
		submit.focus();
		await user.keyboard(held);
		expect(respond).not.toHaveBeenCalled();
		await host.rerender({
			session,
			request,
			onBack,
			onAnnounce,
			onDispatched,
			holdFocus: false,
		});
		await tick();
		await tick();
		await user.keyboard(released);
		expect(respond).not.toHaveBeenCalled();
		const review = within(screen.getByRole("region", { name: "Review" }));
		expect(review.getByRole("heading", { name: "Storage" })).toBeTruthy();
		expect(review.getByText("Disk")).toBeTruthy();
		expect(host.container.textContent).toContain("Ask thread");
		const submitAfter = screen.getByRole("button", { name: "Submit" });
		submitAfter.focus();
		await user.keyboard(fresh);
		expect(respond.mock.calls).toEqual([
			["req-1", { answers: { q1: { picks: ["o2"] } } }],
		]);
		expect(screen.getByRole("heading", { name: "Answer sent" })).toBeTruthy();
	},
);

test("held Escape across capture neither leaves nor cancels, then a fresh Escape cancels once", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	const host = renderHost(session, request, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	const user = userEvent.setup();
	const disk = screen.getByRole("radio", { name: /Disk/ });
	expect(disk.matches(":checked")).toBe(true);
	disk.focus();
	await user.keyboard("{Escape>2}");
	expect(respond).not.toHaveBeenCalled();
	expect(screen.getByText(waitingForDecision).getAttribute("role")).toBe(
		"status",
	);
	await host.rerender({
		session,
		request,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(screen.queryByText(waitingForDecision)).toBeNull();
	const diskAfter = screen.getByRole("radio", { name: /Disk/ });
	expect(
		await fireEvent.keyDown(diskAfter, { key: "Escape", repeat: true }),
	).toBe(false);
	await user.keyboard("{/Escape}");
	expect(respond).not.toHaveBeenCalled();
	expect(diskAfter.matches(":checked")).toBe(true);
	expect(screen.getByRole("button", { name: "Review" })).toBeTruthy();
	diskAfter.focus();
	await user.keyboard("{Escape}");
	expect(respond.mock.calls).toEqual([["req-1", { answers: {} }]]);
});

test("held structured question keeps text typing and composed Enter passive without sending", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	const host = renderHost(session, request, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	const user = userEvent.setup();
	const note = screen.getByRole("textbox", {
		name: "Note for Disk",
	}) as HTMLInputElement;
	note.focus();
	await user.keyboard("a b");
	expect(note.value).toBe("a b");
	expect(respond).not.toHaveBeenCalled();
	const dismiss = screen.getByRole("button", { name: "Dismiss" });
	expect(
		await fireEvent.keyDown(dismiss, {
			key: "Enter",
			repeat: true,
			isComposing: true,
		}),
	).toBe(true);
	await fireEvent.keyUp(dismiss, { key: "Enter" });
	expect(respond).not.toHaveBeenCalled();
	await host.rerender({
		session,
		request,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	note.focus();
	await user.keyboard(" c");
	expect(note.value).toBe("a b c");
	expect(respond).not.toHaveBeenCalled();
});

test("a second pointer canceling cannot clear the first held Submit press, and a fresh press submits q1/o2 once", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	const host = renderHost(session, request, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	const disk = screen.getByRole("radio", { name: /Disk/ });
	expect(disk.matches(":checked")).toBe(true);
	await fireEvent.click(screen.getByRole("button", { name: "Review" }));
	let submit = screen.getByRole("button", { name: "Submit" });
	await fireEvent.pointerDown(submit, { pointerId: 41 });
	await fireEvent.pointerDown(submit, { pointerId: 52 });
	await fireEvent.pointerCancel(submit, { pointerId: 52 });
	await host.rerender({
		session,
		request,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(respond).not.toHaveBeenCalled();
	expect(screen.queryByText(waitingForDecision)).toBeNull();
	submit = screen.getByRole("button", { name: "Submit" });
	await fireEvent.pointerUp(submit, { pointerId: 41 });
	await clickWithPointerId(submit, 41);
	expect(respond).not.toHaveBeenCalled();
	expect(onDispatched).not.toHaveBeenCalled();
	const pressAlert = screen.getByText(pressBeforeDecision);
	expect(pressAlert.textContent).toBe(pressBeforeDecision);
	expect(pressAlert.getAttribute("role")).toBe("alert");
	const review = within(screen.getByRole("region", { name: "Review" }));
	expect(review.getByRole("heading", { name: "Storage" })).toBeTruthy();
	expect(review.getByText("Disk")).toBeTruthy();
	submit = screen.getByRole("button", { name: "Submit" });
	await fireEvent.pointerDown(submit, { pointerId: 53 });
	await clickWithPointerId(submit, 53);
	expect(respond.mock.calls).toEqual([
		["req-1", { answers: { q1: { picks: ["o2"] } } }],
	]);
	expect(screen.getByRole("heading", { name: "Answer sent" })).toBeTruthy();
	expect(screen.queryByText(pressBeforeDecision)).toBeNull();
});

test("a completed Submit during capture leaves a fresh ID-less retry available", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	const host = renderHost(session, request, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	await fireEvent.click(screen.getByRole("button", { name: "Review" }));
	const submit = async (pointerId: number) => {
		const button = screen.getByRole("button", { name: "Submit" });
		await fireEvent.pointerDown(button, { pointerId });
		await fireEvent.pointerUp(button, { pointerId });
		await fireEvent(
			button,
			new MouseEvent("click", { bubbles: true, detail: 1 }),
		);
	};
	await submit(7);
	expect(respond).not.toHaveBeenCalled();
	await host.rerender({
		session,
		request,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	await submit(8);
	expect(respond.mock.calls).toEqual([
		["req-1", { answers: { q1: { picks: ["o2"] } } }],
	]);
});

test("canceling the held Submit pointer alone leaves a fresh press free to submit q1/o2 once", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	const host = renderHost(session, request, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	const disk = screen.getByRole("radio", { name: /Disk/ });
	expect(disk.matches(":checked")).toBe(true);
	await fireEvent.click(screen.getByRole("button", { name: "Review" }));
	let submit = screen.getByRole("button", { name: "Submit" });
	await fireEvent.pointerDown(submit, { pointerId: 41 });
	await fireEvent.pointerCancel(submit, { pointerId: 41 });
	await host.rerender({
		session,
		request,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(respond).not.toHaveBeenCalled();
	expect(screen.queryByText(pressBeforeDecision)).toBeNull();
	submit = screen.getByRole("button", { name: "Submit" });
	await fireEvent.pointerDown(submit, { pointerId: 42 });
	await clickWithPointerId(submit, 42);
	expect(respond.mock.calls).toEqual([
		["req-1", { answers: { q1: { picks: ["o2"] } } }],
	]);
	expect(screen.getByRole("heading", { name: "Answer sent" })).toBeTruthy();
});

test("a second pointer canceling cannot clear the first held Dismiss press, and a fresh Dismiss cancels once", async () => {
	const request = structuredOffer();
	const askThread = thread(request.threadId, "Ask thread", "/work/ask");
	const { session, respond, handlers } = setup([askThread], request.threadId);
	handlers().onQuestion(request);
	const host = renderHost(session, request, { holdFocus: true });
	const { onBack, onAnnounce, onDispatched } = host;
	await tick();
	const disk = screen.getByRole("radio", { name: /Disk/ });
	expect(disk.matches(":checked")).toBe(true);
	let dismiss = screen.getByRole("button", { name: "Dismiss" });
	await fireEvent.pointerDown(dismiss, { pointerId: 41 });
	await fireEvent.pointerDown(dismiss, { pointerId: 52 });
	await fireEvent.pointerCancel(dismiss, { pointerId: 52 });
	await host.rerender({
		session,
		request,
		onBack,
		onAnnounce,
		onDispatched,
		holdFocus: false,
	});
	await tick();
	await tick();
	expect(respond).not.toHaveBeenCalled();
	dismiss = screen.getByRole("button", { name: "Dismiss" });
	await fireEvent.pointerUp(dismiss, { pointerId: 41 });
	await clickWithPointerId(dismiss, 41);
	expect(respond).not.toHaveBeenCalled();
	const pressAlert = screen.getByText(pressBeforeDecision);
	expect(pressAlert.textContent).toBe(pressBeforeDecision);
	expect(pressAlert.getAttribute("role")).toBe("alert");
	const diskAfter = screen.getByRole("radio", { name: /Disk/ });
	expect(diskAfter.matches(":checked")).toBe(true);
	const freshDismiss = screen.getByRole("button", { name: "Dismiss" });
	await fireEvent.pointerDown(freshDismiss, { pointerId: 53 });
	await clickWithPointerId(freshDismiss, 53);
	expect(respond.mock.calls).toEqual([["req-1", { answers: {} }]]);
	expect(screen.queryByText(pressBeforeDecision)).toBeNull();
});

test.each([
	{ action: "Submit", via: "press" },
	{ action: "Submit", via: "keyboard" },
	{ action: "Dismiss", via: "press" },
	{ action: "Dismiss", via: "keyboard" },
])(
	"held $action pointer released outside its button after capture sends nothing, preserves the draft, a zero touch cannot send, and $via confirmation sends once",
	async ({ action, via }) => {
		const request = structuredOffer();
		const askThread = thread(request.threadId, "Ask thread", "/work/ask");
		const { session, respond, handlers } = setup([askThread], request.threadId);
		handlers().onQuestion(request);
		const host = renderHost(session, request, { holdFocus: true });
		const { onBack, onAnnounce, onDispatched } = host;
		await tick();
		const disk = screen.getByRole("radio", { name: /Disk/ });
		expect(disk.matches(":checked")).toBe(true);
		if (action === "Submit") {
			await fireEvent.click(screen.getByRole("button", { name: "Review" }));
		}
		const button = screen.getByRole("button", { name: action });
		await fireEvent.pointerDown(button, { pointerId: 41 });
		await host.rerender({
			session,
			request,
			onBack,
			onAnnounce,
			onDispatched,
			holdFocus: false,
		});
		await tick();
		await tick();
		expect(respond).not.toHaveBeenCalled();
		const releasedButton = screen.getByRole("button", { name: action });
		await fireEvent.pointerUp(releasedButton, {
			pointerId: 41,
			clientX: 9999,
			clientY: 9999,
		});
		await clickWithPointerId(releasedButton, 41);
		expect(respond).not.toHaveBeenCalled();
		expect(onDispatched).not.toHaveBeenCalled();
		await clickWithPointerId(releasedButton, 0, "touch");
		expect(respond).not.toHaveBeenCalled();
		expect(onDispatched).not.toHaveBeenCalled();
		if (action === "Submit") {
			const review = within(screen.getByRole("region", { name: "Review" }));
			expect(review.getByRole("heading", { name: "Storage" })).toBeTruthy();
			expect(review.getByText("Disk")).toBeTruthy();
		} else {
			const diskAfter = screen.getByRole("radio", { name: /Disk/ });
			expect(diskAfter.matches(":checked")).toBe(true);
		}
		if (via === "keyboard") {
			await clickWithPointerId(releasedButton, 0, "", 0);
		} else {
			const freshButton = screen.getByRole("button", { name: action });
			await fireEvent.pointerDown(freshButton, { pointerId: 53 });
			await clickWithPointerId(freshButton, 53);
		}
		if (action === "Submit") {
			expect(respond.mock.calls).toEqual([
				["req-1", { answers: { q1: { picks: ["o2"] } } }],
			]);
			expect(screen.getByRole("heading", { name: "Answer sent" })).toBeTruthy();
		} else {
			expect(respond.mock.calls).toEqual([["req-1", { answers: {} }]]);
		}
	},
);

const firstPatch: FileChange = {
	...patch,
	path: "late-b/needle.txt",
	diff: "--- a/late-b/needle.txt\n+++ b/late-b/needle.txt\n@@ -1,1 +1,1 @@\n-before-needle-late\n+after-needle-late\n",
};

const replacementPatch: FileChange = {
	...patch,
	path: "late-b/replaced.txt",
	diff: "--- a/late-b/replaced.txt\n+++ b/late-b/replaced.txt\n@@ -1,1 +1,1 @@\n-before-replaced-late\n+after-replaced-late\n",
};
const missingPatchText =
	/Offered changes unavailable\.|Offered patch unavailable\.|Grant unavailable: required evidence is missing\./;

function lateBHost() {
	const { session, respond, handlers } = setup([alpha, beta], "thread-1");
	const selectThread = vi.spyOn(session, "selectThread");
	const requestA = command("req-a", "thread-1", "ls -la");
	const requestB: ApprovalRequest = {
		id: "req-b-late",
		method: "item/fileChange/requestApproval",
		threadId: "thread-2",
		turnId: "turn-b-late",
		itemId: "fc-b-late",
		title: "Apply changes",
		detail: "",
		reason: null,
	};
	handlers().onRequest(requestA);
	handlers().onRequest(requestB);
	const deliver = (
		changes: FileChange[],
		triple: { threadId?: string; turnId?: string; itemId?: string } = {},
	) =>
		handlers().onNotification({
			type: "fileChangesUpdated",
			threadId: triple.threadId ?? "thread-2",
			turnId: triple.turnId ?? "turn-b-late",
			itemId: triple.itemId ?? "fc-b-late",
			changes,
		});
	return {
		...renderHost(session, requestB),
		session,
		respond,
		handlers,
		selectThread,
		requestA,
		requestB,
		deliver,
	};
}

test.each([
	{ button: "Accept", decision: "accept" },
	{ button: "Accept for thread", decision: "acceptForSession" },
])(
	"late matching patch adopts into the mounted B host for a fresh $button, a same-triple replacement stays unshown, and the typed decision sends once without switching from A",
	async ({ button, decision }) => {
		const {
			container,
			deliver,
			onDispatched,
			requestA,
			requestB,
			respond,
			selectThread,
			session,
		} = lateBHost();
		await tick();
		const disabled = (name: string) =>
			(screen.getByRole("button", { name }) as HTMLButtonElement).disabled;
		const expectBlocked = () => {
			expect(disabled("Accept")).toBe(true);
			expect(disabled("Accept for thread")).toBe(true);
			expect(disabled("Decline")).toBe(false);
			expect(container.textContent).toMatch(missingPatchText);
			expect(container.textContent).not.toContain(firstPatch.path);
			expect(container.textContent).not.toContain("before-needle-late");
			expect(container.textContent).not.toContain("after-needle-late");
		};
		expect(
			screen.getByRole("heading", { name: "Apply these changes?" }),
		).toBeTruthy();
		expect(container.textContent).toContain("Beta work");
		expectBlocked();
		for (const { changes, triple } of [
			{ changes: [] as FileChange[], triple: {} },
			{ changes: [firstPatch], triple: { threadId: "thread-1" } },
			{ changes: [firstPatch], triple: { turnId: "turn-other" } },
			{ changes: [firstPatch], triple: { itemId: "fc-other" } },
		]) {
			deliver(changes, triple);
			await tick();
			expectBlocked();
		}
		const heading = screen.getByRole("heading", {
			name: "Apply these changes?",
		});
		heading.focus();
		await fireEvent.keyDown(heading, { key: "y" });
		await tick();
		expect(respond).not.toHaveBeenCalled();
		expect(onDispatched).not.toHaveBeenCalled();
		expect(screen.getByRole("alert").textContent).toBe(
			"Offered changes unavailable.",
		);
		const expectFirstPinned = () => {
			expect(container.textContent).toContain(firstPatch.path);
			expect(container.textContent).toContain("before-needle-late");
			expect(container.textContent).toContain("after-needle-late");
			expect(container.textContent).not.toContain(replacementPatch.path);
			expect(container.textContent).not.toContain("before-replaced-late");
			expect(container.textContent).not.toContain("after-replaced-late");
			expect(container.textContent).not.toMatch(missingPatchText);
			expect(
				screen
					.queryAllByRole("alert")
					.filter((alert) => missingPatchText.test(alert.textContent ?? "")),
			).toEqual([]);
			expect(disabled("Accept")).toBe(false);
			expect(disabled("Accept for thread")).toBe(false);
		};
		if (button === "Accept for thread") {
			deliver([firstPatch]);
			deliver([replacementPatch]);
			await tick();
			await tick();
			expectFirstPinned();
		} else {
			deliver([firstPatch]);
			await tick();
			await tick();
			expectFirstPinned();
			deliver([replacementPatch]);
			await tick();
			await tick();
			expectFirstPinned();
		}
		await fireEvent.click(screen.getByRole("button", { name: button }));
		expect(respond.mock.calls).toEqual([[requestB.id, { decision }]]);
		expect(onDispatched).toHaveBeenCalledTimes(1);
		expect(onDispatched.mock.calls[0]?.[0]).toBe(requestB);
		expect(selectThread).not.toHaveBeenCalled();
		expect(session.activeThreadId).toBe("thread-1");
		expect(session.requests.some((entry) => entry === requestA)).toBe(true);
	},
);

test("matching patch after authoritative resolution does not revive grants on the resolved B host", async () => {
	const {
		container,
		deliver,
		handlers,
		onDispatched,
		respond,
		selectThread,
		session,
	} = lateBHost();
	await tick();
	expect(
		screen.getByRole("heading", { name: "Apply these changes?" }),
	).toBeTruthy();
	expect(
		(screen.getByRole("button", { name: "Accept" }) as HTMLButtonElement)
			.disabled,
	).toBe(true);
	handlers().onNotification({
		type: "requestResolved",
		threadId: "thread-2",
		requestId: "req-b-late",
		resolution: "responded",
	});
	await tick();
	expect(
		screen.getByRole("heading", { name: "Already resolved" }),
	).toBeTruthy();
	deliver([firstPatch]);
	await tick();
	expect(
		screen.getByRole("heading", { name: "Already resolved" }),
	).toBeTruthy();
	expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
	expect(
		screen.queryByRole("button", { name: "Accept for thread" }),
	).toBeNull();
	expect(container.textContent).not.toContain(firstPatch.path);
	expect(container.textContent).not.toContain("before-needle-late");
	expect(container.textContent).not.toContain("after-needle-late");
	expect(respond).not.toHaveBeenCalled();
	expect(onDispatched).not.toHaveBeenCalled();
	expect(selectThread).not.toHaveBeenCalled();
	expect(session.activeThreadId).toBe("thread-1");
});

test("identical B request redelivered on a new connection before paint does not show or grant its patch from the original host", async () => {
	const {
		container,
		deliver,
		handlers,
		onDispatched,
		requestB,
		respond,
		selectThread,
		session,
	} = lateBHost();
	await tick();
	try {
		expect(
			screen.getByRole("heading", { name: "Apply these changes?" }),
		).toBeTruthy();
		expect(container.textContent).toMatch(missingPatchText);
		void session.connect();
		handlers().onRequest(requestB);
		deliver([firstPatch]);
		await tick();
		await tick();
		expect(container.textContent).not.toContain(firstPatch.path);
		expect(container.textContent).not.toContain("before-needle-late");
		expect(container.textContent).not.toContain("after-needle-late");
		const accept = screen.queryByRole("button", { name: "Accept" });
		expect(accept === null || (accept as HTMLButtonElement).disabled).toBe(
			true,
		);
		const acceptForThread = screen.queryByRole("button", {
			name: "Accept for thread",
		});
		expect(
			acceptForThread === null ||
				(acceptForThread as HTMLButtonElement).disabled,
		).toBe(true);
		const pressTarget = screen.queryByRole("heading") ?? container;
		pressTarget.focus();
		await fireEvent.keyDown(pressTarget, { key: "y" });
		await tick();
		expect(container.textContent).not.toContain(firstPatch.path);
		expect(container.textContent).not.toContain("before-needle-late");
		expect(container.textContent).not.toContain("after-needle-late");
		expect(respond).not.toHaveBeenCalled();
		expect(onDispatched).not.toHaveBeenCalled();
		expect(selectThread).not.toHaveBeenCalled();
		expect(session.activeThreadId).toBe("thread-1");
	} finally {
		session.stop();
	}
});
