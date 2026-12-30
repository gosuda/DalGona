import { describe, expect, test } from "vitest";
import {
	buildPaletteGroups,
	commandPrecondition,
	highlightSegments,
	type PaletteContext,
	paletteCommands,
	recordRecentCommand,
} from "#lib/palette.ts";
import { projectThreads } from "#lib/sidebar.ts";
import type { ThreadSummary, ThreadTurnOutcomes } from "#lib/types.ts";

function thread(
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

function projected(
	threads: readonly ThreadSummary[],
	outcomes: ThreadTurnOutcomes = new Map(),
) {
	return {
		threads,
		identities: projectThreads({
			threads,
			requests: [],
			knownChildren: {},
			outcomes,
		}).rows,
	};
}

const idle: PaletteContext = {
	connected: true,
	activeThreadId: null,
	running: false,
	threads: [],
	identities: [],
};

function threadIds(query: string, titles: readonly string[]): string[] {
	const groups = buildPaletteGroups(query, {
		...idle,
		...projected(titles.map((title, index) => thread(`t${index}`, { title }))),
	});
	return (
		groups
			.find((group) => group.id === "threads")
			?.entries.map((entry) => (entry.kind === "thread" ? entry.title : "")) ??
		[]
	);
}

describe("palette ranking and highlight segments", () => {
	test("orders thread hits by prefix, then substring, then subsequence", () => {
		expect(
			threadIds("mod", ["my old draft", "a model", "model notes"]),
		).toEqual(["model notes", "a model", "my old draft"]);
	});

	test("finds an in-order abbreviation but not a one-letter typo", () => {
		expect(threadIds("abc", ["a_b_c", "unrelated"])).toEqual(["a_b_c"]);
		expect(threadIds("mdoel", ["model"])).toEqual([]);
	});

	test("an unavailable prefix match ranks above an available subsequence", () => {
		const groups = buildPaletteGroups("sw", { ...idle, connected: false });
		const ids =
			groups
				.find((group) => group.id === "commands")
				?.entries.map((entry) => entry.id) ?? [];
		expect(ids).toContain("cmd:model");
		expect(ids.indexOf("cmd:model")).toBeLessThan(ids.indexOf("cmd:help"));
	});

	test("an unavailable command never outranks an available one with an equal score", () => {
		const groups = buildPaletteGroups("thread", { ...idle, connected: false });
		const entries =
			groups.find((group) => group.id === "commands")?.entries ?? [];
		const unavailable = entries.map((entry) =>
			entry.kind === "command" && entry.precondition !== null ? 1 : 0,
		);
		expect(unavailable).toContain(1);
		expect(unavailable).toContain(0);
		expect(unavailable).toEqual([...unavailable].sort());
	});

	test("marks title matches only and counts an astral character as one scalar", () => {
		const groups = buildPaletteGroups("mod", {
			...idle,
			...projected([thread("t1", { title: "\u{1F600} model" })]),
		});
		const entry = groups.find((group) => group.id === "threads")?.entries[0];
		expect(entry?.kind === "thread" ? entry.spans : null).toEqual([
			{ start: 2, end: 5 },
		]);
		const keywordOnly = buildPaletteGroups("navigation", idle)
			.find((group) => group.id === "commands")
			?.entries.find((candidate) => candidate.id === "cmd:toggle-sidebar");
		expect(keywordOnly?.kind === "command" ? keywordOnly.spans : null).toEqual(
			[],
		);
	});

	test("splits highlighted segments around matched scalar spans", () => {
		expect(
			highlightSegments("Switch model", [
				{ start: 0, end: 1 },
				{ start: 7, end: 10 },
			]),
		).toEqual([
			{ text: "S", matched: true },
			{ text: "witch ", matched: false },
			{ text: "mod", matched: true },
			{ text: "el", matched: false },
		]);
	});

	test("converts scalar spans to UTF-16 offsets after an astral character", () => {
		expect(
			highlightSegments("\u{1F600} model", [{ start: 2, end: 5 }]),
		).toEqual([
			{ text: "\u{1F600} ", matched: false },
			{ text: "mod", matched: true },
			{ text: "el", matched: false },
		]);
	});
});

describe("palette command preconditions and grouping", () => {
	test.each([
		{ connected: false, activeThreadId: "t1", label: "Needs connection" },
		{ connected: true, activeThreadId: null, label: "Needs active thread" },
	])(
		"blocks Clear model context: $label",
		({ connected, activeThreadId, label }) => {
			const clear = paletteCommands.find((cmd) => cmd.id === "cmd:clear");
			if (clear === undefined) {
				throw new Error("missing Clear model context");
			}
			expect(
				commandPrecondition(clear, {
					connected,
					activeThreadId,
					running: false,
				}),
			).toBe(label);
		},
	);
	test("labels commands needing active or idle threads", () => {
		const fork = paletteCommands.find((cmd) => cmd.id === "cmd:fork");
		const start = paletteCommands.find((cmd) => cmd.id === "cmd:new");
		if (fork === undefined || start === undefined) {
			throw new Error("missing expected palette commands");
		}

		expect(
			commandPrecondition(fork, {
				connected: true,
				activeThreadId: null,
				running: false,
			}),
		).toBe("Needs active thread");
		expect(
			commandPrecondition(fork, {
				connected: true,
				activeThreadId: "t1",
				running: true,
			}),
		).toBe("Needs idle thread");
		expect(
			commandPrecondition(fork, {
				connected: true,
				activeThreadId: "t1",
				running: false,
			}),
		).toBeNull();
		expect(
			commandPrecondition(start, {
				connected: false,
				activeThreadId: null,
				running: false,
			}),
		).toBe("Needs connection");
	});

	test("offers the exit action offline with no thread and no precondition", () => {
		const exit = paletteCommands.find((cmd) => cmd.id === "cmd:exit");
		expect(exit?.action).toEqual({ kind: "exit" });
		expect(exit?.shortcut).toBe("/exit");
		expect(
			commandPrecondition(exit as NonNullable<typeof exit>, {
				connected: false,
				activeThreadId: null,
				running: true,
			}),
		).toBeNull();

		const groups = buildPaletteGroups("/exit", {
			connected: false,
			activeThreadId: null,
			running: true,
			threads: [],
			identities: [],
		});
		const commands = groups.find((group) => group.id === "commands");
		expect(commands?.entries).toHaveLength(1);
		expect(commands?.entries[0]?.kind).toBe("command");
		if (commands?.entries[0]?.kind === "command") {
			expect(commands.entries[0].id).toBe("cmd:exit");
			expect(commands.entries[0].action).toEqual({ kind: "exit" });
		}
	});

	test("hides panel commands behind a slash query but keeps the exit action reachable only by exact /exit", () => {
		const ctx = {
			connected: true,
			activeThreadId: "t1",
			running: false,
			threads: [],
			identities: [],
		};
		const commandIds = (query: string) =>
			buildPaletteGroups(query, ctx)
				.find((group) => group.id === "commands")
				?.entries.map((entry) => (entry.kind === "command" ? entry.id : "")) ??
			[];

		expect(commandIds("/mod")).toEqual([]);
		expect(commandIds("/ex")).toEqual([]);
		expect(commandIds("/exit")).toEqual(["cmd:exit"]);
		expect(commandIds("/exit e")).toEqual([]);
		expect(commandIds("/run")).toEqual([]);
		expect(commandIds("exit")).toContain("cmd:exit");
	});

	test("groups an empty query as Thread, Model, Review, Settings and Threads with open and waiting threads surfaced first", () => {
		const groups = buildPaletteGroups("", {
			connected: true,
			activeThreadId: "t2",
			running: false,
			...projected(
				[
					thread("t1", { title: "Older work" }),
					thread("t2", { title: "Active work" }),
					thread("t3", {
						title: "Waiting task",
						status: "active",
						activeFlags: ["waitingOnApproval"],
					}),
				],
				new Map([["t1", "completed"]]),
			),
		});
		expect(groups.map((group) => group.label)).toEqual([
			"Thread",
			"Model",
			"Review",
			"Settings",
			"Threads",
		]);
		const threadEntries =
			groups.find((group) => group.id === "threads")?.entries ?? [];
		expect(
			threadEntries.map((entry) =>
				entry.kind === "thread"
					? [entry.identity.id, entry.open, entry.identity.state]
					: null,
			),
		).toEqual([
			["t2", true, "idle"],
			["t3", false, "awaitingApproval"],
			["t1", false, "completed"],
		]);
	});
});

describe("palette empty-query groups, recents and thread identity", () => {
	test("groups every registry command once under Thread, Model, Review and Settings", () => {
		const groups = buildPaletteGroups("", idle);
		expect(groups.map((group) => group.id)).toEqual([
			"thread",
			"model",
			"review",
			"settings",
		]);
		expect(groups.map((group) => group.label)).toEqual([
			"Thread",
			"Model",
			"Review",
			"Settings",
		]);
		expect(
			groups.map((group) => group.entries.map((entry) => entry.id)),
		).toEqual([
			[
				"cmd:resume",
				"cmd:new",
				"cmd:clear",
				"cmd:compact",
				"cmd:fork",
				"cmd:tree",
				"cmd:revert",
				"cmd:mail",
				"cmd:agents",
				"cmd:btw",
				"cmd:handoff",
				"cmd:copy",
				"cmd:run",
				"cmd:toggle-sidebar",
			],
			["cmd:model", "cmd:advisor", "cmd:preset"],
			[
				"cmd:review",
				"cmd:flow",
				"cmd:blame",
				"cmd:undo-files",
				"cmd:search-transcript",
				"cmd:changed-files",
			],
			[
				"cmd:settings",
				"cmd:login",
				"cmd:help",
				"cmd:usage",
				"cmd:bug",
				"cmd:mcp",
				"cmd:keywords",
				"cmd:sandbox",
				"cmd:exit",
			],
		]);
		const ids = groups.flatMap((group) =>
			group.entries.map((entry) => entry.id),
		);
		expect(new Set(ids).size).toBe(ids.length);
		expect(new Set(ids)).toEqual(
			new Set(paletteCommands.map((command) => command.id)),
		);
	});

	test("shows five distinct recents first, newest first, and excludes them from category groups", () => {
		const groups = buildPaletteGroups("", idle, [
			"cmd:model",
			"cmd:settings",
			"cmd:model",
			"cmd:missing",
			"cmd:new",
			"cmd:clear",
			"cmd:compact",
			"cmd:fork",
		]);
		expect(groups[0]?.id).toBe("recent");
		expect(groups[0]?.label).toBe("Recent");
		expect(groups[0]?.entries.map((entry) => entry.id)).toEqual([
			"cmd:model",
			"cmd:settings",
			"cmd:new",
			"cmd:clear",
			"cmd:compact",
		]);
		const ids = groups.flatMap((group) =>
			group.entries.map((entry) => entry.id),
		);
		expect(new Set(ids).size).toBe(ids.length);
		expect(ids.length).toBe(paletteCommands.length);
	});

	test("places Recent before category groups and Threads last", () => {
		const groups = buildPaletteGroups(
			"",
			{
				...idle,
				activeThreadId: "t1",
				...projected([thread("t1")]),
			},
			["cmd:model"],
		);
		expect(groups.map((group) => group.id)).toEqual([
			"recent",
			"thread",
			"model",
			"review",
			"settings",
			"threads",
		]);
		expect(
			groups
				.find((group) => group.id === "model")
				?.entries.map((entry) => entry.id),
		).toEqual(["cmd:advisor", "cmd:preset"]);
	});

	test("keeps ranked Commands grouping for a query regardless of recents", () => {
		const groups = buildPaletteGroups("switch model", idle, ["cmd:settings"]);
		expect(groups.map((group) => group.id)).toEqual(["commands"]);
		expect(groups[0]?.entries[0]?.id).toBe("cmd:model");
	});

	test("records a repeated command at the front without duplicating it and caps recents at five", () => {
		expect(recordRecentCommand([], "cmd:model")).toEqual(["cmd:model"]);
		expect(
			recordRecentCommand(["cmd:model", "cmd:settings"], "cmd:settings"),
		).toEqual(["cmd:settings", "cmd:model"]);
		const folded = ["a", "b", "c", "d", "e", "f"].reduce<readonly string[]>(
			(recents, id) => recordRecentCommand(recents, id),
			[],
		);
		expect(folded).toEqual(["f", "e", "d", "c", "b"]);
		expect(recordRecentCommand(folded, "d")).toEqual(["d", "f", "e", "c", "b"]);
	});

	test("distinguishes identical thread titles with their project and a unique ID suffix", () => {
		const groups = buildPaletteGroups("", {
			...idle,
			...projected([
				thread("t-1", { title: "Same title", cwd: "/work/alpha" }),
				thread("t-2", { title: "Same title", cwd: "/work/beta" }),
				thread("t-3", { title: "Unique title", cwd: "/work/alpha" }),
			]),
		});
		const entries =
			groups.find((group) => group.id === "threads")?.entries ?? [];
		expect(
			entries
				.map((entry) =>
					entry.kind === "thread" && entry.title.startsWith("Same title")
						? [entry.title, entry.identity.project]
						: null,
				)
				.filter((value) => value !== null),
		).toEqual([
			["Same title #1", "alpha"],
			["Same title #2", "beta"],
		]);
		expect(
			entries.map((entry) => (entry.kind === "thread" ? entry.title : "")),
		).toContain("Unique title");
	});
});
