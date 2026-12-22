import { cleanup, render } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import ThreadIdentity from "#lib/components/ThreadIdentity.svelte";
import type { ThreadIdentityView } from "#lib/sidebar.ts";

const NOW = Date.UTC(2026, 0, 15, 12, 0, 0);
const UPDATED_AT = NOW / 1000 - 300;

function view(overrides: Partial<ThreadIdentityView> = {}): ThreadIdentityView {
	return {
		id: "01JTHREAD000000000000000001",
		title: "Parser cleanup",
		project: "dalgona",
		suffix: "",
		state: "idle",
		reason: null,
		remaining: 0,
		bubbled: false,
		updatedAt: UPDATED_AT,
		model: "local/qwen-test",
		...overrides,
	};
}

function mount(identity: ThreadIdentityView): HTMLElement {
	const { container } = render(ThreadIdentity, {
		props: { identity, now: NOW },
	});
	return container;
}

afterEach(() => {
	cleanup();
	vi.useRealTimers();
});

describe("ThreadIdentity", () => {
	test("colliding titles are distinct by project and stable suffix", () => {
		const first = mount(view({ suffix: "a1b2c3" }));
		const second = mount(view({ suffix: "f00d42" }));

		for (const container of [first, second]) {
			expect(container.textContent).toContain("Parser cleanup");
			expect(container.textContent).toContain("dalgona");
		}
		expect(first.textContent).toContain("#a1b2c3");
		expect(first.textContent).not.toContain("#f00d42");
		expect(second.textContent).toContain("#f00d42");
		expect(second.textContent).not.toContain("#a1b2c3");
		expect(first.textContent).not.toBe(second.textContent);
	});

	test("user-authored bidi controls are isolated and escaped, and markup stays text", () => {
		const title = "Parser \u202Ecleanup <b>now</b>";
		const container = mount(view({ title }));

		const heading = container.querySelector("strong");
		expect(heading?.querySelector("bdi")).not.toBeNull();
		expect(heading?.textContent).toBe(title);
		expect(
			[...(heading?.querySelectorAll("[data-escape]") ?? [])].map((marker) =>
				marker.getAttribute("data-escape"),
			),
		).toEqual(["U+202E"]);
		expect(container.querySelector("b")).toBeNull();
	});

	test("direct waiting shows the waiting mark, current reason and remaining count when offers overlap", () => {
		const approval = mount(
			view({
				state: "awaitingApproval",
				reason: "needs approval",
				remaining: 2,
			}),
		);
		expect(approval.textContent).toContain("? Waiting");
		expect(approval.textContent).toContain("needs approval");
		expect(approval.textContent).toContain("2 more reasons");
		expect(approval.textContent).not.toContain("more waiting");
		expect(approval.textContent).not.toContain("Subagent waiting");

		const answer = mount(
			view({ state: "awaitingApproval", reason: "needs an answer" }),
		);
		expect(answer.textContent).toContain("? Waiting");
		expect(answer.textContent).toContain("needs an answer");
		expect(answer.textContent).not.toContain("more reason");
		expect(answer.textContent).not.toContain("more waiting");

		const both = mount(
			view({
				state: "awaitingApproval",
				reason: "needs approval",
				remaining: 2,
				bubbled: true,
			}),
		);
		expect(both.textContent).toContain("? Waiting");
		expect(both.textContent).toContain("needs approval");
		expect(both.textContent).toContain("2 more reasons");
		expect(both.textContent).toContain("Subagent waiting");
		expect(both.textContent).not.toContain("more waiting");
	});

	test("bubbled waiting keeps the parent state word and adds the ancestry cue", () => {
		const container = mount(view({ state: "inProgress", bubbled: true }));

		expect(container.textContent).toContain("Working");
		expect(container.textContent).toContain("Subagent waiting");
		expect(container.textContent).not.toContain("? Waiting");
		expect(container.textContent).not.toContain("needs approval");
		expect(container.textContent).not.toContain("needs an answer");
	});

	test("missing state, model and time are named or omitted without borrowed defaults", () => {
		const container = mount(
			view({
				state: null,
				reason: "needs approval",
				remaining: 1,
				project: "",
				updatedAt: null,
				model: null,
			}),
		);

		expect(container.textContent).toContain("Parser cleanup");
		expect(container.textContent).toContain("? Waiting");
		expect(container.textContent).toContain("State unavailable");
		expect(container.textContent).toContain("needs approval");
		expect(container.textContent).toContain("1 more reason");
		expect(container.textContent).not.toContain("1 more reasons");
		expect(container.textContent).not.toContain("more waiting");
		expect(container.textContent).toContain("Model unavailable");
		expect(container.textContent).toContain("Age unavailable");
		expect(container.querySelector("time")).toBeNull();
		expect(container.textContent).not.toContain("Ready");
		expect(container.textContent).not.toContain("Working");
		expect(container.textContent).not.toContain("Default model");
	});

	test("Done, Failed and Stopped keep distinct words and marks", () => {
		const done = mount(view({ state: "completed" }));
		const failed = mount(view({ state: "failed" }));
		const stopped = mount(view({ state: "interrupted" }));

		expect(done.textContent).toContain("+ Done");
		expect(failed.textContent).toContain("x Failed");
		expect(stopped.textContent).toContain("/ Stopped");
		expect(done.textContent).not.toContain("Failed");
		expect(stopped.textContent).not.toContain("Failed");
		expect(failed.textContent).not.toContain("Done");
	});

	test("stale reason and remaining never mask confirmed Failed, Stopped, Ready or Done, and bubbled cue stays", () => {
		const cases = [
			{ state: "failed", label: "x Failed" },
			{ state: "interrupted", label: "/ Stopped" },
			{ state: "idle", label: ": Ready" },
			{ state: "completed", label: "+ Done" },
			{ state: "inProgress", label: "Working" },
		] as const;

		for (const { state, label } of cases) {
			const container = mount(
				view({ state, reason: "needs approval", remaining: 2 }),
			);
			expect(container.textContent).toContain(label);
			expect(container.textContent).not.toContain("? Waiting");
			expect(container.textContent).not.toContain("needs approval");
			expect(container.textContent).not.toContain("more reason");
			expect(container.textContent).not.toContain("more waiting");
		}

		const bubbled = mount(
			view({
				state: "failed",
				reason: "needs approval",
				remaining: 2,
				bubbled: true,
			}),
		);
		expect(bubbled.textContent).toContain("x Failed");
		expect(bubbled.textContent).toContain("Subagent waiting");
		expect(bubbled.textContent).toContain("local/qwen-test");
		expect(bubbled.textContent).not.toContain("? Waiting");
		expect(bubbled.textContent).not.toContain("needs approval");
		expect(bubbled.textContent).not.toContain("more reason");
		expect(bubbled.textContent).not.toContain("more waiting");
	});

	test("known update time shows relative age and the absolute time on the time element", () => {
		const container = mount(view());

		const time = container.querySelector("time");
		expect(time?.textContent).toBe("5 minutes ago");
		expect(time?.getAttribute("datetime")).toBe(
			new Date(UPDATED_AT * 1000).toISOString(),
		);
		expect(time?.getAttribute("title")).toBeTruthy();
		expect(container.textContent).toContain("local/qwen-test");
		expect(container.textContent).toContain(": Ready");
	});

	test("long unbroken title, project, suffix and model stay whole and distinct in DOM", () => {
		const title =
			"ParserCleanupWithAVeryLongUnbrokenTitleThatKeepsGoingOnAndOnAndOn";
		const project = "dalgonaVeryLongUnbrokenProjectNameThatKeepsGoingOnAndOn";
		const firstSuffix = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5aaaa01";
		const secondSuffix = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5aaaa02";
		const model =
			"local/very-long-unbroken-model-name-for-wrappable-testing-0123456789";
		const first = mount(view({ title, project, suffix: firstSuffix, model }));
		const second = mount(view({ title, project, suffix: secondSuffix, model }));

		for (const container of [first, second]) {
			expect(container.textContent).toContain(title);
			expect(container.textContent).toContain(project);
			expect(container.textContent).toContain(model);
		}
		expect(first.textContent).toContain(`#${firstSuffix}`);
		expect(second.textContent).toContain(`#${secondSuffix}`);
		expect(first.textContent).not.toContain(secondSuffix);
		expect(second.textContent).not.toContain(firstSuffix);
	});

	test("waiting metadata with a long model stays whole in DOM when state is missing", () => {
		const model =
			"local/very-long-unbroken-model-name-for-wrappable-testing-0123456789";
		const container = mount(
			view({ state: null, reason: "needs approval", remaining: 3, model }),
		);

		expect(container.textContent).toContain("? Waiting");
		expect(container.textContent).toContain("State unavailable");
		expect(container.textContent).toContain("needs approval");
		expect(container.textContent).toContain("3 more reasons");
		expect(container.textContent).not.toContain("more waiting");
		expect(container.textContent).toContain(model);

		const time = container.querySelector("time");
		expect(time?.getAttribute("datetime")).toBe(
			new Date(UPDATED_AT * 1000).toISOString(),
		);
		expect(time?.getAttribute("title")).toBeTruthy();
	});

	test("a finished row adds no nested control and starts no timer to advance its age", async () => {
		vi.useFakeTimers();
		const container = mount(view({ state: "completed" }));
		await tick();

		expect(
			container.querySelectorAll("button, a, input, select, textarea"),
		).toHaveLength(0);
		expect(container.querySelector("time")?.textContent).toBe("5 minutes ago");

		vi.advanceTimersByTime(10 * 60 * 1000);
		await tick();
		expect(container.querySelector("time")?.textContent).toBe("5 minutes ago");
	});
});
