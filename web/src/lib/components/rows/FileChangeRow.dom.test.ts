import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import FileChangeRow from "#lib/components/rows/FileChangeRow.svelte";
import ToolCard from "#lib/components/rows/ToolCard.svelte";
import type { FileChange, TranscriptItem } from "#lib/types.ts";
import { parseNotification } from "#lib/validation.ts";
import { presentRow } from "#lib/verbosity.ts";

afterEach(cleanup);

describe("file change row", () => {
	const declined = {
		id: "edit",
		type: "fileChange",
		status: "declined",
		changes: [],
		arguments: { paths: ["notes.md", "next.md"] },
		aggregatedOutput: "declined by decider judge: outside scope",
	};

	function completion(item: object) {
		return parseNotification({
			method: "item/completed",
			params: { threadId: "thread", turnId: "turn", completedAtMs: 1, item },
		});
	}

	test("a declined edit keeps every proposed target and reason without a diff", async () => {
		const notice = completion(declined);
		if (notice?.type !== "itemCompleted") throw new Error("missing completion");
		const { container } = render(ToolCard, {
			props: { item: notice.item, running: false, awaiting: new Set<string>() },
		});
		expect(container.textContent).toContain("Declined");
		expect(container.textContent).not.toContain("next.md");
		await fireEvent.click(
			screen.getByRole("button", {
				expanded: false,
				name: /Edit.*notes.md.*Declined/u,
			}),
		);
		expect(container.textContent).toContain("notes.md, next.md");
		expect(container.textContent).toContain(declined.aggregatedOutput);
		expect(container.querySelector("details")).toBeNull();
	});

	test.each([
		{ arguments: "patch" },
		{ arguments: { paths: ["notes.md", 42] } },
		{ aggregatedOutput: { text: "reason" } },
	])("rejects malformed decline details %o", (invalid) => {
		expect(() => completion({ ...declined, ...invalid })).toThrow();
	});

	test("Copy patch preserves joiners and whitespace while review escapes invisible characters", async () => {
		const diff = "@@ -0,0 +1 @@\n+\t👩\u200d💻  \n";
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue(undefined);
		try {
			const { container } = render(FileChangeRow, {
				props: {
					item: {
						id: "joined",
						kind: "fileChange",
						status: "completed",
						review: null,
						changes: [
							{ path: "a\u200b.md", kind: "add", diff, diffOmitted: false },
						],
					},
				},
			});
			expect(container.textContent).toContain("a<U+200B>.md");
			expect(container.textContent).toContain("👩<U+200D>💻");
			expect(container.textContent).not.toMatch(/[\u200b\u200d]/u);
			await fireEvent.click(screen.getByRole("button", { name: "Copy patch" }));
			expect(writeText).toHaveBeenCalledWith(diff);
			expect(screen.getByRole("status").textContent).toBe("Patch copied");
		} finally {
			writeText.mockRestore();
		}
	});

	test("expanding a long file reveals all lines without a second toggle", async () => {
		const body = Array.from({ length: 80 }, (_, index) => `+line ${index + 1}`);
		const change: FileChange = {
			path: "long.txt",
			kind: "add",
			diff: `@@ -0,0 +1,80 @@\n${body.join("\n")}\n`,
			additions: 80,
			deletions: 0,
			diffOmitted: false,
		};
		const item: TranscriptItem = {
			id: "f1",
			kind: "fileChange",
			changes: [change],
			status: "completed",
			review: null,
		};
		const { container } = render(ToolCard, {
			props: {
				item,
				running: false,
				awaiting: new Set<string>(),
				presentation: presentRow(item, "medium", false),
			},
		});
		expect(container.querySelector("pre.diff")).toBeNull();
		await fireEvent.click(
			screen.getByRole("button", { expanded: false, name: /Edit.*long.txt/u }),
		);
		const rows = Array.from(
			container.querySelectorAll("pre.diff > .line"),
			(line) => line.textContent ?? "",
		);
		expect(rows).toEqual(["@@ -0,0 +1,80 @@", ...body]);
	});
});
