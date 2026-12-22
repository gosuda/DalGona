import { cleanup, render } from "@testing-library/svelte";
import { afterEach, expect, it } from "vitest";
import KeywordText from "./KeywordText.svelte";

afterEach(cleanup);

it("counts leading U+FEFF as content when highlighting a keyword by byte range", () => {
	const text = "\uFEFFplease ultrathink";
	const { container } = render(KeywordText, {
		props: {
			text,
			matches: [{ word: "ultrathink", byteRange: { start: 10, end: 20 } }],
		},
	});
	expect(container.textContent).toBe(text);
	expect(container.querySelector("mark")?.textContent).toBe("ultrathink");
});
