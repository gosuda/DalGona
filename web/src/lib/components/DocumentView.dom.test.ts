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

	test("shows read-only task states without replacing ordinary or nested list items", () => {
		const document = view([
			{
				id: `${ITEM}#0`,
				kind: "unordered_list",
				span: { start: 0, end: 80 },
				children: [
					block("list_item", 0, "Finished", { task: "done" }),
					block("list_item", 20, "Notes"),
					{
						kind: "list_item",
						span: { start: 30, end: 80 },
						task: "open",
						children: [
							block("paragraph", 36, "Pending"),
							{
								kind: "ordered_list",
								span: { start: 50, end: 80 },
								startNumber: 3,
								children: [block("list_item", 53, "Review")],
							},
						],
					},
				],
			},
		]);
		const { container } = render(DocumentView, {
			props: { threadId: THREAD, itemId: ITEM, document, fallbackText: "raw" },
		});

		const done = screen.getByRole("checkbox", {
			name: "Finished",
			checked: true,
		});
		const open = screen.getByRole("checkbox", {
			name: "Pending",
			checked: false,
		});
		expect(screen.getAllByRole("checkbox")).toHaveLength(2);
		expect(done.matches(":disabled")).toBe(true);
		expect(open.matches(":disabled")).toBe(true);
		const items = container.querySelectorAll("ul > li");
		expect(items).toHaveLength(3);
		expect(done.closest("li")).toBe(items[0]);
		expect(items[1]?.textContent).toBe("Notes");
		expect(open.closest("li")).toBe(items[2]);
		const nested = items[2]?.querySelector("ol");
		expect(nested?.start).toBe(3);
		expect(nested?.querySelector("li")?.textContent).toBe("Review");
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

	test.each([
		{
			language: "svg",
			source: '<svg viewBox="0 0 80 30"><text x="2" y="15">Start</text></svg>',
		},
		{ language: "nomnoml", source: "[Start] -> [Finish]" },
	])(
		"renders sealed $language locally and copies the original fence",
		async ({ language, source }) => {
			const { writeText } = stubClipboard();
			const fence = `\`\`\`${language}\n${source}\n\`\`\``;
			const code = block("code_block", 0, fence, {
				language,
				runs: [run(source, language.length + 4)],
			});
			const onCopySpan = vi.fn(async () => fence);
			const onReadFigure = vi.fn();
			const { container, rerender } = render(DocumentView, {
				props: {
					threadId: THREAD,
					itemId: ITEM,
					document: view([], [code], false),
					fallbackText: "raw",
					onCopySpan,
					onReadFigure,
				},
			});
			expect(container.querySelector("pre code")?.textContent).toBe(source);
			expect(
				container.querySelector("figure, img, svg, [aria-busy=true]"),
			).toBeNull();

			await rerender({ document: view([code], [], false) });
			const preview = await screen.findByRole("img");
			expect(preview.getAttribute("src")).toMatch(/^data:image\/svg\+xml/);
			await fireEvent.click(preview);
			const dialog = await screen.findByRole("dialog");
			expect(dialog.querySelector("svg")?.textContent).toContain("Start");
			if (language === "nomnoml") {
				expect(dialog.querySelector("svg")?.textContent).toContain("Finish");
			}
			await fireEvent.click(screen.getByRole("button", { name: "Close" }));
			await fireEvent.click(screen.getByText("Source"));
			expect(container.querySelector("pre code")?.textContent).toBe(source);
			await fireEvent.click(
				screen.getByRole("button", {
					name: "Copy source for code_block block",
				}),
			);
			expect(onCopySpan).toHaveBeenCalledWith(code.span);
			expect(writeText).toHaveBeenCalledWith(fence);
			expect(onReadFigure).not.toHaveBeenCalled();
		},
	);

	test("opens RPC-rendered diagrams in the pan-zoom viewer", async () => {
		const onReadFigure = vi.fn(async (params: FigureReadParams) => ({
			kind: params.kind,
			png: "iVBORw0KGgo=",
			width: 640,
			height: 120,
			baseline: 0,
			nodes: 0,
			edges: 0,
			accessibleText: "wide graph",
			source: "",
			reason: "",
			detail: "",
		}));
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
			expect(container.querySelector("img.doc-figure-image")).not.toBeNull();
		});
		const enlarge = screen.getByRole("button", {
			name: "Enlarge mermaid diagram",
		});
		await fireEvent.click(enlarge);
		const dialog = await screen.findByRole("dialog", {
			name: "Diagram · mermaid",
		});
		expect(dialog.querySelector("img")?.getAttribute("src")).toBe(
			"data:image/png;base64,iVBORw0KGgo=",
		);
	});

	test("keeps unsupported code and unrenderable local diagrams as source without figure reads", async () => {
		const xml = '<svg viewBox="0 0 10 10"><circle r="3" /></svg>';
		const caption = "Diagram to be drawn";
		const onReadFigure = vi.fn();
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: view([
					block("code_block", 0, xml, { language: "xml" }),
					block("code_block", 80, caption, { language: "svg" }),
				]),
				fallbackText: "raw",
				onReadFigure,
			},
		});
		await waitFor(() => {
			expect(container.querySelector("[aria-busy=true]")).toBeNull();
		});
		expect(
			Array.from(
				container.querySelectorAll("pre code"),
				(code) => code.textContent,
			),
		).toEqual([xml, caption]);
		expect(container.querySelector("img, svg")).toBeNull();
		expect(onReadFigure).not.toHaveBeenCalled();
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
		expect(requests[0]?.inputs.display).toBe(true);
		expect(requests[2]?.inputs.display).toBe(true);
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

	test("uses each inline formula run display mode and standalone display default", async () => {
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
			{
				id: `${ITEM}#10`,
				kind: "paragraph",
				span: { start: 10, end: 20 },
				runs: [
					{
						kind: "formula",
						span: { start: 11, end: 14 },
						text: "y+1",
						display: false,
					},
				],
			},
			{
				id: `${ITEM}#20`,
				kind: "paragraph",
				span: { start: 20, end: 30 },
				runs: [
					{
						kind: "formula",
						span: { start: 21, end: 24 },
						text: "z+1",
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
		expect(requests.map((request) => request.inputs.display)).toEqual([
			true,
			false,
			true,
		]);
	});

	test("aligns inline formula images by the returned baseline and leaves block formulas unoffset", async () => {
		const requests: FigureReadParams[] = [];
		const onReadFigure = vi.fn(async (params: FigureReadParams) => {
			requests.push(params);
			return {
				kind: params.kind,
				png: "iVBORw0KGgo=",
				width: 12,
				height: 8,
				baseline: 5,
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
			{
				id: `${ITEM}#10`,
				kind: "paragraph",
				span: { start: 10, end: 20 },
				runs: [
					{
						kind: "formula",
						span: { start: 11, end: 14 },
						text: "y+1",
						display: false,
					},
				],
			},
			{
				id: `${ITEM}#20`,
				kind: "paragraph",
				span: { start: 20, end: 30 },
				runs: [
					{
						kind: "formula",
						span: { start: 21, end: 24 },
						text: "z+1",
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
		expect(requests.map((request) => request.inputs.display)).toEqual([
			true,
			false,
			true,
		]);
		const images = container.querySelectorAll<HTMLImageElement>(
			"img.doc-figure-image",
		);
		expect(images[0]?.style.verticalAlign).toBe("");
		expect(images[1]?.style.verticalAlign).toBe("-3px");
		expect(images[2]?.style.verticalAlign).toBe("-3px");
	});

	test("does not offset an inline formula with a missing baseline and keeps fallback text unoffset", async () => {
		const document = view([
			{
				id: `${ITEM}#10`,
				kind: "paragraph",
				span: { start: 10, end: 20 },
				runs: [
					{
						kind: "formula",
						span: { start: 11, end: 14 },
						text: "y+1",
						display: false,
					},
				],
			},
		]);
		const onReadFigure = vi.fn(async (params: FigureReadParams) => {
			return {
				kind: params.kind,
				png: "iVBORw0KGgo=",
				width: 12,
				height: 8,
				baseline: 0,
				nodes: 0,
				edges: 0,
				accessibleText: "y plus one",
				source: "",
				reason: "",
				detail: "",
			};
		});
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
				1,
			);
		});
		const image = container.querySelector<HTMLImageElement>(
			"img.doc-figure-image",
		);
		expect(image?.style.verticalAlign).toBe("");
		cleanup();
		const failing = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document,
				fallbackText: "raw",
				onReadFigure: vi.fn(async () => {
					throw new Error("render failed");
				}),
			},
		});
		await waitFor(() => {
			expect(
				failing.container.querySelector(".doc-figure-source")?.textContent,
			).toBe("y+1");
		});
		const source =
			failing.container.querySelector<HTMLElement>(".doc-figure-source");
		expect(source?.style.verticalAlign).toBe("");
		expect(failing.container.querySelector("img")).toBeNull();
		cleanup();
		const emptyPng = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document,
				fallbackText: "raw",
				onReadFigure: vi.fn(async (params: FigureReadParams) => {
					return {
						kind: params.kind,
						png: "",
						width: 12,
						height: 8,
						baseline: 0,
						nodes: 0,
						edges: 0,
						accessibleText: "y plus one",
						source: "",
						reason: "",
						detail: "",
					};
				}),
			},
		});
		await waitFor(() => {
			expect(
				emptyPng.container.querySelector(".doc-figure-source")?.textContent,
			).toBe("y+1");
		});
		const emptySource =
			emptyPng.container.querySelector<HTMLElement>(".doc-figure-source");
		expect(emptySource?.style.verticalAlign).toBe("");
		expect(emptyPng.container.querySelector("img")).toBeNull();
	});

	test("requests nested figures through the sealed parent and descendant start", async () => {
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
		const quote = {
			id: `${ITEM}#0`,
			kind: "quote",
			span: { start: 0, end: 40 },
			children: [
				{
					kind: "formula",
					span: { start: 2, end: 11 },
					runs: [run("x+1", 4)],
				},
				{
					kind: "paragraph",
					span: { start: 13, end: 24 },
					runs: [
						run("value ", 13),
						{
							kind: "formula",
							span: { start: 19, end: 22 },
							text: "y+1",
							display: false,
						},
					],
				},
			],
		};
		const list = {
			id: `${ITEM}#40`,
			kind: "unordered_list",
			span: { start: 40, end: 80 },
			children: [
				{
					kind: "list_item",
					span: { start: 42, end: 78 },
					children: [
						{
							kind: "diagram",
							language: "mermaid",
							span: { start: 44, end: 70 },
							runs: [run("a --> b", 44)],
						},
					],
				},
			],
		};
		const { container } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: view([quote, list]),
				fallbackText: "raw",
				onReadFigure,
			},
		});
		await waitFor(() => {
			expect(container.querySelectorAll("img.doc-figure-image")).toHaveLength(
				3,
			);
		});
		expect(requests[0]?.block).toBe(`${ITEM}#0`);
		expect(requests[0]?.kind).toBe("math");
		expect(requests[0]?.runStart).toBe(2);
		expect(requests[0]?.inputs.display).toBe(true);
		expect(requests[1]?.block).toBe(`${ITEM}#0`);
		expect(requests[1]?.kind).toBe("math");
		expect(requests[1]?.runStart).toBe(19);
		expect(requests[1]?.inputs.display).toBe(false);
		expect(requests[2]?.block).toBe(`${ITEM}#40`);
		expect(requests[2]?.kind).toBe("mermaid");
		expect(requests[2]?.runStart).toBe(44);
	});

	test("keeps sealed figures visible while the tail streams and reads it only when sealed", async () => {
		const onReadFigure = vi.fn(async (params: FigureReadParams) => ({
			kind: params.kind,
			png: "iVBORw0KGgo=",
			width: 12,
			height: 8,
			baseline: 0,
			nodes: 0,
			edges: 0,
			accessibleText: params.kind === "math" ? "x squared" : "a to b",
			source: "",
			reason: "",
			detail: "",
		}));
		const quote = {
			id: `${ITEM}#0`,
			kind: "quote",
			span: { start: 0, end: 10 },
			children: [
				{
					kind: "formula",
					span: { start: 2, end: 9 },
					runs: [run("x^2", 4)],
				},
			],
		};
		const tail = block("diagram", 10, "a -->", { language: "mermaid" });
		const { rerender } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: view([quote], [tail], false),
				fallbackText: "raw",
				onReadFigure,
			},
		});
		const image = await screen.findByRole("img", { name: "x squared" });
		expect(onReadFigure).toHaveBeenCalledTimes(1);
		expect(onReadFigure.mock.calls[0]?.[0]).toMatchObject({
			block: `${ITEM}#0`,
			runStart: 2,
			kind: "math",
			generation: ITEM,
		});
		expect(screen.getByText("a -->").hasAttribute("aria-busy")).toBe(false);

		const diagram = block("diagram", 10, "a --> b", { language: "mermaid" });
		await rerender({
			document: { ...view([{ ...quote }], [diagram], false), revision: "5" },
		});
		expect(screen.getByRole("img", { name: "x squared" })).toBe(image);
		expect(screen.getByText("a --> b").hasAttribute("aria-busy")).toBe(false);
		expect(onReadFigure).toHaveBeenCalledTimes(1);

		await rerender({
			document: { ...view([quote, diagram]), revision: "6" },
		});
		await screen.findByRole("img", { name: "a to b" });
		expect(screen.getByRole("img", { name: "x squared" })).toBe(image);
		expect(screen.queryByText("a --> b")).toBeNull();
		expect(onReadFigure).toHaveBeenCalledTimes(2);
		expect(onReadFigure.mock.calls[1]?.[0]).toMatchObject({
			block: `${ITEM}#10`,
			kind: "mermaid",
		});
		expect(onReadFigure.mock.calls[1]?.[0].runStart).toBeUndefined();
	});

	test("does not read figures without a sealed owner in the current generation", async () => {
		const onReadFigure = vi.fn();
		const owner = block("paragraph", 0, "sealed");
		const unidentified = {
			kind: "formula",
			span: { start: 10, end: 13 },
			runs: [run("x+1", 10)],
		};
		const reused = block("formula", 20, "y+1", { id: `${ITEM}#0` });
		const { rerender } = render(DocumentView, {
			props: {
				threadId: THREAD,
				itemId: ITEM,
				document: view([owner, unidentified], [reused], false),
				fallbackText: "raw",
				onReadFigure,
			},
		});
		await tick();
		expect(screen.getByText("x+1").hasAttribute("aria-busy")).toBe(false);
		expect(screen.getByText("y+1").hasAttribute("aria-busy")).toBe(false);
		expect(onReadFigure).not.toHaveBeenCalled();

		await rerender({
			document: {
				...view([block("formula", 0, "z+1")]),
				generation: "other-item",
			},
		});
		expect(screen.getByText("z+1").hasAttribute("aria-busy")).toBe(false);
		expect(onReadFigure).not.toHaveBeenCalled();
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

describe("DocumentView linked inline content", () => {
	test("preserves the destination when a link label is an image", () => {
		const document = view([
			{
				id: `${ITEM}#0`,
				kind: "paragraph",
				span: { start: 0, end: 4 },
				runs: [
					run("badge", 0, {
						kind: "image",
						imageUrl: "https://example.com/badge.svg",
						link: "https://example.com/project",
						linkStart: 0,
						title: "Project",
					}),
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
		const anchor = container.querySelector("a");
		expect(anchor?.getAttribute("href")).toBe("https://example.com/project");
		expect(anchor?.querySelector("img")?.getAttribute("src")).toBe(
			"https://example.com/badge.svg",
		);
	});

	test("keeps an unsafe destination inert when a link label is an image", () => {
		const document = view([
			{
				id: `${ITEM}#0`,
				kind: "paragraph",
				span: { start: 0, end: 4 },
				runs: [
					run("badge", 0, {
						kind: "image",
						imageUrl: "https://example.com/badge.svg",
						link: "javascript:alert(1)",
						linkStart: 0,
					}),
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
		expect(container.querySelector("a")).toBeNull();
		expect(container.querySelector("img")?.getAttribute("src")).toBe(
			"https://example.com/badge.svg",
		);
	});

	test("preserves the destination when a link label is inline code", () => {
		const document = view([
			{
				id: `${ITEM}#0`,
				kind: "paragraph",
				span: { start: 0, end: 4 },
				runs: [
					run("code", 0, {
						kind: "code",
						link: "https://example.com/api",
						linkStart: 0,
						title: "API",
					}),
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
		const anchor = container.querySelector("a");
		expect(anchor?.getAttribute("href")).toBe("https://example.com/api");
		expect(anchor?.querySelector("code")?.textContent).toBe("code");
	});
});
