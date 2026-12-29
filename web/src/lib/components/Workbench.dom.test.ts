import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import type { PanelKind } from "#lib/commands.ts";
import App from "#lib/components/App.svelte";
import DecisionHost from "#lib/components/DecisionHost.svelte";
import DiffCard from "#lib/components/DiffCard.svelte";
import { Session } from "#lib/session.svelte.ts";
import type {
	ApprovalRequest,
	JsonValue,
	RequestId,
	RpcHandlers,
} from "#lib/types.ts";

const panels = [
	"model",
	"settings",
	"login",
	"resume",
	"new",
	"clear",
	"compact",
	"fork",
	"tree",
	"rewind",
	"advisor",
	"mail",
	"review",
	"keys",
	"preset",
	"usage",
	"flow",
	"blame",
	"agents",
	"btw",
	"undo-files",
	"bug",
	"handoff",
	"copy",
	"mcp",
	"keywords",
	"sandbox",
] satisfies PanelKind[];

function workbench() {
	const respond = vi.fn<(id: RequestId, result: JsonValue) => boolean>(
		() => true,
	);
	let incoming: RpcHandlers | undefined;
	const session = new Session((_url, handlers) => {
		incoming = handlers;
		return {
			open: () => Promise.resolve(),
			close: () => undefined,
			notify: () => undefined,
			respond,
			call: () => new Promise<never>(() => undefined),
		};
	});
	session.start({
		hash: "#token=test",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	if (!incoming) throw new Error("Session did not dial");
	session.threads = Array.from({ length: 10 }, (_, index) => ({
		id: `thread-${index}`,
		title: `Workspace ${index}`,
		cwd: `/work/${index}`,
		preview: "",
		status: "active",
		activeFlags: [],
		updatedAt: index,
		model: null,
	}));
	session.activeThreadId = "thread-0";
	return { session, incoming, respond };
}

function offer(index: number): ApprovalRequest {
	return {
		id: `receipt-${100 - index}`,
		threadId: `thread-${index}`,
		turnId: "turn-1",
		itemId: `item-${index}`,
		method: "item/commandExecution/requestApproval",
		title: "Run command",
		detail: `echo ${index}`,
		reason: null,
	};
}

afterEach(cleanup);

test.each(panels)(
	"%s opens a named dialog and releases it on Escape",
	async (kind) => {
		const { session } = workbench();
		render(App, { props: { session } });
		session.openPanel(kind);
		await tick();
		const dialog = screen.getByRole("dialog", { name: /\S/ });
		expect(
			within(dialog).getByRole("heading", { level: 2 }).textContent?.trim(),
		).toBeTruthy();
		await fireEvent.keyDown(dialog, { key: "Escape" });
		await fireEvent.keyUp(dialog, { key: "Escape" });
		expect(screen.queryByRole("dialog")).toBeNull();
		session.stop();
	},
);

test.each([
	{ resolved: 7, expected: [] },
	{ resolved: 3, expected: [["receipt-93", { decision: "accept" }]] },
])(
	"ten threads keep the displayed reply identity when thread $resolved resolves",
	async ({ resolved, expected }) => {
		const { session, incoming, respond } = workbench();
		const request = offer(7);
		const requests = Array.from({ length: 10 }, (_, index) =>
			index === 7 ? request : offer(index),
		);
		for (const request of requests) incoming.onRequest(request);
		render(DecisionHost, {
			props: {
				session,
				request,
				onBack: vi.fn(),
				onAnnounce: vi.fn(),
				onDispatched: vi.fn(),
			},
		});
		const accept = screen.getByRole("button", { name: "Accept" });
		incoming.onNotification({
			type: "requestResolved",
			threadId: `thread-${resolved}`,
			requestId: `receipt-${100 - resolved}`,
			resolution: "responded",
		});
		await fireEvent.click(accept);
		expect(respond.mock.calls).toEqual(expected);
		expect(session.activeThreadId).toBe("thread-0");
		expect(session.requests.map((entry) => entry.id)).toContain("receipt-100");
		session.stop();
	},
);

test("a notice and a pending request retain separate actions", async () => {
	const { session, incoming, respond } = workbench();
	const retry = vi.fn();
	session.notices = [
		{
			id: 1,
			tone: "error",
			text: "Unable to load more threads.",
			actions: [{ label: "Try again", run: retry }],
		},
	];
	incoming.onRequest(offer(0));
	render(App, { props: { session } });
	expect(screen.getByText("Unable to load more threads.")).toBeTruthy();
	await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
	expect(retry).toHaveBeenCalledOnce();
	expect(respond).not.toHaveBeenCalled();
	retry.mockClear();
	await fireEvent.click(screen.getByRole("button", { name: "Decline" }));
	expect(retry).not.toHaveBeenCalled();
	expect(respond.mock.calls).toEqual([
		["receipt-100", { decision: "decline" }],
	]);
	expect(screen.getByText("Unable to load more threads.")).toBeTruthy();
	session.stop();
});

test("streamed prose, table and diagram retain their distinct content", async () => {
	const text =
		'Measured results\n\n| Trial | Result |\n| --- | --- |\n| North | 47 |\n\n```svg\n<svg xmlns="http://www.w3.org/2000/svg"><text>North route</text></svg>\n```';
	const { session } = workbench();
	const message = {
		id: "reply",
		kind: "agentMessage" as const,
		text: "Measured results",
		complete: false,
	};
	session.transcript = {
		...session.transcript,
		threadId: "thread-0",
		items: [message],
	};
	const { container } = render(App, { props: { session } });
	session.transcript = {
		...session.transcript,
		items: [{ ...message, text, complete: true }],
	};
	await tick();
	expect(container.querySelector(".agent-message .prose p")?.textContent).toBe(
		"Measured results",
	);
	expect(
		within(screen.getByRole("table")).getByRole("cell", { name: "47" }),
	).toBeTruthy();
	await screen.findByRole("button", { name: "Inspect diagram" });
	expect(container.querySelector(".agent-message svg text")?.textContent).toBe(
		"North route",
	);
	session.stop();
});

test("separated hunks preserve both source ranges when quoted", async () => {
	const quotes: string[] = [];
	const { container } = render(DiffCard, {
		props: {
			change: {
				path: "route.ts",
				kind: "update",
				diff: "@@ -2 +2 @@\n-old\n+north\n@@ -81 +81 @@\n-far\n+south",
				diffOmitted: false,
			},
			open: true,
			onQuote: (text: string) => quotes.push(text),
		},
	});
	for (const line of [2, 81]) {
		const button = container.querySelector(`button[data-number="${line}"]`);
		if (!button) throw new Error(`No quote action for line ${line}`);
		await fireEvent.click(button);
		await fireEvent.click(screen.getByRole("button", { name: "Quote lines" }));
	}
	expect(quotes[0]).toContain(":2-2 (old)");
	expect(quotes[0]).toContain("\n-old\n");
	expect(quotes[1]).toContain(":81-81 (old)");
	expect(quotes[1]).toContain("\n-far\n");
});
