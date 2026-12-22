import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import SubagentDock from "#lib/components/SubagentDock.svelte";
import {
	buildSubagentDockSnapshot,
	formatDockCapsule,
	groupTopologyWaves,
	renderUnicodeWaveTree,
	resolveParentThread,
} from "#lib/subagent-dock.ts";
import type { ThreadSummary, TopologyReadResult } from "#lib/types.ts";

function makeThread(
	id: string,
	title: string,
	status: ThreadSummary["status"] = "active",
): ThreadSummary {
	return {
		id,
		title,
		preview: title,
		status,
		updatedAt: 1,
		model: null,
		cwd: "/repo",
	};
}

function stubNarrow(): void {
	vi.stubGlobal(
		"matchMedia",
		vi.fn((query: string) => ({
			matches: query === "(max-width: 52rem)",
			media: query,
			onchange: null,
			addEventListener: vi.fn(),
			removeEventListener: vi.fn(),
			addListener: vi.fn(),
			removeListener: vi.fn(),
			dispatchEvent: vi.fn(),
		})),
	);
}

describe("SubagentDock fixed-slot capsule", () => {
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("renders the populated Agents capsule as a non-destructive quiet button", async () => {
		render(SubagentDock, {
			props: {
				childIds: ["c1"],
				threads: [makeThread("c1", "Worker 1", "active")],
				waitingThreadIds: new Set<string>(),
				onOpenTopology: vi.fn(),
			},
		});
		await tick();
		const button = screen.getByRole("button", {
			name: /Agents.*0 waiting.*1 working/,
		});
		expect(button.matches("button.quiet:not(.danger)")).toBe(true);
	});

	test("shows no capsule while empty and one fixed-slot Agents · N waiting · M working capsule across 1 and 5 agents with bold failed-text and zero 4-color dots", async () => {
		vi.useFakeTimers();
		const onOpenTopology = vi.fn();
		const threads: ThreadSummary[] = [
			makeThread("c1", "Worker 1", "active"),
			makeThread("c2", "Worker 2", "active"),
			makeThread("c3", "Worker 3", "systemError"),
			makeThread("c4", "Worker 4", "idle"),
			makeThread("c5", "Worker 5", "active"),
		];
		const { container, rerender } = render(SubagentDock, {
			props: {
				childIds: [],
				threads,
				waitingThreadIds: new Set<string>(),
				onOpenTopology,
			},
		});
		await tick();

		expect(container.querySelector(".subagent-dock")).toBeNull();
		expect(screen.queryByRole("button", { name: /Agents/ })).toBeNull();
		expect(container.textContent).toBe("");
		expect(container.querySelector(".dock-mark")).toBeNull();
		expect(container.querySelector(".dock-pill")).toBeNull();
		expect(vi.getTimerCount()).toBe(0);

		await rerender({
			childIds: ["c1"],
			threads,
			waitingThreadIds: new Set<string>(),
			onOpenTopology,
		});
		await vi.advanceTimersByTimeAsync(200);
		await tick();
		expect(container.querySelector(".subagent-dock")).not.toBeNull();
		expect(screen.getByText("0 waiting")).toBeTruthy();
		expect(screen.getByText("1 working")).toBeTruthy();
		expect(container.querySelector(".dock-failed")).toBeNull();

		await rerender({
			childIds: ["c1", "c2", "c3", "c4", "c5"],
			threads,
			waitingThreadIds: new Set<string>(["c1", "c2"]),
			onOpenTopology,
		});
		await tick();
		expect(screen.getByText("2 waiting")).toBeTruthy();
		expect(screen.getByText("1 working")).toBeTruthy();
		const failed = container.querySelector(".dock-failed");
		expect(failed?.textContent).toBe("1 failed");
		expect(container.querySelector(".dock-mark")).toBeNull();
		expect(container.querySelector(".dock-pill")).toBeNull();
		expect(vi.getTimerCount()).toBe(0);

		const capsule = screen.getByRole("button", {
			name: /Agents.*2 waiting.*1 working.*1 failed/,
		});
		await fireEvent.click(capsule);
		expect(onOpenTopology).toHaveBeenCalledTimes(1);
	});

	test("removes the Agents row when the last child leaves", async () => {
		vi.useFakeTimers();
		const onOpenTopology = vi.fn();
		const threads: ThreadSummary[] = [makeThread("c1", "Worker 1", "active")];
		const { container, rerender } = render(SubagentDock, {
			props: {
				childIds: ["c1"],
				threads,
				waitingThreadIds: new Set<string>(),
				onOpenTopology,
			},
		});
		await tick();
		expect(
			screen.getByRole("button", { name: /Agents.*1 working/ }),
		).toBeTruthy();

		await rerender({
			childIds: [],
			threads,
			waitingThreadIds: new Set<string>(),
			onOpenTopology,
		});
		await vi.advanceTimersByTimeAsync(200);
		await tick();
		expect(container.querySelector(".subagent-dock")).toBeNull();
		expect(screen.queryByRole("button", { name: /Agents/ })).toBeNull();
	});

	test("compact child rows distinguish missing and unknown status from idle", async () => {
		stubNarrow();
		render(SubagentDock, {
			props: {
				childIds: ["spawned", "c1", "c2", "pending"],
				threads: [
					makeThread("c1", "Worker 1", "unknown"),
					makeThread("c2", "Worker 2", "idle"),
				],
				waitingThreadIds: new Set(["pending"]),
				topology: {
					activeCount: 0,
					doneCount: 0,
					failedCount: 0,
					d2Source: "",
					nodes: [{ id: "c3", label: "Worker 3", state: "paused" }],
					edges: [],
				},
				onOpenTopology: vi.fn(),
			},
		});
		await tick();
		await fireEvent.click(
			screen.getByRole("button", { name: /Agents.*1 waiting.*0 working/ }),
		);
		expect(
			screen.getAllByRole("listitem").map((row) => row.textContent?.trim()),
		).toEqual(
			expect.arrayContaining([
				"spawned · Status unavailable",
				"Worker 1 · unknown",
				"Worker 2 · idle",
				"Worker 3 · paused",
				"pending · waiting",
			]),
		);
	});

	test("keeps recipe steps out of child navigation", async () => {
		stubNarrow();
		const onOpenThread = vi.fn();
		render(SubagentDock, {
			childIds: ["child"],
			threads: [makeThread("child", "Worker", "active")],
			waitingThreadIds: new Set<string>(),
			topology: {
				recipe: "boost",
				activeCount: 1,
				doneCount: 0,
				failedCount: 0,
				d2Source: "",
				nodes: [
					{ id: "plan", label: "Plan", role: "worker", state: "running" },
				],
				edges: [],
			},
			onOpenTopology: vi.fn(),
			onOpenThread,
		});
		await fireEvent.click(screen.getByRole("button", { name: /Agents/ }));
		const step = screen.getByText(/Plan · working/);
		await fireEvent.click(step);
		await fireEvent.click(
			screen.getByRole("button", { name: /Worker · working/ }),
		);
		expect(onOpenThread.mock.calls).toEqual([["child"]]);
		expect(step.closest("button")).toBeNull();
	});

	test("on compact screens reveals the full child list only when expanded and selects a child", async () => {
		stubNarrow();
		const onOpenTopology = vi.fn();
		const onOpenThread = vi.fn();
		render(SubagentDock, {
			props: {
				childIds: ["c1", "c2"],
				threads: [
					makeThread("c1", "Worker 1", "active"),
					makeThread("c2", "Worker 2", "active"),
				],
				waitingThreadIds: new Set<string>(["c2"]),
				onOpenTopology,
				onOpenThread,
			},
		});
		await tick();
		const capsule = screen.getByRole("button", {
			name: /Agents.*1 waiting.*1 working/,
		});
		expect(capsule.getAttribute("aria-expanded")).toBe("false");
		expect(capsule.getAttribute("aria-controls")).toBeNull();
		expect(screen.queryByText(/Worker 1/)).toBeNull();
		expect(screen.queryByText(/Worker 2/)).toBeNull();

		await fireEvent.click(capsule);
		expect(capsule.getAttribute("aria-expanded")).toBe("true");
		const controls = capsule.getAttribute("aria-controls");
		expect(controls).toBeTruthy();
		const controlledList = controls ? document.getElementById(controls) : null;
		expect(controlledList?.tagName).toBe("UL");
		expect(controlledList).not.toBeNull();
		const worker2 = within(controlledList as HTMLElement).getByRole("button", {
			name: /Worker 2 · waiting/,
		});
		expect(controlledList?.contains(worker2)).toBe(true);
		expect(
			screen.getByRole("button", { name: /Worker 1 · working/ }),
		).toBeTruthy();

		await fireEvent.click(worker2);
		expect(onOpenThread).toHaveBeenCalledTimes(1);
		expect(onOpenThread).toHaveBeenCalledWith("c2");
		expect(onOpenTopology).not.toHaveBeenCalled();

		await fireEvent.click(
			screen.getByRole("button", { name: "Subagent topology" }),
		);
		expect(onOpenTopology).toHaveBeenCalledTimes(1);

		await fireEvent.click(capsule);
		expect(screen.queryByText(/Worker 1/)).toBeNull();
		expect(capsule.getAttribute("aria-expanded")).toBe("false");
		expect(capsule.getAttribute("aria-controls")).toBeNull();
	});

	test("compact capsule controls resolve to each mount's own list and closing clears the relationship without extra dispatch", async () => {
		stubNarrow();
		const firstOnOpenTopology = vi.fn();
		const firstOnOpenThread = vi.fn();
		const secondOnOpenTopology = vi.fn();
		const secondOnOpenThread = vi.fn();
		const first = render(SubagentDock, {
			props: {
				childIds: ["f1"],
				threads: [makeThread("f1", "FirstWorker", "active")],
				waitingThreadIds: new Set<string>(),
				onOpenTopology: firstOnOpenTopology,
				onOpenThread: firstOnOpenThread,
			},
		});
		const second = render(SubagentDock, {
			props: {
				childIds: ["s1"],
				threads: [makeThread("s1", "SecondWorker", "active")],
				waitingThreadIds: new Set<string>(),
				onOpenTopology: secondOnOpenTopology,
				onOpenThread: secondOnOpenThread,
			},
		});
		await tick();

		const firstCapsule = within(first.container).getByRole("button", {
			name: /Agents.*0 waiting.*1 working/,
		});
		const secondCapsule = within(second.container).getByRole("button", {
			name: /Agents.*0 waiting.*1 working/,
		});
		expect(firstCapsule.getAttribute("aria-expanded")).toBe("false");
		expect(firstCapsule.getAttribute("aria-controls")).toBeNull();
		expect(secondCapsule.getAttribute("aria-expanded")).toBe("false");
		expect(secondCapsule.getAttribute("aria-controls")).toBeNull();
		expect(first.container.querySelector("ul.dock-list")).toBeNull();
		expect(second.container.querySelector("ul.dock-list")).toBeNull();

		await fireEvent.click(firstCapsule);
		await fireEvent.click(secondCapsule);
		expect(firstOnOpenTopology).not.toHaveBeenCalled();
		expect(secondOnOpenTopology).not.toHaveBeenCalled();

		const firstControls = firstCapsule.getAttribute("aria-controls");
		const secondControls = secondCapsule.getAttribute("aria-controls");
		expect(firstControls).toBeTruthy();
		expect(secondControls).toBeTruthy();
		expect(firstControls).not.toBe(secondControls);
		const firstList = firstControls
			? document.getElementById(firstControls)
			: null;
		const secondList = secondControls
			? document.getElementById(secondControls)
			: null;
		expect(firstList).toBe(first.container.querySelector("ul.dock-list"));
		expect(secondList).toBe(second.container.querySelector("ul.dock-list"));
		expect(firstList).not.toBe(secondList);
		expect(firstCapsule.getAttribute("aria-expanded")).toBe("true");
		expect(secondCapsule.getAttribute("aria-expanded")).toBe("true");

		const secondWorker = within(secondList as HTMLElement).getByRole("button", {
			name: /SecondWorker · working/,
		});
		await fireEvent.click(secondWorker);
		expect(secondOnOpenThread).toHaveBeenCalledTimes(1);
		expect(secondOnOpenThread).toHaveBeenCalledWith("s1");
		expect(firstOnOpenThread).not.toHaveBeenCalled();
		expect(firstOnOpenTopology).not.toHaveBeenCalled();
		expect(secondOnOpenTopology).not.toHaveBeenCalled();

		const firstTopologyButton = within(firstList as HTMLElement).getByRole(
			"button",
			{ name: "Subagent topology" },
		);
		await fireEvent.click(firstTopologyButton);
		expect(firstOnOpenTopology).toHaveBeenCalledTimes(1);
		expect(secondOnOpenTopology).not.toHaveBeenCalled();

		await fireEvent.click(secondCapsule);
		expect(secondCapsule.getAttribute("aria-expanded")).toBe("false");
		expect(secondCapsule.getAttribute("aria-controls")).toBeNull();
		expect(
			secondControls ? document.getElementById(secondControls) : null,
		).toBeNull();
		expect(second.container.querySelector("ul.dock-list")).toBeNull();
		expect(firstCapsule.getAttribute("aria-expanded")).toBe("true");
		expect(firstCapsule.getAttribute("aria-controls")).toBe(firstControls);
		expect(firstControls ? document.getElementById(firstControls) : null).toBe(
			firstList,
		);
		expect(firstOnOpenTopology).toHaveBeenCalledTimes(1);
		expect(secondOnOpenTopology).not.toHaveBeenCalled();
		expect(secondOnOpenThread).toHaveBeenCalledTimes(1);
		expect(firstOnOpenThread).not.toHaveBeenCalled();
	});

	test("wide capsule has no expanded or controls relationship and opens topology exactly once", async () => {
		const onOpenTopology = vi.fn();
		const onOpenThread = vi.fn();
		const { container } = render(SubagentDock, {
			props: {
				childIds: ["c1"],
				threads: [makeThread("c1", "Worker 1", "active")],
				waitingThreadIds: new Set<string>(),
				onOpenTopology,
				onOpenThread,
			},
		});
		await tick();

		const capsule = screen.getByRole("button", {
			name: /Agents.*0 waiting.*1 working/,
		});
		expect(capsule.getAttribute("aria-expanded")).toBeNull();
		expect(capsule.getAttribute("aria-controls")).toBeNull();

		await fireEvent.click(capsule);
		expect(onOpenTopology).toHaveBeenCalledTimes(1);
		expect(onOpenThread).not.toHaveBeenCalled();
		expect(container.querySelector("ul.dock-list")).toBeNull();
		expect(capsule.getAttribute("aria-expanded")).toBeNull();
		expect(capsule.getAttribute("aria-controls")).toBeNull();
	});

	test("excludes root node from topology counts and formats fixed-slot capsule text", () => {
		const topology: TopologyReadResult = {
			recipe: "teamwork",
			activeCount: 1,
			doneCount: 1,
			failedCount: 0,
			d2Source: "",
			nodes: [
				{ id: "root-1", label: "Root", role: "root", state: "running" },
				{ id: "w1", label: "Builder", role: "worker", state: "running" },
				{ id: "w2", label: "Tester", role: "worker", state: "done" },
			],
			edges: [{ from: "root-1", to: "w1", kind: "spawn" }],
		};
		const snap = buildSubagentDockSnapshot([], [], new Set(), topology);
		expect(snap.working).toBe(1);
		expect(snap.done).toBe(1);
		expect(snap.entries.map((entry) => entry.id)).toEqual(["w1", "w2"]);
		expect(formatDockCapsule(snap)).toBe("Agents · 0 waiting · 1 working");
	});

	test("resolves parent threads and groups waves with cycle safety and Unicode tree formatting", () => {
		const parent = resolveParentThread("child-1", { "parent-1": ["child-1"] }, [
			makeThread("parent-1", "Main thread"),
		]);
		expect(parent).toEqual({ id: "parent-1", title: "Main thread" });
		expect(
			resolveParentThread("parent-1", { "parent-1": ["child-1"] }, []),
		).toBeNull();

		const waves = groupTopologyWaves(
			[
				{ id: "root", label: "Root", role: "root", state: "running" },
				{
					id: "a",
					label: "Schema",
					role: "author",
					model: "gpt-5",
					state: "done",
					durationMs: 450,
				},
				{
					id: "b",
					label: "Client",
					role: "author",
					state: "working",
					needs: ["a"],
					durationMs: 125_000,
				},
				{
					id: "c",
					label: "Verifier",
					role: "reviewer",
					state: "failed",
					needs: ["b"],
					durationMs: 3_900_000,
				},
			],
			[
				{ from: "root", to: "a", kind: "spawn" },
				{ from: "a", to: "b", kind: "needs" },
				{ from: "b", to: "c", kind: "needs" },
			],
		);
		expect(waves.map((group) => group.wave)).toEqual([1, 2, 3]);
		expect(waves[0]?.nodes[0]?.formattedDuration).toBe("450 ms");
		expect(waves[1]?.nodes[0]?.formattedDuration).toBe("2m 05s");
		expect(waves[2]?.nodes[0]?.formattedDuration).toBe("1h 05m");
		expect(waves[2]?.nodes[0]?.canonical).toMatchObject({
			word: "Failed",
			tone: "failed",
		});

		const tree = renderUnicodeWaveTree(waves);
		expect(tree).toContain(
			"Wave 1\n└─ Schema · Done · 450 ms (author · gpt-5)",
		);
		expect(tree).toContain(
			"Wave 2\n└─ Client · Working · 2m 05s (author) <- a",
		);
		expect(tree).toContain(
			"Wave 3\n└─ Verifier · Failed · 1h 05m (reviewer) <- b",
		);
	});
});
