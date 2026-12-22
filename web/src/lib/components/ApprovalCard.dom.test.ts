import { cleanup, fireEvent, render, within } from "@testing-library/svelte";
import type { Window as HappyWindow } from "happy-dom";
import { afterEach, describe, expect, type Mock, test, vi } from "vitest";
import ApprovalCard from "#lib/components/ApprovalCard.svelte";
import type { ApprovalRequest, FileChange } from "#lib/types.ts";

declare const happyDOM: HappyWindow["happyDOM"];

afterEach(cleanup);

const commandRequest: ApprovalRequest = {
	id: "req-1",
	method: "item/commandExecution/requestApproval",
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "run-1/2",
	title: "Run ls",
	detail: "ls",
	reason: null,
};

const fileRequest: ApprovalRequest = {
	id: "req-2",
	method: "item/fileChange/requestApproval",
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "fc-2",
	title: "Apply changes",
	detail: "",
	reason: null,
};

const rewrite: FileChange = {
	path: "b.txt",
	kind: "update",
	diff: "--- a/b.txt\n+++ b/b.txt\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+gamma\n",
	additions: 1,
	deletions: 1,
	diffOmitted: false,
};

function props(request: ApprovalRequest, changes: readonly FileChange[] = []) {
	return {
		request,
		changes,
		position: 1,
		total: 1,
		subagent: null,
		onDecision: vi.fn(() => true),
	};
}

function requestDetails(container: HTMLElement): HTMLElement {
	const details = container.querySelector<HTMLElement>(
		'[aria-label="Request details"]',
	);
	if (details === null) throw new Error("no request details region");
	return details;
}

function mockScrolling(details: HTMLElement) {
	const scrollBy = vi.fn();
	const scrollTo = vi.fn();
	const metrics = { scrollBy, scrollTo, scrollHeight: 1000, clientHeight: 200 };
	for (const [name, value] of Object.entries(metrics)) {
		Object.defineProperty(details, name, { value, configurable: true });
	}
	return { scrollBy, scrollTo };
}

function lastTop(scroll: Mock): number {
	const options = scroll.mock.lastCall?.[0] as { top: number } | undefined;
	if (options === undefined) throw new Error("the details did not scroll");
	return options.top;
}

function clickWithPointerId(
	element: Element,
	pointerId: number,
	pointerType = "",
	detail = 0,
) {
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

describe("approval card", () => {
	test.each(["add", "delete"])("accepts a zero-byte file %s", async (kind) => {
		const input = props(fileRequest, [
			{ ...rewrite, kind, diff: "", additions: 0, deletions: 0 },
		]);
		const { container } = render(ApprovalCard, { props: input });
		await fireEvent.click(
			within(container).getByRole("button", { name: "Accept" }),
		);
		expect(input.onDecision).toHaveBeenCalledOnce();
	});

	test("an ID-less Accept click cannot consume a held Decline press", async () => {
		const input = props(commandRequest);
		const { container } = render(ApprovalCard, { props: input });
		const card = within(container);
		const accept = card.getByRole("button", { name: "Accept" });
		const decline = card.getByRole("button", { name: "Decline" });
		await fireEvent.pointerDown(decline, { pointerId: 7 });
		await fireEvent.pointerDown(accept, { pointerId: 8 });
		await fireEvent.pointerCancel(accept, { pointerId: 8 });
		await fireEvent(
			accept,
			new MouseEvent("click", { bubbles: true, detail: 1 }),
		);
		expect(input.onDecision).not.toHaveBeenCalled();
		await fireEvent(
			decline,
			new MouseEvent("click", { bubbles: true, detail: 1 }),
		);
		expect(input.onDecision.mock.calls).toEqual([[commandRequest, "decline"]]);
	});
	test.each([0, -1])(
		"refuses a canceled positive-detail click with pointer ID %i",
		async (pointerId) => {
			const input = props(commandRequest);
			const { container } = render(ApprovalCard, { props: input });
			const button = within(container).getByRole("button", { name: "Accept" });
			await fireEvent.pointerDown(button, { pointerId: 8 });
			await fireEvent.pointerCancel(button, { pointerId: 8 });
			await fireEvent(
				button,
				new PointerEvent("click", { bubbles: true, pointerId, detail: 1 }),
			);
			expect(input.onDecision).not.toHaveBeenCalled();
			await fireEvent(
				button,
				new PointerEvent("click", { bubbles: true, pointerId, detail: 0 }),
			);
			expect(input.onDecision).toHaveBeenCalledOnce();
		},
	);
	test("refuses an ID-less mouse click after pointer cancellation", async () => {
		const input = props(commandRequest);
		const { container } = render(ApprovalCard, { props: input });
		const button = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(button, { pointerId: 8 });
		await fireEvent.pointerCancel(button, { pointerId: 8 });
		await fireEvent(
			button,
			new MouseEvent("click", { bubbles: true, detail: 1 }),
		);
		expect(input.onDecision).not.toHaveBeenCalled();
		await fireEvent(
			button,
			new MouseEvent("click", { bubbles: true, detail: 0 }),
		);
		expect(input.onDecision).toHaveBeenCalledOnce();
	});
	test("keeps the actions outside the scrolling details", () => {
		const { container } = render(ApprovalCard, {
			props: props(commandRequest),
		});
		const details = container.querySelector<HTMLElement>(
			'[aria-label="Request details"]',
		);
		if (details === null) throw new Error("no request details region");
		expect(
			within(details).queryByRole("button", { name: "Accept" }),
		).toBeNull();
		expect(container.querySelector(".request-actions")?.contains(details)).toBe(
			false,
		);
	});

	test.each([
		["a", "acceptForSession"],
		["n", "decline"],
	])(
		"focused card sends %s as %s on the first press",
		async (key, decision) => {
			const input = props(commandRequest);
			const view = render(ApprovalCard, { props: input });
			const heading = view.getByRole("heading");
			heading.focus();
			await fireEvent.keyDown(heading, { key });
			expect(input.onDecision.mock.calls).toEqual([[commandRequest, decision]]);
		},
	);

	test("the thread grant sends the persistent approval decision", async () => {
		const input = props(commandRequest);
		const { container } = render(ApprovalCard, { props: input });
		await fireEvent.click(
			within(container).getByRole("button", { name: "Accept for thread" }),
		);
		expect(input.onDecision.mock.calls).toEqual([
			[commandRequest, "acceptForSession"],
		]);
	});

	test("a refused accept stays on the card and says nothing was sent", async () => {
		const onDecision = vi.fn(() => false);
		const { container } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision },
		});
		await fireEvent.click(
			within(container).getByRole("button", { name: "Accept" }),
		);
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
		expect(within(container).getByRole("alert").textContent).toMatch(
			/could not be sent/,
		);
	});

	test("a sent accept shows no refusal", async () => {
		const input = props(commandRequest);
		const { container } = render(ApprovalCard, { props: input });
		await fireEvent.click(
			within(container).getByRole("button", { name: "Accept" }),
		);
		expect(input.onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
		expect(within(container).queryByRole("alert")).toBeNull();
	});

	test("y accepts and Escape cancels and interrupts", async () => {
		const request = commandRequest;
		const onDecision = vi.fn(() => true);
		const { container } = render(ApprovalCard, {
			props: { ...props(request), onDecision },
		});
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		expect(onDecision).toHaveBeenLastCalledWith(request, "accept");
		await fireEvent.keyDown(card, { key: "Escape" });
		expect(onDecision).toHaveBeenLastCalledWith(request, "cancel");
	});

	test("ignores a shortcut pressed with Ctrl, Meta or Alt", () => {
		const onDecision = vi.fn(() => true);
		const { container } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision },
		});
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		for (const modifier of ["ctrlKey", "metaKey", "altKey"] as const) {
			const chord = new KeyboardEvent("keydown", {
				key: "a",
				bubbles: true,
				cancelable: true,
				[modifier]: true,
			});
			const notHandled = card.dispatchEvent(chord);
			expect(notHandled, modifier).toBe(true);
		}
		expect(onDecision).not.toHaveBeenCalled();
	});

	test("scrolls the details from the title and the actions with the keyboard", async () => {
		const { container } = render(ApprovalCard, {
			props: props(commandRequest),
		});
		const { scrollBy, scrollTo } = mockScrolling(requestDetails(container));
		const title = container.querySelector("h2");
		if (title === null) throw new Error("no approval title");
		const accept = within(container).getByRole("button", { name: "Accept" });
		const cancel = within(container).getByRole("button", {
			name: "Cancel and interrupt",
		});

		expect(await fireEvent.keyDown(title, { key: "ArrowDown" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(48);
		expect(await fireEvent.keyDown(title, { key: "ArrowUp" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(-48);

		expect(await fireEvent.keyDown(accept, { key: "PageDown" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(152);
		expect(await fireEvent.keyDown(cancel, { key: "PageUp" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(-152);

		expect(await fireEvent.keyDown(title, { key: "Home" })).toBe(false);
		expect(lastTop(scrollTo)).toBe(0);
		expect(await fireEvent.keyDown(cancel, { key: "End" })).toBe(false);
		expect(lastTop(scrollTo)).toBe(1000);
	});

	test("leaves scrolling keys to the browser inside the details, with a modifier, and without overflow", async () => {
		const { container } = render(ApprovalCard, {
			props: props(commandRequest),
		});
		const details = requestDetails(container);
		const { scrollBy, scrollTo } = mockScrolling(details);
		const title = container.querySelector("h2");
		const command = details.querySelector("pre");
		if (title === null || command === null) throw new Error("no approval card");

		expect(await fireEvent.keyDown(command, { key: "PageDown" })).toBe(true);
		expect(
			await fireEvent.keyDown(title, { key: "PageDown", ctrlKey: true }),
		).toBe(true);
		expect(
			await fireEvent.keyDown(title, { key: "PageDown", altKey: true }),
		).toBe(true);
		Object.defineProperty(details, "scrollHeight", {
			value: 200,
			configurable: true,
		});
		expect(await fireEvent.keyDown(title, { key: "End" })).toBe(true);
		expect(scrollBy).not.toHaveBeenCalled();
		expect(scrollTo).not.toHaveBeenCalled();
	});

	test("shows a nested exec approval with its command and no eval name", () => {
		const { container } = render(ApprovalCard, {
			props: props(commandRequest),
		});
		expect(container.querySelector("h2")?.textContent).toBe(
			"Run this command?",
		);
		const details = container.querySelector<HTMLElement>(
			'[aria-label="Request details"]',
		);
		expect(details?.textContent).toContain("ls");
		expect(container.textContent).not.toContain("eval");
	});

	test("shows a rewrite change as a diff in a file-change approval", () => {
		const { container } = render(ApprovalCard, {
			props: props(fileRequest, [rewrite]),
		});
		expect(container.querySelector("h2")?.textContent).toBe(
			"Apply these changes?",
		);
		const cards = container.querySelectorAll<HTMLDetailsElement>(
			"details.file-change",
		);
		expect(cards).toHaveLength(1);
		expect(cards[0]?.open).toBe(true);
		const summary = cards[0]?.querySelector("summary")?.textContent ?? "";
		expect(summary).toContain("Changed");
		expect(summary).toContain("b.txt");
		expect(summary).toContain("+1 −1");
		expect(cards[0]?.querySelector("del")?.textContent).toBe("-beta");
		expect(cards[0]?.querySelector("ins")?.textContent).toBe("+gamma");
	});

	test("shows two identical changes as two diffs", () => {
		const { container } = render(ApprovalCard, {
			props: props(fileRequest, [rewrite, rewrite]),
		});
		const cards = container.querySelectorAll("details.file-change");
		expect(cards).toHaveLength(2);
		for (const card of cards) {
			expect(card.querySelector("ins")?.textContent).toBe("+gamma");
		}
	});

	test("shows escalation notice only when request.escalated is true", () => {
		const { container, unmount } = render(ApprovalCard, {
			props: props({ ...commandRequest, escalated: true }),
		});
		const notice = container.querySelector(".escalated");
		expect(document.activeElement?.getAttribute("aria-describedby")).toBe(
			notice?.id,
		);
		expect(container.querySelector('[role="status"]')).toBeNull();
		expect(notice?.textContent?.trim()).toBe(
			"Escalated: this command runs outside the harness sandbox.",
		);
		unmount();

		const plain = render(ApprovalCard, {
			props: props({ ...commandRequest, escalated: false }),
		});
		expect(plain.container.querySelector(".escalated")).toBeNull();
	});

	test("shows source, working directory, escalation and reason before the command evidence", () => {
		const { container } = render(ApprovalCard, {
			props: {
				...props({
					...commandRequest,
					detail: "run-target",
					cwd: "/work/real",
					escalated: true,
					reason: "needs disk",
				}),
				sourceTitle: "Owner title",
				folder: "/home/thread",
				subagent: "Child title",
			},
		});
		expect(container.textContent).toContain("Owner title");
		expect(container.textContent).toContain("From subagent Child title");
		expect(container.textContent).toContain("Working directory: /work/real");
		expect(container.textContent).toContain("Thread folder: /home/thread");
		const text = container.textContent ?? "";
		expect(text.indexOf("Owner title")).toBeLessThan(
			text.indexOf("Working directory"),
		);
		expect(text.indexOf("Working directory")).toBeLessThan(
			text.indexOf("needs disk"),
		);
		expect(text.indexOf("needs disk")).toBeLessThan(text.indexOf("run-target"));
	});

	test("labels a known thread folder without calling it the working directory", () => {
		const { container } = render(ApprovalCard, {
			props: { ...props(commandRequest), folder: "/home/thread" },
		});
		expect(container.textContent).toContain("thread-1");
		expect(container.textContent).toContain("Thread folder: /home/thread");
		expect(container.textContent).toContain("Execution directory unavailable.");
		expect(container.textContent).not.toContain("Working directory:");
	});

	test("collapses a three-line command behind its source line count and expands the full source", async () => {
		const { container } = render(ApprovalCard, {
			props: props({ ...commandRequest, detail: "one\ntwo\nthree" }),
		});
		const toggle = within(container).getByRole("button", {
			name: "Command · 3 lines",
		});
		expect(toggle.getAttribute("aria-expanded")).toBe("false");
		expect(container.querySelector(".command-preview")?.textContent).toBe(
			"one",
		);
		expect(
			container.querySelector<HTMLElement>("#request-command-full")?.hidden,
		).toBe(true);
		await fireEvent.click(toggle);
		expect(toggle.getAttribute("aria-expanded")).toBe("true");
		expect(
			container.querySelector<HTMLElement>("#request-command-full")?.hidden,
		).toBe(false);
		expect(container.textContent).toContain("three");
	});

	test("does not grant a missing command but still declines", async () => {
		const request = { ...commandRequest, detail: "  " };
		const input = props(request);
		const { container } = render(ApprovalCard, { props: input });
		const accept = within(container).getByRole("button", {
			name: "Accept",
		}) as HTMLButtonElement;
		const acceptForThread = within(container).getByRole("button", {
			name: "Accept for thread",
		}) as HTMLButtonElement;
		const decline = within(container).getByRole("button", {
			name: "Decline",
		}) as HTMLButtonElement;
		expect(accept.disabled).toBe(true);
		expect(acceptForThread.disabled).toBe(true);
		expect(decline.disabled).toBe(false);
		expect(container.textContent).toContain("Command unavailable.");
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		await fireEvent.keyDown(card, { key: "a" });
		expect(input.onDecision).not.toHaveBeenCalled();
		await fireEvent.click(decline);
		expect(input.onDecision.mock.calls).toEqual([[request, "decline"]]);
	});

	test("does not grant a file approval without offered changes but still cancels", async () => {
		const input = props(fileRequest);
		const { container } = render(ApprovalCard, { props: input });
		const accept = within(container).getByRole("button", {
			name: "Accept",
		}) as HTMLButtonElement;
		expect(accept.disabled).toBe(true);
		expect(container.textContent).toContain("Offered changes unavailable.");
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "Escape" });
		expect(input.onDecision.mock.calls).toEqual([[fileRequest, "cancel"]]);
	});

	test("canGrant false blocks pointer and keyboard grants while decline remains", async () => {
		const input = { ...props(commandRequest), canGrant: false };
		const { container } = render(ApprovalCard, { props: input });
		const accept = within(container).getByRole("button", {
			name: "Accept",
		}) as HTMLButtonElement;
		const acceptForThread = within(container).getByRole("button", {
			name: "Accept for thread",
		}) as HTMLButtonElement;
		const decline = within(container).getByRole("button", {
			name: "Decline",
		}) as HTMLButtonElement;
		expect(accept.disabled).toBe(true);
		expect(acceptForThread.disabled).toBe(true);
		expect(container.textContent).toContain("Grant unavailable");
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		await fireEvent.keyDown(card, { key: "a" });
		await fireEvent.click(accept);
		expect(input.onDecision).not.toHaveBeenCalled();
		await fireEvent.click(decline);
		expect(input.onDecision.mock.calls).toEqual([[commandRequest, "decline"]]);
	});

	test("a press bound to the first request reports stale instead of answering its successor", async () => {
		const onDecision = vi.fn(() => true);
		const onStale = vi.fn();
		const successor: ApprovalRequest = {
			...commandRequest,
			id: "req-9",
			detail: "pwd",
		};
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision, onStale },
		});
		let accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept);
		await rerender({ ...props(successor), onDecision, onStale });
		accept = within(container).getByRole("button", { name: "Accept" });
		const heading = within(container).getByRole("heading");
		await fireEvent.click(accept);
		expect(onDecision).not.toHaveBeenCalled();
		expect(onStale).toHaveBeenCalledTimes(1);
		expect(container.textContent).toContain("Already resolved");
		expect(document.activeElement).toBe(heading);
		accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept);
		await fireEvent.click(accept);
		expect(onDecision.mock.calls).toEqual([[successor, "accept"]]);
	});

	test("a press canceled while the decision is pending does not poison a fresh keyboard grant", async () => {
		const onDecision = vi.fn(() => true);
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision, pendingCapture: true },
		});
		const accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 41 });
		await fireEvent.pointerCancel(accept, { pointerId: 41 });
		await rerender({
			...props(commandRequest),
			onDecision,
			pendingCapture: false,
		});
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
	});

	test("canceling one pending press leaves another held press unable to grant, and a fresh keyboard grant then succeeds", async () => {
		const onDecision = vi.fn(() => true);
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision, pendingCapture: true },
		});
		let accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 51 });
		await fireEvent.pointerDown(accept, { pointerId: 52 });
		await fireEvent.pointerCancel(accept, { pointerId: 51 });
		await rerender({
			...props(commandRequest),
			onDecision,
			pendingCapture: false,
		});
		accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.click(accept);
		expect(onDecision).not.toHaveBeenCalled();
		expect(container.textContent).toContain(
			"This press started before the decision became available",
		);
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
	});

	test("losing capture releases only that press", async () => {
		const onDecision = vi.fn(() => true);
		const { container } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision },
		});
		const accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 81 });
		await fireEvent.lostPointerCapture(accept, { pointerId: 81 });
		await fireEvent.pointerDown(accept, { pointerId: 82 });
		await fireEvent.click(accept);
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
	});

	test("a press that lost capture still reports stale on its exact-id release", async () => {
		const onDecision = vi.fn(() => true);
		const onStale = vi.fn();
		const successor: ApprovalRequest = {
			...commandRequest,
			id: "req-9",
			detail: "pwd",
		};
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision, onStale },
		});
		let accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 91 });
		await fireEvent.lostPointerCapture(accept, { pointerId: 91 });
		await rerender({ ...props(successor), onDecision, onStale });
		accept = within(container).getByRole("button", { name: "Accept" });
		await clickWithPointerId(accept, 91);
		expect(onDecision).not.toHaveBeenCalled();
		expect(onStale).toHaveBeenCalledTimes(1);
		expect(container.textContent).toContain("Already resolved");
		accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 92 });
		await clickWithPointerId(accept, 92);
		expect(onDecision.mock.calls).toEqual([[successor, "accept"]]);
	});

	test("a fallback click after pointerup and capture loss cannot grant a press begun while pending", async () => {
		const onDecision = vi.fn(() => true);
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision, pendingCapture: true },
		});
		let accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 93 });
		await fireEvent.pointerDown(accept, { pointerId: 94 });
		await fireEvent.pointerUp(accept, { pointerId: 93 });
		await fireEvent.lostPointerCapture(accept, { pointerId: 93 });
		await rerender({
			...props(commandRequest),
			onDecision,
			pendingCapture: false,
		});
		accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.click(accept);
		expect(onDecision).not.toHaveBeenCalled();
		expect(container.textContent).toContain(
			"This press started before the decision became available",
		);
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
		accept = within(container).getByRole("button", { name: "Accept" });
		await clickWithPointerId(accept, 94);
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
	});

	test("an off-button release expires the press so a later click without a down is fresh", async () => {
		const onDecision = vi.fn(() => true);
		const successor: ApprovalRequest = {
			...commandRequest,
			id: "req-9",
			detail: "pwd",
		};
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision },
		});
		let accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 95 });
		await fireEvent.pointerUp(document.body, { pointerId: 95 });
		await rerender({ ...props(successor), onDecision });
		accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.click(accept);
		expect(onDecision.mock.calls).toEqual([[successor, "accept"]]);
		expect(container.textContent).not.toContain("Already resolved");
	});

	test("a held press on the first request does not stale the next request's keyboard grant but still cannot answer it on release", async () => {
		const onDecision = vi.fn(() => true);
		const successor: ApprovalRequest = {
			...commandRequest,
			id: "req-9",
			detail: "pwd",
		};
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision },
		});
		let accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 61 });
		await fireEvent.pointerDown(accept, { pointerId: 62 });
		await fireEvent.click(accept);
		expect(onDecision).not.toHaveBeenCalled();
		await clickWithPointerId(accept, 62);
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
		await rerender({ ...props(successor), onDecision });
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		expect(onDecision.mock.calls).toEqual([
			[commandRequest, "accept"],
			[successor, "accept"],
		]);
		accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.click(accept);
		expect(onDecision.mock.calls).toEqual([
			[commandRequest, "accept"],
			[successor, "accept"],
		]);
		expect(container.textContent).toContain("Already resolved");
	});

	test("a canceled press and an unrelated click cannot consume a held press, and a fresh keyboard grant succeeds", async () => {
		const onDecision = vi.fn(() => true);
		const { container, rerender } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision, pendingCapture: true },
		});
		let accept = within(container).getByRole("button", { name: "Accept" });
		await fireEvent.pointerDown(accept, { pointerId: 71 });
		await fireEvent.pointerDown(accept, { pointerId: 72 });
		await fireEvent.pointerCancel(accept, { pointerId: 71 });
		await rerender({
			...props(commandRequest),
			onDecision,
			pendingCapture: false,
		});
		accept = within(container).getByRole("button", { name: "Accept" });
		const textBeforeUnmatchedClick = container.textContent ?? "";
		await clickWithPointerId(accept, 71);
		expect(onDecision).not.toHaveBeenCalled();
		expect(container.textContent).not.toBe(textBeforeUnmatchedClick);
		expect(container.textContent).toContain("could not be matched");
		await clickWithPointerId(accept, 99);
		expect(onDecision).not.toHaveBeenCalled();
		expect(container.textContent).toContain("could not be matched");
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y" });
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
		accept = within(container).getByRole("button", { name: "Accept" });
		await clickWithPointerId(accept, 72);
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
		expect(container.textContent).toContain(
			"This press started before the decision became available",
		);
	});

	test.each([
		["Accept", "on-button", "accept"],
		["Accept", "off-button", "accept"],
		["Accept for thread", "on-button", "acceptForSession"],
		["Accept for thread", "off-button", "acceptForSession"],
	] as const)(
		"the %s press begun before its file evidence arrives cannot grant after the patch appears with an %s release",
		async (name, release, decision) => {
			const onDecision = vi.fn(() => true);
			const view = render(ApprovalCard, {
				props: {
					...props(fileRequest),
					onDecision,
					canGrant: false,
					pendingCapture: false,
				},
			});
			let button = within(view.container).getByRole("button", {
				name,
			}) as HTMLButtonElement;
			expect(button.disabled).toBe(true);
			expect(view.container.textContent).toContain(
				"Offered changes unavailable.",
			);
			await fireEvent.pointerDown(button, { pointerId: 101 });
			await view.rerender({
				...props(fileRequest, [rewrite]),
				onDecision,
				canGrant: true,
				pendingCapture: false,
			});
			const { container } = view;
			button = within(container).getByRole("button", {
				name,
			}) as HTMLButtonElement;
			expect(button.disabled).toBe(false);
			await fireEvent.pointerUp(
				button,
				release === "on-button"
					? { pointerId: 101, clientX: 0, clientY: 0 }
					: {
							pointerId: 101,
							pointerType: "touch",
							clientX: 999,
							clientY: 999,
						},
			);
			const textBeforeOrphanClick = container.textContent ?? "";
			await clickWithPointerId(button, 101);
			expect(onDecision).not.toHaveBeenCalled();
			expect(container.textContent).not.toBe(textBeforeOrphanClick);
			expect(container.textContent).toContain(
				release === "on-button"
					? "This press started before the decision became available"
					: "nothing was sent",
			);
			expect(container.textContent).not.toContain(
				release === "on-button"
					? "could not be matched"
					: "This press started before the decision became available",
			);
			await fireEvent.pointerDown(button, { pointerId: 102 });
			await fireEvent.pointerUp(button, { pointerId: 102 });
			await clickWithPointerId(button, 102);
			expect(onDecision.mock.calls).toEqual([[fileRequest, decision]]);
		},
	);

	test("an unmatched real pointer click is refused while assistive activations still grant", async () => {
		const onDecision = vi.fn(() => true);
		const { container } = render(ApprovalCard, {
			props: { ...props(commandRequest), onDecision },
		});
		const accept = within(container).getByRole("button", { name: "Accept" });
		const textBeforeOrphanClick = container.textContent ?? "";
		await clickWithPointerId(accept, 201);
		expect(onDecision).not.toHaveBeenCalled();
		expect(container.textContent).not.toBe(textBeforeOrphanClick);
		expect(container.textContent).toContain("nothing was sent");
		await clickWithPointerId(accept, 0, "touch");
		expect(onDecision).not.toHaveBeenCalled();
		await fireEvent(
			accept,
			new PointerEvent("click", {
				pointerId: -1,
				pointerType: "",
				bubbles: true,
				cancelable: true,
			}),
		);
		expect(onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
		await clickWithPointerId(accept, 0, "", 0);
		expect(onDecision.mock.calls).toEqual([
			[commandRequest, "accept"],
			[commandRequest, "accept"],
		]);
		await fireEvent.pointerDown(accept, { pointerId: 202 });
		await fireEvent.pointerCancel(accept, { pointerId: 202 });
		await fireEvent.pointerDown(accept, { pointerId: 203 });
		await fireEvent.pointerUp(document.body, { pointerId: 203 });
		await fireEvent.click(accept);
		expect(onDecision.mock.calls).toEqual([
			[commandRequest, "accept"],
			[commandRequest, "accept"],
			[commandRequest, "accept"],
		]);
	});

	test("reportStale does not steal focus to the heading while holdFocus holds focus elsewhere", async () => {
		const onDecision = vi.fn(() => true);
		const onStale = vi.fn();
		const successor: ApprovalRequest = {
			...commandRequest,
			id: "req-9",
			detail: "pwd",
		};
		const outside = document.createElement("button");
		outside.textContent = "Outside";
		document.body.appendChild(outside);
		try {
			outside.focus();
			const { container, rerender } = render(ApprovalCard, {
				props: {
					...props(commandRequest),
					onDecision,
					onStale,
					holdFocus: true,
				},
			});
			let accept = within(container).getByRole("button", { name: "Accept" });
			await fireEvent.pointerDown(accept);
			await rerender({
				...props(successor),
				onDecision,
				onStale,
				holdFocus: true,
			});
			expect(document.activeElement).toBe(outside);
			accept = within(container).getByRole("button", { name: "Accept" });
			await fireEvent.click(accept);
			expect(onDecision).not.toHaveBeenCalled();
			expect(onStale).toHaveBeenCalledTimes(1);
			expect(container.textContent).toContain("Already resolved");
			expect(document.activeElement).not.toBe(
				within(container).getByRole("heading"),
			);
			expect(document.activeElement).toBe(outside);
			await rerender({
				...props(successor),
				onDecision,
				onStale,
				holdFocus: false,
			});
			accept = within(container).getByRole("button", { name: "Accept" });
			await fireEvent.pointerDown(accept);
			await fireEvent.click(accept);
			expect(onDecision.mock.calls).toEqual([[successor, "accept"]]);
		} finally {
			outside.remove();
		}
	});

	test("held-key repeats never decide and a fresh press does", async () => {
		const input = props(commandRequest);
		const { container } = render(ApprovalCard, { props: input });
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		await fireEvent.keyDown(card, { key: "y", repeat: true });
		const heldEscape = new KeyboardEvent("keydown", {
			key: "Escape",
			repeat: true,
			bubbles: true,
			cancelable: true,
		});
		expect(card.dispatchEvent(heldEscape)).toBe(false);
		expect(heldEscape.defaultPrevented).toBe(true);
		expect(input.onDecision).not.toHaveBeenCalled();
		await fireEvent.keyDown(card, { key: "y" });
		expect(input.onDecision.mock.calls).toEqual([[commandRequest, "accept"]]);
	});

	test("shortcuts pressed outside the card decide nothing", async () => {
		const input = props(commandRequest);
		const outside = document.createElement("button");
		outside.textContent = "Outside";
		document.body.appendChild(outside);
		try {
			render(ApprovalCard, { props: input });
			outside.focus();
			await fireEvent.keyDown(outside, { key: "y" });
			expect(input.onDecision).not.toHaveBeenCalled();
		} finally {
			outside.remove();
		}
	});

	test("holdFocus leaves focus with its current owner", () => {
		const outside = document.createElement("button");
		outside.textContent = "Outside";
		document.body.appendChild(outside);
		try {
			outside.focus();
			render(ApprovalCard, {
				props: { ...props(commandRequest), holdFocus: true },
			});
			expect(document.activeElement).toBe(outside);
		} finally {
			outside.remove();
		}
	});

	test("Back navigates without deciding and is absent without onBack", async () => {
		const onBack = vi.fn();
		const input = { ...props(commandRequest), onBack };
		const { container, unmount } = render(ApprovalCard, { props: input });
		await fireEvent.click(
			within(container).getByRole("button", { name: "Back" }),
		);
		expect(onBack).toHaveBeenCalledTimes(1);
		expect(input.onDecision).not.toHaveBeenCalled();
		unmount();

		const plain = render(ApprovalCard, {
			props: props(commandRequest),
		});
		expect(
			within(plain.container).queryByRole("button", { name: "Back" }),
		).toBeNull();
	});

	test("keeps four actions in order with the persistence warning beside Accept for thread", () => {
		const { container } = render(ApprovalCard, {
			props: props(commandRequest),
		});
		const actions = container.querySelector(".request-actions");
		if (actions === null) throw new Error("no request actions");
		const buttons = [...actions.querySelectorAll("button")];
		expect(buttons.map((button) => button.textContent?.trim())).toEqual([
			"Accept",
			"Accept for thread",
			"Decline",
			"Cancel and interrupt",
		]);
		const warning = container.querySelector("#request-grant-warning");
		if (warning === null) throw new Error("no grant warning");
		expect(warning.textContent).toContain("survive restarts");
		const acceptForThread = within(container).getByRole("button", {
			name: "Accept for thread",
		});
		expect(warning.parentElement).toBe(acceptForThread.parentElement);
		expect(acceptForThread.getAttribute("aria-describedby")).toContain(
			warning.id,
		);
	});

	test("restores body scrolling when a taller dock fits the footer but not the full diff", async () => {
		let resize: () => void = vi.fn();
		vi.stubGlobal(
			"ResizeObserver",
			class {
				constructor(callback: () => void) {
					resize = callback;
				}
				observe = vi.fn();
				disconnect = vi.fn();
			},
		);
		try {
			const { container } = render(ApprovalCard, {
				props: props(fileRequest, [rewrite]),
			});
			const card = container.querySelector("section");
			if (card === null) throw new Error("no approval card");
			const body = requestDetails(container);
			body.style.minHeight = "80px";
			let height = 320;
			Object.defineProperties(card, {
				clientHeight: { get: () => height },
				scrollHeight: { get: () => 300 + body.offsetHeight },
			});
			Object.defineProperty(body, "offsetHeight", {
				get: () =>
					card.classList.contains("flow") ? 2000 : Math.max(80, height - 300),
			});
			resize();
			await Promise.resolve();
			expect(getComputedStyle(body).overflowY).toBe("visible");
			height = 700;
			resize();
			await Promise.resolve();
			expect(getComputedStyle(body).overflowY).toBe("auto");
		} finally {
			vi.unstubAllGlobals();
		}
	});

	test("lets a short dock shrink the scrollable card instead of scrolling its contents in the dock", () => {
		const root = document.documentElement;
		const fontSize = root.style.fontSize;
		root.style.fontSize = "16px";
		const viewport = { width: innerWidth, height: innerHeight };
		happyDOM.setViewport({ width: 667, height: 375 });
		try {
			const { container } = render(ApprovalCard, {
				props: props(commandRequest),
			});
			container.classList.add("dock", "deciding");
			const card = container.querySelector("section");
			if (card === null) throw new Error("no approval card");
			const style = getComputedStyle(card);
			expect(style.overflowY).toBe("auto");
			expect(getComputedStyle(requestDetails(container)).overflowY).toBe(
				"visible",
			);
			expect(style.flexShrink).toBe("1");
		} finally {
			happyDOM.setViewport(viewport);
			root.style.fontSize = fontSize;
		}
	});

	test("scrolls the whole card from the heading but leaves PageDown native inside details", async () => {
		const { container } = render(ApprovalCard, {
			props: props(commandRequest),
		});
		const details = requestDetails(container);
		const body = mockScrolling(details);
		Object.defineProperty(details, "scrollHeight", {
			value: 200,
			configurable: true,
		});
		Object.defineProperty(details, "clientHeight", {
			value: 200,
			configurable: true,
		});
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		const cardScrolling = mockScrolling(card);
		const heading = container.querySelector("h2");
		if (heading === null) throw new Error("no approval heading");

		const command = details.querySelector("pre");
		if (command === null) throw new Error("no command");
		expect(await fireEvent.keyDown(command, { key: "PageDown" })).toBe(true);
		expect(cardScrolling.scrollBy).not.toHaveBeenCalled();
		expect(cardScrolling.scrollTo).not.toHaveBeenCalled();

		expect(await fireEvent.keyDown(heading, { key: "ArrowDown" })).toBe(false);
		expect(lastTop(cardScrolling.scrollBy)).toBe(48);
		expect(await fireEvent.keyDown(heading, { key: "PageDown" })).toBe(false);
		expect(lastTop(cardScrolling.scrollBy)).toBe(152);
		expect(await fireEvent.keyDown(heading, { key: "End" })).toBe(false);
		expect(lastTop(cardScrolling.scrollTo)).toBe(1000);
		expect(body.scrollBy).not.toHaveBeenCalled();
		expect(body.scrollTo).not.toHaveBeenCalled();
	});

	test("expanded forty-line command reaches its last line through the whole-card scroll owner", async () => {
		const detail = Array.from(
			{ length: 40 },
			(_, index) => `line-${index + 1}`,
		).join("\n");
		const { container } = render(ApprovalCard, {
			props: props({ ...commandRequest, detail }),
		});
		const toggle = within(container).getByRole("button", {
			name: "Command · 40 lines",
		});
		await fireEvent.click(toggle);
		expect(toggle.getAttribute("aria-expanded")).toBe("true");

		const fullPre = container.querySelector<HTMLPreElement>(
			"#request-command-full",
		);
		if (fullPre === null) throw new Error("no full command");
		expect(fullPre.hidden).toBe(false);
		expect(fullPre.textContent).toContain("line-1");
		expect(fullPre.textContent).toContain("line-40");

		const details = requestDetails(container);
		const actions = container.querySelector(".request-actions");
		if (actions === null) throw new Error("no request actions");
		expect(details.contains(actions)).toBe(false);
		expect(actions.contains(details)).toBe(false);
		const position = details.compareDocumentPosition(actions);
		expect(position & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

		const body = mockScrolling(details);
		Object.defineProperty(details, "scrollHeight", {
			value: 200,
			configurable: true,
		});
		Object.defineProperty(details, "clientHeight", {
			value: 200,
			configurable: true,
		});
		const card = container.querySelector("section");
		if (card === null) throw new Error("no approval card");
		const cardScrolling = mockScrolling(card);
		const heading = container.querySelector("h2");
		if (heading === null) throw new Error("no approval heading");

		expect(await fireEvent.keyDown(heading, { key: "End" })).toBe(false);
		expect(lastTop(cardScrolling.scrollTo)).toBe(1000);
		expect(await fireEvent.keyDown(heading, { key: "ArrowDown" })).toBe(false);
		expect(lastTop(cardScrolling.scrollBy)).toBe(48);
		expect(body.scrollBy).not.toHaveBeenCalled();
		expect(body.scrollTo).not.toHaveBeenCalled();
	});
});
