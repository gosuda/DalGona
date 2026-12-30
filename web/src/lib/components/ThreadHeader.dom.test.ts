import { cleanup, fireEvent, render } from "@testing-library/svelte";
import { type ComponentProps, tick } from "svelte";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import ThreadHeader from "#lib/components/ThreadHeader.svelte";
import type { ThreadIdentityView } from "#lib/sidebar.ts";
import type { ModelOption, StatusInfo, TokenUsage } from "#lib/types.ts";

class MotionPreference extends EventTarget {
	readonly media = "(prefers-reduced-motion: reduce)";
	matches: boolean;

	constructor(reduced: boolean) {
		super();
		this.matches = reduced;
	}
}

function stubMotion(reduced: boolean): MotionPreference {
	const preference = new MotionPreference(reduced);
	vi.stubGlobal("matchMedia", () => preference);
	return preference;
}

const status: StatusInfo = {
	model: "local/qwen-test",
	approval: "auto",
	sandbox: "workspace-write",
	effort: "high",
};

const model: ModelOption = {
	id: "local/qwen-test",
	label: "Qwen",
	description: "A model",
	hidden: false,
	efforts: ["low", "medium", "high"],
	defaultEffort: "medium",
	presets: [],
	inputModalities: ["text"],
};

const usage: TokenUsage = {
	last: {
		totalTokens: 50_000,
		inputTokens: 50_000,
		cachedInputTokens: 0,
		cacheWriteInputTokens: 0,
		outputTokens: 0,
		reasoningOutputTokens: 0,
	},
	total: {
		totalTokens: 50_000,
		inputTokens: 50_000,
		cachedInputTokens: 0,
		cacheWriteInputTokens: 0,
		outputTokens: 0,
		reasoningOutputTokens: 0,
	},
	contextWindow: 200_000,
	estimatedContextTokens: null,
};

function identity(
	overrides: Partial<ThreadIdentityView> = {},
): ThreadIdentityView {
	return {
		id: "thread-1",
		title: "A thread title",
		project: "app",
		suffix: "",
		state: "idle",
		reason: null,
		remaining: 0,
		bubbled: false,
		updatedAt: null,
		model: "local/qwen-test",
		...overrides,
	};
}

function props(
	overrides: Partial<ComponentProps<typeof ThreadHeader>> = {},
): ComponentProps<typeof ThreadHeader> {
	return {
		identity: identity(),
		state: "idle",
		status,
		models: [model],
		selectedModel: "local/qwen-test",
		modelDisabled: false,
		usage,
		statusHide: [] as readonly string[],
		folder: "app",
		queued: 0,
		onOpenWaiting: vi.fn(),
		onOpenModel: vi.fn(),
		waitingCount: 0,
		...overrides,
	};
}

describe("ThreadHeader", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		stubMotion(false);
	});

	afterEach(() => {
		cleanup();
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("keeps the full title and collision suffix beside the state word and the full sample model", () => {
		const title = "A long thread title that stays whole";
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				identity: identity({ title, suffix: "x9", project: "app" }),
			}),
		});
		const heading = getByRole("heading", { name: /A long thread title/ });
		expect(heading.textContent).toContain(title);
		expect(heading.getAttribute("title")).toBe(title);
		expect(heading.textContent).toContain("app");
		expect(heading.textContent).toContain("#x9");
		expect(
			container.querySelector(".identity-row .tag")?.textContent,
		).toContain("Ready");
		expect(getByRole("button", { name: "local/qwen-test" }).textContent).toBe(
			"local/qwen-test",
		);
	});

	test("the Waiting button names the approval reason and count and emits open-waiting per activation", async () => {
		const onOpenWaiting = vi.fn();
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				state: "awaitingApproval",
				identity: identity({
					state: "awaitingApproval",
					reason: "needs approval",
					remaining: 1,
				}),
				waitingCount: 2,
				onOpenWaiting,
			}),
		});
		const button = getByRole("button", {
			name: /Waiting.*needs approval.*2 waiting threads.*1 more reason/,
		});
		expect(button.querySelector(".tag")).toBeNull();
		expect(button.parentElement?.querySelector(".tag")?.textContent).toBe(
			"? Waiting",
		);
		expect(button.querySelector(".waiting-mark")).toBeNull();
		expect(button.getAttribute("aria-label")).toBe(
			"Waiting · needs approval · 2 waiting threads · 1 more reason",
		);
		expect(container.querySelectorAll(".waiting-button")).toHaveLength(1);
		const visibleText = (button.textContent ?? "").replace(/\s+/g, " ").trim();
		expect(visibleText.match(/Waiting/g) ?? []).toHaveLength(0);
		expect(visibleText).toContain("· 2 waiting threads");
		expect(visibleText).toContain("· 1 more reason");
		expect(visibleText).not.toContain("1 more reasons");
		expect(visibleText).not.toContain("more waiting");
		expect(button.getAttribute("aria-label")).toContain("1 more reason");
		expect(button.getAttribute("aria-label")).not.toContain("1 more reasons");
		expect(button.getAttribute("aria-label")).not.toContain("more waiting");
		const siblingTagText =
			button.parentElement?.querySelector(".tag")?.textContent ?? "";
		expect(siblingTagText.match(/Waiting/g) ?? []).toHaveLength(1);
		const identityRowText =
			container.querySelector(".identity-row")?.textContent ?? "";
		expect(identityRowText.match(/Waiting/g) ?? []).toHaveLength(1);
		expect(visibleText.match(/needs approval/g)).toHaveLength(1);
		expect(button.getAttribute("aria-describedby")).toBeNull();
		await fireEvent.click(button);
		await tick();
		expect(onOpenWaiting).toHaveBeenCalledTimes(1);
		await fireEvent.click(button);
		await tick();
		expect(onOpenWaiting).toHaveBeenCalledTimes(2);
	});

	test("the Waiting button names an answer reason for a question wait", () => {
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				state: "awaitingApproval",
				identity: identity({
					state: "awaitingApproval",
					reason: "needs an answer",
				}),
				waitingCount: 1,
			}),
		});
		const button = getByRole("button", {
			name: /Waiting.*needs an answer.*1 waiting thread/,
		});
		expect(container.querySelector(".identity-row .tag")?.textContent).toBe(
			"? Waiting",
		);
		expect(button.querySelector(".waiting-mark")).toBeNull();
		const identityRowText =
			container.querySelector(".identity-row")?.textContent ?? "";
		expect(identityRowText.match(/Waiting/g) ?? []).toHaveLength(1);
		expect(button.getAttribute("aria-label")).toBe(
			"Waiting · needs an answer · 1 waiting thread",
		);
		expect(container.textContent).not.toContain("more reason");
		expect(container.textContent).not.toContain("more waiting");
	});

	test("a question wait with no count still reads ? Waiting once and keeps the button name", () => {
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				state: "awaitingApproval",
				identity: identity({
					state: "awaitingApproval",
					reason: "needs an answer",
				}),
				waitingCount: 0,
			}),
		});
		const button = getByRole("button", {
			name: "Waiting · needs an answer",
		});
		expect(container.querySelector(".identity-row .tag")?.textContent).toBe(
			"? Waiting",
		);
		const identityRowText =
			container.querySelector(".identity-row")?.textContent ?? "";
		expect(identityRowText.match(/Waiting/g) ?? []).toHaveLength(1);
		expect(button.querySelector(".waiting-mark")).toBeNull();
	});

	test("one waiting thread with multiple remaining causes keeps the thread and reason counts independent", () => {
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				state: "awaitingApproval",
				identity: identity({
					state: "awaitingApproval",
					reason: "needs an answer",
					remaining: 2,
				}),
				waitingCount: 1,
			}),
		});
		const button = getByRole("button", {
			name: /Waiting.*needs an answer.*1 waiting thread.*2 more reasons/,
		});
		const visibleText = (button.textContent ?? "").replace(/\s+/g, " ").trim();
		expect(visibleText).toContain("· 1 waiting thread");
		expect(visibleText).toContain("· 2 more reasons");
		expect(visibleText).not.toContain("2 waiting threads");
		expect(visibleText).not.toContain("1 more reason");
		expect(visibleText).not.toContain("more waiting");
		expect(button.getAttribute("aria-label")).toContain("1 waiting thread");
		expect(button.getAttribute("aria-label")).toContain("2 more reasons");
		expect(button.getAttribute("aria-label")).not.toContain(
			"2 waiting threads",
		);
		expect(button.getAttribute("aria-label")).not.toContain("more waiting");
		expect(
			container.querySelector(".waiting-remaining")?.textContent,
		).toContain("2 more reasons");
	});

	test("waiting work elsewhere leaves the Working tag and elapsed time beside a separate Waiting button naming the count", async () => {
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				state: "inProgress",
				identity: identity({ state: "inProgress" }),
				startedAtMs: Date.now() - 59_000,
				point: true,
				waitingCount: 3,
			}),
		});
		await tick();
		const button = getByRole("button", {
			name: "Waiting · 3 waiting threads",
		});
		expect(button.querySelector(".waiting-mark")?.textContent).toBe("?");
		expect(container.querySelectorAll(".waiting-button")).toHaveLength(1);
		expect(container.querySelector(".waiting-reason")).toBeNull();
		expect(container.querySelector(".waiting-remaining")).toBeNull();
		const visibleText = (button.textContent ?? "").replace(/\s+/g, " ").trim();
		expect(visibleText).toContain("Waiting");
		expect(visibleText).toContain("· 3");
		expect(visibleText).toContain("· 3 waiting threads");
		expect(button.getAttribute("aria-label")).toContain("3 waiting threads");
		expect(button.querySelector(".tag")).toBeNull();
		const tag = button.parentElement?.querySelector(".tag");
		expect(tag?.textContent).toContain("Working");
		expect(tag?.textContent).not.toContain("Waiting");
		expect(container.querySelector(".elapsed")?.textContent).toBe("59s");
	});

	test("a positive waiting count alone shows Waiting and its number beside the Ready tag without an invented reason", async () => {
		const onOpenWaiting = vi.fn();
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				state: "idle",
				waitingCount: 2,
				onOpenWaiting,
			}),
		});
		const button = getByRole("button", {
			name: /Waiting.*2 waiting threads/,
		});
		expect(button.querySelector(".waiting-mark")?.textContent).toBe("?");
		expect(container.querySelectorAll(".waiting-button")).toHaveLength(1);
		const visibleText = (button.textContent ?? "").replace(/\s+/g, " ").trim();
		expect(visibleText).toContain("Waiting");
		expect(visibleText).toContain("· 2");
		expect(visibleText).toContain("· 2 waiting threads");
		expect(button.getAttribute("aria-describedby")).toBeNull();
		expect(
			container.querySelector(".identity-row .tag")?.textContent,
		).toContain("Ready");
		expect(container.textContent).not.toContain("needs approval");
		expect(container.textContent).not.toContain("needs an answer");
		await fireEvent.click(button);
		await tick();
		expect(onOpenWaiting).toHaveBeenCalledTimes(1);
	});

	test("no Waiting button or invented reason appears when idle with zero waiting", () => {
		const { container, queryByRole } = render(ThreadHeader, {
			props: props({ waitingCount: 0 }),
		});
		expect(queryByRole("button", { name: /Waiting/ })).toBeNull();
		expect(container.textContent).not.toContain("needs approval");
		expect(container.textContent).not.toContain("needs an answer");
		expect(container.querySelector("details")?.textContent).not.toContain(
			"0 waiting",
		);
	});

	test("Status lists hidden effective values and unknown context instead of inventing a percent", async () => {
		const { container } = render(ThreadHeader, {
			props: props({
				usage: null,
				statusHide: [
					"effort",
					"approval",
					"sandbox",
					"folder",
					"queue",
					"context",
					"mark",
				],
				queued: 2,
				status: {
					...status,
					sandbox: "accept",
					sandboxFallback: { cause: "no landlock", choice: "accept" },
				},
			}),
		});
		expect(container.querySelector('[data-item="folder"]')).toBeNull();
		expect(container.querySelector('[data-item="context"]')).toBeNull();
		const details = container.querySelector("details.band-more");
		await fireEvent.click(container.querySelector("summary") as Element);
		await tick();
		const text = details?.textContent ?? "";
		expect(text).toContain("model local/qwen-test");
		expect(text).toContain("effort high");
		expect(text).toContain("approval auto");
		expect(text).toContain("sandbox accept");
		expect(text).toContain("fallback: no landlock (accept)");
		expect(text).toContain("folder app");
		expect(text).toContain("2 follow-ups queued");
		expect(text).toContain("context unavailable");
		expect(text).not.toContain("% used");
		expect(text).toContain("mark dalgona · Ready");
	});

	test("Escape inside Status closes it and returns focus to the summary", async () => {
		const { container } = render(ThreadHeader, { props: props() });
		const summary = container.querySelector("summary");
		const details = container.querySelector("details.band-more");
		if (
			!(summary instanceof HTMLElement) ||
			!(details instanceof HTMLDetailsElement)
		) {
			throw new Error("missing status disclosure");
		}
		const focusSummary = vi.spyOn(summary, "focus");
		await fireEvent.click(summary);
		await tick();
		expect(details.open).toBe(true);
		summary.focus();
		focusSummary.mockClear();
		await fireEvent.keyDown(summary, { key: "Escape" });
		await tick();
		expect(details.open).toBe(false);
		expect(focusSummary).toHaveBeenCalledTimes(1);
	});

	test("elapsed crosses from 59s to 1m 00s in the same field with the single point on the live tag", async () => {
		const { container, getByRole } = render(ThreadHeader, {
			props: props({
				state: "inProgress",
				identity: identity({ state: "inProgress" }),
				startedAtMs: Date.now() - 59_000,
				point: true,
				waitingCount: 2,
			}),
		});
		const expectElsewhereWaiting = (elapsedText: string) => {
			expect(
				getByRole("button", { name: "Waiting · 2 waiting threads" }),
			).toBeTruthy();
			expect(container.querySelector(".waiting-reason")).toBeNull();
			expect(container.querySelector(".waiting-remaining")).toBeNull();
			expect(container.querySelector(".tag")?.textContent).toContain("Working");
			expect(container.querySelector(".elapsed")?.textContent).toBe(
				elapsedText,
			);
		};
		await tick();
		expectElsewhereWaiting("59s");
		const elapsed = container.querySelector(".elapsed");
		expect(elapsed?.textContent).toBe("59s");
		expect(container.querySelectorAll(".point")).toHaveLength(1);
		expect(container.querySelector(".tag.point")).not.toBeNull();
		vi.advanceTimersByTime(1000);
		await tick();
		expectElsewhereWaiting("1m 00s");
		expect(container.querySelector(".elapsed")?.textContent).toBe("1m 00s");
		expect(container.querySelector(".elapsed")).toBe(elapsed);
	});

	test("an inProgress header without a start time shows Working with no elapsed field at all", async () => {
		const { container } = render(ThreadHeader, {
			props: props({
				state: "inProgress",
				identity: identity({ state: "inProgress" }),
				startedAtMs: null,
			}),
		});
		await tick();
		expect(container.querySelector(".tag")?.textContent).toContain("Working");
		expect(container.querySelector(".elapsed")).toBeNull();
	});

	test("Offline and the rate-limit retry read through the header with no raw token counts", async () => {
		const view = render(ThreadHeader, {
			props: props({ state: "disconnected" }),
		});
		await tick();
		expect(view.container.textContent).toContain("Offline");
		expect(view.container.querySelector(".offline")).not.toBeNull();
		expect(view.container.querySelector(".elapsed")).toBeNull();

		await view.rerender({
			state: "inProgress",
			startedAtMs: Date.now(),
			retryRemainingMs: 125_000,
		});
		await tick();
		expect(view.container.querySelector(".elapsed")?.textContent).toBe(
			"rate limited · retrying in 2m 05s · esc stops",
		);
		expect(view.container.textContent).not.toContain("50000");
		expect(view.container.textContent).not.toContain("200000");
		expect(view.container.querySelector("details")?.textContent).toContain(
			"context 25% used",
		);
	});
});
