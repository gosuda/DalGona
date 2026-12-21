import "../../app.css";
import { cleanup, fireEvent, render } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, assert, describe, expect, test, vi } from "vitest";
import DiffCard from "#lib/components/DiffCard.svelte";
import type { FileChange } from "#lib/types.ts";

afterEach(cleanup);

function lineTexts(container: HTMLElement): readonly string[] {
	return Array.from(
		container.querySelectorAll("pre.diff > .line"),
		(line) => line.textContent ?? "",
	);
}

function numbers(line: Element | undefined): readonly string[] {
	return Array.from(
		line?.querySelectorAll(".number") ?? [],
		(cell) => cell.getAttribute("data-number") ?? "",
	);
}

describe("diff card", () => {
	test("no quote buttons without onQuote", async () => {
		const change: FileChange = {
			path: "a.ts",
			kind: "update",
			diff: "@@ -2 +3 @@\n-old\n+new",
			diffOmitted: false,
		};
		const { container, rerender } = render(DiffCard, {
			props: { change, open: true },
		});
		const buttons = () => container.querySelectorAll("button[data-number]");
		expect(buttons()).toHaveLength(0);
		await rerender({ view: "split" });
		expect(buttons()).toHaveLength(0);
		const quotes: string[] = [];
		await rerender({ onQuote: (text: string) => quotes.push(text) });
		expect(buttons()).toHaveLength(2);
	});

	test.each(["unified", "split"] as const)(
		"%s quotes follow the anchor column through edits but not across hunks",
		async (view) => {
			const change: FileChange = {
				path: "a.ts",
				kind: "update",
				diff: "@@ -10,3 +21,3 @@\n keep\n-old\n+new\n tail\n@@ -13 +24 @@\n next",
				diffOmitted: false,
			};
			const quotes: string[] = [];
			const onQuote = (text: string) => quotes.push(text);
			const { container } = render(DiffCard, {
				props: { change, open: true, view, onQuote },
			});
			const insert = () =>
				Array.from(container.querySelectorAll("button")).find(
					(button) => button.textContent === "Quote lines",
				) ?? null;
			function line(n: number) {
				const button = container.querySelector(`button[data-number="${n}"]`);
				assert.isNotNull(button);
				return button;
			}

			for (const [anchor, end, range, body] of [
				[10, null, "10-10 (old)", " keep"],
				[21, null, "21-21 (new)", " keep"],
				[12, 21, "10-12 (old)", " keep\n-old\n tail"],
				[23, 10, "21-23 (new)", " keep\n+new\n tail"],
			] as const) {
				await fireEvent.click(line(anchor));
				if (end !== null) await fireEvent.click(line(end), { shiftKey: true });
				const button = insert();
				assert.isNotNull(button);
				await fireEvent.click(button);
				const quote = quotes.pop();
				expect(quote).toContain(`:${range}\n`);
				expect(quote).toContain(`\n${body}\n`);
			}

			await fireEvent.click(line(12));
			await fireEvent.click(line(13), { shiftKey: true });
			expect(insert()).toBeNull();
		},
	);

	test("shows counts as text and marks lines with ins and del", () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		expect(container.querySelector("summary")?.textContent).toContain("+1 −1");
		expect(container.querySelector("ins")?.textContent).toBe("+new");
		expect(container.querySelector("del")?.textContent).toBe("-old");
		expect(container.querySelector(".hunk")?.textContent).toBe("@@ -1 +1 @@");
	});

	test("says when the server omitted the diff", () => {
		const change: FileChange = {
			path: "big.bin",
			kind: "update",
			diff: "",
			diffOmitted: true,
		};
		const { container } = render(DiffCard, {
			props: { change, open: false },
		});
		expect(container.textContent).toContain("Diff not shown.");
		expect(container.querySelector("pre")).toBeNull();
	});

	test("shows the added count alone when the server sends no deletions", () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "add",
			diff: "@@ -0,0 +1 @@\n+new\n",
			additions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		expect(container.querySelector(".counts")?.textContent).toBe("+1");
	});

	test("shows 24 of 25 diff lines and says that one line is hidden", () => {
		const body = Array.from({ length: 24 }, (_, index) => `+line ${index + 1}`);
		const change: FileChange = {
			path: "long.txt",
			kind: "add",
			diff: `@@ -0,0 +1,24 @@\n${body.join("\n")}\n`,
			additions: 24,
			deletions: 0,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		const rows = lineTexts(container);
		expect(rows).toHaveLength(25);
		expect(rows[0]).toBe("@@ -0,0 +1,24 @@");
		expect(rows[24]).toBe("… 1 more line");
	});

	test("shows old and new numbers from the hunk header beside each sign", () => {
		const change: FileChange = {
			path: "a.go",
			kind: "update",
			diff: "--- a/a.go\n+++ b/a.go\n@@ -8,3 +8,3 @@\n keep\n-old\n+new\n tail\n\\ No newline at end of file\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		const lines = Array.from(container.querySelectorAll("pre.diff > .line"));
		expect(lineTexts(container)).toEqual([
			"--- a/a.go",
			"+++ b/a.go",
			"@@ -8,3 +8,3 @@",
			" keep",
			"-old",
			"+new",
			" tail",
			"\\ No newline at end of file",
		]);
		expect(lines.map(numbers)).toEqual([
			[],
			[],
			[],
			["8", "8"],
			["9", ""],
			["", "9"],
			["10", "10"],
			["", ""],
		]);
		expect(lines[4]?.querySelector(".sign")?.textContent).toBe("-");
		expect(lines[5]?.querySelector("ins .code")?.textContent).toBe("new");
		const diff = container.querySelector("pre.diff") as HTMLElement;
		expect(diff.classList.contains("numbered")).toBe(true);
		expect(diff.style.getPropertyValue("--diff-digits")).toBe("2");
	});

	test("shows no number columns when no hunk header can be read", () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: "@@\n-old\n+new\n",
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		expect(container.querySelector("pre.diff.numbered")).toBeNull();
		expect(container.querySelectorAll(".number")).toHaveLength(0);
		expect(lineTexts(container)).toEqual(["@@", "-old", "+new"]);
	});

	test("renders side-by-side split rows without an inner scroll container", () => {
		const change: FileChange = {
			path: "a.go",
			kind: "update",
			diff: "@@ -4,2 +4,2 @@\n keep\n-old\n+new\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, {
			props: { change, open: true, view: "split" },
		});
		const diff = container.querySelector("pre.diff.split");
		expect(diff).not.toBeNull();
		const splitRows = container.querySelectorAll(".split-row");
		expect(splitRows).toHaveLength(2);
		expect(splitRows[1]?.querySelector("del .code")?.textContent).toBe("old");
		expect(splitRows[1]?.querySelector("ins .code")?.textContent).toBe("new");
		const style = getComputedStyle(diff as Element);
		expect(style.overflowX).toBe("visible");
		expect(style.overflowY).toBe("visible");
	});

	test("defers rendering diff body until disclosure opens", async () => {
		const change: FileChange = {
			path: "lazy.ts",
			kind: "update",
			diff: "@@ -1 +1 @@\n-before\n+after\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, {
			props: { change, open: false },
		});
		const details = container.querySelector("details");
		expect(details?.open).toBe(false);
		expect(container.querySelector("pre.diff")).toBeNull();
		const summary = container.querySelector("summary");
		summary?.click();
		await tick();
		expect(details?.open).toBe(true);
		expect(lineTexts(container)).toEqual(["@@ -1 +1 @@", "-before", "+after"]);
	});

	test.each(["unified", "split"] as const)(
		"%s reveals the zero-based active hunk in place",
		async (view) => {
			const headers = [
				"@@ -10,2 +20,2 @@",
				"@@ -20,2 +30,2 @@",
				"@@ -30,2 +40,2 @@",
			] as const;
			const change: FileChange = {
				path: "a.txt",
				kind: "update",
				diff: "--- a/a.txt\n+++ b/a.txt\n@@ -10,2 +20,2 @@\n context-one\n-old-one\n+new-one\n@@ -20,2 +30,2 @@\n context-two\n-old-two\n+new-two\n@@ -30,2 +40,2 @@\n context-three\n-old-three\n+new-three\n",
				additions: 3,
				deletions: 3,
				diffOmitted: false,
			};
			const { container, rerender } = render(DiffCard, {
				props: { change, open: true, view, activeHunk: 0 },
			});
			const initialHunks = Array.from(
				container.querySelectorAll("[data-hunk]"),
			);
			expect(initialHunks).toHaveLength(3);
			expect(initialHunks.map((hunk) => hunk.textContent)).toEqual(headers);
			expect(initialHunks[0]?.classList.contains("active-hunk")).toBe(true);

			const thirdHunk = initialHunks[2];
			if (thirdHunk === undefined) throw new Error("expected a third hunk");
			const scrollIntoView = vi
				.spyOn(thirdHunk, "scrollIntoView")
				.mockImplementation(() => undefined);

			await rerender({ activeHunk: 2 });
			await tick();
			await tick();
			expect(scrollIntoView).toHaveBeenCalledTimes(1);

			const activeHunks = Array.from(container.querySelectorAll("[data-hunk]"));
			expect(activeHunks).toHaveLength(3);
			expect(activeHunks[2]?.classList.contains("active-hunk")).toBe(true);
			expect(activeHunks[0]?.classList.contains("active-hunk")).toBe(false);

			if (view === "unified") {
				expect(lineTexts(container)).toEqual([
					"--- a/a.txt",
					"+++ b/a.txt",
					"@@ -10,2 +20,2 @@",
					" context-one",
					"-old-one",
					"+new-one",
					"@@ -20,2 +30,2 @@",
					" context-two",
					"-old-two",
					"+new-two",
					"@@ -30,2 +40,2 @@",
					" context-three",
					"-old-three",
					"+new-three",
				]);
				const lines = Array.from(
					container.querySelectorAll("pre.diff > .line"),
				);
				const lastAdded = lines.find(
					(line) => line.textContent === "+new-three",
				);
				assert.isNotNull(lastAdded);
				expect(numbers(lastAdded)).toEqual(["", "41"]);
			} else {
				const wideHeaderTexts = Array.from(
					container.querySelectorAll("[data-hunk]"),
					(hunk) => hunk.textContent ?? "",
				);
				expect(wideHeaderTexts).toEqual(headers);
				expect(container.querySelectorAll(".split-row")).toHaveLength(6);
			}

			await rerender({ activeHunk: 9 });
			await tick();
			expect(container.querySelector('[data-hunk="9"]')).toBeNull();
			expect(scrollIntoView).toHaveBeenCalledTimes(1);
		},
	);

	test("does not scroll to the active hunk on mount", async () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: "--- a/a.txt\n+++ b/a.txt\n@@ -10,2 +20,2 @@\n context-one\n-old-one\n+new-one\n@@ -20,2 +30,2 @@\n context-two\n-old-two\n+new-two\n",
			additions: 2,
			deletions: 2,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, {
			props: { change, open: true, activeHunk: 0 },
		});
		const firstHunk = container.querySelector('[data-hunk="0"]');
		assert.isNotNull(firstHunk);
		const scrollIntoView = vi
			.spyOn(firstHunk, "scrollIntoView")
			.mockImplementation(() => undefined);
		await tick();
		await tick();
		expect(scrollIntoView).not.toHaveBeenCalled();
	});

	test("reveals a non-default active hunk restored on mount and re-reveals on deliberate back and forward changes", async () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: "--- a/a.txt\n+++ b/a.txt\n@@ -10,2 +20,2 @@\n context-one\n-old-one\n+new-one\n@@ -20,2 +30,2 @@\n context-two\n-old-two\n+new-two\n@@ -30,2 +40,2 @@\n context-three\n-old-three\n+new-three\n",
			additions: 3,
			deletions: 3,
			diffOmitted: false,
		};
		const revealed: Element[] = [];
		const scrollIntoViewDescriptor = Object.getOwnPropertyDescriptor(
			Element.prototype,
			"scrollIntoView",
		);
		Object.defineProperty(Element.prototype, "scrollIntoView", {
			configurable: true,
			value: function (this: Element) {
				revealed.push(this);
			},
		});
		try {
			const { container, rerender } = render(DiffCard, {
				props: { change, open: true, activeHunk: 1 },
			});
			await tick();
			await tick();
			const secondHunk = container.querySelector('[data-hunk="1"]');
			assert.isNotNull(secondHunk);
			expect(revealed).toHaveLength(1);
			expect(revealed[0]).toBe(secondHunk);
			expect(secondHunk.classList.contains("active-hunk")).toBe(true);

			await rerender({ activeHunk: 0 });
			await tick();
			await tick();
			const firstHunk = container.querySelector('[data-hunk="0"]');
			assert.isNotNull(firstHunk);
			expect(revealed).toHaveLength(2);
			expect(revealed[1]).toBe(firstHunk);
			expect(firstHunk.classList.contains("active-hunk")).toBe(true);

			await rerender({ activeHunk: 1 });
			await tick();
			await tick();
			const restoredSecondHunk = container.querySelector('[data-hunk="1"]');
			assert.isNotNull(restoredSecondHunk);
			expect(revealed).toHaveLength(3);
			expect(revealed[2]).toBe(restoredSecondHunk);
			expect(restoredSecondHunk.classList.contains("active-hunk")).toBe(true);
		} finally {
			if (scrollIntoViewDescriptor) {
				Object.defineProperty(
					Element.prototype,
					"scrollIntoView",
					scrollIntoViewDescriptor,
				);
			} else {
				Reflect.deleteProperty(Element.prototype, "scrollIntoView");
			}
		}
	});

	test("Copy patch writes the exact projected diff and shows Patch copied without counts", async () => {
		const projectedDiff = "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n";
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: projectedDiff,
			diffOmitted: false,
		};
		const writeText = vi.fn().mockResolvedValue(undefined);
		const clipboardDescriptor = Object.getOwnPropertyDescriptor(
			navigator,
			"clipboard",
		);
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText },
		});
		try {
			const { container, rerender } = render(DiffCard, {
				props: { change, open: true },
			});
			expect(container.querySelector(".counts")).toBeNull();
			expect(container.querySelector(".counts-unavailable")?.textContent).toBe(
				"Counts unavailable",
			);
			const button = Array.from(container.querySelectorAll("button")).find(
				(candidate) => candidate.textContent?.includes("Copy patch"),
			);
			if (button === undefined) throw new Error("expected a Copy patch button");
			await fireEvent.click(button);
			await tick();
			expect(writeText).toHaveBeenCalledTimes(1);
			expect(writeText).toHaveBeenCalledWith(projectedDiff);
			expect(container.textContent).toContain("Patch copied");
			await rerender({
				change: {
					...change,
					diff: projectedDiff.replace("+new", "+newer"),
				},
			});
			expect(container.textContent).toContain("+newer");
			expect(container.textContent).not.toContain("Patch copied");
		} finally {
			if (clipboardDescriptor) {
				Object.defineProperty(navigator, "clipboard", clipboardDescriptor);
			} else {
				Reflect.deleteProperty(navigator, "clipboard");
			}
		}
	});

	test("Copy patch offers manual copy when clipboard is unavailable", async () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: "@@ -1 +1 @@\n-old\n+new\n",
			diffOmitted: false,
		};
		const clipboardDescriptor = Object.getOwnPropertyDescriptor(
			navigator,
			"clipboard",
		);
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: undefined,
		});
		try {
			const { container, rerender } = render(DiffCard, {
				props: { change, open: true },
			});
			const button = Array.from(container.querySelectorAll("button")).find(
				(candidate) => candidate.textContent?.includes("Copy patch"),
			);
			if (button === undefined) throw new Error("expected a Copy patch button");
			await fireEvent.click(button);
			await tick();
			expect(container.textContent).toMatch(/manual/i);
			expect(container.textContent).not.toContain("Patch copied");
			await rerender({
				change: {
					...change,
					diff: "@@ -1 +1 @@\n-new\n+newer\n",
				},
			});
			expect(container.textContent).not.toMatch(/manual/i);
		} finally {
			if (clipboardDescriptor) {
				Object.defineProperty(navigator, "clipboard", clipboardDescriptor);
			} else {
				Reflect.deleteProperty(navigator, "clipboard");
			}
		}
	});

	test("long unbroken unified added line wraps anywhere with pre-wrap", () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: `@@ -0,0 +1 @@\n+${"x".repeat(240)}\n`,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, {
			props: { change, open: true, view: "unified" },
		});
		const diff = container.querySelector("pre.diff");
		assert.isNotNull(diff);
		const code = container.querySelector("ins .code");
		assert.isNotNull(code);
		expect(getComputedStyle(code).overflowWrap).toBe("anywhere");
		expect(getComputedStyle(diff).whiteSpace).toBe("pre-wrap");
	});
});
