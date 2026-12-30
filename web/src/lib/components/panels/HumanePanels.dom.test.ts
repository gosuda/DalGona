import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, assert, describe, expect, test, vi } from "vitest";
import ChangedFilesDrawer from "#lib/components/ChangedFilesDrawer.svelte";
import DiffCard from "#lib/components/DiffCard.svelte";
import BlamePanel from "#lib/components/panels/BlamePanel.svelte";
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
import { Session } from "#lib/session.svelte.ts";
import type {
	BlameContextReadResult,
	BlameQueryResult,
	BlameStatusResult,
	ChangeReadResult,
	FileChange,
	ProviderQuotaSnapshot,
	ThreadSummary,
} from "#lib/types.ts";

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

	test("UndoFilesPanel previews dry-run first, shows fallback mode, and refreshes stale preview", async () => {
		const session = fakeSession();
		const undoSpy = vi
			.spyOn(session, "undoFiles")
			.mockResolvedValueOnce({
				turnId: "turn-7",
				files: [
					{
						path: "src/main.go",
						restoredSha: "1234567890abcdef",
						defaultMode: true,
					},
				],
			})
			.mockRejectedValueOnce(
				new Error(
					"undo-files: preview turn no longer matches latest completed turn",
				),
			)
			.mockResolvedValueOnce({
				turnId: "turn-8",
				files: [{ path: "src/next.go", restoredSha: "abcdef1234567890" }],
			})
			.mockResolvedValueOnce({
				turnId: "turn-8",
				files: [{ path: "src/next.go", restoredSha: "abcdef1234567890" }],
			});

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("src/main.go")).toBeTruthy();
		expect(screen.getByText("mode 0644 (default)")).toBeTruthy();
		expect(undoSpy).toHaveBeenCalledExactlyOnceWith(true);

		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		expect(await screen.findByText("src/next.go")).toBeTruthy();
		expect(undoSpy).toHaveBeenNthCalledWith(2, false, "turn-7");
		expect(undoSpy).toHaveBeenNthCalledWith(3, true);

		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);
		await waitFor(() => {
			expect(undoSpy).toHaveBeenNthCalledWith(4, false, "turn-8");
		});
	});

	test("UndoFilesPanel reports an empty latest turn and offers another check", async () => {
		const session = fakeSession();
		const undoSpy = vi
			.spyOn(session, "undoFiles")
			.mockResolvedValueOnce({
				turnId: "turn-7",
				files: [{ path: "src/main.go", restoredSha: "1234567890abcdef" }],
			})
			.mockRejectedValueOnce(
				new Error(
					"undo-files: preview turn no longer matches latest completed turn",
				),
			)
			.mockRejectedValueOnce(new Error("undo-files: no undoable file edits"))
			.mockResolvedValueOnce({
				turnId: "turn-9",
				files: [{ path: "src/new.go", restoredSha: "abcdef1234567890" }],
			});

		render(UndoFilesPanel, { props: { session, open: true } });
		expect(await screen.findByText("src/main.go")).toBeTruthy();
		await fireEvent.click(
			screen.getByRole("button", { name: "Restore files" }),
		);

		expect(
			await screen.findByText("undo-files: no undoable file edits"),
		).toBeTruthy();
		const again = screen.getByRole("button", { name: "Check again" });
		await fireEvent.click(again);
		expect(await screen.findByText("src/new.go")).toBeTruthy();
		expect(undoSpy).toHaveBeenNthCalledWith(4, true);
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

	test("BlamePanel enforces two-tier lazy RPC loading, candidate stepping, and policy notices", async () => {
		const session = fakeSession();
		const statusSpy = vi.spyOn(session, "readBlameStatus").mockResolvedValue({
			schemaVersion: 1,
			workspaceId: "ws-1",
			threadCount: 2,
			damagedThreadCount: 0,
			editCount: 3,
			applicationCount: 3,
			installedApplicationCount: 3,
			legacyApplicationCount: 0,
			versionCount: 4,
			fileCount: 1,
			aliasCount: 1,
			excludedPathCount: 0,
			threads: [
				{
					threadId: "t-1",
					status: "verified",
					headSeq: 12,
					verifiedSeq: 12,
				},
			],
			aliasWatermark: {
				status: "verified",
				verifiedSeq: 1,
				aliasCount: 1,
			},
		});
		const querySpy = vi.spyOn(session, "queryBlame").mockResolvedValue({
			schemaVersion: 1,
			workspaceId: "ws-1",
			targetKind: "working_tree",
			path: "src/main.ts",
			totalBytes: 64,
			totalLines: 6,
			validUtf8: true,
			lineEnding: "lf",
			hasFinalNewline: true,
			capturePolicy: "captured",
			spans: [
				{
					startByte: 0,
					endByte: 32,
					startLine: 1,
					endLine: 3,
					state: "ambiguous",
					evidence: "correspondence",
					attributions: [
						{
							editId: "edit-1",
							applicationId: "app-1",
							tool: "edit",
							outcome: "installed",
							origin: { threadId: "t-1", turnId: "turn-1" },
						},
						{
							editId: "edit-2",
							applicationId: "app-2",
							tool: "apply_patch",
							outcome: "installed",
							origin: { threadId: "t-2", turnId: "turn-9" },
						},
					],
				},
			],
		});
		const changeSpy = vi
			.spyOn(session, "readChange")
			.mockImplementation(async (applicationId: string) => ({
				schemaVersion: 1,
				editId: applicationId === "app-1" ? "edit-1" : "edit-2",
				applicationId,
				workspaceId: "ws-1",
				origin: {
					threadId: applicationId === "app-1" ? "t-1" : "t-2",
					turnId: "turn-1",
				},
				tool: applicationId === "app-1" ? "edit" : "apply_patch",
				outcome: "installed",
				commitState: "complete",
				installed: true,
				paths: [
					{
						path: "src/main.ts",
						op: "update",
						pathState: "after",
						installed: true,
						totalBytes: 64,
						capturePolicy: "captured",
						splices: [
							{
								beforeOffset: 0,
								beforeLen: 12,
								afterOffset: 0,
								afterLen: 32,
							},
						],
					},
				],
			}));
		const contextSpy = vi
			.spyOn(session, "readBlameContext")
			.mockImplementation(async (opts) => ({
				schemaVersion: 1,
				editId: "edit-2",
				applicationId: opts.applicationId,
				workspaceId: "ws-1",
				origin: { threadId: "t-2", turnId: "turn-9" },
				promptRef: {
					available: true,
					bytes: 21,
					...(opts.includePrompt ? { text: "Refactor main handler" } : {}),
				},
				planRef: {
					available: true,
					itemCount: 1,
					...(opts.includePlan
						? { items: [{ text: "Update handler", status: "completed" }] }
						: {}),
				},
				toolCallRef: {
					threadId: "t-2",
					tool: "apply_patch",
					outcome: "installed",
				},
				...(opts.includeDiff
					? {
							diffs: [
								{
									path: "src/main.ts",
									op: "update",
									capturePolicy: "captured" as const,
									diff: "@@ -1 +1 @@\n-oldLine\n+newLine\n",
								},
							],
						}
					: {}),
			}));

		render(BlamePanel, { props: { session, open: true } });
		expect(await screen.findByText("Provenance index")).toBeTruthy();
		expect(statusSpy).toHaveBeenCalledTimes(1);
		expect(querySpy).not.toHaveBeenCalled();
		expect(changeSpy).not.toHaveBeenCalled();
		expect(contextSpy).not.toHaveBeenCalled();

		const input = screen.getByLabelText("File path or range (optional)");
		await fireEvent.input(input, { target: { value: "src/main.ts:1-3" } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Inspect blame" }),
		);
		expect(await screen.findByText("L1–L3")).toBeTruthy();
		expect(querySpy).toHaveBeenCalledWith("src/main.ts", {
			startLine: 1,
			endLine: 3,
		});
		expect(changeSpy).not.toHaveBeenCalled();
		expect(contextSpy).not.toHaveBeenCalled();

		await fireEvent.click(
			screen.getByRole("button", { name: "Inspect receipts (2)" }),
		);
		expect(await screen.findByText("Receipt app-1")).toBeTruthy();
		expect(changeSpy).toHaveBeenCalledExactlyOnceWith("app-1", "src/main.ts");
		expect(contextSpy).not.toHaveBeenCalled();

		await fireEvent.click(
			screen.getByRole("button", { name: "Next candidate" }),
		);
		expect(await screen.findByText("Receipt app-2")).toBeTruthy();
		expect(changeSpy).toHaveBeenLastCalledWith("app-2", "src/main.ts");
		expect(contextSpy).not.toHaveBeenCalled();

		await fireEvent.click(
			screen.getByRole("button", { name: "Load prompt and plan" }),
		);
		expect(await screen.findByText("Refactor main handler")).toBeTruthy();
		expect(screen.getByText("Update handler")).toBeTruthy();
		expect(contextSpy).toHaveBeenCalledExactlyOnceWith({
			applicationId: "app-2",
			path: "src/main.ts",
			includePrompt: true,
			includePlan: true,
			maxBytes: 65536,
		});

		await fireEvent.click(screen.getByRole("button", { name: "Load diff" }));
		expect(await screen.findByText(/newLine/)).toBeTruthy();
		expect(contextSpy).toHaveBeenLastCalledWith({
			applicationId: "app-2",
			path: "src/main.ts",
			includeDiff: true,
			maxBytes: 65536,
		});
	});

	test("BlamePanel resolves concurrent prompt and diff loads independently", async () => {
		const session = fakeSession();
		session.blameTarget = { path: "src/main.ts" };
		vi.spyOn(session, "queryBlame").mockResolvedValue({
			schemaVersion: 1,
			workspaceId: "ws-1",
			targetKind: "working_tree",
			path: "src/main.ts",
			totalBytes: 32,
			totalLines: 2,
			validUtf8: true,
			lineEnding: "lf",
			hasFinalNewline: true,
			capturePolicy: "captured",
			spans: [
				{
					startByte: 0,
					endByte: 32,
					startLine: 1,
					endLine: 2,
					state: "exact",
					evidence: "splice_lineage",
					attributions: [
						{
							editId: "edit-1",
							applicationId: "app-1",
							tool: "edit",
							outcome: "installed",
							origin: { threadId: "t-1", turnId: "turn-1" },
						},
					],
				},
			],
		});
		vi.spyOn(session, "readChange").mockResolvedValue({
			schemaVersion: 1,
			editId: "edit-1",
			applicationId: "app-1",
			workspaceId: "ws-1",
			origin: { threadId: "t-1", turnId: "turn-1" },
			tool: "edit",
			outcome: "installed",
			commitState: "complete",
			installed: true,
			paths: [
				{
					path: "src/main.ts",
					op: "update",
					pathState: "after",
					installed: true,
					totalBytes: 32,
					capturePolicy: "captured",
				},
			],
		});
		let resolvePrompt: ((v: BlameContextReadResult) => void) | undefined;
		let resolveDiff: ((v: BlameContextReadResult) => void) | undefined;
		vi.spyOn(session, "readBlameContext").mockImplementation((opts) => {
			return new Promise<BlameContextReadResult>((resolve) => {
				if (opts.includePrompt) resolvePrompt = resolve;
				if (opts.includeDiff) resolveDiff = resolve;
			});
		});

		render(BlamePanel, { props: { session, open: true } });
		await fireEvent.click(
			await screen.findByRole("button", { name: "Inspect receipt" }),
		);
		expect(await screen.findByText("Receipt app-1")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Load prompt and plan" }),
		);
		await fireEvent.click(screen.getByRole("button", { name: "Load diff" }));
		expect(
			screen
				.getByRole("button", { name: "Loading prompt…" })
				.getAttribute("aria-disabled"),
		).toBe("true");
		expect(
			screen
				.getByRole("button", { name: "Loading diff…" })
				.getAttribute("aria-disabled"),
		).toBe("true");

		resolvePrompt?.({
			schemaVersion: 1,
			editId: "edit-1",
			applicationId: "app-1",
			workspaceId: "ws-1",
			origin: { threadId: "t-1", turnId: "turn-1" },
			promptRef: { available: true, bytes: 12, text: "Concurrent prompt" },
			planRef: { available: false, itemCount: 0 },
			toolCallRef: { threadId: "t-1", tool: "edit", outcome: "installed" },
		});
		resolveDiff?.({
			schemaVersion: 1,
			editId: "edit-1",
			applicationId: "app-1",
			workspaceId: "ws-1",
			origin: { threadId: "t-1", turnId: "turn-1" },
			promptRef: { available: true, bytes: 12 },
			planRef: { available: false, itemCount: 0 },
			toolCallRef: { threadId: "t-1", tool: "edit", outcome: "installed" },
			diffs: [
				{
					path: "src/main.ts",
					op: "update",
					capturePolicy: "captured",
					diff: "@@ -1 +1 @@\n-before\n+concurrentDiff\n",
				},
			],
		});

		expect(await screen.findByText("Concurrent prompt")).toBeTruthy();
		expect(await screen.findByText(/concurrentDiff/)).toBeTruthy();
		expect(
			screen
				.getByRole("button", { name: "Load prompt and plan" })
				.hasAttribute("aria-disabled"),
		).toBe(false);
		expect(
			screen
				.getByRole("button", { name: "Load diff" })
				.hasAttribute("aria-disabled"),
		).toBe(false);
	});

	test("BlamePanel blocks context loads while switching receipt candidates and verifies applicationId", async () => {
		const session = fakeSession();
		session.blameTarget = { path: "src/main.ts" };
		vi.spyOn(session, "queryBlame").mockResolvedValue({
			schemaVersion: 1,
			workspaceId: "ws-1",
			targetKind: "working_tree",
			path: "src/main.ts",
			totalBytes: 32,
			totalLines: 2,
			validUtf8: true,
			lineEnding: "lf",
			hasFinalNewline: true,
			capturePolicy: "captured",
			spans: [
				{
					startByte: 0,
					endByte: 32,
					startLine: 1,
					endLine: 2,
					state: "ambiguous",
					evidence: "correspondence",
					attributions: [
						{
							editId: "edit-1",
							applicationId: "app-1",
							tool: "edit",
							outcome: "installed",
							origin: { threadId: "t-1", turnId: "turn-1" },
						},
						{
							editId: "edit-2",
							applicationId: "app-2",
							tool: "apply_patch",
							outcome: "installed",
							origin: { threadId: "t-2", turnId: "turn-2" },
						},
					],
				},
			],
		});
		const pendingApp2 = Promise.withResolvers<ChangeReadResult>();
		vi.spyOn(session, "readChange").mockImplementation(
			(applicationId: string) => {
				if (applicationId === "app-2") return pendingApp2.promise;
				return Promise.resolve({
					schemaVersion: 1,
					editId: "edit-1",
					applicationId: "app-1",
					workspaceId: "ws-1",
					origin: { threadId: "t-1", turnId: "turn-1" },
					tool: "edit",
					outcome: "installed",
					commitState: "complete",
					installed: true,
					paths: [
						{
							path: "src/main.ts",
							op: "update",
							pathState: "after",
							installed: true,
							totalBytes: 32,
							capturePolicy: "captured",
						},
					],
				});
			},
		);
		const contextSpy = vi
			.spyOn(session, "readBlameContext")
			.mockResolvedValueOnce({
				schemaVersion: 1,
				editId: "edit-1",
				applicationId: "app-1",
				workspaceId: "ws-1",
				origin: { threadId: "t-1", turnId: "turn-1" },
				promptRef: { available: true, bytes: 12, text: "Stale app-1 prompt" },
				planRef: { available: false, itemCount: 0 },
				toolCallRef: { threadId: "t-1", tool: "edit", outcome: "installed" },
			})
			.mockResolvedValueOnce({
				schemaVersion: 1,
				editId: "edit-2",
				applicationId: "app-2",
				workspaceId: "ws-1",
				origin: { threadId: "t-2", turnId: "turn-2" },
				promptRef: {
					available: true,
					bytes: 14,
					text: "Verified app-2 prompt",
				},
				planRef: { available: false, itemCount: 0 },
				toolCallRef: {
					threadId: "t-2",
					tool: "apply_patch",
					outcome: "installed",
				},
			});

		render(BlamePanel, { props: { session, open: true } });
		await fireEvent.click(
			await screen.findByRole("button", { name: "Inspect receipts (2)" }),
		);
		expect(await screen.findByText("Receipt app-1")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Next candidate" }),
		);
		const promptBtn = screen.getByRole("button", {
			name: "Load prompt and plan",
		});
		const diffBtn = screen.getByRole("button", { name: "Load diff" });
		expect(promptBtn.getAttribute("aria-disabled")).toBe("true");
		expect(diffBtn.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(promptBtn);
		await fireEvent.click(diffBtn);
		expect(contextSpy).not.toHaveBeenCalled();

		pendingApp2.resolve({
			schemaVersion: 1,
			editId: "edit-2",
			applicationId: "app-2",
			workspaceId: "ws-1",
			origin: { threadId: "t-2", turnId: "turn-2" },
			tool: "apply_patch",
			outcome: "installed",
			commitState: "complete",
			installed: true,
			paths: [
				{
					path: "src/main.ts",
					op: "update",
					pathState: "after",
					installed: true,
					totalBytes: 32,
					capturePolicy: "captured",
				},
			],
		});
		expect(await screen.findByText("Receipt app-2")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Load prompt and plan" }),
		);
		await waitFor(() => {
			expect(contextSpy).toHaveBeenCalledTimes(1);
		});
		expect(screen.queryByText("Stale app-1 prompt")).toBeNull();

		await fireEvent.click(
			screen.getByRole("button", { name: "Load prompt and plan" }),
		);
		expect(await screen.findByText("Verified app-2 prompt")).toBeTruthy();
	});

	test("BlamePanel clears stale spans when switching targets or loading index status", async () => {
		const session = fakeSession();
		session.blameTarget = { path: "src/a.ts" };
		const pendingB = Promise.withResolvers<BlameQueryResult>();
		const pendingStatus = Promise.withResolvers<BlameStatusResult>();
		vi.spyOn(session, "queryBlame").mockImplementation((targetPath) => {
			if (targetPath === "src/b.ts") return pendingB.promise;
			return Promise.resolve({
				schemaVersion: 1,
				workspaceId: "ws-1",
				targetKind: "working_tree",
				path: "src/a.ts",
				totalBytes: 16,
				totalLines: 1,
				validUtf8: true,
				lineEnding: "lf",
				hasFinalNewline: true,
				capturePolicy: "captured",
				spans: [
					{
						startByte: 0,
						endByte: 16,
						startLine: 1,
						endLine: 1,
						state: "exact",
						evidence: "splice_lineage",
						attributions: [
							{
								editId: "edit-a",
								applicationId: "app-a",
								tool: "edit",
								outcome: "installed",
								origin: { threadId: "t-1", turnId: "turn-1" },
							},
						],
					},
				],
			});
		});
		const changeSpy = vi.spyOn(session, "readChange");
		vi.spyOn(session, "readBlameStatus").mockReturnValue(pendingStatus.promise);

		render(BlamePanel, { props: { session, open: true } });
		expect(
			await screen.findByRole("button", { name: "Inspect receipt" }),
		).toBeTruthy();

		const input = screen.getByLabelText("File path or range (optional)");
		await fireEvent.input(input, { target: { value: "src/b.ts" } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Inspect blame" }),
		);
		expect(
			screen.queryByRole("button", { name: "Inspect receipt" }),
		).toBeNull();
		expect(screen.queryByText("src/a.ts")).toBeNull();
		expect(screen.getByText("Loading provenance…")).toBeTruthy();
		expect(changeSpy).not.toHaveBeenCalled();

		pendingB.resolve({
			schemaVersion: 1,
			workspaceId: "ws-1",
			targetKind: "working_tree",
			path: "src/b.ts",
			totalBytes: 24,
			totalLines: 2,
			validUtf8: true,
			lineEnding: "lf",
			hasFinalNewline: true,
			capturePolicy: "captured",
			spans: [
				{
					startByte: 0,
					endByte: 24,
					startLine: 1,
					endLine: 2,
					state: "exact",
					evidence: "splice_lineage",
					attributions: [
						{
							editId: "edit-b",
							applicationId: "app-b",
							tool: "apply_patch",
							outcome: "installed",
							origin: { threadId: "t-1", turnId: "turn-2" },
						},
					],
				},
			],
		});
		expect(await screen.findByText("src/b.ts")).toBeTruthy();

		await fireEvent.click(screen.getByRole("button", { name: "Index status" }));
		expect(
			screen.queryByRole("button", { name: "Inspect receipt" }),
		).toBeNull();
		expect(screen.queryByText("src/b.ts")).toBeNull();

		pendingStatus.resolve({
			schemaVersion: 1,
			threadCount: 1,
			damagedThreadCount: 0,
			editCount: 1,
			applicationCount: 1,
			installedApplicationCount: 1,
			legacyApplicationCount: 0,
			versionCount: 1,
			fileCount: 1,
			excludedPathCount: 0,
			aliasCount: 0,
			threads: [],
			aliasWatermark: { status: "ok", verifiedSeq: 0, aliasCount: 0 },
		});
		expect(await screen.findByText("Provenance index")).toBeTruthy();
	});

	test("BlamePanel invalidates pending receipt reads when returning to spans", async () => {
		const session = fakeSession();
		session.blameTarget = { path: "src/main.ts" };
		vi.spyOn(session, "queryBlame").mockResolvedValue({
			schemaVersion: 1,
			workspaceId: "ws-1",
			targetKind: "working_tree",
			path: "src/main.ts",
			totalBytes: 32,
			totalLines: 2,
			validUtf8: true,
			lineEnding: "lf",
			hasFinalNewline: true,
			capturePolicy: "captured",
			spans: [
				{
					startByte: 0,
					endByte: 32,
					startLine: 1,
					endLine: 2,
					state: "ambiguous",
					evidence: "correspondence",
					attributions: [
						{
							editId: "edit-1",
							applicationId: "app-1",
							tool: "edit",
							outcome: "installed",
							origin: { threadId: "t-1", turnId: "turn-1" },
						},
						{
							editId: "edit-2",
							applicationId: "app-2",
							tool: "apply_patch",
							outcome: "installed",
							origin: { threadId: "t-2", turnId: "turn-2" },
						},
					],
				},
			],
		});
		const pendingApp2 = Promise.withResolvers<ChangeReadResult>();
		vi.spyOn(session, "readChange").mockImplementation((applicationId) => {
			if (applicationId === "app-2") return pendingApp2.promise;
			return Promise.resolve({
				schemaVersion: 1,
				editId: "edit-1",
				applicationId: "app-1",
				workspaceId: "ws-1",
				origin: { threadId: "t-1", turnId: "turn-1" },
				tool: "edit",
				outcome: "installed",
				commitState: "complete",
				installed: true,
				paths: [
					{
						path: "src/main.ts",
						op: "update",
						pathState: "after",
						installed: true,
						totalBytes: 32,
						capturePolicy: "captured",
					},
				],
			});
		});

		render(BlamePanel, { props: { session, open: true } });
		await fireEvent.click(
			await screen.findByRole("button", { name: "Inspect receipts (2)" }),
		);
		expect(await screen.findByText("Receipt app-1")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Next candidate" }),
		);
		await fireEvent.click(
			screen.getByRole("button", { name: "Back to spans" }),
		);
		const inspectBtn = screen.getByRole("button", {
			name: "Inspect receipts (2)",
		});
		expect(inspectBtn.hasAttribute("aria-disabled")).toBe(false);

		pendingApp2.resolve({
			schemaVersion: 1,
			editId: "edit-2",
			applicationId: "app-2",
			workspaceId: "ws-1",
			origin: { threadId: "t-2", turnId: "turn-2" },
			tool: "apply_patch",
			outcome: "installed",
			commitState: "complete",
			installed: true,
			paths: [
				{
					path: "src/main.ts",
					op: "update",
					pathState: "after",
					installed: true,
					totalBytes: 32,
					capturePolicy: "captured",
				},
			],
		});
		await tick();
		expect(screen.queryByText("Receipt app-2")).toBeNull();
		expect(
			screen.getByRole("region", { name: "File provenance spans" }),
		).toBeTruthy();
	});

	test("DiffCard and ChangedFilesDrawer expose Blame inspection triggers", async () => {
		const onInspectBlame = vi.fn();
		const change: FileChange = {
			path: "pkg/service.go",
			kind: "update",
			diff: "@@ -1,1 +1,1 @@\n-old\n+new\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const card = render(DiffCard, {
			props: { change, open: true, onInspectBlame },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Blame" }));
		expect(onInspectBlame).toHaveBeenCalledExactlyOnceWith("pkg/service.go");
		card.unmount();

		onInspectBlame.mockClear();
		render(ChangedFilesDrawer, {
			props: {
				open: true,
				threadId: "t-1",
				files: [
					{
						path: "pkg/service.go",
						itemId: "fc-1",
						turnId: "turn-1",
						editCount: 1,
						change,
					},
				],
				onClose: () => undefined,
				onInspectBlame,
			},
		});
		await fireEvent.click(screen.getByRole("button", { name: "Blame" }));
		expect(onInspectBlame).toHaveBeenCalledExactlyOnceWith("pkg/service.go");
	});
});
