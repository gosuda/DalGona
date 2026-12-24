import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import DocumentView from "#lib/components/DocumentView.svelte";
import ReviewView from "#lib/components/ReviewView.svelte";
import MessageRow from "#lib/components/rows/MessageRow.svelte";
import type {
	DocBlock,
	DocRun,
	DocumentStateView,
	FigureReadParams,
} from "#lib/types.ts";

const THREAD = "thread-1";
const ITEM = "item-1";

afterEach(() => {
	cleanup();
	document.documentElement.removeAttribute("data-theme");
	vi.unstubAllGlobals();
});

function run(text: string, start: number, extra: Partial<DocRun> = {}): DocRun {
	return {
		kind: "text",
		span: { start, end: start + text.length },
		text,
		...extra,
	};
}

function block(
	kind: string,
	start: number,
	text: string,
	extra: Partial<DocBlock> = {},
): DocBlock {
	return {
		id: `${ITEM}#${start}`,
		kind,
		span: { start, end: start + text.length },
		runs: [run(text, start)],
		...extra,
	};
}

function view(
	sealed: readonly DocBlock[],
	tail: readonly DocBlock[] = [],
	final = true,
): DocumentStateView {
	return {
		generation: ITEM,
		dialectRevision: 1,
		revision: "4",
		through: "999",
		final,
		sealed,
		tail,
	};
}

function stubClipboard(): {
	readonly writeText: (text: string) => Promise<void>;
} {
	const writeText = vi.fn(async (_text: string) => {});
	Object.defineProperty(navigator, "clipboard", {
		value: { writeText },
		configurable: true,
	});
	return { writeText };
}

describe("DocumentView", () => {
	test("renders semantic blocks, styled runs, safe links, lists, code, and tables", () => {
		const document = view([
			block("heading", 0, "Title", { level: 2 }),
			{
				id: `${ITEM}#10`,
				kind: "paragraph",
				span: { start: 10, end: 30 },
				runs: [
					run("bold ", 10, { style: 1 }),
					run("link", 16, {
						link: "https://example.com/docs",
						linkStart: 0,
						title: "Docs",
					}),
				],
			},
			{
				id: `${ITEM}#40`,
				kind: "unordered_list",
				span: { start: 40, end: 50 },
				children: [
					{
						kind: "list_item",
						span: { start: 42, end: 50 },
						runs: [run("item one", 42)],
					},
				],
			},
			block("code_block", 60, "const x = 1;", { language: "typescript" }),
			{
				id: `${ITEM}#80`,
				kind: "table",
				span: { start: 80, end: 100 },
				children: [
					{
						kind: "table_header",
						span: { start: 82, end: 88 },
						children: [
							{
								kind: "table_cell",
								span: { start: 82, end: 86 },
								align: "center",
								runs: [run("Head", 82)],
							},
						],
					},
					{
						kind: "table_row",
						span: { start: 90, end: 98 },
						children: [
							{
								kind: "table_cell",
								span: { start: 90, end: 94 },
								runs: [run("Cell", 90)],
							},
						],
					},
				],
			},
		]);
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document,
				fallbackText: "raw",
			},
		});
		expect(container.querySelector("h2")?.textContent).toBe("Title");
		expect(container.querySelector("strong")?.textContent).toBe("bold ");
		const anchor = container.querySelector("a");
		expect(anchor?.getAttribute("href")).toBe("https://example.com/docs");
		expect(anchor?.getAttribute("target")).toBe("_blank");
		expect(anchor?.getAttribute("rel")).toContain("noopener");
		expect(container.querySelector("li")?.textContent).toBe("item one");
		expect(container.querySelector("pre code")?.textContent).toBe(
			"const x = 1;",
		);
		expect(container.querySelector("th")?.textContent).toBe("Head");
		expect(container.querySelector("th")?.getAttribute("align")).toBe("center");
		expect(container.querySelector("td")?.textContent).toBe("Cell");
	});

	test("renders unknown kinds as escaped text and keeps unsafe targets inert", () => {
		const hostile = "<script>alert(1)</script>";
		const document = view([
			{
				id: `${ITEM}#0`,
				kind: "future_block",
				span: { start: 0, end: hostile.length },
				runs: [
					{
						kind: "future_run",
						span: { start: 0, end: hostile.length },
						text: hostile,
						link: "javascript:alert(1)",
						linkStart: 0,
					},
				],
			},
			{
				id: `${ITEM}#30`,
				kind: "paragraph",
				span: { start: 30, end: 40 },
				runs: [
					{
						kind: "image",
						span: { start: 30, end: 35 },
						text: "pic",
						imageUrl: "javascript:alert(1)",
					},
				],
			},
		]);
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document,
				fallbackText: "raw",
			},
		});
		expect(container.querySelector("script")).toBeNull();
		expect(container.querySelector("a")).toBeNull();
		expect(container.querySelector("img")).toBeNull();
		expect(container.textContent).toContain(hostile);
		expect(container.querySelector(".doc-unknown")?.textContent).toContain(
			hostile,
		);
	});

	test("falls back to plain fallback text without markup when no document exists", () => {
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: null,
				fallbackText: "**not bold** <b>raw</b>",
			},
		});
		expect(container.querySelector("strong")).toBeNull();
		expect(container.querySelector("b")).toBeNull();
		expect(container.querySelector(".doc-fallback")?.textContent).toBe(
			"**not bold** <b>raw</b>",
		);
	});

	test("requests a sealed figure and shows its image, then falls back to source on failure", async () => {
		const requests: FigureReadParams[] = [];
		const onReadFigure = vi.fn(async (params: FigureReadParams) => {
			requests.push(params);
			return {
				kind: params.kind,
				png: "iVBORw0KGgo=",
				width: 12,
				height: 8,
				baseline: 0,
				nodes: 0,
				edges: 0,
				accessibleText: "x squared",
				source: "",
				reason: "",
				detail: "",
			};
		});
		const document = view([
			block("formula", 0, "x^2"),
			block("diagram", 10, "a --> b", { language: "mermaid" }),
			{
				id: `${ITEM}#20`,
				kind: "paragraph",
				span: { start: 20, end: 26 },
				runs: [
					{
						kind: "formula",
						span: { start: 21, end: 24 },
						text: "y+1",
						display: true,
					},
				],
			},
		]);
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document,
				fallbackText: "raw",
				onReadFigure,
			},
		});
		await waitFor(() => {
			expect(container.querySelectorAll("img.doc-figure-image")).toHaveLength(
				3,
			);
		});
		expect(container.querySelector("img")?.getAttribute("alt")).toBe(
			"x squared",
		);
		expect(requests.map((request) => request.kind)).toEqual([
			"math",
			"mermaid",
			"math",
		]);
		expect(requests[2]?.runStart).toBe(21);
		expect(requests[0]?.runStart).toBeUndefined();
		expect(requests[0]?.block).toBe(`${ITEM}#0`);
		expect(requests[0]?.generation).toBe(ITEM);
		cleanup();
		const failing = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: view([block("formula", 0, "x^2")]),
				fallbackText: "raw",
				onReadFigure: vi.fn(async () => {
					throw new Error("render failed");
				}),
			},
		});
		await waitFor(() => {
			expect(
				failing.container.querySelector(".doc-figure-source")?.textContent,
			).toBe("x^2");
		});
		expect(failing.container.querySelector("img")).toBeNull();
	});

	test("does not request figures for tail blocks", async () => {
		const onReadFigure = vi.fn();
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: view([], [block("formula", 0, "x^2")], false),
				fallbackText: "raw",
				onReadFigure,
			},
		});
		await tick();
		expect(onReadFigure).not.toHaveBeenCalled();
		expect(container.querySelector(".doc-figure-source")?.textContent).toBe(
			"x^2",
		);
	});

	test("passes the active concrete theme to sealed figure requests", async () => {
		async function renderMermaid(): Promise<FigureReadParams[]> {
			const requests: FigureReadParams[] = [];
			const onReadFigure = vi.fn(async (params: FigureReadParams) => {
				requests.push(params);
				return {
					kind: params.kind,
					png: "iVBORw0KGgo=",
					width: 12,
					height: 8,
					baseline: 0,
					nodes: 0,
					edges: 0,
					accessibleText: "x squared",
					source: "",
					reason: "",
					detail: "",
				};
			});
			const { container } = render(DocumentView, {
				props: {
					threadId: THREAD,
					itemId: ITEM,
					document: view([
						block("diagram", 0, "a --> b", { language: "mermaid" }),
					]),
					fallbackText: "raw",
					onReadFigure,
				},
			});
			await waitFor(() => {
				expect(container.querySelectorAll("img.doc-figure-image")).toHaveLength(
					1,
				);
			});
			return requests;
		}
		try {
			document.documentElement.setAttribute("data-theme", "night");
			const nightRequests = await renderMermaid();
			expect(nightRequests[0]?.kind).toBe("mermaid");
			expect(nightRequests[0]?.inputs?.dark).toBe(true);
			expect(nightRequests[0]?.inputs?.palette).toBe("night");
			cleanup();
			document.documentElement.setAttribute("data-theme", "day");
			const dayRequests = await renderMermaid();
			expect(dayRequests[0]?.inputs?.dark).toBe(false);
			expect(dayRequests[0]?.inputs?.palette).toBe("day");
		} finally {
			document.documentElement.removeAttribute("data-theme");
		}
	});

	test("copies exact host source for a block span", async () => {
		const { writeText } = stubClipboard();
		const onCopySpan = vi.fn(async () => "const x = 1;");
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: view([block("code_block", 5, "const x = 1;")]),
				fallbackText: "raw",
				onCopySpan,
			},
		});
		await fireEvent.click(
			screen.getByRole("button", { name: "Copy source for code_block block" }),
		);
		expect(onCopySpan).toHaveBeenCalledWith({ start: 5, end: 17 });
		expect(writeText).toHaveBeenCalledWith("const x = 1;");
		expect(container.querySelector(".doc-copy")?.textContent).toContain(
			"Copied",
		);
	});
});

describe("MessageRow document copy", () => {
	test("copies the full host source span instead of reconstructed text", async () => {
		const { writeText } = stubClipboard();
		const onCopySpanSource = vi.fn(async () => "host source bytes");
		const { container } = render(MessageRow, {
			props: {
				item: {
					id: ITEM,
					kind: "agentMessage",
					text: "reconstructed display text",
					complete: true,
					turnId: "turn-1",
				},
				running: false,
				awaiting: new Set<string>(),
				threadId: THREAD,
				document: view([block("paragraph", 0, "hello")]),
				onCopySpanSource,
			},
		});
		expect(container.querySelector(".agent-message p")?.textContent).toBe(
			"hello",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Copy" }));
		expect(onCopySpanSource).toHaveBeenCalledWith(THREAD, ITEM, {
			start: 0,
			end: 999,
		});
		expect(writeText).toHaveBeenCalledWith("host source bytes");
	});
});

describe("ReviewView document rendering", () => {
	test("renders the typed document for a completed agent message", async () => {
		const { container } = render(ReviewView, {
			props: {
				target: {
					id: ITEM,
					kind: "agentMessage",
					text: "raw text",
					complete: true,
					turnId: "turn-1",
				},
				readOutput: async () => ({ text: "", offset: 0, next: 0, total: 0 }),
				onClose: () => {},
				threadId: THREAD,
				document: view([block("heading", 0, "Reviewed", { level: 3 })]),
			},
		});
		await tick();
		expect(container.querySelector("h3")?.textContent).toBe("Reviewed");
	});
});
