import { describe, expect, test } from "vitest";
import type { KnownChildThreads } from "#lib/reducer.ts";
import { withThreadStatus } from "#lib/session/threads.ts";
import {
	effectiveWaitingThreadIds,
	groupThreadsByProject,
	projectKey,
	projectLabels,
	projectThreads,
} from "#lib/sidebar.ts";
import {
	QUESTION_METHOD,
	type ServerRequest,
	type TerminalTurnStatus,
	type ThreadSummary,
	type ThreadTurnOutcomes,
} from "#lib/types.ts";

function makeThread(
	id: string,
	overrides: Partial<ThreadSummary> = {},
): ThreadSummary {
	return {
		id,
		title: `Thread ${id}`,
		preview: "",
		status: "idle",
		updatedAt: 1,
		model: null,
		cwd: "/work/app",
		...overrides,
	};
}

function approvalRequest(threadId: string, id: string): ServerRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId,
		turnId: `turn-${id}`,
		itemId: `item-${id}`,
		title: "Run this command?",
		detail: "make test",
		reason: null,
	};
}

function questionRequest(threadId: string, id: string): ServerRequest {
	return {
		id,
		method: QUESTION_METHOD,
		threadId,
		turnId: `turn-${id}`,
		itemId: `item-${id}`,
		questions: [
			{
				id: `question-${id}`,
				header: "Choice",
				question: "Which option?",
				options: [],
				multiSelect: false,
				isOther: true,
			},
		],
	};
}

function projectInput(
	partial: {
		readonly threads?: readonly ThreadSummary[];
		readonly requests?: readonly ServerRequest[];
		readonly knownChildren?: KnownChildThreads;
		readonly outcomes?: ThreadTurnOutcomes;
	} = {},
) {
	return projectThreads({
		threads: partial.threads ?? [],
		requests: partial.requests ?? [],
		knownChildren: partial.knownChildren ?? {},
		outcomes: partial.outcomes ?? new Map(),
	});
}

describe("sidebar project grouping and triage", () => {
	test("groups threads by normalized cwd and disambiguates duplicate basenames", () => {
		const threads = [
			makeThread("t1", { cwd: "/home/dev/api/" }),
			makeThread("t2", { cwd: "/home/dev/web" }),
			makeThread("t3", { cwd: "/home/dev/api" }),
			makeThread("t4", { cwd: "/srv/other/api" }),
		];
		const groups = groupThreadsByProject(threads, {
			query: "",
			waitingOnly: false,
			waitingThreadIds: new Set(),
		});
		expect(
			groups.map((group) => [group.label, group.threads.map((t) => t.id)]),
		).toEqual([
			["dev/api", ["t1", "t3"]],
			["web", ["t2"]],
			["other/api", ["t4"]],
		]);
		expect(projectKey("/work/app///")).toBe("/work/app");
		expect(projectKey("")).toBe("");
		expect(projectLabels([""]).get("")).toBe("Workspace");
	});

	test("keeps the empty cwd label distinct from folders named Workspace", () => {
		const labels = projectLabels(["", "/work/Workspace", "/other/Workspace"]);
		expect(labels.get("")).toBe("Workspace");
		expect(labels.get("/work/Workspace")).toBe("work/Workspace");
		expect(labels.get("/other/Workspace")).toBe("other/Workspace");
	});

	test("never hides waiting threads even when inline filter does not match", () => {
		const threads = [
			makeThread("t1", { title: "Alpha build", cwd: "/work/a" }),
			makeThread("t2", { title: "Beta deploy", cwd: "/work/b" }),
			makeThread("t3", {
				title: "Gamma fix",
				cwd: "/work/b",
				status: "active",
				activeFlags: ["waitingOnApproval"],
			}),
		];
		const groups = groupThreadsByProject(threads, {
			query: "alpha",
			waitingOnly: false,
			waitingThreadIds: new Set(["t2"]),
		});
		expect(groups.map((group) => group.threads.map((t) => t.id))).toEqual([
			["t1"],
			["t2", "t3"],
		]);
		expect(groups[1]?.waitingCount).toBe(2);
	});

	test("waiting toggle filters out non-waiting threads while keeping all waiting threads", () => {
		const threads = [
			makeThread("t1", { title: "Idle work" }),
			makeThread("t2", { title: "Needs input" }),
			makeThread("t3", {
				title: "Flagged waiting",
				status: "active",
				activeFlags: ["waitingOnUserInput"],
			}),
		];
		const groups = groupThreadsByProject(threads, {
			query: "nomatch",
			waitingOnly: true,
			waitingThreadIds: new Set(["t2"]),
		});
		expect(groups).toHaveLength(1);
		expect(groups[0]?.threads.map((t) => t.id)).toEqual(["t2", "t3"]);
	});

	test("bubbles subagent waiting attention up to ancestor root threads safely", () => {
		const threads = [
			makeThread("root"),
			makeThread("child"),
			makeThread("grandchild"),
			makeThread("other"),
		];
		const attention = effectiveWaitingThreadIds(
			threads,
			[{ threadId: "grandchild" }],
			{
				root: ["child"],
				child: ["grandchild"],
				grandchild: ["root"],
			},
		);
		expect([...attention.waiting].sort()).toEqual([
			"child",
			"grandchild",
			"root",
		]);
		expect([...attention.bubbled].sort()).toEqual(["child", "root"]);
		expect(attention.waiting.has("other")).toBe(false);
	});
});

describe("projectThreads identity projection", () => {
	test("counts a waiting child once at its source and marks only the ancestor bubbled", () => {
		const result = projectInput({
			threads: [
				makeThread("root", {
					title: "Root work",
					status: "active",
					model: "m1",
					updatedAt: 30,
				}),
				makeThread("child", {
					title: "Child work",
					updatedAt: 20,
				}),
				makeThread("done", {
					title: "Done work",
					cwd: "/work/web",
					updatedAt: 10,
				}),
			],
			requests: [approvalRequest("child", "a1")],
			knownChildren: { root: ["child"] },
			outcomes: new Map<string, TerminalTurnStatus>([["done", "completed"]]),
		});
		expect(result.rows.map((row) => row.id)).toEqual(["root", "child", "done"]);
		expect(result.rows.find((row) => row.id === "root")).toEqual({
			id: "root",
			title: "Root work",
			project: "app",
			suffix: "",
			state: "inProgress",
			reason: null,
			remaining: 0,
			bubbled: true,
			updatedAt: 30,
			model: "m1",
		});
		expect(result.rows.find((row) => row.id === "child")).toEqual({
			id: "child",
			title: "Child work",
			project: "app",
			suffix: "",
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 0,
			bubbled: false,
			updatedAt: 20,
			model: null,
		});
		expect(result.rows.find((row) => row.id === "done")?.state).toBe(
			"completed",
		);
		expect(result.counts).toEqual({
			all: 3,
			waiting: 1,
			working: 1,
			done: 1,
		});
	});

	test("extends ID suffixes through common endings for identical title cwd model and time", () => {
		const result = projectInput({
			threads: [
				makeThread("thread-alpha-99", {
					title: "Same",
					model: "model-x",
					updatedAt: 100,
				}),
				makeThread("thread-beta-99", {
					title: "Same",
					model: "model-x",
					updatedAt: 100,
				}),
				makeThread("thread-gamma-99", {
					title: "Different",
					model: "model-x",
					updatedAt: 100,
				}),
			],
			outcomes: new Map<string, TerminalTurnStatus>([
				["thread-alpha-99", "completed"],
				["thread-beta-99", "completed"],
			]),
		});
		expect(
			result.rows.find((row) => row.id === "thread-alpha-99")?.suffix,
		).toBe("ha-99");
		expect(result.rows.find((row) => row.id === "thread-beta-99")?.suffix).toBe(
			"ta-99",
		);
		expect(
			result.rows.find((row) => row.id === "thread-gamma-99")?.suffix,
		).toBe("");
		expect(result.rows.every((row) => row.project === "app")).toBe(true);
		expect(result.counts).toEqual({
			all: 3,
			waiting: 0,
			working: 0,
			done: 2,
		});
	});

	test("keeps Unicode code points intact in colliding ID suffixes", () => {
		const result = projectInput({
			threads: [
				makeThread("thread-🐰x", { title: "Critters" }),
				makeThread("thread-🐢x", { title: "Critters" }),
				makeThread("one-🐰", { title: "Garden" }),
				makeThread("two-🐰", { title: "Garden" }),
			],
		});
		expect(result.rows.find((row) => row.id === "thread-🐰x")?.suffix).toBe(
			"🐰x",
		);
		expect(result.rows.find((row) => row.id === "thread-🐢x")?.suffix).toBe(
			"🐢x",
		);
		expect(result.rows.find((row) => row.id === "one-🐰")?.suffix).toBe("e-🐰");
		expect(result.rows.find((row) => row.id === "two-🐰")?.suffix).toBe("o-🐰");
	});

	test("gives each colliding row its own shortest suffix length", () => {
		const result = projectInput({
			threads: [
				makeThread("a-x", { title: "Mixed" }),
				makeThread("b-y", { title: "Mixed" }),
				makeThread("c-x", { title: "Mixed" }),
				makeThread("x", { title: "Endpoint" }),
				makeThread("ax", { title: "Endpoint" }),
			],
		});
		expect(result.rows.find((row) => row.id === "a-x")?.suffix).toBe("a-x");
		expect(result.rows.find((row) => row.id === "b-y")?.suffix).toBe("y");
		expect(result.rows.find((row) => row.id === "c-x")?.suffix).toBe("c-x");
		expect(result.rows.find((row) => row.id === "x")?.suffix).toBe("x");
		expect(result.rows.find((row) => row.id === "ax")?.suffix).toBe("ax");
	});

	test("represents a request-only source after summaries with missing age and model", () => {
		const result = projectInput({
			threads: [makeThread("parent", { title: "Parent" })],
			requests: [
				questionRequest("child-only", "q1"),
				approvalRequest("child-only", "a1"),
			],
			knownChildren: { parent: ["child-only"] },
		});
		expect(result.rows.map((row) => row.id)).toEqual(["parent", "child-only"]);
		expect(result.rows.find((row) => row.id === "parent")).toEqual({
			id: "parent",
			title: "Parent",
			project: "app",
			suffix: "",
			state: "idle",
			reason: null,
			remaining: 0,
			bubbled: true,
			updatedAt: 1,
			model: null,
		});
		expect(result.rows.find((row) => row.id === "child-only")).toEqual({
			id: "child-only",
			title: "Untitled thread",
			project: "Workspace",
			suffix: "",
			state: "awaitingApproval",
			reason: "needs an answer",
			remaining: 1,
			bubbled: false,
			updatedAt: null,
			model: null,
		});
		expect(result.counts).toEqual({
			all: 2,
			waiting: 1,
			working: 0,
			done: 0,
		});
	});

	test("direct offers and waiting flags override Working with first reason and remaining count", () => {
		const result = projectInput({
			threads: [
				makeThread("t-req", { status: "active" }),
				makeThread("t-flag", {
					status: "active",
					activeFlags: ["waitingOnUserInput"],
				}),
				makeThread("t-bothflags", {
					status: "active",
					activeFlags: ["waitingOnApproval", "waitingOnUserInput"],
				}),
				makeThread("t-bothreq", {
					status: "active",
					activeFlags: ["waitingOnApproval"],
				}),
			],
			requests: [
				approvalRequest("t-req", "a1"),
				approvalRequest("t-bothreq", "a2"),
				questionRequest("t-bothreq", "q2"),
			],
		});
		const byId = (id: string) => result.rows.find((row) => row.id === id);
		expect(byId("t-req")).toMatchObject({
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 0,
		});
		expect(byId("t-flag")).toMatchObject({
			state: "awaitingApproval",
			reason: "needs an answer",
			remaining: 0,
		});
		expect(byId("t-bothflags")).toMatchObject({
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 1,
		});
		expect(byId("t-bothreq")).toMatchObject({
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 1,
		});
		expect(result.counts).toEqual({
			all: 4,
			waiting: 4,
			working: 0,
			done: 0,
		});
	});

	test("counts a second pending approval offer in remaining while its flag only corroborates", () => {
		const result = projectInput({
			threads: [
				makeThread("t-two-approvals", {
					status: "active",
					activeFlags: ["waitingOnApproval"],
				}),
			],
			requests: [
				approvalRequest("t-two-approvals", "a1"),
				approvalRequest("t-two-approvals", "a2"),
			],
		});
		expect(result.rows[0]).toMatchObject({
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 1,
		});
		expect(result.counts).toEqual({
			all: 1,
			waiting: 1,
			working: 0,
			done: 0,
		});
	});

	test("keeps a direct parent's own reason and descendant cue while counting each direct thread once", () => {
		const threads = [
			makeThread("parent", {
				status: "active",
				activeFlags: ["waitingOnApproval"],
			}),
			makeThread("child", {
				status: "active",
				activeFlags: ["waitingOnUserInput"],
			}),
		];
		const requests = [
			approvalRequest("parent", "p1"),
			questionRequest("child", "c1"),
		];
		const knownChildren = { parent: ["child"] };
		const result = projectInput({ threads, requests, knownChildren });
		const byId = (id: string) => result.rows.find((row) => row.id === id);
		expect(byId("parent")).toMatchObject({
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 0,
			bubbled: true,
		});
		expect(byId("child")).toMatchObject({
			state: "awaitingApproval",
			reason: "needs an answer",
			remaining: 0,
			bubbled: false,
		});
		expect(result.counts).toEqual({
			all: 2,
			waiting: 2,
			working: 0,
			done: 0,
		});
		const attention = effectiveWaitingThreadIds(
			threads,
			requests,
			knownChildren,
		);
		expect([...attention.waiting].sort()).toEqual(["child", "parent"]);
		expect([...attention.bubbled].sort()).toEqual([]);
	});

	test("counts distinct typed receipts and absent flag reasons, not duplicate deliveries or corroborating flags", () => {
		const threads = [
			makeThread("t-typed", {
				status: "active",
				activeFlags: ["waitingOnApproval", "waitingOnApproval"],
			}),
			makeThread("t-flagcause", {
				status: "active",
				activeFlags: [
					"waitingOnUserInput",
					"waitingOnUserInput",
					"waitingOnApproval",
				],
			}),
		];
		const requests: readonly ServerRequest[] = [
			approvalRequest("t-typed", "1"),
			approvalRequest("t-typed", "1"),
			{
				...approvalRequest("t-typed", "1"),
				id: 1,
			},
			{
				...approvalRequest("t-typed", "2"),
				id: 2,
			},
			approvalRequest("t-flagcause", "a1"),
		];
		const result = projectInput({ threads, requests });
		const byId = (id: string) => result.rows.find((row) => row.id === id);
		expect(byId("t-typed")).toMatchObject({
			reason: "needs approval",
			remaining: 2,
		});
		expect(byId("t-flagcause")).toMatchObject({
			reason: "needs approval",
			remaining: 1,
		});
		expect(result.counts).toEqual({
			all: 2,
			waiting: 2,
			working: 0,
			done: 0,
		});
	});

	test("does not make a sole waiting thread its own descendant through a self cycle", () => {
		const threads = [
			makeThread("solo", {
				status: "active",
				activeFlags: ["waitingOnApproval"],
			}),
		];
		const requests = [
			approvalRequest("solo", "s1"),
			approvalRequest("solo", "s1"),
		];
		const knownChildren = { solo: ["solo"] };
		const result = projectInput({ threads, requests, knownChildren });
		expect(result.rows[0]).toMatchObject({
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 0,
			bubbled: false,
		});
		expect(result.counts).toEqual({
			all: 1,
			waiting: 1,
			working: 0,
			done: 0,
		});
		const attention = effectiveWaitingThreadIds(
			threads,
			requests,
			knownChildren,
		);
		expect([...attention.waiting].sort()).toEqual(["solo"]);
		expect([...attention.bubbled].sort()).toEqual([]);
	});

	test("maps notLoaded through idle and finished outcomes while unknown stays unclassified", () => {
		const result = projectInput({
			threads: [
				makeThread("done-t"),
				makeThread("failed-t"),
				makeThread("stopped-t"),
				makeThread("ready-t", {
					title: "",
					preview: "",
					cwd: "",
					updatedAt: 0,
				}),
				makeThread("unknown-t", { status: "unknown" }),
				makeThread("notloaded-t", { status: "notLoaded" }),
				makeThread("notloaded-done", { status: "notLoaded" }),
			],
			outcomes: new Map<string, TerminalTurnStatus>([
				["done-t", "completed"],
				["failed-t", "failed"],
				["stopped-t", "interrupted"],
				["unknown-t", "completed"],
				["notloaded-done", "completed"],
			]),
		});
		expect(result.rows.map((row) => row.state)).toEqual([
			"completed",
			"failed",
			"interrupted",
			"idle",
			null,
			"idle",
			"completed",
		]);
		expect(result.rows.find((row) => row.id === "ready-t")).toEqual({
			id: "ready-t",
			title: "Untitled thread",
			project: "Workspace",
			suffix: "",
			state: "idle",
			reason: null,
			remaining: 0,
			bubbled: false,
			updatedAt: 0,
			model: null,
		});
		expect(result.counts).toEqual({
			all: 7,
			waiting: 0,
			working: 0,
			done: 2,
		});
	});

	test("settled outcomes with stale waiting flags keep authoritative state, null reason and no waiting count", () => {
		const result = projectInput({
			threads: [
				makeThread("settled-completed", {
					status: "idle",
					activeFlags: ["waitingOnApproval", "waitingOnUserInput"],
				}),
				makeThread("settled-failed", {
					status: "idle",
					activeFlags: ["waitingOnApproval", "waitingOnUserInput"],
				}),
				makeThread("settled-interrupted", {
					status: "idle",
					activeFlags: ["waitingOnApproval", "waitingOnUserInput"],
				}),
				makeThread("stale-idle", {
					status: "idle",
					activeFlags: ["waitingOnApproval", "waitingOnUserInput"],
				}),
				makeThread("system-error", {
					status: "systemError",
					activeFlags: ["waitingOnApproval"],
				}),
			],
			outcomes: new Map<string, TerminalTurnStatus>([
				["settled-completed", "completed"],
				["settled-failed", "failed"],
				["settled-interrupted", "interrupted"],
			]),
		});
		expect(result.rows.map((row) => row.state)).toEqual([
			"completed",
			"failed",
			"interrupted",
			"idle",
			"failed",
		]);
		expect(result.rows.every((row) => row.reason === null)).toBe(true);
		expect(result.rows.every((row) => row.remaining === 0)).toBe(true);
		expect(result.counts).toEqual({
			all: 5,
			waiting: 0,
			working: 0,
			done: 1,
		});
	});

	test("ignores stale flags on ready notLoaded rows while preserving unknown flag reasons", () => {
		const result = projectInput({
			threads: [
				makeThread("unknown-stale", {
					status: "unknown",
					activeFlags: ["waitingOnApproval", "waitingOnUserInput"],
				}),
				makeThread("notloaded-stale", {
					status: "notLoaded",
					activeFlags: ["waitingOnApproval"],
				}),
			],
		});
		expect(result.rows.map((row) => row.state)).toEqual([null, "idle"]);
		expect(result.rows.map((row) => row.reason)).toEqual([
			"needs approval",
			null,
		]);
		expect(result.rows.map((row) => row.remaining)).toEqual([1, 0]);
		expect(result.counts).toEqual({
			all: 2,
			waiting: 0,
			working: 0,
			done: 0,
		});
	});

	test("real direct offers and active waiting flags still override settled outcomes", () => {
		const result = projectInput({
			threads: [
				makeThread("offer-overrides-outcome", {
					status: "idle",
					activeFlags: ["waitingOnApproval"],
				}),
				makeThread("active-flag-overrides-outcome", {
					status: "active",
					activeFlags: ["waitingOnUserInput"],
				}),
			],
			requests: [questionRequest("offer-overrides-outcome", "q1")],
			outcomes: new Map<string, TerminalTurnStatus>([
				["offer-overrides-outcome", "failed"],
				["active-flag-overrides-outcome", "completed"],
			]),
		});
		expect(result.rows.map((row) => row.id)).toEqual([
			"offer-overrides-outcome",
			"active-flag-overrides-outcome",
		]);
		expect(result.rows[0]).toMatchObject({
			state: "awaitingApproval",
			reason: "needs an answer",
			remaining: 1,
		});
		expect(result.rows[1]).toMatchObject({
			state: "awaitingApproval",
			reason: "needs an answer",
			remaining: 0,
		});
		expect(result.counts).toEqual({
			all: 2,
			waiting: 2,
			working: 0,
			done: 0,
		});
	});

	test("deduplicates repeated summaries and repeated request delivery keeping the first summary", () => {
		const result = projectInput({
			threads: [
				makeThread("dup", { title: "First", model: "m-first" }),
				makeThread("dup", { title: "Second", model: "m-second" }),
				makeThread("solo", { title: "Solo" }),
			],
			requests: [approvalRequest("dup", "r1"), approvalRequest("dup", "r1")],
		});
		expect(result.rows.map((row) => row.id)).toEqual(["dup", "solo"]);
		expect(result.rows.find((row) => row.id === "dup")).toMatchObject({
			title: "First",
			model: "m-first",
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 0,
		});
		expect(result.counts).toEqual({
			all: 2,
			waiting: 1,
			working: 0,
			done: 0,
		});
	});
});

describe("thread status sequence handling through withThreadStatus", () => {
	test("a lower sequence cannot replace a waiting status and a higher sequence can", () => {
		const threads = [
			makeThread("seq-t", {
				status: "active",
				activeFlags: ["waitingOnApproval"],
			}),
		];
		const stale = withThreadStatus(
			threads,
			{ "seq-t": 5 },
			"seq-t",
			3,
			"idle",
			[],
		);
		expect(stale).toBeNull();
		expect(projectInput({ threads }).rows[0]?.state).toBe("awaitingApproval");
		const fresh = withThreadStatus(
			threads,
			{ "seq-t": 5 },
			"seq-t",
			9,
			"idle",
			[],
		);
		expect(fresh?.threads[0]?.status).toBe("idle");
		expect(fresh?.threads[0]?.activeFlags).toEqual([]);
		expect(
			projectInput({ threads: fresh?.threads ?? threads }).rows[0]?.state,
		).toBe("idle");
	});
});
