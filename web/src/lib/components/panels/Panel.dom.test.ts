import { cleanup, render, screen } from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { createRawSnippet, tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import Panel from "#lib/components/panels/Panel.svelte";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

function bodyWith(html: string) {
	return createRawSnippet(() => ({ render: () => html }));
}

describe("panel focus", () => {
	test.each([
		["an input", '<input id="first" type="text">'],
		["a select", '<select id="first"><option>a</option></select>'],
		["a textarea", '<textarea id="first"></textarea>'],
		["a summary", '<details><summary id="first">More</summary></details>'],
		["an element with a tabindex", '<div id="first" tabindex="0">Item</div>'],
	])("focuses %s, the first focusable control in the body", async (_, html) => {
		const user = userEvent.setup();
		render(Panel, {
			props: {
				title: "Full text",
				open: true,
				onClose: vi.fn(),
				children: bodyWith(
					`<div>${html}<button type="button">Later</button></div>`,
				),
			},
		});
		await tick();
		expect(document.activeElement?.id).toBe("first");
		await user.tab();
		expect(document.activeElement).toBe(
			screen.getByRole("button", { name: "Later" }),
		);
	});
});

describe("panel close", () => {
	function field(): HTMLTextAreaElement {
		const prompt = document.createElement("textarea");
		prompt.id = "prompt";
		document.body.append(prompt);
		return prompt;
	}

	function transcript(): HTMLElement {
		const region = document.createElement("section");
		region.id = "transcript";
		region.tabIndex = -1;
		document.body.append(region);
		return region;
	}

	async function closed(opener: HTMLElement | null): Promise<void> {
		opener?.focus();
		const view = render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		expect(document.querySelector("dialog[open]")).not.toBeNull();
		await view.rerender({ open: false });
		await tick();
		expect(document.querySelector("dialog[open]")).toBeNull();
	}

	test("returns focus to a connected, enabled opener", async () => {
		const prompt = field();
		const opener = document.createElement("button");
		document.body.append(opener);
		await closed(opener);
		expect(document.activeElement).toBe(opener);
		expect(document.activeElement).not.toBe(prompt);
	});

	test("hands focus to the message field when the page body opened it", async () => {
		const prompt = field();
		(document.activeElement as HTMLElement | null)?.blur();
		expect(document.activeElement).toBe(document.body);
		await closed(null);
		expect(document.activeElement).toBe(prompt);
	});

	test("hands focus to the message field when the opener left the page", async () => {
		const prompt = field();
		const opener = document.createElement("button");
		document.body.append(opener);
		opener.focus();
		const view = render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		opener.remove();
		await view.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(prompt);
	});

	test("hands focus to the message field when the opener is disabled", async () => {
		const prompt = field();
		const opener = document.createElement("button");
		document.body.append(opener);
		opener.focus();
		const view = render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		opener.disabled = true;
		await view.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(prompt);
	});

	test("hands focus to the transcript when the message field is disabled", async () => {
		const prompt = field();
		prompt.disabled = true;
		const region = transcript();
		(document.activeElement as HTMLElement | null)?.blur();
		await closed(null);
		expect(document.activeElement).toBe(region);
		expect(document.activeElement).not.toBe(prompt);
	});

	test("focuses the transcript without scrolling to it", async () => {
		const prompt = field();
		prompt.disabled = true;
		const region = transcript();
		const focus = vi.spyOn(region, "focus");
		(document.activeElement as HTMLElement | null)?.blur();
		await closed(null);
		expect(focus).toHaveBeenCalledWith({ preventScroll: true });
	});

	test("hands focus to the transcript when the message field is inert", async () => {
		const prompt = field();
		prompt.setAttribute("inert", "");
		const region = transcript();
		(document.activeElement as HTMLElement | null)?.blur();
		await closed(null);
		expect(document.activeElement).toBe(region);
		expect(document.activeElement).not.toBe(prompt);
	});

	test("restores the opener field's exact selection without scrolling", async () => {
		const opener = document.createElement("textarea");
		opener.value = "hello world";
		document.body.append(opener);
		opener.focus();
		opener.setSelectionRange(2, 5);
		const direction = opener.selectionDirection;
		const setSelectionRange = vi.spyOn(opener, "setSelectionRange");
		const view = render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		await view.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(opener);
		expect(setSelectionRange).toHaveBeenCalledWith(2, 5, direction);
		expect(opener.selectionStart).toBe(2);
		expect(opener.selectionEnd).toBe(5);
	});

	test("closing a nested panel returns to its parent opener without moving the parent scroll or field selection direction", async () => {
		render(Panel, {
			props: {
				title: "Parent",
				open: true,
				onClose: vi.fn(),
				children: bodyWith(
					'<div><textarea id="parent-field">hello world</textarea><button id="parent-opener" type="button">Parent opener</button></div>',
				),
			},
		});
		await tick();
		const parentField = screen.getByRole("textbox") as HTMLTextAreaElement;
		const parentOpener = screen.getByRole("button", {
			name: "Parent opener",
		});
		parentField.setSelectionRange(2, 5, "backward");
		parentOpener.focus();
		const direction = parentField.selectionDirection;
		expect(direction).toBe("backward");
		const parentBody = document.querySelector<HTMLElement>(
			".panel-body",
		) as HTMLElement;
		parentBody.scrollTop = 37;
		const child = render(Panel, {
			props: {
				title: "Child",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Inside child</button>'),
			},
		});
		await tick();
		await child.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(parentOpener);
		expect(parentBody.scrollTop).toBe(37);
		expect(parentField.selectionStart).toBe(2);
		expect(parentField.selectionEnd).toBe(5);
		expect(parentField.selectionDirection).toBe(direction);
		expect(document.querySelectorAll("dialog[open]")).toHaveLength(1);
	});

	test("rejects an opener that became inert while open", async () => {
		const prompt = field();
		const opener = document.createElement("button");
		document.body.append(opener);
		opener.focus();
		const view = render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		opener.setAttribute("inert", "");
		await view.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(prompt);
	});

	test("rejects an opener inside a closed dialog", async () => {
		const prompt = field();
		const first = render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose: vi.fn(),
				children: bodyWith(
					'<button id="closed-opener" type="button">Closed opener</button>',
				),
			},
		});
		await tick();
		await first.rerender({ open: false });
		await tick();
		const closedOpener = document.getElementById(
			"closed-opener",
		) as HTMLButtonElement;
		closedOpener.focus();
		const second = render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		await second.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(prompt);
		expect(document.activeElement).not.toBe(closedOpener);
	});

	test("does not steal focus from another live dialog when the opener is covered by it", async () => {
		const prompt = field();
		const opener = document.createElement("button");
		document.body.append(opener);
		opener.focus();
		const first = render(Panel, {
			props: {
				title: "First",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">First inside</button>'),
			},
		});
		await tick();
		render(Panel, {
			props: {
				title: "Second",
				open: true,
				onClose: vi.fn(),
				children: bodyWith('<button type="button">Second inside</button>'),
			},
		});
		await tick();
		const secondDialog = Array.from(
			document.querySelectorAll("dialog[open]"),
		).find((dialog) =>
			dialog.textContent.includes("Second inside"),
		) as HTMLDialogElement;
		await first.rerender({ open: false });
		await tick();
		expect(secondDialog.contains(document.activeElement)).toBe(true);
		expect(document.activeElement).not.toBe(opener);
		expect(document.activeElement).not.toBe(prompt);
		expect(secondDialog.hasAttribute("open")).toBe(true);
	});

	test("a removed composing field releases the sheet for native cancel", async () => {
		const onClose = vi.fn();
		render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose,
				children: bodyWith('<div><input type="text"></div>'),
			},
		});
		const field = screen.getByRole("textbox");
		field.dispatchEvent(new Event("compositionstart", { bubbles: true }));
		field.remove();
		await tick();
		screen
			.getByRole("dialog")
			.dispatchEvent(new Event("cancel", { cancelable: true }));
		expect(onClose).toHaveBeenCalledOnce();
	});

	test("holds native cancel while an IME Escape is held, then closes on cancel after keyup", async () => {
		const onClose = vi.fn();
		render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose,
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		const dialog = document.querySelector<HTMLDialogElement>(
			"dialog[open]",
		) as HTMLDialogElement;
		const target = document.activeElement ?? dialog;
		target.dispatchEvent(
			new KeyboardEvent("keydown", {
				key: "Escape",
				isComposing: true,
				bubbles: true,
				cancelable: true,
			}),
		);
		const cancel = new Event("cancel", { cancelable: true });
		dialog.dispatchEvent(cancel);
		expect(onClose).not.toHaveBeenCalled();
		expect(cancel.defaultPrevented).toBe(true);
		target.dispatchEvent(
			new KeyboardEvent("keyup", {
				key: "Escape",
				bubbles: true,
				cancelable: true,
			}),
		);
		dialog.dispatchEvent(new Event("cancel", { cancelable: true }));
		expect(onClose).toHaveBeenCalledTimes(1);
	});

	test("ignores a repeating Escape keydown", async () => {
		const onClose = vi.fn();
		render(Panel, {
			props: {
				title: "Keys",
				open: true,
				onClose,
				children: bodyWith('<button type="button">Inside</button>'),
			},
		});
		await tick();
		const dialog = document.querySelector<HTMLDialogElement>(
			"dialog[open]",
		) as HTMLDialogElement;
		const target = document.activeElement ?? dialog;
		target.dispatchEvent(
			new KeyboardEvent("keydown", {
				key: "Escape",
				repeat: true,
				bubbles: true,
				cancelable: true,
			}),
		);
		expect(onClose).not.toHaveBeenCalled();
		target.dispatchEvent(
			new KeyboardEvent("keydown", {
				key: "Escape",
				bubbles: true,
				cancelable: true,
			}),
		);
		expect(onClose).toHaveBeenCalledTimes(1);
	});
});
