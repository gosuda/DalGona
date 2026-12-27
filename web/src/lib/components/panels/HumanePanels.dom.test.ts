import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, assert, describe, expect, test, vi } from "vitest";
import DiffCard from "#lib/components/DiffCard.svelte";
import BtwDrawer from "#lib/components/panels/BtwDrawer.svelte";
import BugPanel from "#lib/components/panels/BugPanel.svelte";
import CopyPanel from "#lib/components/panels/CopyPanel.svelte";
import FlowPanel from "#lib/components/panels/FlowPanel.svelte";
import HandoffPanel from "#lib/components/panels/HandoffPanel.svelte";
import KeywordsPanel from "#lib/components/panels/KeywordsPanel.svelte";
import McpPanel from "#lib/components/panels/McpPanel.svelte";
import PresetPanel from "#lib/components/panels/PresetPanel.svelte";
import TopologyViewer from "#lib/components/panels/TopologyViewer.svelte";
import UndoFilesPanel from "#lib/components/panels/UndoFilesPanel.svelte";
import UsagePanel from "#lib/components/panels/UsagePanel.svelte";
import SubagentDock from "#lib/components/SubagentDock.svelte";
import { RpcError } from "#lib/protocol.ts";
import { Session } from "#lib/session.svelte.ts";
import type {
	FileChange,
	ProviderQuotaSnapshot,
	ThreadSummary,
	UndoFilesResult,
} from "#lib/types.ts";
import { parseUndoFilesResponse } from "#lib/validation.ts";

function fakeSession(): Session {
	const session = new Session(
		() => ({
			open: () => Promise.resolve(),
			notify: () => undefined,
			call: () => Promise.reject(new Error("unmocked")),
			respond: () => true,
			close: () => undefined,
		}),
		() => undefined,
	);
	session.connection = "connected";
	session.activeThreadId = "t-1";
	session.transcript = {
		...session.transcript,
		threadId: "t-1",
		items: [
			{
				id: "m-1",
				kind: "agentMessage",
				text: "Final summary text",
				complete: true,
			},
		],
	};
	session.keywords = [{ word: "ultrathink" }];
	return session;
}

function undoPreview(turnId: string, path: string): UndoFilesResult {
	return { turnId, files: [{ path, restoredSha: "1234567890abcdef" }] };
}

describe("Humane Harness Svelte 5 panels and views", () => {
	afterEach(() => {
		cleanup();
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	test("PresetPanel lists presets and applies selection", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listPresets").mockResolvedValue({
			active: "fast",
			presets: [
				{
					name: "fast",
					default: "gpt-5-mini",
					slow: "gpt-5",
					smol: "gpt-5-nano",
					active: true,
					builtin: true,
				},
				{
					name: "deep",
					default: "gpt-5-pro",
					slow: "gpt-5-pro",
					smol: "gpt-5-mini",
					active: false,
					builtin: false,
				},
			],
		});
		const setPreset = vi.spyOn(session, "setPreset").mockResolvedValue(true);

		render(PresetPanel, { props: { session, open: true } });
		const deepBtn = await screen.findByRole("button", { name: /deep/ });
		await fireEvent.click(deepBtn);
		await fireEvent.click(screen.getByRole("button", { name: "Apply preset" }));
		await waitFor(() => {
			expect(setPreset).toHaveBeenCalledWith("deep", "thread");
		});
	});

	test("UsagePanel renders spend table and 24 provider quotas including unavailable status", async () => {
		const session = fakeSession();
		const quotas: ProviderQuotaSnapshot[] = Array.from(
			{ length: 24 },
			(_, i) =>
				i === 23
					? {
							provider: `provider-${i + 1}`,
							status: "unavailable",
							usedPct: 0,
						}
					: {
							provider: `provider-${i + 1}`,
							status: "ok",
							usedPct: (i + 1) * 3,
							remaining: `${100 - (i + 1) * 3}% left`,
						},
		);
		vi.spyOn(session, "readUsage").mockResolvedValue({
			reservePct: 78,
			totalCostUsd: "4.50",
			threadCostUsd: "0.75",
			models: [
				{
					provider: "openai",
					model: "gpt-5",
					inputTokens: 1200,
					outputTokens: 300,
					cachedTokens: 0,
					costUsd: "0.75",
				},
			],
			quotas,
		});

		render(UsagePanel, { props: { session, open: true } });
		expect(await screen.findByText("$4.50")).toBeTruthy();
		expect(screen.getAllByText("$0.75")).toHaveLength(2);
		expect(screen.getByText("provider-24")).toBeTruthy();
		expect(screen.getByText("unavailable")).toBeTruthy();
	});

	test("FlowPanel distinguishes Untouched callers from Updated callers", async () => {
		const session = fakeSession();
		vi.spyOn(session, "queryFlow").mockResolvedValue({
			symbols: ["BuildIndex"],
			updated: [
				{
					path: "pkg/new_caller.go",
					line: 14,
					symbol: "BuildIndex",
					updated: true,
					snippet: "BuildIndex(ctx, opts)",
				},
			],
			untouched: [
				{
					path: "pkg/stale_caller.go",
					line: 42,
					symbol: "BuildIndex",
					updated: false,
					snippet: "BuildIndex(ctx)",
				},
			],
		});

		render(FlowPanel, { props: { session, open: true } });
		expect(await screen.findByText("pkg/stale_caller.go:42")).toBeTruthy();
		expect(screen.getByText("pkg/new_caller.go:14")).toBeTruthy();
	});

	test("DiffCard renders AST structural header, collapses only when collapseBody is true, and keeps predicate diff verbatim", async () => {
		const onInspectFlow = vi.fn();
		const collapsible: FileChange = {
			path: "pkg/parser.go",
			kind: "update",
			diff: "@@ -1,2 +1,3 @@\n-old\n+new\n+more",
			diffOmitted: false,
			astSummary: {
				path: "pkg/parser.go",
				language: "go",
				changedLines: 32,
				collapseBody: true,
				symbols: [
					{
						kind: "func",
						name: "Parse",
						change: "signature",
						signatureBefore: "Parse(a)",
						signatureAfter: "Parse(a, b)",
						line: 10,
					},
				],
				importsAdded: [],
				importsRemoved: [],
				callsChanged: [],
			},
		};

		const { unmount } = render(DiffCard, {
			props: { change: collapsible, open: true, onInspectFlow },
		});
		expect(screen.getByText("~1 sig")).toBeTruthy();
		expect(screen.queryByText("+more")).toBeNull();

		await fireEvent.click(screen.getByRole("button", { name: "Callers" }));
		expect(onInspectFlow).toHaveBeenCalledWith("Parse", "pkg/parser.go");

		await fireEvent.click(screen.getByRole("button", { name: "Expand diff" }));
		expect(screen.getByText("more")).toBeTruthy();
		unmount();

		const predicate: FileChange = {
			...collapsible,
			diff: "@@ -1,1 +1,1 @@\n-if a < b\n+if a <= b",
			astSummary: {
				...(collapsible.astSummary as NonNullable<FileChange["astSummary"]>),
				changedLines: 2,
				collapseBody: false,
			},
		};
		render(DiffCard, { props: { change: predicate, open: true } });
		expect(screen.queryByRole("button", { name: "Expand diff" })).toBeNull();
		expect(screen.getByText("if a <= b")).toBeTruthy();
	});

	test("SubagentDock renders 1-row summary and promotes Waiting state immediately", async () => {
		const threads: ThreadSummary[] = [
			{
				id: "child-1",
				title: "Auth worker",
				preview: "",
				status: "active",
				updatedAt: 1,
				model: null,
				cwd: "/repo",
			},
		];
		const onOpenTopology = vi.fn();
		const { rerender } = render(SubagentDock, {
			props: {
				childIds: ["child-1"],
				threads,
				waitingThreadIds: new Set<string>(),
				onOpenTopology,
			},
		});
		await tick();
		expect(screen.getByText("1 working")).toBeTruthy();

		await rerender({
			childIds: ["child-1"],
			threads,
			waitingThreadIds: new Set<string>(["child-1"]),
			onOpenTopology,
		});
		await tick();
		expect(screen.getByText("1 waiting")).toBeTruthy();

		await fireEvent.click(screen.getByRole("button", { name: /Agents/ }));
		expect(onOpenTopology).toHaveBeenCalledTimes(1);
	});

	test("TopologyViewer falls back to vertical lane-tree below 640px", async () => {
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: query.includes("max-width: 639px"),
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		const session = fakeSession();
		vi.spyOn(session, "readTopology").mockResolvedValue({
			recipe: "diamond-2",
			activeCount: 1,
			doneCount: 1,
			failedCount: 0,
			d2Source: "lane1 -> lane2",
			nodes: [
				{
					id: "lane-1",
					label: "Web lane",
					role: "author",
					model: "gpt-5",
					state: "working",
					writes: ["web/src/**"],
				},
				{
					id: "lane-2",
					label: "RPC lane",
					role: "bridge",
					state: "done",
					needs: ["lane-1"],
				},
			],
			edges: [{ from: "lane-1", to: "lane-2", kind: "needs" }],
		});

		render(TopologyViewer, { props: { session, open: true } });
		expect(await screen.findByText("Web lane")).toBeTruthy();
		expect(screen.getByRole("list", { name: "Subagent lanes" })).toBeTruthy();
		expect(
			screen.queryByRole("application", { name: "Subagent graph canvas" }),
		).toBeNull();
	});

	test.each(["Copy last reply", "Copy export"])(
		"%s offers the full text for manual copy after clipboard rejection",
		async (name) => {
			const session = fakeSession();
			const content = `${"a".repeat(4000)}\nEnd of export`;
			vi.spyOn(session, "exportThread").mockResolvedValue({
				content,
				filename: "t-1.md",
			});
			const writeText = vi.fn().mockRejectedValue(new Error("denied"));
			vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
			render(CopyPanel, { props: { session, open: true } });
			if (name === "Copy export") {
				await fireEvent.click(
					screen.getByRole("button", { name: "Export Markdown" }),
				);
			}
			await fireEvent.click(await screen.findByRole("button", { name }));
			const expected = name === "Copy export" ? content : "Final summary text";
			expect(writeText).toHaveBeenCalledWith(expected);
			const field = screen.getByRole("textbox", { name: "Manual copy" });
			assert(field instanceof HTMLTextAreaElement);
			expect(field.value).toBe(expected);
			field.select();
			expect(field.selectionEnd - field.selectionStart).toBe(expected.length);
			expect(screen.getByRole("alert").textContent).toMatch(/manually/);
			expect(session.notices).toEqual([]);
		},
	);

	test.each(["Copy last reply", "Copy"])(
		"%s explains how to recover without a clipboard",
		async (name) => {
			const session = fakeSession();
			vi.stubGlobal("navigator", { ...navigator, clipboard: undefined });
			if (name === "Copy") {
				vi.spyOn(session, "askBtw").mockResolvedValue({
					answer: "Use the parser",
				});
				render(BtwDrawer, { props: { session, open: true } });
				await fireEvent.input(screen.getByLabelText("Side question"), {
					target: { value: "What next?" },
				});
				await fireEvent.click(screen.getByRole("button", { name: "Ask" }));
			} else {
				render(CopyPanel, { props: { session, open: true } });
			}
			await fireEvent.click(await screen.findByRole("button", { name }));
			expect(screen.getByRole("alert").textContent).toMatch(/manually/);
			expect(session.notices).toEqual([]);
		},
	);

	test("BtwDrawer opens scrim-free via show() and asks without mutating transcript", async () => {
		const session = fakeSession();
		const showSpy = vi.spyOn(HTMLDialogElement.prototype, "show");
		const showModalSpy = vi.spyOn(HTMLDialogElement.prototype, "showModal");
		const askSpy = vi
			.spyOn(session, "askBtw")
			.mockResolvedValue({ answer: "Use Effect Schema", model: "smol" });

		const beforeCount = session.transcript.items.length;
		render(BtwDrawer, { props: { session, open: true } });
		await tick();

		expect(showSpy).toHaveBeenCalledTimes(1);
		expect(showModalSpy).not.toHaveBeenCalled();
		expect(
			screen.getByRole("dialog").querySelectorAll("img.mark"),
		).toHaveLength(0);

		const field = screen.getByLabelText("Side question");
		await fireEvent.input(field, { target: { value: "Which validator?" } });
		await fireEvent.click(screen.getByRole("button", { name: "Ask" }));

		expect(await screen.findByText("Use Effect Schema")).toBeTruthy();
		expect(askSpy).toHaveBeenCalledWith("Which validator?");
		expect(session.transcript.items).toHaveLength(beforeCount);
		expect(session.sentTexts).toHaveLength(0);

		await fireEvent.click(screen.getByRole("button", { name: "Insert" }));
		expect(session.composerInsertion?.text).toBe("Use Effect Schema");
	});

	test("UndoFilesPanel previews dry-run first and restores only on confirm", async () => {
		const session = fakeSession();
		const result = parseUndoFilesResponse({
			turnId: "turn-7",
			files: [
				{
					path: "src/main.go",
					restoredSha: "1234567890abcdef",
					restoredMode: "0600",
					modeFallback: true,
				},
			],
		});
		const previewSpy = vi
			.spyOn(session, "previewUndoFiles")
			.mockResolvedValue(result);
		const restoreSpy = vi
			.spyOn(session, "restoreUndoFiles")
			.mockResolvedValue(result);

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("src/main.go")).toBeTruthy();
		expect(previewSpy).toHaveBeenCalledExactlyOnceWith();
		expect(restoreSpy).not.toHaveBeenCalled();
		expect(screen.getByText("mode 0600 (original mode missing)")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		await waitFor(() => {
			expect(restoreSpy).toHaveBeenCalledExactlyOnceWith("turn-7");
			expect(session.notices[0]).toMatchObject({
				tone: "warning",
				text: expect.stringContaining(
					"src/main.go: mode 0600 (original mode missing)",
				),
			});
		});
	});

	test.each(["Rebuild preview", "Submit report"])(
		"BugPanel keeps %s focused while discarding the reviewed bundle",
		async (name) => {
			const session = fakeSession();
			const bundle = {
				bundlePath: "/tmp/preview",
				digest: "b".repeat(64),
				title: "stale title",
				body: "stale body",
				redactedCount: 1,
			};
			const pending = Promise.withResolvers<typeof bundle>();
			const create = vi
				.spyOn(session, "createBugBundle")
				.mockResolvedValueOnce(bundle)
				.mockReturnValueOnce(pending.promise);
			render(BugPanel, { props: { session, open: true } });
			await fireEvent.click(
				screen.getByRole("button", { name: "Build redacted preview" }),
			);
			await fireEvent.click(await screen.findByRole("checkbox"));
			const action = screen.getByRole("button", { name });
			action.focus();
			await fireEvent.click(action);
			expect(screen.queryByText(bundle.bundlePath)).toBeNull();
			expect(screen.queryByRole("checkbox")).toBeNull();
			expect(document.activeElement === action).toBe(true);
			expect(action.getAttribute("aria-disabled")).toBe("true");
			await fireEvent.click(action);
			expect(create).toHaveBeenCalledTimes(2);
			pending.resolve(bundle);
			await tick();
		},
	);

	test("BugPanel shows the labelled server digest as plain text before consent", async () => {
		const session = fakeSession();
		const digest = "0123456789abcdef".repeat(4);
		vi.spyOn(session, "createBugBundle").mockResolvedValue({
			bundlePath: "/tmp/preview",
			digest,
			title: "[dalgona test] bug report",
			body: "# [dalgona test] bug report\n- Redacted values: 1",
			redactedCount: 1,
		});
		render(BugPanel, { props: { session, open: true } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Build redacted preview" }),
		);
		const label = await screen.findByText("Digest");
		expect(label.tagName).toBe("DT");
		const value = label.nextElementSibling;
		expect(value?.tagName).toBe("DD");
		expect(value?.textContent).toBe(digest);
		expect(value?.closest("button, [role=button]")).toBeNull();
		expect(value?.querySelector("button, input, [role=button]")).toBeNull();
		expect(screen.getByRole<HTMLInputElement>("checkbox").checked).toBe(false);
	});

	test("BugPanel invalidates consent and the reviewed bundle on edits", async () => {
		const session = fakeSession();
		vi.spyOn(session, "createBugBundle").mockResolvedValue({
			bundlePath: "/tmp/preview",
			digest: "b".repeat(64),
			title: "[dalgona test] bug report",
			body: "# [dalgona test] bug report\n- Redacted values: 1",
			redactedCount: 1,
		});
		render(BugPanel, { props: { session, open: true } });
		const build = { name: "Build redacted preview" };
		const submit = { name: "Submit report" };
		await fireEvent.click(screen.getByRole("button", build));
		await fireEvent.click(await screen.findByRole("checkbox"));
		expect(
			screen.getByRole("button", submit).hasAttribute("aria-disabled"),
		).toBe(false);
		await fireEvent.input(screen.getByRole("textbox"), {
			target: { value: "edited" },
		});
		expect(screen.queryByText("/tmp/preview")).toBeNull();
		expect(screen.queryByRole("checkbox")).toBeNull();
		expect(screen.queryByRole("button", submit)).toBeNull();
		await fireEvent.click(screen.getByRole("button", build));
		expect(
			(await screen.findByRole<HTMLInputElement>("checkbox")).checked,
		).toBe(false);
		expect(
			screen.getByRole("button", submit).getAttribute("aria-disabled"),
		).toBe("true");
	});

	test("UndoFilesPanel refuses a stale preview until refresh, then confirms the fresh turn", async () => {
		const session = fakeSession();
		const previewSpy = vi
			.spyOn(session, "previewUndoFiles")
			.mockResolvedValueOnce(undoPreview("t1", "a.txt"))
			.mockResolvedValueOnce(undoPreview("t2", "b.txt"));
		const restoreSpy = vi
			.spyOn(session, "restoreUndoFiles")
			.mockRejectedValueOnce(new RpcError(-32012, "stale_revision"))
			.mockResolvedValueOnce(undoPreview("t2", "b.txt"));

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("a.txt")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		expect(
			await screen.findByText("This preview is out of date."),
		).toBeTruthy();
		expect(
			screen.getByRole("button", { name: "Refresh preview" }),
		).toBeTruthy();

		const restore = screen.getByRole("button", { name: "Restore files" });
		expect(restore.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(restore);
		expect(restoreSpy).toHaveBeenCalledExactlyOnceWith("t1");
		expect(session.notices).toHaveLength(0);

		const refresh = screen.getByRole("button", { name: "Refresh preview" });
		refresh.focus();
		await fireEvent.click(refresh);
		expect(await screen.findByText("b.txt")).toBeTruthy();
		expect(screen.queryByText("a.txt")).toBeNull();
		expect(screen.queryByText("This preview is out of date.")).toBeNull();
		expect(
			screen.queryByRole("button", { name: "Refresh preview" }),
		).toBeNull();
		expect(document.activeElement).toBe(
			screen.getByRole("button", { name: "Close" }),
		);
		await waitFor(() => {
			expect(restore.getAttribute("aria-disabled")).toBeNull();
		});
		await userEvent.setup().keyboard("{Enter>3/}");
		expect(restoreSpy).toHaveBeenCalledExactlyOnceWith("t1");

		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		await waitFor(() => {
			expect(restoreSpy).toHaveBeenNthCalledWith(2, "t2");
		});
		expect(restoreSpy).toHaveBeenCalledTimes(2);
		expect(previewSpy).toHaveBeenCalledTimes(2);
		await waitFor(() => {
			expect(session.notices).toHaveLength(1);
		});
	});

	test("UndoFilesPanel moves focus to Close when a refresh finds no files", async () => {
		const session = fakeSession();
		vi.spyOn(session, "previewUndoFiles")
			.mockResolvedValueOnce(undoPreview("t1", "a.txt"))
			.mockResolvedValueOnce({ turnId: "t2", files: [] });
		vi.spyOn(session, "restoreUndoFiles").mockRejectedValueOnce(
			new RpcError(-32012, "stale_revision"),
		);

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("a.txt")).toBeTruthy();
		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		const refresh = await screen.findByRole("button", {
			name: "Refresh preview",
		});
		refresh.focus();
		await fireEvent.click(refresh);
		expect(await screen.findByText(/^No files to restore\./)).toBeTruthy();
		expect(document.activeElement).toBe(
			screen.getByRole("button", { name: "Close" }),
		);
	});

	test("UndoFilesPanel offers Refresh preview again after a failed refresh", async () => {
		const session = fakeSession();
		const previewSpy = vi
			.spyOn(session, "previewUndoFiles")
			.mockResolvedValueOnce(undoPreview("t1", "a.txt"))
			.mockRejectedValueOnce(new Error("connection lost"))
			.mockResolvedValueOnce(undoPreview("t2", "b.txt"));
		const restoreSpy = vi
			.spyOn(session, "restoreUndoFiles")
			.mockRejectedValueOnce(new RpcError(-32012, "stale_revision"));

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("a.txt")).toBeTruthy();
		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		const refresh = await screen.findByRole("button", {
			name: "Refresh preview",
		});
		await waitFor(() => {
			expect(document.activeElement).toBe(refresh);
		});

		await fireEvent.click(refresh);
		expect(
			await screen.findByText("Unable to preview file edits: connection lost"),
		).toBeTruthy();
		expect(screen.queryByText("a.txt")).toBeNull();
		await waitFor(() => {
			expect(screen.getByRole("button", { name: "Refresh preview" })).toBe(
				refresh,
			);
		});
		expect(refresh.getAttribute("aria-disabled")).toBeNull();
		expect(document.activeElement).toBe(refresh);
		const restore = screen.getByRole("button", { name: "Restore files" });
		expect(restore.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(restore);
		expect(restoreSpy).toHaveBeenCalledExactlyOnceWith("t1");

		await fireEvent.click(refresh);
		expect(await screen.findByText("b.txt")).toBeTruthy();
		expect(screen.queryByText("connection lost")).toBeNull();
		await waitFor(() => {
			expect(restore.getAttribute("aria-disabled")).toBeNull();
		});
		expect(
			screen.queryByRole("button", { name: "Refresh preview" }),
		).toBeNull();
		expect(previewSpy).toHaveBeenCalledTimes(3);
	});

	test("UndoFilesPanel shows the mode that undo will set beside the current one", async () => {
		const session = fakeSession();
		vi.spyOn(session, "previewUndoFiles").mockResolvedValue(
			parseUndoFilesResponse({
				turnId: "t3",
				files: [
					{
						path: "run.sh",
						restoredSha: "1234567890abcdef",
						mode: "0600 -> 0755",
						restoredMode: "0755",
					},
				],
			}),
		);

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText(/mode 0600 -> 0755/)).toBeTruthy();
	});

	test("UndoFilesPanel reports missing modes without inventing permissions", async () => {
		const session = fakeSession();
		vi.spyOn(session, "previewUndoFiles").mockResolvedValue(
			parseUndoFilesResponse({
				turnId: "t4",
				files: [
					{ path: "old.txt", restoredSha: "abc123", modeFallback: true },
					{
						path: "private.txt",
						restoredSha: "def456",
						mode: "unknown",
						modeFallback: true,
					},
				],
			}),
		);

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("original mode missing")).toBeTruthy();
		expect(
			screen.getByText("mode unknown (original mode missing)"),
		).toBeTruthy();
		expect(screen.queryByText(/0644/)).toBeNull();
	});

	test.each(["", "   "])(
		"UndoFilesPanel cannot confirm a preview with turn ID %j",
		async (turnId) => {
			const session = fakeSession();
			vi.spyOn(session, "previewUndoFiles").mockResolvedValue(
				undoPreview(turnId, "unbound.txt"),
			);
			const restore = vi.spyOn(session, "restoreUndoFiles");
			render(UndoFilesPanel, { props: { session, open: true } });
			expect(await screen.findByText(/missing a turn ID/)).toBeTruthy();
			const button = screen.getByRole("button", { name: "Restore files" });
			expect(button.getAttribute("aria-disabled")).toBe("true");
			await fireEvent.click(button);
			expect(restore).not.toHaveBeenCalled();
			expect(
				screen.getByRole("button", { name: "Retry preview" }),
			).toBeTruthy();
		},
	);

	test("UndoFilesPanel keeps an external edit refusal apart from a stale preview", async () => {
		const session = fakeSession();
		const previewSpy = vi.spyOn(session, "previewUndoFiles");
		previewSpy.mockResolvedValue(undoPreview("t2", "b.txt"));
		const restoreSpy = vi.spyOn(session, "restoreUndoFiles");
		restoreSpy.mockRejectedValueOnce(
			new RpcError(
				-32600,
				"undo-files: refused because file drifted externally: b.txt",
			),
		);

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("b.txt")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		const refusal =
			"The server refused to restore the files, so nothing was changed. Details: undo-files: refused because file drifted externally: b.txt";
		expect(await screen.findByText(refusal)).toBeTruthy();
		expect(screen.queryByText("This preview is out of date.")).toBeNull();
		expect(
			screen.queryByRole("button", { name: "Refresh preview" }),
		).toBeNull();
		const restore = screen.getByRole("button", { name: "Restore files" });
		expect(restore.getAttribute("aria-disabled")).toBeNull();
		expect(restoreSpy).toHaveBeenCalledExactlyOnceWith("t2");
		expect(session.notices).toHaveLength(0);
	});

	test("BugPanel enforces 2-tier redacted preview before opt-in submit", async () => {
		const session = fakeSession();
		const bugSpy = vi
			.spyOn(session, "createBugBundle")
			.mockResolvedValueOnce({
				bundlePath: "/tmp/redacted.tar.gz",
				digest: "a".repeat(64),
				title: "[dalgona test] bug report: Crash",
				body: "# [dalgona test] bug report: Crash\n- Redacted values: 3\n\n## Note\n\nCrash",
				redactedCount: 3,
			})
			.mockResolvedValueOnce({
				bundlePath: "/tmp/redacted.tar.gz",
				redactedCount: 3,
				issueUrl: "https://github.com/gosuda/dalgona/issues/new",
			});

		render(BugPanel, { props: { session, open: true } });
		await fireEvent.input(screen.getByRole("textbox"), {
			target: { value: "Crash" },
		});
		await fireEvent.click(
			screen.getByRole("button", { name: "Build redacted preview" }),
		);
		expect(await screen.findByText("/tmp/redacted.tar.gz")).toBeTruthy();
		expect(bugSpy).toHaveBeenCalledWith({ submit: false, note: "Crash" });

		const submitBtn = screen.getByRole("button", { name: "Submit report" });
		expect(submitBtn.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(submitBtn);
		expect(bugSpy).toHaveBeenCalledTimes(1);

		await fireEvent.click(screen.getByRole("checkbox"));
		await fireEvent.click(submitBtn);
		await waitFor(() => {
			expect(bugSpy).toHaveBeenCalledWith({
				submit: true,
				note: "Crash",
				bundlePath: "/tmp/redacted.tar.gz",
				digest: "a".repeat(64),
			});
		});
		expect(
			await screen.findByRole("link", {
				name: "https://github.com/gosuda/dalgona/issues/new",
			}),
		).toBeTruthy();
		expect(screen.queryByRole("checkbox")).toBeNull();
		expect(screen.queryByText("/tmp/redacted.tar.gz")).toBeNull();
	});

	test("HandoffPanel, CopyPanel, McpPanel, and KeywordsPanel execute their primary flows", async () => {
		const session = fakeSession();
		const handoffSpy = vi.spyOn(session, "handoffThread").mockResolvedValue({
			newThreadId: "t-2",
			brief: "Brief",
		});
		const exportSpy = vi.spyOn(session, "exportThread").mockResolvedValue({
			content: "# Exported",
			filename: "t-1.md",
		});
		vi.spyOn(session, "listMcpStatus").mockResolvedValue({
			data: [
				{
					name: "git-mcp",
					source: "user",
					authStatus: "ok",
					runtimeStatus: "ready",
					tools: [{ name: "status", description: "Git status" }],
				},
			],
			nextCursor: null,
			configVersion: "v1",
		});
		vi.spyOn(session, "readMcpConfig").mockResolvedValue({
			version: "v1",
			trustedWorkspace: true,
			servers: [
				{
					name: "git-mcp",
					source: "user",
					editable: true,
					effective: true,
					kind: "stdio",
					target: "git-mcp --stdio",
				},
			],
		});
		const reloadSpy = vi
			.spyOn(session, "reloadMcpServers")
			.mockResolvedValue(undefined);
		const matchSpy = vi
			.spyOn(session, "matchKeywords")
			.mockResolvedValue([
				{ word: "ultrathink", byteRange: { start: 0, end: 10 } },
			]);

		const h = render(HandoffPanel, { props: { session, open: true } });
		await fireEvent.input(screen.getByLabelText("Next goal (optional)"), {
			target: { value: "Finish tests" },
		});
		await fireEvent.click(
			screen.getByRole("button", { name: "Create handoff thread" }),
		);
		await waitFor(() => {
			expect(handoffSpy).toHaveBeenCalledWith("Finish tests");
		});
		h.unmount();

		const c = render(CopyPanel, { props: { session, open: true } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Export Markdown" }),
		);
		expect(await screen.findByText("t-1.md")).toBeTruthy();
		expect(exportSpy).toHaveBeenCalledWith("markdown");
		c.unmount();

		const m = render(McpPanel, { props: { session, open: true } });
		expect(await screen.findByText("git-mcp")).toBeTruthy();
		await fireEvent.click(
			screen.getByRole("button", { name: "Reconnect servers" }),
		);
		await waitFor(() => {
			expect(reloadSpy).toHaveBeenCalledTimes(1);
		});
		m.unmount();

		const k = render(KeywordsPanel, { props: { session, open: true } });
		await fireEvent.input(screen.getByLabelText("Test prompt matching"), {
			target: { value: "ultrathink" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Test" }));
		expect(await screen.findByText("Matched: ultrathink")).toBeTruthy();
		expect(matchSpy).toHaveBeenCalledWith("ultrathink");
		await fireEvent.click(screen.getByRole("button", { name: "Insert" }));
		expect(session.composerInsertion?.text).toBe("ultrathink");
		k.unmount();
	});
});
