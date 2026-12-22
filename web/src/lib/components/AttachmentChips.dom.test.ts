import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import AttachmentChips from "#lib/components/AttachmentChips.svelte";
import CompletionList from "#lib/components/CompletionList.svelte";

afterEach(cleanup);

function escapesIn(element: Element | null | undefined): readonly string[] {
	return [...(element?.querySelectorAll(".escape") ?? [])].map(
		(marker) => marker.getAttribute("data-escape") ?? "",
	);
}

function chipWith(text: string): HTMLElement {
	const chip = [...document.querySelectorAll<HTMLElement>(".chip")].find(
		(element) => element.textContent?.includes(text) === true,
	);
	if (chip === undefined) {
		throw new Error(`no chip containing ${JSON.stringify(text)}`);
	}
	return chip;
}

describe("display escapes in chips and completions", () => {
	test("a paste chip and an image name show control escapes and keep their source text", async () => {
		const pasted = "red \x1b[31m\u202eevil\n\tnext \u{1F469}\u200d\u{1F4BB}";
		const name = "photo\u202egnp.exe";
		render(AttachmentChips, {
			props: {
				chips: [
					{ kind: "paste", id: 1, text: pasted, lines: 2 },
					{
						kind: "image",
						id: 2,
						name,
						mime: "image/png",
						size: 10,
						dataUrl: "data:image/png;base64,",
					},
				],
				onRemove: vi.fn(),
			},
		});
		await fireEvent.click(screen.getByRole("button", { name: "Show" }));
		const shown = document.querySelector(".chips pre");
		expect(shown?.textContent).toBe(pasted);
		expect(escapesIn(shown)).toEqual(["U+001B", "U+202E"]);
		const image = [...document.querySelectorAll(".chip .label")].find(
			(label) => label.textContent?.includes(name) === true,
		);
		expect(image?.textContent).toBe(`Image · ${name} · 10 B`);
		expect(escapesIn(image)).toEqual(["U+202E"]);
	});

	test("file completions show control escapes in names and paths", () => {
		render(CompletionList, {
			props: {
				id: "files",
				label: "Files",
				active: 0,
				items: [
					{
						id: "src/a\u202eb.ts",
						primary: "a\u202eb.ts",
						secondary: "src/a\u202eb.ts",
					},
				],
			},
		});
		const option = screen.getByRole("option");
		expect(option.querySelector(".primary")?.textContent).toBe("a\u202eb.ts");
		expect(option.querySelector(".secondary")?.textContent).toBe(
			"src/a\u202eb.ts",
		);
		expect(escapesIn(option)).toEqual(["U+202E", "U+202E"]);
	});
});

describe("compact surfaces keep attached work reachable", () => {
	test("long image names and reordered chips keep every action and remove by exact id", async () => {
		const onRemove = vi.fn();
		const name = `/${"segment-".repeat(24)}photo.png`;
		const pasted = "p".repeat(160);
		render(AttachmentChips, {
			props: {
				chips: [
					{
						kind: "image",
						id: 31,
						name,
						mime: "image/png",
						size: 2621440,
						dataUrl: "data:image/png;base64,",
					},
					{ kind: "shell", id: 12, n: 2, text: "out", exitCode: 3, lines: 40 },
					{ kind: "paste", id: 47, text: pasted, lines: 1 },
				],
				onRemove,
			},
		});
		expect(screen.getAllByRole("button", { name: /remove/i })).toHaveLength(3);
		const imageLabel = [...document.querySelectorAll(".chip .label")].find(
			(label) => label.textContent?.includes(name) === true,
		);
		expect(imageLabel?.textContent).toBe(`Image · ${name} · 2.5 MB`);
		const shellChip = chipWith("[Shell #2 exit 3, 40 lines]");
		expect(shellChip.querySelector(".label")?.textContent).toBe(
			"[Shell #2 exit 3, 40 lines]",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Show" }));
		expect(document.querySelector(".chips pre")?.textContent).toBe(pasted);
		expect(screen.getByRole("button", { name: "Hide" })).toBeTruthy();
		await fireEvent.click(screen.getByRole("button", { name: "Hide" }));
		expect(document.querySelector(".chips pre")).toBeNull();
		const imageChip = chipWith(name);
		await fireEvent.click(
			within(imageChip).getByRole("button", { name: /remove/i }),
		);
		expect(onRemove).toHaveBeenCalledTimes(1);
		expect(onRemove).toHaveBeenCalledWith(31);
		await fireEvent.click(
			within(chipWith("Pasted text")).getByRole("button", { name: /remove/i }),
		);
		expect(onRemove).toHaveBeenCalledTimes(2);
		expect(onRemove).toHaveBeenLastCalledWith(47);
	});
});
