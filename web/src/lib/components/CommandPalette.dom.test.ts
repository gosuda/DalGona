import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import CommandPalette from "#lib/components/CommandPalette.svelte";
import type { PaletteAction } from "#lib/palette.ts";
import { projectThreads } from "#lib/sidebar.ts";
import type { ThreadSummary } from "#lib/types.ts";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

const sampleThreads: readonly ThreadSummary[] = [
	{
		id: "t-1",
		title: "Parser cleanup",
		preview: "Refactor tokenizer",
		status: "idle",
		updatedAt: 2,
		model: "gpt-test",
		cwd: "/work/dalgona",
	},
	{
		id: "t-2",
		title: "Release notes",
		preview: "Draft changelog",
		status: "active",
		activeFlags: ["waitingOnApproval"],
		updatedAt: 3,
		model: "gpt-test",
		cwd: "/work/docs",
	},
];

function baseProps(
	overrides: Partial<Parameters<typeof CommandPalette>[1]> = {},
) {
	const threads = overrides.threads ?? sampleThreads;
	return {
		open: true,
		connected: true,
		activeThreadId: "t-1",
		running: false,
		threads,
		identities: projectThreads({
			threads,
			requests: [],
			knownChildren: {},
			outcomes: new Map([["t-1", "completed"]]),
		}).rows,
		onClose: vi.fn(),
		onAction: vi.fn(() => true),
		onSelectThread: vi.fn(),
		...overrides,
	};
}

async function invokeCommand(query: string) {
	const input = screen.getByRole("combobox", { name: "Command palette" });
	await fireEvent.input(input, { target: { value: query } });
	await tick();
	await fireEvent.keyDown(input, { key: "Enter" });
	await tick();
}

async function showAllCommands() {
	const input = screen.getByRole("combobox", { name: "Command palette" });
	await fireEvent.input(input, { target: { value: "" } });
	await tick();
}

function groupOptionTitles(label: string): string[] {
	const group = screen.getByRole("group", { name: label });
	return [...group.querySelectorAll('[role="option"]')].map(
		(option) =>
			option.querySelector(".option-title")?.textContent?.trim() ?? "",
	);
}

describe("global command palette", () => {
	test("the palette describes a refused multiline paste until correction", async () => {
		render(CommandPalette, { props: baseProps() });
		await tick();
		const input = screen.getByRole("combobox");
		await fireEvent.paste(input, {
			clipboardData: { getData: () => "one\ntwo" },
		});
		const error = screen.getByText(
			"This field takes one line. Nothing was pasted.",
		);
		expect(input.getAttribute("aria-describedby")).toBe(error.id);
		await fireEvent.input(input, { target: { value: "one" } });
		expect(input.hasAttribute("aria-describedby")).toBe(false);
	});

	test("renders instant modal with Thread, Model, Review, Settings and Threads groups, keycaps, and matched-character highlights", async () => {
		const { container } = render(CommandPalette, { props: baseProps() });
		await tick();

		const dialog = container.querySelector<HTMLDialogElement>("dialog.panel");
		expect(dialog?.open).toBe(true);
		expect(dialog?.classList.contains("instant")).toBe(true);
		expect(screen.getByText("Thread")).toBeTruthy();
		expect(screen.getByText("Model")).toBeTruthy();
		expect(screen.getByText("Review")).toBeTruthy();
		expect(screen.getByText("Settings")).toBeTruthy();
		expect(screen.queryByText("Commands")).toBeNull();
		expect(screen.getByText("Threads")).toBeTruthy();
		expect(screen.getByText("Ctrl+B")).toBeTruthy();
		expect(screen.getByText("Open")).toBeTruthy();

		const input = screen.getByRole("combobox", { name: "Command palette" });
		expect(input.getAttribute("placeholder")).toBe("Commands or threads");
		await fireEvent.input(input, { target: { value: "swmo" } });
		await tick();

		const marks = [...container.querySelectorAll("mark.palette-match")].map(
			(node) => node.textContent,
		);
		expect(marks.join("").toLowerCase()).toBe("swmo");
	});

	test("surfaces precondition labels and blocks execution when a thread or idle state is required", async () => {
		const onAction = vi.fn();
		const onClose = vi.fn();
		const view = render(CommandPalette, {
			props: baseProps({
				activeThreadId: null,
				running: false,
				onAction,
				onClose,
			}),
		});
		await tick();

		const input = screen.getByRole("combobox", { name: "Command palette" });
		await fireEvent.input(input, { target: { value: "fork" } });
		await tick();

		const option = screen.getByRole("option", { selected: true });
		expect(option.textContent).toContain("Needs active thread");
		expect(option.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.keyDown(input, { key: "Enter" });
		expect(onAction).not.toHaveBeenCalled();
		expect(onClose).not.toHaveBeenCalled();

		await view.rerender({ activeThreadId: "t-1", running: true });
		await tick();
		expect(
			screen.getByRole("option", { selected: true }).textContent,
		).toContain("Needs idle thread");
	});

	test("keeps a working parent's state and title match when its child needs approval", async () => {
		const threads = sampleThreads.map((thread) => ({
			...thread,
			status: "active" as const,
			activeFlags: [],
		}));
		const identities = projectThreads({
			threads,
			requests: [
				{
					id: "r1",
					method: "item/commandExecution/requestApproval",
					threadId: "t-2",
					turnId: "turn",
					itemId: "item",
					title: "Run this command?",
					detail: "make test",
					reason: null,
				},
			],
			knownChildren: { "t-1": ["t-2"] },
			outcomes: new Map(),
		}).rows;
		render(CommandPalette, { props: baseProps({ threads, identities }) });
		await fireEvent.input(screen.getByRole("combobox"), {
			target: { value: "parser" },
		});
		const parent = screen.getByRole("option", { name: /Parser cleanup/i });
		expect(parent.textContent).toContain("Working");
		expect(parent.textContent).toContain("Subagent waiting");
		expect(parent.textContent).toContain("gpt-test");
		expect(parent.querySelector("time")?.textContent).toMatch(/ago/);
		expect(parent.querySelector("mark")?.textContent).toBe("Parser");
	});

	test("switches threads and invokes runnable commands from the keyboard", async () => {
		const onSelectThread = vi.fn();
		const onAction = vi.fn();
		const onClose = vi.fn();
		render(CommandPalette, {
			props: baseProps({ onSelectThread, onAction, onClose }),
		});
		await tick();

		const input = screen.getByRole("combobox", { name: "Command palette" });
		await fireEvent.input(input, { target: { value: "release notes" } });
		await tick();
		await fireEvent.keyDown(input, { key: "Enter" });

		expect(onClose).toHaveBeenCalledTimes(1);
		expect(onSelectThread).toHaveBeenCalledWith("t-2");
		expect(onAction).not.toHaveBeenCalled();
	});

	test("records only accepted dispatches as five distinct recents, newest first, without duplicating category entries", async () => {
		let refuseChangedFiles = false;
		const onAction = vi.fn((action: PaletteAction) => {
			if (action.kind === "panel" && action.panel === "clear") {
				return false;
			}
			if (action.kind === "toggleFilesDrawer" && refuseChangedFiles) {
				return false;
			}
			return true;
		});
		const onClose = vi.fn();
		const { container } = render(CommandPalette, {
			props: baseProps({ onAction, onClose }),
		});
		await tick();

		for (const query of [
			"switch model",
			"open settings",
			"start a new",
			"toggle sidebar",
			"exit the web",
			"changed files",
		]) {
			await invokeCommand(query);
		}
		await invokeCommand("switch model");
		await invokeCommand("clear model context");

		const closeCallsBeforeRefusedRepeat = onClose.mock.calls.length;
		refuseChangedFiles = true;
		await invokeCommand("changed files");
		expect(onClose.mock.calls.length).toBe(closeCallsBeforeRefusedRepeat);

		await showAllCommands();

		const headings = [
			...container.querySelectorAll(".palette-group-title"),
		].map((node) => node.textContent?.trim() ?? "");
		expect(headings).toEqual([
			"Recent",
			"Thread",
			"Model",
			"Review",
			"Settings",
			"Threads",
		]);

		const recentTitles = groupOptionTitles("Recent");
		expect(recentTitles).toEqual([
			"Switch model",
			"Toggle changed files",
			"Exit the web client",
			"Toggle sidebar",
			"Start a new thread",
		]);

		const categoryTitles = ["Thread", "Model", "Review", "Settings"].flatMap(
			(label) => groupOptionTitles(label),
		);
		expect(categoryTitles).toHaveLength(26);
		const combinedTitles = [...categoryTitles, ...recentTitles];
		expect(new Set(combinedTitles).size).toBe(combinedTitles.length);
		expect(groupOptionTitles("Thread")).toContain("Clear model context");
		expect(recentTitles).not.toContain("Clear model context");

		expect(onAction).toHaveBeenCalledWith({ kind: "panel", panel: "clear" });

		const keycaps = [...document.querySelectorAll('kbd, [class*="keycap"]')];
		expect(keycaps).toHaveLength(31);
		expect(keycaps.every((keycap) => Boolean(keycap.textContent?.trim()))).toBe(
			true,
		);
	});

	test("selects the exact thread among identical titles by its ID query", async () => {
		const onSelectThread = vi.fn();
		render(CommandPalette, {
			props: baseProps({
				activeThreadId: null,
				onSelectThread,
				threads: [
					{
						id: "t-1",
						title: "Same title",
						preview: "First thread",
						status: "idle",
						updatedAt: 2,
						model: "gpt-test",
						cwd: "/work/alpha",
					},
					{
						id: "t-2",
						title: "Same title",
						preview: "Second thread",
						status: "idle",
						updatedAt: 3,
						model: "gpt-test",
						cwd: "/work/beta",
					},
				],
			}),
		});
		await tick();

		expect(screen.getByText("Same title #1")).toBeTruthy();
		expect(screen.getByText("Same title #2")).toBeTruthy();

		await invokeCommand("t-2");

		expect(onSelectThread).toHaveBeenCalledTimes(1);
		expect(onSelectThread).toHaveBeenCalledWith("t-2");
	});

	test("Escape closes the palette and returns focus to its opener", async () => {
		const opener = document.createElement("button");
		opener.textContent = "Opener";
		document.body.append(opener);
		opener.focus();

		const onClose = vi.fn();
		const view = render(CommandPalette, {
			props: baseProps({ open: true, onClose }),
		});
		await tick();

		const dialog = document.querySelector<HTMLDialogElement>("dialog[open]");
		expect(dialog).not.toBeNull();
		await fireEvent.keyDown(dialog as HTMLElement, { key: "Escape" });
		expect(onClose).toHaveBeenCalledOnce();

		await view.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(opener);
	});
});
