import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import type { Window as HappyWindow } from "happy-dom";
import { mount, tick, unmount } from "svelte";
import { fromStore, writable } from "svelte/store";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import ThreadList from "#lib/components/ThreadList.svelte";
import { threadHue } from "#lib/hue.ts";
import type { KnownChildThreads } from "#lib/reducer.ts";
import {
	type ApprovalRequest,
	QUESTION_METHOD,
	type QuestionRequest,
	type ServerRequest,
	type ThreadSummary,
	type ThreadTurnOutcomes,
} from "#lib/types.ts";

declare const happyDOM: HappyWindow["happyDOM"];

const thread: ThreadSummary = {
	id: "thread-1",
	title: "Plan",
	preview: "Write the parser for the config files",
	status: "idle",
	updatedAt: 1,
	model: null,
	cwd: "/work",
};

function props(
	threads: readonly ThreadSummary[],
	extra: {
		activeId?: string | null;
		waitingThreadIds?: ReadonlySet<string>;
		bubbledWaitingIds?: ReadonlySet<string>;
		threadTurnOutcomes?: ThreadTurnOutcomes;
		requests?: readonly ServerRequest[];
		knownChildren?: KnownChildThreads;
		decisionHeads?: readonly ServerRequest[];
		onReviewRequest?: (request: ServerRequest) => void;
	} = {},
) {
	return {
		threads,
		activeId: extra.activeId ?? null,
		loading: false,
		hasMore: false,
		connected: true,
		disabled: false,
		starting: false,
		waitingThreadIds: extra.waitingThreadIds ?? new Set<string>(),
		threadTurnOutcomes: extra.threadTurnOutcomes ?? new Map(),
		onNew: vi.fn(),
		onSelect: vi.fn(),
		onLoadMore: vi.fn(),
		...(extra.bubbledWaitingIds !== undefined
			? { bubbledWaitingIds: extra.bubbledWaitingIds }
			: {}),
		...(extra.requests !== undefined ? { requests: extra.requests } : {}),
		...(extra.knownChildren !== undefined
			? { knownChildren: extra.knownChildren }
			: {}),
		...(extra.decisionHeads !== undefined
			? { decisionHeads: extra.decisionHeads }
			: {}),
		...(extra.onReviewRequest !== undefined
			? { onReviewRequest: extra.onReviewRequest }
			: {}),
	};
}

function approval(threadId: string, id: number): ApprovalRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId,
		turnId: `turn-${threadId}`,
		itemId: `item-${threadId}`,
		title: "Run command",
		detail: "make test",
		reason: null,
	};
}

function question(threadId: string, id: number): QuestionRequest {
	return {
		id,
		method: QUESTION_METHOD,
		threadId,
		turnId: `turn-${threadId}`,
		itemId: `item-${threadId}`,
		questions: [
			{
				id: "q1",
				header: "Confirm",
				question: "Proceed?",
				options: [],
				multiSelect: false,
				isOther: false,
			},
		],
	};
}

function rowTitles(container: HTMLElement): (string | null)[] {
	return [...container.querySelectorAll("button.thread .title")].map(
		(el) => el.textContent,
	);
}

function buttonText(el: Element): string {
	return (el.textContent ?? "").replace(/\s+/g, " ").trim();
}

function stateFilterButton(name: string): HTMLElement {
	return within(
		screen.getByRole("group", { name: "Filter by state" }),
	).getByRole("button", { name });
}

describe("thread list typography", () => {
	afterEach(() => {
		cleanup();
	});

	test("the thread count is a tabular count", () => {
		const { container } = render(ThreadList, {
			props: props([thread, { ...thread, id: "thread-2" }]),
		});
		expect(container.querySelector(".count")?.textContent).toBe("2");
	});
});

describe("thread list selection", () => {
	afterEach(() => {
		cleanup();
	});

	test("a short drawer scrolls the filters and paginated threads together", () => {
		const root = document.documentElement;
		const fontSize = root.style.fontSize;
		const viewport = { width: innerWidth, height: innerHeight };
		root.style.fontSize = "16px";
		happyDOM.setViewport({ width: 667, height: 375 });
		try {
			render(ThreadList, {
				props: {
					...props([thread]),
					drawerOpen: true,
					onCloseDrawer: vi.fn(),
					hasMore: true,
				},
			});
			const drawer = screen.getByRole("dialog", { name: "Thread navigation" });
			const nav = within(drawer).getByRole("navigation");
			within(nav).getByRole("button", { name: "Load more threads" });
			expect(getComputedStyle(drawer).overflowY).toBe("auto");
			const style = getComputedStyle(nav);
			expect(style.overflowY).toBe("visible");
			expect(style.maxHeight).toBe("none");
			expect(style.flexShrink).toBe("0");
		} finally {
			happyDOM.setViewport(viewport);
			root.style.fontSize = fontSize;
		}
	});

	test("a refused multiline paste preserves filter text and focus and announces the error until correction", async () => {
		render(ThreadList, { props: props([thread]) });
		const input = screen.getByRole("searchbox");
		input.focus();
		await fireEvent.input(input, { target: { value: "Plan" } });
		expect(document.activeElement).toBe(input);
		const accepted = await fireEvent.paste(input, {
			cancelable: true,
			clipboardData: { getData: () => "one\ntwo" },
		});
		expect(accepted).toBe(false);
		expect(screen.getByDisplayValue("Plan")).toBe(input);
		expect(document.activeElement).toBe(input);
		const error = screen.getByText(
			"This field takes one line. Nothing was pasted.",
		);
		expect(screen.getByRole("alert")).toBe(error);
		expect(input.getAttribute("aria-invalid")).toBe("true");
		expect(input.getAttribute("aria-describedby")).toBe(error.id);
		await fireEvent.input(input, { target: { value: "one" } });
		expect(input.hasAttribute("aria-describedby")).toBe(false);
		expect(input.getAttribute("aria-invalid")).not.toBe("true");
		expect(screen.queryByRole("alert")).toBeNull();
	});

	test("marks only the open thread with aria-current", () => {
		const second = { ...thread, id: "thread-2", title: "Review" };
		const { container } = render(ThreadList, {
			props: props([thread, second], { activeId: "thread-2" }),
		});
		const rows = [...container.querySelectorAll("button.thread")];
		expect(rows).toHaveLength(2);
		expect(rows[0]?.getAttribute("aria-current")).toBeNull();
		expect(rows[1]?.getAttribute("aria-current")).toBe("true");
		expect(container.querySelectorAll('[aria-current="true"]')).toHaveLength(1);
		expect(container.querySelector(".selected")).toBeNull();
	});

	test("gives each row a hue dot that the text does not depend on", () => {
		const { container } = render(ThreadList, { props: props([thread]) });
		const dot = container.querySelector(".hue-dot");
		expect(dot?.getAttribute("aria-hidden")).toBe("true");
		expect(dot?.getAttribute("data-hue")).toBe(String(threadHue("thread-1")));
	});
});

describe("thread list states", () => {
	afterEach(() => {
		cleanup();
	});

	test.each([
		["completed", "Done"],
		["failed", "Failed"],
		["interrupted", "Stopped"],
	] as const)("shows %s as %s for an idle thread", (outcome, word) => {
		const { container } = render(ThreadList, {
			props: props([thread], {
				threadTurnOutcomes: new Map([["thread-1", outcome]]),
			}),
		});
		const row = container.querySelector("button.thread");
		if (!(row instanceof HTMLElement)) throw new Error("missing thread row");
		expect(row.textContent).toContain(word);
	});

	test("shows Ready for an idle thread without a finished turn", () => {
		const { container } = render(ThreadList, { props: props([thread]) });
		expect(container.querySelector("button.thread")?.textContent).toContain(
			"Ready",
		);
	});

	test.each([
		["notLoaded", "Ready"],
		["unknown", "State unavailable"],
	] as const)("shows %s as %s without a finished turn", (status, word) => {
		const { container } = render(ThreadList, {
			props: props([{ ...thread, status }]),
		});
		const rowText = container.querySelector("button.thread")?.textContent;
		expect(rowText).toContain(word);
		expect(rowText).not.toContain(status);
	});

	test("shows the finished turn for a notLoaded thread", () => {
		const { container } = render(ThreadList, {
			props: props([{ ...thread, status: "notLoaded" }], {
				threadTurnOutcomes: new Map([[thread.id, "completed"]]),
			}),
		});
		expect(container.querySelector("button.thread")?.textContent).toContain(
			"Done",
		);
	});
});

describe("thread list start", () => {
	afterEach(() => {
		cleanup();
	});

	test("keeps focus on New thread while a thread starts", async () => {
		const base = props([thread]);
		const view = render(ThreadList, { props: base });
		const start = screen.getByRole("button", { name: "New thread" });
		start.focus();
		await view.rerender({ starting: true });
		expect(screen.getByRole("button", { name: "New thread" })).toBe(start);
		expect(document.activeElement).toBe(start);
		expect(start.getAttribute("aria-disabled")).toBe("true");
		expect(start.hasAttribute("disabled")).toBe(false);
		await fireEvent.click(start);
		expect(base.onNew).not.toHaveBeenCalled();
	});

	test("does not select a thread while a thread starts", async () => {
		const base = props([thread]);
		render(ThreadList, { props: { ...base, starting: true } });
		const row = document.querySelector("button.thread");
		await fireEvent.click(row as Element);
		expect(base.onSelect).not.toHaveBeenCalled();
	});
});

describe("thread list loading", () => {
	afterEach(() => {
		cleanup();
	});

	test("shows the loading line and renders no status region", () => {
		const { container } = render(ThreadList, {
			props: { ...props([]), loading: true },
		});
		expect(container.textContent).toContain("Loading threads…");
		expect(container.querySelectorAll('[role="status"]')).toHaveLength(0);
	});
});

describe("sidebar project grouping and triage", () => {
	afterEach(() => {
		cleanup();
	});

	test("groups normalized paths and distinguishes projects sharing a basename", () => {
		const { container } = render(ThreadList, {
			props: props([
				{ ...thread, id: "1", title: "Build", cwd: "/home/dev/api/" },
				{ ...thread, id: "2", title: "Deploy", cwd: "/srv/other/api" },
				{ ...thread, id: "3", title: "Test", cwd: "/home/dev/api" },
			]),
		});
		expect(rowTitles(container)).toEqual(["Build", "Test", "Deploy"]);
		expect(
			within(screen.getByRole("region", { name: "dev/api" })).getAllByRole(
				"button",
			),
		).toHaveLength(2);
		expect(
			screen.getByRole("region", { name: "other/api" }).textContent,
		).toContain("Deploy");
	});

	test("puts the waiting partition first and pins waiting exceptions outside the query", async () => {
		const alpha: ThreadSummary = {
			...thread,
			id: "t-alpha",
			title: "Alpha refactor",
			cwd: "/work/alpha",
		};
		const beta: ThreadSummary = {
			...thread,
			id: "t-beta",
			title: "Beta deploy",
			cwd: "/work/beta",
		};
		const waiting: ThreadSummary = {
			...thread,
			id: "t-wait",
			title: "Gamma migration",
			cwd: "/work/gamma",
			status: "active",
		};
		const { container } = render(ThreadList, {
			props: props([alpha, beta, waiting], {
				requests: [approval("t-wait", 7)],
			}),
		});

		const groupNames = [
			...container.querySelectorAll(
				":scope section.project-group:not(.pinned-group) .project-name",
			),
		].map((el) => el.textContent);
		expect(groupNames).toEqual(["gamma", "alpha", "beta"]);
		expect(rowTitles(container)).toEqual([
			"Gamma migration",
			"Alpha refactor",
			"Beta deploy",
		]);

		const search = screen.getByRole("searchbox", {
			name: "Filter sidebar threads",
		});
		await fireEvent.input(search, { target: { value: "alpha" } });

		expect(container.querySelector(".count")?.textContent).toBe("1");
		expect(rowTitles(container)).toEqual(["Gamma migration", "Alpha refactor"]);
		const pinned = container.querySelector(".pinned-group");
		if (!(pinned instanceof HTMLElement)) throw new Error("missing pinned");
		expect(rowTitles(pinned)).toEqual(["Gamma migration"]);
		expect(
			[...pinned.querySelectorAll(".project-name")].map((el) => el.textContent),
		).toEqual(["Pinned waiting", "gamma"]);
		expect(pinned.textContent).toContain("needs approval");
	});

	test.each([
		["waitingOnApproval", "needs approval"],
		["waitingOnUserInput", "needs an answer"],
	] as const)("shows Waiting reason for %s", (flag, reason) => {
		const flagged: ThreadSummary = {
			...thread,
			status: "active",
			activeFlags: [flag],
		};
		const { container } = render(ThreadList, {
			props: props([flagged]),
		});
		const row = container.querySelector("button.thread");
		expect(row?.textContent).toContain("Waiting");
		expect(row?.textContent).toContain(reason);
	});

	test("counts a bubbled parent once under All and pins it under Waiting without a second waiting count", async () => {
		const root: ThreadSummary = {
			...thread,
			id: "t-root",
			title: "Root task",
		};
		const child: ThreadSummary = {
			...thread,
			id: "t-child",
			title: "Child task",
			status: "active",
		};
		const { container } = render(ThreadList, {
			props: props([root, child], {
				requests: [approval("t-child", 9)],
				knownChildren: { "t-root": ["t-child"] },
				waitingThreadIds: new Set(["t-root", "t-child"]),
				bubbledWaitingIds: new Set(["t-root"]),
			}),
		});

		expect(buttonText(stateFilterButton("All 2"))).toBe("All 2");
		expect(buttonText(stateFilterButton("Waiting 1"))).toBe("Waiting 1");
		expect(rowTitles(container)).toEqual(["Child task", "Root task"]);
		expect(container.textContent).toContain("Subagent waiting");

		const toggle = stateFilterButton("Waiting 1");
		expect(toggle.getAttribute("aria-pressed")).toBe("false");
		await fireEvent.click(toggle);
		expect(toggle.getAttribute("aria-pressed")).toBe("true");
		expect(rowTitles(container)).toEqual(["Root task", "Child task"]);
		const pinned = container.querySelector(".pinned-group");
		if (!(pinned instanceof HTMLElement)) throw new Error("missing pinned");
		expect(rowTitles(pinned)).toEqual(["Root task"]);
		expect(pinned.textContent).toContain("Subagent waiting");
		expect(container.querySelector(".count")?.textContent).toBe("1");
		expect(buttonText(stateFilterButton("Waiting 1"))).toBe("Waiting 1");

		await fireEvent.click(stateFilterButton("All 2"));
		expect(rowTitles(container)).toEqual(["Child task", "Root task"]);
	});
});

describe("thread list state filters and request intent", () => {
	const filterKey = "dalgona.threadFilter";

	beforeEach(() => {
		localStorage.clear();
	});

	afterEach(() => {
		cleanup();
		localStorage.clear();
	});

	test("pins both requested and flagged threads outside the search and filters idle matches under Waiting", async () => {
		const { container } = render(ThreadList, {
			props: props(
				[
					{ ...thread, id: "1", title: "Build" },
					{ ...thread, id: "2", title: "Deploy" },
					{
						...thread,
						id: "3",
						title: "Test",
						status: "active",
						activeFlags: ["waitingOnUserInput"],
					},
				],
				{ requests: [approval("2", 7)] },
			),
		});
		await fireEvent.input(
			screen.getByRole("searchbox", { name: "Filter sidebar threads" }),
			{ target: { value: "build" } },
		);
		expect(rowTitles(container)).toEqual(["Deploy", "Test", "Build"]);
		await fireEvent.click(stateFilterButton("Waiting 2"));
		expect(rowTitles(container)).toEqual(["Deploy", "Test"]);
	});

	test("hands off main thread focus when a working thread finishes", async () => {
		const prompt = document.createElement("textarea");
		prompt.id = "prompt";
		document.body.append(prompt);
		try {
			const view = render(ThreadList, {
				props: props([{ ...thread, status: "active" }]),
			});
			await fireEvent.click(stateFilterButton("Working 1"));
			const choice = screen.getByRole("button", { name: /^Plan\b/ });
			choice.focus();
			expect(document.activeElement).toBe(choice);
			await view.rerender({ threads: [thread] });
			expect(choice.isConnected).toBe(false);
			expect(document.activeElement).toBe(prompt);
		} finally {
			prompt.remove();
		}
	});

	test("loads the first match for an empty persisted Working filter", async () => {
		localStorage.setItem(filterKey, "working");
		const base = props([thread]);
		const view = render(ThreadList, { props: { ...base, hasMore: true } });
		expect(screen.getByText("No known threads working")).toBeTruthy();
		await fireEvent.click(
			screen.getByRole("button", { name: "Load more threads" }),
		);
		expect(base.onLoadMore).toHaveBeenCalledOnce();
		await view.rerender({
			threads: [
				thread,
				{ ...thread, id: "next", title: "Later", status: "active" },
			],
			hasMore: false,
		});
		expect(rowTitles(view.container)).toEqual(["Later"]);
		expect(stateFilterButton("Working 1").getAttribute("aria-pressed")).toBe(
			"true",
		);
	});

	test("clearing an unmatched drawer filter restores thread choices and focus to Close without sending a request", async () => {
		const root = document.documentElement;
		const fontSize = root.style.fontSize;
		const viewport = { width: innerWidth, height: innerHeight };
		root.style.fontSize = "16px";
		happyDOM.setViewport({ width: 375, height: 812 });
		try {
			const base = props([thread]);
			render(ThreadList, {
				props: { ...base, drawerOpen: true, onCloseDrawer: vi.fn() },
			});
			const drawer = within(
				screen.getByRole("dialog", { name: "Thread navigation" }),
			);
			const close = drawer.getByRole("button", { name: "Close" });
			expect(document.activeElement).toBe(close);
			const input = drawer.getByRole("searchbox", {
				name: "Filter sidebar threads",
			});
			input.focus();
			await fireEvent.input(input, { target: { value: "unmatched project" } });
			expect(drawer.queryByRole("button", { name: /^Plan\b/ })).toBeNull();
			const clear = drawer.getByRole("button", { name: "Clear filter" });
			clear.focus();
			expect(document.activeElement).toBe(clear);
			await fireEvent.click(clear);
			await tick();
			expect(clear.isConnected).toBe(false);
			expect(drawer.getByRole("button", { name: /^Plan\b/ })).toBeTruthy();
			expect(document.activeElement).toBe(close);
			expect(base.onSelect).not.toHaveBeenCalled();
			expect(base.onNew).not.toHaveBeenCalled();
			expect(base.onLoadMore).not.toHaveBeenCalled();
		} finally {
			happyDOM.setViewport(viewport);
			root.style.fontSize = fontSize;
		}
	});

	test("returns review focus to Close in the open Threads drawer", async () => {
		const viewport = { width: innerWidth, height: innerHeight };
		happyDOM.setViewport({ width: 375, height: 667 });
		const workspace = document.createElement("main");
		workspace.inert = true;
		const transcript = document.createElement("div");
		transcript.id = "transcript";
		transcript.tabIndex = -1;
		workspace.append(transcript);
		document.body.append(workspace);
		const requests = writable<readonly ServerRequest[]>([
			approval(thread.id, 1),
		]);
		const live = fromStore(requests);
		const list = mount(ThreadList, {
			target: document.body,
			props: {
				...props([thread], { onReviewRequest: vi.fn() }),
				get requests() {
					return live.current;
				},
				drawerOpen: true,
				onCloseDrawer: vi.fn(),
			},
		});
		try {
			const close = await screen.findByRole("button", { name: "Close" });
			expect(document.activeElement).toBe(close);
			const review = screen.getByRole("button", { name: "Review approval" });
			review.focus();
			expect(document.activeElement).toBe(review);
			requests.set([]);
			await tick();
			expect(review.isConnected).toBe(false);
			expect(document.activeElement).toBe(close);
		} finally {
			await unmount(list);
			workspace.remove();
			happyDOM.setViewport(viewport);
		}
	});

	test("reloads the persisted Working filter", async () => {
		const working: ThreadSummary = {
			...thread,
			id: "t-working",
			title: "Working task",
			status: "active",
		};
		const first = render(ThreadList, {
			props: props([thread, working]),
		});
		await fireEvent.click(stateFilterButton("Working 1"));
		expect(localStorage.getItem(filterKey)).toBe("working");
		expect(stateFilterButton("Working 1").getAttribute("aria-pressed")).toBe(
			"true",
		);
		expect(rowTitles(first.container)).toEqual(["Working task"]);

		cleanup();
		const { container } = render(ThreadList, {
			props: props([thread, working]),
		});
		expect(localStorage.getItem(filterKey)).toBe("working");
		expect(buttonText(stateFilterButton("Working 1"))).toBe("Working 1");
		expect(stateFilterButton("Working 1").getAttribute("aria-pressed")).toBe(
			"true",
		);
		expect(rowTitles(container)).toEqual(["Working task"]);
	});

	test.each([
		["Waiting", "waiting"],
		["Working", "working"],
		["Done", "done"],
	] as const)(
		"an empty %s filter over a partial list does not claim all clear",
		async (label, state) => {
			const partial = render(ThreadList, {
				props: { ...props([thread]), hasMore: true },
			});
			await fireEvent.click(stateFilterButton(`${label} 0`));
			expect(screen.getByText(`No known threads ${state}`)).toBeTruthy();
			expect(screen.queryByText(`No threads ${state}`)).toBeNull();

			partial.unmount();
			render(ThreadList, { props: props([thread]) });
			expect(screen.getByText(`No threads ${state}`)).toBeTruthy();
		},
	);

	test("defaults to All on corrupt storage", () => {
		localStorage.setItem(filterKey, "banana");
		const working: ThreadSummary = {
			...thread,
			id: "t-working",
			title: "Working task",
			status: "active",
		};
		const { container } = render(ThreadList, {
			props: props([thread, working]),
		});
		expect(stateFilterButton("All 2").getAttribute("aria-pressed")).toBe(
			"true",
		);
		expect(rowTitles(container)).toEqual(["Plan", "Working task"]);
	});

	test("defaults to All when storage is unavailable", () => {
		const spy = vi.spyOn(localStorage, "getItem").mockImplementation(() => {
			throw new Error("denied");
		});
		try {
			const { container } = render(ThreadList, {
				props: props([thread]),
			});
			expect(stateFilterButton("All 1").getAttribute("aria-pressed")).toBe(
				"true",
			);
			expect(rowTitles(container)).toEqual(["Plan"]);
		} finally {
			spy.mockRestore();
		}
	});

	test("computes counts before filtering and pins a waiting child and its parent outside the query", async () => {
		const alpha: ThreadSummary = {
			...thread,
			id: "t-alpha",
			title: "Alpha refactor",
			status: "active",
			cwd: "/work/alpha",
		};
		const parent: ThreadSummary = {
			...thread,
			id: "t-parent",
			title: "Parent task",
			cwd: "/work/parent",
		};
		const child: ThreadSummary = {
			...thread,
			id: "t-child",
			title: "Child task",
			status: "active",
			activeFlags: ["waitingOnApproval"],
			cwd: "/work/beta",
		};
		const { container } = render(ThreadList, {
			props: props([alpha, parent, child], {
				requests: [approval("t-child", 3)],
				knownChildren: { "t-parent": ["t-child"] },
				waitingThreadIds: new Set(["t-parent", "t-child"]),
				bubbledWaitingIds: new Set(["t-parent"]),
			}),
		});

		expect(buttonText(stateFilterButton("All 3"))).toBe("All 3");
		expect(buttonText(stateFilterButton("Waiting 1"))).toBe("Waiting 1");
		expect(buttonText(stateFilterButton("Working 1"))).toBe("Working 1");
		expect(buttonText(stateFilterButton("Done 0"))).toBe("Done 0");
		expect(rowTitles(container)).toEqual([
			"Child task",
			"Alpha refactor",
			"Parent task",
		]);
		expect(container.textContent).toContain("Subagent waiting");

		const search = screen.getByRole("searchbox", {
			name: "Filter sidebar threads",
		});
		await fireEvent.input(search, { target: { value: "alpha" } });

		expect(container.querySelector(".count")?.textContent).toBe("1");
		const pinned = container.querySelector(".pinned-group");
		if (!(pinned instanceof HTMLElement)) throw new Error("missing pinned");
		expect(rowTitles(pinned)).toEqual(["Parent task", "Child task"]);
		expect(pinned.textContent).toContain("Subagent waiting");
		expect(
			[...pinned.querySelectorAll(".project-name")].map((el) => el.textContent),
		).toEqual(["Pinned waiting", "parent", "beta"]);
		expect(rowTitles(container)).toEqual([
			"Parent task",
			"Child task",
			"Alpha refactor",
		]);
		expect(buttonText(stateFilterButton("All 3"))).toBe("All 3");
	});

	test("keeps a bubbled parent pinned exactly once under Working and a nonmatching query without a phantom waiting count", async () => {
		localStorage.setItem(filterKey, "working");
		const working: ThreadSummary = {
			...thread,
			id: "t-working",
			title: "Tokenizer tuning",
			status: "active",
			cwd: "/work/tokenizer",
		};
		const parent: ThreadSummary = {
			...thread,
			id: "t-parent",
			title: "Parent task",
			cwd: "/work/parent",
		};
		const child: ThreadSummary = {
			...thread,
			id: "t-child",
			title: "Child task",
			status: "active",
			cwd: "/work/beta",
		};
		const childReq = approval("t-child", 12);
		const onReviewRequest = vi.fn<(request: ServerRequest) => void>();
		const base = props([working, parent, child], {
			requests: [childReq],
			knownChildren: { "t-parent": ["t-child"] },
			decisionHeads: [childReq],
			waitingThreadIds: new Set(["t-parent", "t-child"]),
			bubbledWaitingIds: new Set(["t-parent"]),
			onReviewRequest,
		});
		const { container } = render(ThreadList, { props: base });

		expect(buttonText(stateFilterButton("All 3"))).toBe("All 3");
		expect(buttonText(stateFilterButton("Waiting 1"))).toBe("Waiting 1");
		expect(buttonText(stateFilterButton("Working 1"))).toBe("Working 1");
		expect(buttonText(stateFilterButton("Done 0"))).toBe("Done 0");
		expect(stateFilterButton("Working 1").getAttribute("aria-pressed")).toBe(
			"true",
		);

		const search = screen.getByRole("searchbox", {
			name: "Filter sidebar threads",
		});
		await fireEvent.input(search, { target: { value: "tokenizer" } });

		expect(container.querySelector(".count")?.textContent).toBe("1");
		expect(buttonText(stateFilterButton("Waiting 1"))).toBe("Waiting 1");
		const pinned = container.querySelector(".pinned-group");
		if (!(pinned instanceof HTMLElement)) throw new Error("missing pinned");
		expect(rowTitles(pinned)).toEqual(["Parent task", "Child task"]);
		expect(rowTitles(container)).toEqual([
			"Parent task",
			"Child task",
			"Tokenizer tuning",
		]);

		const parentRows = container.querySelectorAll(
			'li[data-thread-id="t-parent"]',
		);
		expect(parentRows).toHaveLength(1);
		const parentRow = parentRows[0];
		if (!(parentRow instanceof HTMLElement)) {
			throw new Error("missing parent row");
		}
		expect(parentRow.textContent).toContain("Subagent waiting");
		expect(parentRow.querySelectorAll(".ancestry")).toHaveLength(1);
		expect(
			within(parentRow).queryByRole("button", { name: "Review approval" }),
		).toBeNull();

		const childRows = container.querySelectorAll(
			'li[data-thread-id="t-child"]',
		);
		expect(childRows).toHaveLength(1);
		const childRow = childRows[0];
		if (!(childRow instanceof HTMLElement)) {
			throw new Error("missing child row");
		}
		expect(
			within(childRow).getByRole("button", { name: "Review approval" }),
		).toBeTruthy();

		await fireEvent.click(
			within(childRow).getByRole("button", { name: "Review approval" }),
		);
		expect(onReviewRequest).toHaveBeenCalledTimes(1);
		expect(onReviewRequest.mock.calls[0]?.[0]).toBe(childReq);
		expect(base.onSelect).not.toHaveBeenCalled();

		await fireEvent.click(
			within(childRow).getByRole("button", { name: /Child/ }),
		);
		expect(base.onSelect).toHaveBeenCalledTimes(1);
		expect(base.onSelect).toHaveBeenCalledWith("t-child");

		await fireEvent.click(
			within(parentRow).getByRole("button", { name: /Parent/ }),
		);
		expect(base.onSelect).toHaveBeenLastCalledWith("t-parent");
	});

	test("shows a direct parent's own reason and Subagent waiting once beside its waiting child", async () => {
		const parent: ThreadSummary = {
			...thread,
			id: "t-parent",
			title: "Parent task",
			status: "active",
			activeFlags: ["waitingOnApproval"],
		};
		const child: ThreadSummary = {
			...thread,
			id: "t-child",
			title: "Child task",
			status: "active",
			activeFlags: ["waitingOnUserInput"],
		};
		const { container } = render(ThreadList, {
			props: props([parent, child], {
				requests: [
					approval("t-parent", 11),
					approval("t-parent", 11),
					approval("t-parent", 12),
					question("t-child", 21),
					question("t-child", 21),
				],
				knownChildren: { "t-parent": ["t-child"] },
				waitingThreadIds: new Set(["t-parent", "t-child"]),
				bubbledWaitingIds: new Set<string>(),
			}),
		});

		expect(buttonText(stateFilterButton("Waiting 2"))).toBe("Waiting 2");
		expect(buttonText(stateFilterButton("All 2"))).toBe("All 2");
		expect(rowTitles(container)).toEqual(["Parent task", "Child task"]);
		expect(container.querySelectorAll("button.thread")).toHaveLength(2);

		const parentRows = container.querySelectorAll(
			'li[data-thread-id="t-parent"]',
		);
		expect(parentRows).toHaveLength(1);
		const parentRow = parentRows[0];
		if (!(parentRow instanceof HTMLElement)) {
			throw new Error("missing parent row");
		}
		expect(parentRow.textContent).toContain("needs approval");
		expect(parentRow.textContent).toContain("Subagent waiting");
		expect(parentRow.querySelectorAll(".ancestry")).toHaveLength(1);
		expect(parentRow.textContent).toContain("1 more reason");
		expect(parentRow.textContent).not.toContain("needs an answer");
		expect(parentRow.textContent).not.toContain("more waiting");

		const childRows = container.querySelectorAll(
			'li[data-thread-id="t-child"]',
		);
		expect(childRows).toHaveLength(1);
		const childRow = childRows[0];
		if (!(childRow instanceof HTMLElement)) {
			throw new Error("missing child row");
		}
		expect(childRow.textContent).toContain("needs an answer");
		expect(childRow.querySelectorAll(".ancestry")).toHaveLength(0);
		expect(childRow.textContent).not.toContain("Subagent waiting");
		expect(childRow.textContent).not.toContain("more reason");

		const search = screen.getByRole("searchbox", {
			name: "Filter sidebar threads",
		});
		await fireEvent.input(search, { target: { value: "child" } });

		expect(buttonText(stateFilterButton("Waiting 2"))).toBe("Waiting 2");
		expect(rowTitles(container)).toEqual(["Parent task", "Child task"]);
		expect(
			container.querySelectorAll('li[data-thread-id="t-parent"]'),
		).toHaveLength(1);
		expect(
			container.querySelectorAll('li[data-thread-id="t-child"]'),
		).toHaveLength(1);
		expect(container.querySelectorAll("button.thread")).toHaveLength(2);
	});

	test("does not show Subagent waiting for a sole waiting thread in a self cycle", () => {
		const solo: ThreadSummary = {
			...thread,
			id: "t-solo",
			title: "Solo task",
			status: "active",
			activeFlags: ["waitingOnApproval"],
		};
		const { container } = render(ThreadList, {
			props: props([solo], {
				requests: [approval("t-solo", 31), approval("t-solo", 31)],
				knownChildren: { "t-solo": ["t-solo"] },
				waitingThreadIds: new Set(["t-solo"]),
				bubbledWaitingIds: new Set<string>(),
			}),
		});

		expect(buttonText(stateFilterButton("Waiting 1"))).toBe("Waiting 1");
		expect(buttonText(stateFilterButton("All 1"))).toBe("All 1");
		expect(rowTitles(container)).toEqual(["Solo task"]);
		expect(container.querySelectorAll("button.thread")).toHaveLength(1);
		const soloRows = container.querySelectorAll('li[data-thread-id="t-solo"]');
		expect(soloRows).toHaveLength(1);
		const soloRow = soloRows[0];
		if (!(soloRow instanceof HTMLElement)) {
			throw new Error("missing solo row");
		}
		expect(soloRow.textContent).toContain("needs approval");
		expect(soloRow.querySelectorAll(".ancestry")).toHaveLength(0);
		expect(soloRow.textContent).not.toContain("Subagent waiting");
		expect(soloRow.textContent).not.toContain("more reason");
		expect(soloRow.textContent).not.toContain("more waiting");
	});

	test("pins waiting threads under the Working filter outside the selected subtotal", () => {
		localStorage.setItem(filterKey, "working");
		const working: ThreadSummary = {
			...thread,
			id: "t-working",
			title: "Working task",
			status: "active",
		};
		const waiting: ThreadSummary = {
			...thread,
			id: "t-waiting",
			title: "Waiting task",
			status: "active",
		};
		const { container } = render(ThreadList, {
			props: props([working, waiting], {
				requests: [approval("t-waiting", 41)],
			}),
		});
		expect(stateFilterButton("Working 1").getAttribute("aria-pressed")).toBe(
			"true",
		);
		expect(buttonText(stateFilterButton("Waiting 1"))).toBe("Waiting 1");
		expect(container.querySelector(".count")?.textContent).toBe("1");
		const pinned = container.querySelector(".pinned-group");
		if (!(pinned instanceof HTMLElement)) throw new Error("missing pinned");
		expect(rowTitles(pinned)).toEqual(["Waiting task"]);
		expect(rowTitles(container)).toEqual(["Waiting task", "Working task"]);
	});

	test("distinguishes identical titles by a stable ID suffix", () => {
		const first: ThreadSummary = { ...thread, id: "thread-1a" };
		const second: ThreadSummary = { ...thread, id: "thread-2a" };
		const { container } = render(ThreadList, {
			props: props([first, second]),
		});
		const rows = [...container.querySelectorAll("button.thread")];
		expect(rows[0]?.textContent).toContain("#1a");
		expect(rows[1]?.textContent).toContain("#2a");
		expect(rows[0]?.textContent).not.toContain("#2a");
	});

	test("emits Review approval and Answer question as distinct intents with the received object", async () => {
		const a: ThreadSummary = {
			...thread,
			id: "t-a",
			title: "Alpha approval",
			status: "active",
		};
		const b: ThreadSummary = {
			...thread,
			id: "t-b",
			title: "Beta question",
			status: "active",
		};
		const reqA = approval("t-a", 11);
		const reqB = question("t-b", 22);
		const onReviewRequest = vi.fn<(request: ServerRequest) => void>();
		const base = props([a, b], {
			requests: [reqA, reqB],
			decisionHeads: [reqA, reqB],
			onReviewRequest,
		});
		const { container } = render(ThreadList, { props: base });
		const rowsById = new Map(
			[...container.querySelectorAll("li[data-thread-id]")].map((el) => [
				el.getAttribute("data-thread-id"),
				el,
			]),
		);
		const rowA = rowsById.get("t-a");
		const rowB = rowsById.get("t-b");
		if (!(rowA instanceof HTMLElement) || !(rowB instanceof HTMLElement)) {
			throw new Error("missing rows");
		}

		await fireEvent.click(
			within(rowA).getByRole("button", { name: "Review approval" }),
		);
		expect(onReviewRequest).toHaveBeenCalledTimes(1);
		expect(onReviewRequest.mock.calls[0]?.[0]).toBe(reqA);
		expect(base.onSelect).not.toHaveBeenCalled();

		await fireEvent.click(
			within(rowB).getByRole("button", { name: "Answer question" }),
		);
		expect(onReviewRequest).toHaveBeenCalledTimes(2);
		expect(onReviewRequest.mock.calls[1]?.[0]).toBe(reqB);
		expect(base.onSelect).not.toHaveBeenCalled();

		await fireEvent.click(within(rowA).getByRole("button", { name: /Alpha/ }));
		expect(base.onSelect).toHaveBeenCalledTimes(1);
		expect(base.onSelect).toHaveBeenCalledWith("t-a");
		expect(onReviewRequest).toHaveBeenCalledTimes(2);
	});

	test.each(["resolved", "filtered"])(
		"hands off review focus when %s",
		async (reason) => {
			const prompt = document.createElement("textarea");
			prompt.id = "prompt";
			document.body.append(prompt);
			try {
				const view = render(ThreadList, {
					props: props([thread], {
						requests: [approval(thread.id, 1)],
						onReviewRequest: vi.fn(),
					}),
				});
				screen.getByRole("button", { name: "Review approval" }).focus();
				if (reason === "filtered") {
					await fireEvent.input(
						screen.getByRole("searchbox", { name: "Filter sidebar threads" }),
						{ target: { value: "unmatched" } },
					);
				}
				await view.rerender({ requests: [], decisionHeads: [] });
				expect(document.activeElement).toBe(prompt);
			} finally {
				prompt.remove();
			}
		},
	);

	test("offers no review action without a delivered head and disables it while disabled", async () => {
		const flagged: ThreadSummary = {
			...thread,
			id: "t-flagged",
			title: "Flagged task",
			status: "active",
			activeFlags: ["waitingOnApproval"],
		};
		const parent: ThreadSummary = {
			...thread,
			id: "t-parent",
			title: "Parent task",
		};
		const child: ThreadSummary = {
			...thread,
			id: "t-child",
			title: "Child task",
			status: "active",
		};
		const legacy: ThreadSummary = {
			...thread,
			id: "t-legacy",
			title: "Legacy task",
		};
		const childReq = approval("t-child", 5);
		const onReviewRequest = vi.fn<(request: ServerRequest) => void>();
		const view = render(ThreadList, {
			props: props([flagged, parent, child, legacy], {
				requests: [childReq],
				knownChildren: { "t-parent": ["t-child"] },
				waitingThreadIds: new Set(["t-legacy"]),
				onReviewRequest,
			}),
		});
		const { container } = view;
		const rowsById = new Map(
			[...container.querySelectorAll("li[data-thread-id]")].map((el) => [
				el.getAttribute("data-thread-id"),
				el,
			]),
		);
		const flaggedRow = rowsById.get("t-flagged");
		const parentRow = rowsById.get("t-parent");
		const childRow = rowsById.get("t-child");
		const legacyRow = rowsById.get("t-legacy");
		if (
			!(flaggedRow instanceof HTMLElement) ||
			!(parentRow instanceof HTMLElement) ||
			!(childRow instanceof HTMLElement) ||
			!(legacyRow instanceof HTMLElement)
		) {
			throw new Error("missing rows");
		}
		expect(flaggedRow.textContent).toContain("needs approval");
		expect(
			within(flaggedRow).queryByRole("button", { name: "Review approval" }),
		).toBeNull();
		expect(legacyRow.textContent).toContain("details unavailable");
		expect(
			within(legacyRow).queryByRole("button", { name: "Review approval" }),
		).toBeNull();
		expect(
			within(parentRow).queryByRole("button", { name: "Review approval" }),
		).toBeNull();
		expect(
			within(childRow).getByRole("button", { name: "Review approval" }),
		).toBeTruthy();

		await view.rerender({ decisionHeads: [] });
		expect(
			within(childRow).queryByRole("button", { name: "Review approval" }),
		).toBeNull();

		await view.rerender({ decisionHeads: [childReq], disabled: true });
		const review = within(childRow).getByRole("button", {
			name: "Review approval",
		}) as HTMLButtonElement;
		expect(review.disabled).toBe(true);
		await fireEvent.click(review);
		expect(onReviewRequest).not.toHaveBeenCalled();
	});

	test("pins a request-only child source outside the query with its own review intent", async () => {
		const working: ThreadSummary = {
			...thread,
			id: "t-working",
			title: "Working task",
			status: "active",
		};
		const childReq = approval("t-child-only", 6);
		const onReviewRequest = vi.fn<(request: ServerRequest) => void>();
		const base = props([working], {
			requests: [childReq],
			decisionHeads: [childReq],
			onReviewRequest,
		});
		const { container } = render(ThreadList, { props: base });
		const search = screen.getByRole("searchbox", {
			name: "Filter sidebar threads",
		});
		await fireEvent.input(search, { target: { value: "zzz-no-match" } });

		expect(container.querySelector(".count")?.textContent).toBe("0");
		const pinned = container.querySelector(".pinned-group");
		if (!(pinned instanceof HTMLElement)) throw new Error("missing pinned");
		expect(rowTitles(pinned)).toEqual(["Untitled thread"]);
		await fireEvent.click(
			within(pinned).getByRole("button", { name: "Review approval" }),
		);
		expect(onReviewRequest.mock.calls[0]?.[0]).toBe(childReq);
		expect(base.onSelect).not.toHaveBeenCalled();
	});

	test("defers reordering a focused row until blur while updating its status", async () => {
		const first: ThreadSummary = {
			...thread,
			id: "t-first",
			title: "First task",
		};
		const second: ThreadSummary = {
			...thread,
			id: "t-second",
			title: "Second task",
			status: "active",
		};
		const req = approval("t-second", 31);
		const view = render(ThreadList, { props: props([first, second]) });
		const { container } = view;
		const secondButton = container.querySelectorAll("button.thread")[1];
		if (!(secondButton instanceof HTMLButtonElement)) {
			throw new Error("missing second row");
		}
		secondButton.focus();
		await fireEvent.focusIn(secondButton);

		await view.rerender({ requests: [req] });
		expect(rowTitles(container)).toEqual(["First task", "Second task"]);
		expect(document.activeElement).toBe(secondButton);
		expect(secondButton.textContent).toContain("needs approval");
		await fireEvent.pointerDown(secondButton, { button: 0 });
		await fireEvent.pointerUp(secondButton);
		await view.rerender({ requests: [req] });
		expect(rowTitles(container)).toEqual(["First task", "Second task"]);

		await fireEvent.focusOut(secondButton);
		secondButton.blur();
		await view.rerender({ requests: [req] });
		expect(rowTitles(container)).toEqual(["Second task", "First task"]);
	});

	test("keeps a pressed row in place when another thread starts waiting", async () => {
		const other = { ...thread, id: "other", title: "Other" };
		const view = render(ThreadList, { props: props([thread, other]) });
		const first = screen.getByRole("button", { name: /^Plan\b/ });
		await fireEvent.pointerDown(first, { button: 0, pointerId: 7 });
		await view.rerender({ requests: [approval(other.id, 2)] });
		expect(rowTitles(view.container)).toEqual(["Plan", "Other"]);
		expect(
			screen.getByRole("button", { name: /^Other\b/ }).textContent,
		).toContain("needs approval");
		await fireEvent.pointerUp(first, { pointerId: 7 });
		expect(rowTitles(view.container)).toEqual(["Other", "Plan"]);
	});

	test("defers reordering a pressed row until release", async () => {
		const first: ThreadSummary = {
			...thread,
			id: "t-first",
			title: "First task",
		};
		const second: ThreadSummary = {
			...thread,
			id: "t-second",
			title: "Second task",
			status: "active",
		};
		const req = approval("t-second", 32);
		const base = props([first, second]);
		const view = render(ThreadList, { props: base });
		const { container } = view;
		const secondButton = container.querySelectorAll("button.thread")[1];
		if (!(secondButton instanceof HTMLButtonElement)) {
			throw new Error("missing second row");
		}
		secondButton.focus();
		await fireEvent.focusIn(secondButton);
		await fireEvent.pointerDown(secondButton, { button: 0, pointerId: 7 });

		await view.rerender({ requests: [req] });
		expect(rowTitles(container)).toEqual(["First task", "Second task"]);

		await fireEvent.focusOut(secondButton);
		secondButton.blur();
		await view.rerender({ requests: [req] });
		expect(rowTitles(container)).toEqual(["First task", "Second task"]);

		await fireEvent.pointerUp(document.body, { pointerId: 99 });
		await view.rerender({ requests: [req] });
		expect(rowTitles(container)).toEqual(["First task", "Second task"]);

		await fireEvent.pointerUp(document.body, { pointerId: 7 });
		await view.rerender({ requests: [req] });
		expect(rowTitles(container)).toEqual(["Second task", "First task"]);

		await fireEvent.pointerDown(
			screen.getByRole("button", { name: /^Second task/ }),
			{ button: 0, pointerId: 8 },
		);
		await view.rerender({ requests: [] });
		expect(rowTitles(container)).toEqual(["Second task", "First task"]);

		await fireEvent.pointerCancel(document.body, { pointerId: 8 });
		await view.rerender({ requests: [] });
		expect(rowTitles(container)).toEqual(["First task", "Second task"]);
		expect(base.onSelect).not.toHaveBeenCalled();
		expect(base.onNew).not.toHaveBeenCalled();
	});

	test("preserves loaded rows and the active thread across a paging failure and retry", async () => {
		const a: ThreadSummary = { ...thread, id: "t-a", title: "Alpha task" };
		const b: ThreadSummary = { ...thread, id: "t-b", title: "Beta task" };
		const c: ThreadSummary = { ...thread, id: "t-c", title: "Gamma task" };
		const base = props([a, b], { activeId: "t-b" });
		const view = render(ThreadList, {
			props: { ...base, hasMore: true },
		});
		const { container } = view;

		await view.rerender({ loading: true });
		expect(rowTitles(container)).toEqual(["Alpha task", "Beta task"]);
		expect(
			container
				.querySelectorAll("button.thread")[1]
				?.getAttribute("aria-current"),
		).toBe("true");

		await view.rerender({ loading: false, hasMore: true });
		await fireEvent.click(
			screen.getByRole("button", { name: "Load more threads" }),
		);
		expect(base.onLoadMore).toHaveBeenCalledTimes(1);
		expect(rowTitles(container)).toEqual(["Alpha task", "Beta task"]);

		await view.rerender({ threads: [a, b, c] });
		expect(rowTitles(container)).toEqual([
			"Alpha task",
			"Beta task",
			"Gamma task",
		]);
		const currents = container.querySelectorAll('[aria-current="true"]');
		expect(currents).toHaveLength(1);
		expect(currents[0]?.textContent).toContain("Beta task");
	});
});
