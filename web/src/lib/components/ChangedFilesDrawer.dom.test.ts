import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import ChangedFilesDrawer from "#lib/components/ChangedFilesDrawer.svelte";
import type { ChangedFileEntry } from "#lib/transcript.ts";

function stubNarrowSheet(matches: boolean): () => void {
	const original = window.matchMedia;
	window.matchMedia = vi.fn((query: string) => ({
		matches: query === "(max-width: 70rem)" ? matches : false,
		media: query,
		onchange: null,
		addEventListener: vi.fn(),
		removeEventListener: vi.fn(),
		addListener: vi.fn(),
		removeListener: vi.fn(),
		dispatchEvent: vi.fn(),
	})) as unknown as typeof window.matchMedia;
	return () => {
		window.matchMedia = original;
	};
}

const sampleFiles: readonly ChangedFileEntry[] = [
	{
		path: "web/src/app.css",
		itemId: "fc-1",
		turnId: "turn-1",
		editCount: 2,
		change: {
			path: "web/src/app.css",
			kind: "update",
			diff: "@@ -1,2 +1,2 @@\n-color: red;\n+color: blue;\n gap: 4px;\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		},
	},
	{
		path: "web/src/lib/transcript.ts",
		itemId: "fc-2",
		turnId: "turn-2",
		editCount: 1,
		change: {
			path: "web/src/lib/transcript.ts",
			kind: "add",
			diff: "@@ -0,0 +1,2 @@\n+export const ok = true;\n+export const count = 2;\n",
			additions: 2,
			deletions: 0,
			diffOmitted: false,
		},
	},
];

const threeFiles: readonly ChangedFileEntry[] = [
	{
		path: "src/a.ts",
		itemId: "item-a",
		turnId: "turn-a",
		editCount: 1,
		change: {
			path: "src/a.ts",
			kind: "update",
			diff: "@@ -1,1 +1,1 @@\n-old a\n+new a\n@@ -9,1 +9,1 @@\n-old a2\n+new a2\n",
			additions: 2,
			deletions: 2,
			diffOmitted: false,
		},
	},
	{
		path: "src/b.ts",
		itemId: "item-b",
		turnId: "turn-b",
		editCount: 1,
		change: {
			path: "src/b.ts",
			kind: "update",
			diff: "@@ -1,1 +1,1 @@\n-old b\n+new b\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		},
	},
	{
		path: "src/c.ts",
		itemId: "item-c",
		turnId: "turn-c",
		editCount: 1,
		change: {
			path: "src/c.ts",
			kind: "update",
			diff: "@@ -1,1 +1,1 @@\n-old c\n+new c\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		},
	},
];

const newerFiles: readonly ChangedFileEntry[] = [
	{
		path: "src/a.ts",
		itemId: "item-a",
		turnId: "turn-a",
		editCount: 2,
		change: {
			path: "src/a.ts",
			kind: "update",
			diff: "@@ -1,1 +1,2 @@\n-old a\n+newer a\n+extra a\n@@ -9,1 +9,1 @@\n-old a2\n+newer a2\n",
			additions: 3,
			deletions: 2,
			diffOmitted: false,
		},
	},
	{
		path: "src/b.ts",
		itemId: "item-b",
		turnId: "turn-b",
		editCount: 2,
		change: {
			path: "src/b.ts",
			kind: "update",
			diff: "@@ -1,1 +1,1 @@\n-old b\n+newer b\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		},
	},
	{
		path: "src/c.ts",
		itemId: "item-c",
		turnId: "turn-c",
		editCount: 2,
		change: {
			path: "src/c.ts",
			kind: "update",
			diff: "@@ -1,1 +1,1 @@\n-old c\n+newer c\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		},
	},
];

function fileEntry(
	path: string,
	itemId: string,
	counts: { additions?: number; deletions?: number } = {},
): ChangedFileEntry {
	return {
		path,
		itemId,
		turnId: `turn-${itemId}`,
		editCount: 1,
		change: {
			path,
			kind: "update",
			diff: "@@ -1,1 +1,1 @@\n-old\n+new\n",
			...(counts.additions !== undefined
				? { additions: counts.additions }
				: {}),
			...(counts.deletions !== undefined
				? { deletions: counts.deletions }
				: {}),
			diffOmitted: false,
		},
	};
}

describe("ChangedFilesDrawer", () => {
	afterEach(cleanup);

	test("invisible path characters distinguish visible and accessible file labels", async () => {
		const files = sampleFiles.map((entry, index) => {
			const path = index === 0 ? "a.go" : "a\u200b.go";
			return { ...entry, path, change: { ...entry.change, path } };
		});
		render(ChangedFilesDrawer, {
			props: { open: true, files, onClose: vi.fn() },
		});
		const plain = screen.getByRole("button", { name: "a.go +1−1" });
		const label = "a<U+200B>.go";
		const marked = screen.getByRole("button", { name: `${label} +2−0` });
		expect(plain.title).toBe("a.go");
		expect(marked.title).toBe(label);
		expect(marked.textContent).toContain(label);
		await fireEvent.click(marked);
		expect(marked.getAttribute("aria-pressed")).toBe("true");
		expect(plain.getAttribute("aria-pressed")).toBe("false");
	});

	test("renders non-modal drawer on wide viewports with filter, file selection, and unified/split toggle", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const onClose = vi.fn();
			const { container } = render(ChangedFilesDrawer, {
				props: { open: true, files: sampleFiles, onClose },
			});
			const drawer = screen.getByRole("complementary", {
				name: "Changed files",
			});
			expect(drawer.getAttribute("aria-modal")).toBeNull();
			expect(container.querySelector("dialog")).toBeNull();
			expect(container.querySelector(".files-scrim")).toBeNull();
			expect(
				drawer.querySelector(
					"[role=alert],[role=status],[role=log],[aria-live],output",
				),
			).toBeNull();
			expect(drawer.querySelector(".point")).toBeNull();
			const headerSummary =
				drawer.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("2 files");
			expect(headerSummary).toContain("+3");
			expect(headerSummary).toContain("−1");

			await fireEvent.click(screen.getByRole("button", { name: "Split" }));
			expect(container.querySelectorAll("pre.diff.split")).toHaveLength(2);
			expect(container.querySelectorAll(".split-row").length).toBeGreaterThan(
				0,
			);

			await fireEvent.click(screen.getByRole("button", { name: "Unified" }));
			expect(container.querySelectorAll("pre.diff.split")).toHaveLength(0);

			const filter = screen.getByRole("searchbox", {
				name: "Filter changed files",
			});
			await fireEvent.input(filter, { target: { value: "transcript" } });
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(1);
			expect(drawer.textContent).toContain("web/src/lib/transcript.ts");
			expect(drawer.textContent).not.toContain("web/src/app.css");

			await fireEvent.input(filter, { target: { value: "unmatched" } });
			expect(drawer.textContent).toContain(
				"No files match “unmatched”. Clear the filter to see all changed files.",
			);
			await fireEvent.input(filter, { target: { value: "" } });
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(2);

			await fireEvent.click(screen.getByTitle("web/src/app.css"));
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(1);
			await fireEvent.click(screen.getByRole("button", { name: "All files" }));
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(2);
		} finally {
			restore();
		}
	});

	test("opens a native modal dialog on narrow viewports with backdrop, Escape, cancel, IME, and close transitions", async () => {
		const restore = stubNarrowSheet(true);
		const showModalSpy = vi.spyOn(HTMLDialogElement.prototype, "showModal");
		const closeSpy = vi.spyOn(HTMLDialogElement.prototype, "close");
		try {
			const onClose = vi.fn();
			const view = render(ChangedFilesDrawer, {
				props: { open: true, threadId: "t1", files: sampleFiles, onClose },
			});
			await tick();
			const dialog = screen.getByRole("dialog", {
				name: "Changed files",
			}) as HTMLDialogElement;
			expect(dialog.tagName).toBe("DIALOG");
			expect(dialog.open).toBe(true);
			expect(dialog.querySelectorAll("img.mark")).toHaveLength(0);
			expect(showModalSpy).toHaveBeenCalledTimes(1);
			expect(view.container.querySelector(".files-scrim")).toBeNull();
			expect(dialog.contains(document.activeElement)).toBe(true);

			const surface = view.container.querySelector(
				".sheet-surface",
			) as HTMLElement;
			await fireEvent.pointerDown(surface);
			expect(onClose).toHaveBeenCalledTimes(0);

			await fireEvent.pointerDown(dialog);
			expect(onClose).toHaveBeenCalledTimes(1);

			await fireEvent.keyDown(dialog, { key: "Escape" });
			expect(onClose).toHaveBeenCalledTimes(2);

			await fireEvent(dialog, new Event("cancel", { cancelable: true }));
			expect(onClose).toHaveBeenCalledTimes(3);

			await fireEvent.compositionStart(dialog);
			await fireEvent.keyDown(dialog, { key: "Escape" });
			await fireEvent(dialog, new Event("cancel", { cancelable: true }));
			expect(onClose).toHaveBeenCalledTimes(3);
			await fireEvent.compositionEnd(dialog);
			await fireEvent.keyUp(dialog, { key: "Escape" });

			await fireEvent.keyDown(dialog, { key: "Escape" });
			expect(onClose).toHaveBeenCalledTimes(4);

			await view.rerender({
				open: false,
				threadId: "t1",
				files: sampleFiles,
				onClose,
			});
			await tick();
			expect(dialog.open).toBe(false);
			expect(closeSpy).toHaveBeenCalledTimes(1);
		} finally {
			closeSpy.mockRestore();
			showModalSpy.mockRestore();
			restore();
		}
	});

	test("resets filter query and selected file when switching threads", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const view = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: sampleFiles,
					onClose: vi.fn(),
				},
			});
			const filter = screen.getByRole("searchbox", {
				name: "Filter changed files",
			}) as HTMLInputElement;
			await fireEvent.input(filter, { target: { value: "app.css" } });
			await fireEvent.click(screen.getByTitle("web/src/app.css"));
			expect(filter.value).toBe("app.css");

			await view.rerender({
				open: true,
				threadId: "t2",
				files: sampleFiles,
				onClose: vi.fn(),
			});
			await tick();
			expect(filter.value).toBe("");
			expect(view.container.querySelectorAll(".drawer-diff-item")).toHaveLength(
				2,
			);
		} finally {
			restore();
		}
	});

	test("uses frosted non-blocking aside on desktop and interruptible rubber-banded pointer drag with velocity projection on mobile", async () => {
		const restoreWide = stubNarrowSheet(false);
		try {
			const wideView = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: sampleFiles,
					onClose: vi.fn(),
				},
			});
			const aside = screen.getByRole("complementary", {
				name: "Changed files",
			});
			expect(aside.classList.contains("frosted-chrome")).toBe(true);
			wideView.unmount();
		} finally {
			restoreWide();
		}

		const restoreNarrow = stubNarrowSheet(true);
		const onClose = vi.fn();
		const flushFrame = async (): Promise<void> => {
			const { promise, resolve } = Promise.withResolvers<void>();
			requestAnimationFrame(() => resolve());
			await promise;
		};
		try {
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: sampleFiles,
					onClose,
				},
			});
			await tick();
			const dialog = screen.getByRole("dialog", {
				name: "Changed files",
			}) as HTMLDialogElement;
			const surface = container.querySelector<HTMLDivElement>(".sheet-surface");
			expect(surface).not.toBeNull();
			if (surface === null) return;

			const setCapture = vi.fn();
			const releaseCapture = vi.fn();
			Object.defineProperty(dialog, "setPointerCapture", {
				configurable: true,
				value: setCapture,
			});
			Object.defineProperty(dialog, "hasPointerCapture", {
				configurable: true,
				value: () => true,
			});
			Object.defineProperty(dialog, "releasePointerCapture", {
				configurable: true,
				value: releaseCapture,
			});
			Object.defineProperty(dialog, "getBoundingClientRect", {
				configurable: true,
				value: () => ({
					left: 40,
					top: 0,
					width: 360,
					height: 800,
					right: 400,
					bottom: 800,
					x: 40,
					y: 0,
					toJSON: () => ({}),
				}),
			});

			const header = container.querySelector(".drawer-head") as HTMLElement;
			await fireEvent.pointerDown(header, {
				pointerId: 3,
				pointerType: "touch",
				clientX: 120,
				clientY: 24,
			});
			expect(setCapture).toHaveBeenCalledWith(3);

			await fireEvent.pointerMove(surface, {
				pointerId: 3,
				pointerType: "touch",
				clientX: 20,
				clientY: 24,
			});
			await flushFrame();
			const expectedLeftRubber =
				Math.round(((-100 * 360 * 0.55) / (360 + 55)) * 100) / 100;
			expect(dialog.style.transform).toBe(
				`translate3d(${expectedLeftRubber}px, 0px, 0)`,
			);

			await fireEvent.pointerMove(surface, {
				pointerId: 3,
				pointerType: "touch",
				clientX: 330,
				clientY: 24,
			});
			await flushFrame();
			expect(dialog.style.transform).toBe("translate3d(210px, 0px, 0)");
			expect(Number(dialog.style.opacity)).toBeLessThan(1);

			await fireEvent.pointerUp(surface, {
				pointerId: 3,
				pointerType: "touch",
			});
			expect(releaseCapture).toHaveBeenCalledWith(3);
			await flushFrame();
			const midMatch = dialog.style.transform.match(
				/translate3d\(([-\d.]+)px,/,
			);
			const midX = Number(midMatch?.[1] ?? Number.NaN);
			expect(Number.isFinite(midX)).toBe(true);
			expect(midX).toBeGreaterThan(210);

			await fireEvent.pointerDown(header, {
				pointerId: 4,
				pointerType: "touch",
				clientX: 280,
				clientY: 24,
			});
			await flushFrame();
			const caughtMatch = dialog.style.transform.match(
				/translate3d\(([-\d.]+)px,/,
			);
			expect(Number(caughtMatch?.[1])).toBeCloseTo(midX, 1);
			expect(onClose).not.toHaveBeenCalled();

			await fireEvent.pointerMove(surface, {
				pointerId: 4,
				pointerType: "touch",
				clientX: 200,
				clientY: 24,
			});
			await fireEvent.pointerUp(surface, {
				pointerId: 4,
				pointerType: "touch",
			});
		} finally {
			restoreNarrow();
		}
	});

	test("leaves historical diffs unread while closed and pins the opening occurrence", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const entry = fileEntry("src/history.ts", "edit");
			const readDiff = vi.fn(() => entry.change.diff);
			const file = {
				...entry,
				occurrence: Symbol(),
				change: {
					...entry.change,
					get diff() {
						return readDiff();
					},
				},
			};
			const props = { open: false, threadId: "t1", onClose: vi.fn() };
			const view = render(ChangedFilesDrawer, {
				props: { ...props, files: [file] },
			});
			const latest = { ...file, occurrence: Symbol() };
			await view.rerender({ ...props, files: [latest] });
			expect(readDiff).not.toHaveBeenCalled();

			await view.rerender({ ...props, open: true, files: [latest] });
			expect(readDiff).toHaveBeenCalled();
			await view.rerender({ ...props, open: true, files: [{ ...latest }] });
			const button = { name: "View newer changes" };
			expect(screen.queryByRole("button", button)).toBeNull();
			await view.rerender({ ...props, open: true, files: [file] });
			await fireEvent.click(screen.getByRole("button", button));
			expect(screen.queryByRole("button", button)).toBeNull();

			await view.rerender({ ...props, files: [file] });
			readDiff.mockClear();
			await view.rerender({ ...props, files: [latest] });
			expect(readDiff).not.toHaveBeenCalled();
			await view.rerender({ ...props, open: true, files: [latest] });
			expect(screen.getByTitle("src/history.ts")).not.toBeNull();
			expect(screen.queryByRole("button", button)).toBeNull();
		} finally {
			restore();
		}
	});

	test("shows raw replacement lines after collapsing a structural diff", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const file = threeFiles[0] as ChangedFileEntry;
			const astSummary = {
				path: file.path,
				language: "typescript",
				changedLines: 44,
				collapseBody: true,
				symbols: [],
				importsAdded: ["fs"],
				importsRemoved: [],
				callsChanged: [],
			};
			const props = {
				open: true,
				threadId: "t1",
				onClose: vi.fn(),
				onOpenSource: vi.fn(),
				files: [{ ...file, change: { ...file.change, astSummary } }],
			};
			const view = render(ChangedFilesDrawer, { props });
			for (const name of ["Expand diff", "Collapse diff"]) {
				await fireEvent.click(screen.getByRole("button", { name }));
			}
			await view.rerender({ ...props, files: newerFiles });
			await fireEvent.click(
				screen.getByRole("button", { name: "View newer changes" }),
			);
			expect(view.container.textContent).toContain("+newer a");
		} finally {
			restore();
		}
	});

	test("pins the displayed three-file snapshot, selection and hunk until View newer changes is chosen", async () => {
		const restore = stubNarrowSheet(false);
		const writeText = vi.fn(() => Promise.resolve());
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText },
		});
		try {
			const onClose = vi.fn();
			const onOpenSource = vi.fn();
			const view = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: threeFiles,
					onClose,
					onOpenSource,
				},
			});
			const { container } = view;
			expect(
				screen.queryByRole("button", { name: "View newer changes" }),
			).toBeNull();

			await fireEvent.click(screen.getByTitle("src/a.ts"));
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(1);
			expect(container.textContent).toContain("Hunk 1 of 2");
			const nextHunk = screen.getByRole("button", { name: "Next hunk" });
			await fireEvent.click(nextHunk);
			expect(container.textContent).toContain("Hunk 2 of 2");
			expect(
				container
					.querySelector('[data-hunk="1"]')
					?.classList.contains("active-hunk"),
			).toBe(true);
			expect((nextHunk as HTMLButtonElement).disabled).toBe(true);

			await view.rerender({
				open: true,
				threadId: "t1",
				files: newerFiles,
				onClose,
				onOpenSource,
			});
			await tick();
			expect(
				screen.getByRole("button", { name: "View newer changes" }),
			).toBeTruthy();
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(1);
			expect(container.textContent).toContain("+new a");
			expect(container.textContent).not.toContain("+newer a");
			expect(container.textContent).toContain("Hunk 2 of 2");
			expect(
				container
					.querySelector('[data-hunk="1"]')
					?.classList.contains("active-hunk"),
			).toBe(true);
			expect(
				screen
					.getByRole("button", { name: "a.ts +2−2" })
					.getAttribute("aria-pressed"),
			).toBe("true");
			expect(onOpenSource).not.toHaveBeenCalled();
			expect(onClose).not.toHaveBeenCalled();

			await fireEvent.click(screen.getByRole("button", { name: "Copy patch" }));
			expect(writeText).toHaveBeenCalledTimes(1);
			expect(writeText).toHaveBeenCalledWith(
				"@@ -1,1 +1,1 @@\n-old a\n+new a\n@@ -9,1 +9,1 @@\n-old a2\n+new a2\n",
			);

			await fireEvent.click(
				screen.getByRole("button", { name: "Open source" }),
			);
			expect(onOpenSource).toHaveBeenCalledTimes(1);
			expect(onOpenSource).toHaveBeenCalledWith({
				threadId: "t1",
				turnId: "turn-a",
				itemId: "item-a",
				path: "src/a.ts",
				hunk: 1,
			});
			expect(onClose).not.toHaveBeenCalled();

			await fireEvent.click(
				screen.getByRole("button", { name: "View newer changes" }),
			);
			await tick();
			expect(
				screen.queryByRole("button", { name: "View newer changes" }),
			).toBeNull();
			expect(container.textContent).toContain("+newer a");
			expect(container.textContent).not.toContain("+new a");
			expect(container.textContent).toContain("+5");
			expect(container.textContent).toContain("Hunk 2 of 2");
			expect(
				screen
					.getByRole("button", { name: "a.ts +3−2" })
					.getAttribute("aria-pressed"),
			).toBe("true");

			await fireEvent.click(screen.getByRole("button", { name: "Copy patch" }));
			expect(writeText).toHaveBeenCalledTimes(2);
			expect(writeText).toHaveBeenLastCalledWith(
				"@@ -1,1 +1,2 @@\n-old a\n+newer a\n+extra a\n@@ -9,1 +9,1 @@\n-old a2\n+newer a2\n",
			);
		} finally {
			restore();
		}
	});

	test.each([
		["src/b.ts", "j", "src/c.ts"],
		["src/c.ts", "j", "src/c.ts"],
		["src/a.ts", "k", "src/a.ts"],
		["diff", "k", "src/a.ts"],
	])("All files navigates from %s with %s to %s", async (from, key, to) => {
		const { container } = render(ChangedFilesDrawer, {
			props: { open: true, files: threeFiles, onClose: vi.fn() },
		});
		const target =
			from === "diff"
				? container.querySelectorAll("summary")[1]
				: screen.getByTitle(from);
		if (!target) throw new Error("Missing navigation target");
		target.focus();
		await fireEvent.keyDown(target, { key });
		await tick();
		const selected = screen.getByTitle(to);
		expect(selected.getAttribute("aria-pressed")).toBe("true");
		expect(document.activeElement).toBe(selected);
	});

	test.each(["constructor", "toString", "__proto__"])(
		"tracks hunks for a file named %s",
		async (path) => {
			const files = threeFiles.slice(0, 1).map((entry) => ({
				...entry,
				path,
				change: { ...entry.change, path },
			}));
			const onOpenSource = vi.fn();
			render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files,
					onClose: vi.fn(),
					onOpenSource,
				},
			});
			expect(screen.getByText("Hunk 1 of 2")).toBeDefined();
			await fireEvent.click(screen.getByRole("button", { name: "Next hunk" }));
			await fireEvent.click(
				screen.getByRole("button", { name: "Open source" }),
			);
			expect(onOpenSource).toHaveBeenCalledWith(
				expect.objectContaining({ path, hunk: 1 }),
			);
		},
	);

	test("moves selection with j and k in the list or diff, never in the filter, header, with modifiers or during composition, and never wraps", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: threeFiles,
					onClose: vi.fn(),
					onOpenSource: vi.fn(),
				},
			});
			const pillA = screen.getByTitle("src/a.ts");
			const pillB = screen.getByTitle("src/b.ts");
			const pillC = screen.getByTitle("src/c.ts");
			const filter = screen.getByRole("searchbox", {
				name: "Filter changed files",
			});

			await fireEvent.keyDown(filter, { key: "j" });
			await fireEvent.keyDown(filter, { key: "k" });
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(3);
			expect(pillA.getAttribute("aria-pressed")).toBe("false");

			await fireEvent.click(pillA);
			await fireEvent.keyDown(pillA, { key: "j" });
			await tick();
			expect(pillB.getAttribute("aria-pressed")).toBe("true");
			expect(container.textContent).toContain("+new b");
			expect(document.activeElement).toBe(pillB);

			for (const key of ["j", "k"]) {
				await fireEvent.keyDown(pillB, { key, shiftKey: true });
				expect(pillB.getAttribute("aria-pressed")).toBe("true");
			}

			await fireEvent.keyDown(pillB, { key: "j" });
			await tick();
			expect(pillC.getAttribute("aria-pressed")).toBe("true");

			await fireEvent.keyDown(pillC, { key: "j" });
			await tick();
			expect(pillC.getAttribute("aria-pressed")).toBe("true");
			expect(pillA.getAttribute("aria-pressed")).toBe("false");

			await fireEvent.keyDown(pillC, { key: "k" });
			await tick();
			expect(pillB.getAttribute("aria-pressed")).toBe("true");

			await fireEvent.keyDown(pillB, { key: "k" });
			await tick();
			expect(pillA.getAttribute("aria-pressed")).toBe("true");

			await fireEvent.keyDown(pillA, { key: "k" });
			await tick();
			expect(pillA.getAttribute("aria-pressed")).toBe("true");

			await fireEvent.keyDown(pillA, { key: "j", ctrlKey: true });
			expect(pillA.getAttribute("aria-pressed")).toBe("true");
			expect(pillB.getAttribute("aria-pressed")).toBe("false");
			await fireEvent.keyDown(pillA, { key: "j", metaKey: true });
			expect(pillB.getAttribute("aria-pressed")).toBe("false");
			await fireEvent.keyDown(pillA, { key: "J", shiftKey: true });
			expect(pillB.getAttribute("aria-pressed")).toBe("false");

			await fireEvent.compositionStart(pillA);
			await fireEvent.keyDown(pillA, { key: "j" });
			expect(pillB.getAttribute("aria-pressed")).toBe("false");
			await fireEvent.compositionEnd(pillA);

			await fireEvent.keyDown(screen.getByRole("button", { name: "Close" }), {
				key: "j",
			});
			expect(pillA.getAttribute("aria-pressed")).toBe("true");
			expect(pillB.getAttribute("aria-pressed")).toBe("false");

			const summary = container.querySelector(".drawer-diffs summary");
			expect(summary).not.toBeNull();
			if (summary === null) return;
			await fireEvent.keyDown(summary, { key: "j" });
			await tick();
			expect(pillB.getAttribute("aria-pressed")).toBe("true");
			expect(container.textContent).toContain("+new b");
		} finally {
			restore();
		}
	});

	test("disables Open source without complete thread, turn or item identity and closes the narrow sheet after emitting a complete source", async () => {
		const restore = stubNarrowSheet(true);
		try {
			const onClose = vi.fn();
			const onOpenSource = vi.fn();
			const files: readonly ChangedFileEntry[] = [
				threeFiles[0] as ChangedFileEntry,
				{
					path: "src/b.ts",
					itemId: "item-b",
					editCount: 1,
					change: {
						path: "src/b.ts",
						kind: "update",
						diff: "@@ -1,1 +1,1 @@\n-old b\n+new b\n",
						additions: 1,
						deletions: 1,
						diffOmitted: false,
					},
				},
				{
					path: "src/c.ts",
					itemId: "",
					turnId: "turn-c",
					editCount: 1,
					change: {
						path: "src/c.ts",
						kind: "update",
						diff: "@@ -1,1 +1,1 @@\n-old c\n+new c\n",
						additions: 1,
						deletions: 1,
						diffOmitted: false,
					},
				},
			];
			const view = render(ChangedFilesDrawer, {
				props: { open: true, threadId: "t1", files, onClose, onOpenSource },
			});
			await tick();

			const unavailable = screen.getAllByRole("button", {
				name: "Open source unavailable",
			});
			expect(unavailable).toHaveLength(2);
			for (const button of unavailable) {
				expect((button as HTMLButtonElement).disabled).toBe(true);
			}

			const nextHunks = screen.getAllByRole("button", { name: "Next hunk" });
			await fireEvent.click(nextHunks[0] as HTMLElement);
			expect(view.container.textContent).toContain("Hunk 2 of 2");

			await fireEvent.click(
				screen.getByRole("button", { name: "Open source" }),
			);
			expect(onOpenSource).toHaveBeenCalledTimes(1);
			expect(onOpenSource).toHaveBeenCalledWith({
				threadId: "t1",
				turnId: "turn-a",
				itemId: "item-a",
				path: "src/a.ts",
				hunk: 1,
			});
			expect(onClose).toHaveBeenCalledTimes(1);

			await fireEvent.click(unavailable[0] as HTMLElement);
			expect(onOpenSource).toHaveBeenCalledTimes(1);
			expect(onClose).toHaveBeenCalledTimes(1);

			await view.rerender({
				open: true,
				threadId: null,
				files,
				onClose,
				onOpenSource,
			});
			await tick();
			expect(screen.queryByRole("button", { name: "Open source" })).toBeNull();
			const allUnavailable = screen.getAllByRole("button", {
				name: "Open source unavailable",
			});
			expect(allUnavailable).toHaveLength(3);
			for (const button of allUnavailable) {
				expect((button as HTMLButtonElement).disabled).toBe(true);
			}
			expect(onOpenSource).toHaveBeenCalledTimes(1);
			expect(onClose).toHaveBeenCalledTimes(1);
		} finally {
			restore();
		}
	});

	test.each(["Unified", "Split"])(
		"%s hunk navigation opens a collapsed summary and scrolls to each selected change",
		async (view) => {
			const entry = threeFiles[0];
			if (!entry) throw new Error("missing two-hunk file");
			const astSummary = {
				path: entry.path,
				language: "typescript",
				changedLines: 4,
				collapseBody: true,
				symbols: [],
				importsAdded: ["a"],
				importsRemoved: [],
				callsChanged: [],
			};
			const restore = stubNarrowSheet(false);
			const scrolled: Element[] = [];
			const scroll = vi
				.spyOn(Element.prototype, "scrollIntoView")
				.mockImplementation(function (this: Element) {
					scrolled.push(this);
				});
			try {
				const { container } = render(ChangedFilesDrawer, {
					props: {
						open: true,
						files: [{ ...entry, change: { ...entry.change, astSummary } }],
						onClose: vi.fn(),
					},
				});
				const click = (name: string) =>
					fireEvent.click(screen.getByRole("button", { name }));
				await click(view);
				expect(container.querySelector("pre")).toBeNull();
				expect(screen.getByText("Hunk 1 of 2")).toBeDefined();
				for (const [action, header] of [
					["Next hunk", "@@ -9,1 +9,1 @@"],
					["Previous hunk", "@@ -1,1 +1,1 @@"],
				] as const) {
					await click(action);
					await tick();
					const selected = container.querySelector(".active-hunk");
					expect(selected?.textContent).toBe(header);
					expect(scrolled.at(-1)).toBe(selected);
					await click("Collapse diff");
					expect(container.querySelector("pre")).toBeNull();
					if (action === "Next hunk") {
						const filter = screen.getByRole("searchbox", {
							name: "Filter changed files",
						});
						scrolled.length = 0;
						await fireEvent.input(filter, { target: { value: "unmatched" } });
						expect(container.querySelector(".file-change")).toBeNull();
						await fireEvent.input(filter, { target: { value: "" } });
						await tick();
						expect(screen.getByText("Hunk 2 of 2")).toBeDefined();
						expect(
							screen.getByRole("button", { name: "Expand diff" }),
						).toBeDefined();
						expect(container.querySelector("pre")).toBeNull();
						expect(scrolled).toHaveLength(0);
					}
				}
			} finally {
				scroll.mockRestore();
				restore();
			}
		},
	);

	test("does not scroll any diff on open and reveals only the hunk stepped to", async () => {
		const restore = stubNarrowSheet(false);
		const original = Object.getOwnPropertyDescriptor(
			HTMLElement.prototype,
			"scrollIntoView",
		);
		const scrolled: HTMLElement[] = [];
		Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
			configurable: true,
			value(this: HTMLElement) {
				if (this.matches("[data-hunk]")) scrolled.push(this);
			},
		});
		try {
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: threeFiles,
					onClose: vi.fn(),
					onOpenSource: vi.fn(),
				},
			});
			const firstItem = container.querySelector(".drawer-diff-item");
			expect(firstItem).not.toBeNull();
			if (firstItem === null) return;
			const secondHunk = firstItem.querySelector('[data-hunk="1"]');
			expect(secondHunk).not.toBeNull();
			if (secondHunk === null) return;
			await tick();
			await tick();
			expect(scrolled).toHaveLength(0);

			const nextHunks = screen.getAllByRole("button", {
				name: "Next hunk",
			});
			await fireEvent.click(nextHunks[0] as HTMLElement);
			await tick();
			await tick();
			expect(scrolled).toHaveLength(1);
			expect(scrolled[0]).toBe(secondHunk);
			expect(container.textContent).toContain("Hunk 2 of 2");
		} finally {
			if (original)
				Object.defineProperty(
					HTMLElement.prototype,
					"scrollIntoView",
					original,
				);
			else Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
			restore();
		}
	});

	test("offers View newer changes from an empty pinned snapshot when files arrive while open", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const onClose = vi.fn();
			const view = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: [],
					onClose,
					onOpenSource: vi.fn(),
				},
			});
			const { container } = view;
			expect(container.textContent).toContain(
				"No files changed yet. Ask the agent to edit a file.",
			);
			expect(
				screen.queryByRole("button", { name: "View newer changes" }),
			).toBeNull();

			await view.rerender({
				open: true,
				threadId: "t1",
				files: threeFiles,
				onClose,
				onOpenSource: vi.fn(),
			});
			await tick();
			expect(container.textContent).toContain(
				"No files changed yet. Ask the agent to edit a file.",
			);
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(0);

			await fireEvent.click(
				screen.getByRole("button", { name: "View newer changes" }),
			);
			await tick();
			expect(
				screen.queryByRole("button", { name: "View newer changes" }),
			).toBeNull();
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(3);
			expect(container.textContent).toContain("src/a.ts");
			expect(onClose).not.toHaveBeenCalled();
		} finally {
			restore();
		}
	});

	test("names Counts unavailable on the row, header and selected diff when a file has no counts", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const files: readonly ChangedFileEntry[] = [
				{
					path: "src/missingCountsFixture.ts",
					itemId: "item-missing-counts",
					turnId: "turn-missing-counts",
					editCount: 1,
					change: {
						path: "src/missingCountsFixture.ts",
						kind: "add",
						diff: "@@ -0,0 +1,1 @@\n+new\n",
						diffOmitted: false,
					},
				},
			];
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files,
					onClose: vi.fn(),
					onOpenSource: vi.fn(),
				},
			});
			const pill = screen.getByRole("button", {
				name: "missingCountsFixture.ts Counts unavailable",
			});
			expect(pill.title).toBe("src/missingCountsFixture.ts");

			await fireEvent.click(pill);

			const summary = container.querySelector(".drawer-diffs summary");
			expect(summary?.textContent).toContain("Counts unavailable");
			expect(container.querySelector(".drawer-summary")?.textContent).toContain(
				"Counts unavailable",
			);
			expect(container.querySelector(".counts")).toBeNull();
			expect(container.textContent).toContain("+new");
			expect(container.textContent).not.toContain("+0");
			expect(container.textContent).not.toContain("−0");
		} finally {
			restore();
		}
	});

	test("mixed known and missing counts keep the summary unavailable while measured rows stay visible", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const files: readonly ChangedFileEntry[] = [
				fileEntry("src/mountPinned.ts", "item-mount-pinned", {
					additions: 4,
					deletions: 2,
				}),
				fileEntry("src/mountMissing.ts", "item-mount-missing", {}),
				fileEntry("src/mountDeleted.ts", "item-mount-deleted", {
					additions: 0,
					deletions: 3,
				}),
			];
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files,
					onClose: vi.fn(),
				},
			});
			const headerSummary =
				container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("3 files");
			expect(headerSummary).toContain("Counts unavailable");
			expect(headerSummary).not.toContain("+4");
			expect(headerSummary).not.toContain("−5");
			expect(
				screen.getByRole("button", { name: "mountPinned.ts +4−2" }),
			).toBeTruthy();
			expect(
				screen.getByRole("button", {
					name: "mountMissing.ts Counts unavailable",
				}),
			).toBeTruthy();
			expect(
				screen.getByRole("button", { name: "mountDeleted.ts +0−3" }),
			).toBeTruthy();
		} finally {
			restore();
		}
	});

	test("a file with only additions never contributes a zero deletion total", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const files: readonly ChangedFileEntry[] = [
				fileEntry("src/onlyAdditions.ts", "item-only-additions", {
					additions: 2,
				}),
			];
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files,
					onClose: vi.fn(),
				},
			});
			const headerSummary =
				container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("1 file");
			expect(headerSummary).toContain("Counts unavailable");
			expect(headerSummary).not.toContain("+2");
			expect(headerSummary).not.toContain("−0");
			expect(
				screen.getByRole("button", { name: "onlyAdditions.ts +2" }),
			).toBeTruthy();
		} finally {
			restore();
		}
	});

	test("a file with only deletions never contributes a zero addition total", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const files: readonly ChangedFileEntry[] = [
				fileEntry("src/onlyDeletions.ts", "item-only-deletions", {
					deletions: 3,
				}),
			];
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files,
					onClose: vi.fn(),
				},
			});
			const headerSummary =
				container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("1 file");
			expect(headerSummary).toContain("Counts unavailable");
			expect(headerSummary).not.toContain("+0");
			expect(headerSummary).not.toContain("−3");
			expect(
				screen.getByRole("button", { name: "onlyDeletions.ts −3" }),
			).toBeTruthy();
		} finally {
			restore();
		}
	});

	test("explicit zero counts are known and render as zero totals", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const files: readonly ChangedFileEntry[] = [
				fileEntry("src/zeroCounts.ts", "item-zero-counts", {
					additions: 0,
					deletions: 0,
				}),
			];
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files,
					onClose: vi.fn(),
				},
			});
			const headerSummary =
				container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("1 file");
			expect(headerSummary).toContain("+0");
			expect(headerSummary).toContain("−0");
			expect(headerSummary).not.toContain("Counts unavailable");
			expect(
				screen.getByRole("button", { name: "zeroCounts.ts +0−0" }),
			).toBeTruthy();
		} finally {
			restore();
		}
	});

	test("filtering to a fully known subset shows its totals and clearing restores the unavailable mixed summary", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const files: readonly ChangedFileEntry[] = [
				fileEntry("src/knownAlpha.ts", "item-known-alpha", {
					additions: 2,
					deletions: 1,
				}),
				fileEntry("src/knownBeta.ts", "item-known-beta", {
					additions: 3,
					deletions: 0,
				}),
				fileEntry("src/missingGamma.ts", "item-missing-gamma", {}),
			];
			const { container } = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files,
					onClose: vi.fn(),
				},
			});
			const filter = screen.getByRole("searchbox", {
				name: "Filter changed files",
			});
			let headerSummary =
				container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("3 files");
			expect(headerSummary).toContain("Counts unavailable");
			expect(headerSummary).not.toContain("+5");

			await fireEvent.input(filter, { target: { value: "known" } });
			headerSummary = container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("2 files");
			expect(headerSummary).toContain("+5");
			expect(headerSummary).toContain("−1");
			expect(headerSummary).not.toContain("Counts unavailable");

			await fireEvent.input(filter, { target: { value: "missing" } });
			headerSummary = container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("1 file");
			expect(headerSummary).toContain("Counts unavailable");

			await fireEvent.input(filter, { target: { value: "" } });
			headerSummary = container.querySelector(".drawer-summary")?.textContent;
			expect(headerSummary).toContain("3 files");
			expect(headerSummary).toContain("Counts unavailable");
			expect(headerSummary).not.toContain("+5");
		} finally {
			restore();
		}
	});
});
