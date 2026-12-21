import {
	cleanup,
	fireEvent,
	type RenderResult,
	render,
	screen,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import BtwDrawer from "#lib/components/panels/BtwDrawer.svelte";
import { Session } from "#lib/session.svelte.ts";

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
	return session;
}

interface Box {
	readonly left: number;
	readonly top: number;
	readonly right: number;
	readonly bottom: number;
}

const DRAWER: Box = { left: 600, top: 300, right: 1000, bottom: 700 };

type DrawerView = RenderResult<typeof BtwDrawer>;

function stubRect(element: HTMLElement, box: Box): void {
	Object.defineProperty(element, "getBoundingClientRect", {
		configurable: true,
		value: () => ({
			...box,
			x: box.left,
			y: box.top,
			width: box.right - box.left,
			height: box.bottom - box.top,
			toJSON: () => ({}),
		}),
	});
}

function externalButton(label: string): HTMLButtonElement {
	const button = document.createElement("button");
	button.type = "button";
	button.textContent = label;
	document.body.append(button);
	return button;
}

async function syncFromSession(
	view: DrawerView,
	session: Session,
): Promise<void> {
	await view.rerender({ session, open: session.panel === "btw" });
	await tick();
}

async function renderDrawer(session: Session) {
	const view = render(BtwDrawer, { props: { session, open: false } });
	await tick();
	const dialog = view.container.querySelector("dialog");
	if (dialog === null) throw new Error("btw dialog missing");
	stubRect(dialog, DRAWER);
	return { view, dialog };
}

async function openDrawer(
	view: DrawerView,
	session: Session,
	dialog: HTMLDialogElement,
): Promise<void> {
	session.openPanel("btw");
	await syncFromSession(view, session);
	stubRect(dialog, DRAWER);
	expect(session.panel).toBe("btw");
	expect(dialog.open).toBe(true);
}

function dispatchEscapeKey(
	target: EventTarget,
	type: "keydown" | "keyup",
	isComposing: boolean,
): void {
	target.dispatchEvent(
		new KeyboardEvent(type, {
			key: "Escape",
			code: "Escape",
			isComposing,
			bubbles: true,
			cancelable: true,
		}),
	);
}

function dispatchEscape(target: EventTarget, type: "keydown" | "keyup"): void {
	dispatchEscapeKey(target, type, false);
}

function dispatchComposingEscape(target: EventTarget): void {
	dispatchEscapeKey(target, "keydown", true);
}

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

describe("BtwDrawer covered keyboard focus", () => {
	test("closes when an external keyboard target overlaps the drawer by any positive area on any edge", async () => {
		const session = fakeSession();
		const { view, dialog } = await renderDrawer(session);
		const placements: readonly Box[] = [
			{ left: 950, top: 400, right: 1100, bottom: 500 },
			{ left: 500, top: 400, right: 650, bottom: 500 },
			{ left: 700, top: 250, right: 800, bottom: 350 },
			{ left: 700, top: 650, right: 800, bottom: 750 },
			{ left: 700, top: 400, right: 800, bottom: 500 },
			{ left: 500, top: 200, right: 1100, bottom: 800 },
		];
		for (const [index, box] of placements.entries()) {
			const target = externalButton(`Elsewhere ${index}`);
			stubRect(target, box);
			await openDrawer(view, session, dialog);
			target.focus();
			expect(document.activeElement).toBe(target);
			expect(session.panel).toBeNull();
			await syncFromSession(view, session);
			expect(dialog.open).toBe(false);
			expect(document.activeElement).toBe(target);
		}
	});

	test("keeps the drawer open when an external target only touches or misses its rect", async () => {
		const session = fakeSession();
		const { view, dialog } = await renderDrawer(session);
		await openDrawer(view, session, dialog);
		const placements: readonly Box[] = [
			{ left: 400, top: 400, right: 600, bottom: 500 },
			{ left: 1000, top: 400, right: 1200, bottom: 500 },
			{ left: 700, top: 100, right: 900, bottom: 300 },
			{ left: 700, top: 700, right: 900, bottom: 900 },
			{ left: 1050, top: 750, right: 1200, bottom: 900 },
		];
		for (const [index, box] of placements.entries()) {
			const target = externalButton(`Clear ${index}`);
			stubRect(target, box);
			target.focus();
			expect(document.activeElement).toBe(target);
			expect(session.panel).toBe("btw");
			expect(dialog.open).toBe(true);
		}
	});

	test("does not close for focus inside another modal dialog overlapping its rect", async () => {
		const session = fakeSession();
		const { view, dialog } = await renderDrawer(session);
		await openDrawer(view, session, dialog);
		const modal = document.createElement("dialog");
		const inside = document.createElement("button");
		inside.type = "button";
		inside.textContent = "Modal action";
		modal.append(inside);
		document.body.append(modal);
		modal.showModal();
		stubRect(inside, { left: 950, top: 400, right: 1100, bottom: 500 });
		inside.focus();
		expect(document.activeElement).toBe(inside);
		expect(session.panel).toBe("btw");
		expect(dialog.open).toBe(true);
		modal.close();
	});

	test("ignores Escape during composition and closes on Escape after composition ends", async () => {
		const session = fakeSession();
		const { view, dialog } = await renderDrawer(session);
		const opener = externalButton("Open side question");
		opener.focus();
		await openDrawer(view, session, dialog);
		const field = screen.getByLabelText("Side question");
		expect(document.activeElement).toBe(field);
		field.dispatchEvent(new Event("compositionstart", { bubbles: true }));
		dispatchEscape(field, "keydown");
		expect(session.panel).toBe("btw");
		expect(dialog.open).toBe(true);
		expect(document.activeElement).toBe(field);
		field.dispatchEvent(new Event("compositionend", { bubbles: true }));
		dispatchEscape(field, "keyup");
		expect(session.panel).toBe("btw");
		expect(dialog.open).toBe(true);
		dispatchEscape(field, "keydown");
		expect(session.panel).toBeNull();
		await syncFromSession(view, session);
		expect(dialog.open).toBe(false);
		expect(document.activeElement).toBe(opener);
	});

	test("an IME-held Escape blocks dialog cancel until keyup, then Escape closes", async () => {
		const session = fakeSession();
		const { view, dialog } = await renderDrawer(session);
		const opener = externalButton("Open side question");
		opener.focus();
		await openDrawer(view, session, dialog);
		const field = screen.getByLabelText("Side question");
		expect(document.activeElement).toBe(field);
		dispatchComposingEscape(field);
		expect(session.panel).toBe("btw");
		expect(dialog.open).toBe(true);
		expect(document.activeElement).toBe(field);
		const cancel = new Event("cancel", { cancelable: true });
		dialog.dispatchEvent(cancel);
		expect(cancel.defaultPrevented).toBe(true);
		expect(session.panel).toBe("btw");
		expect(dialog.open).toBe(true);
		expect(document.activeElement).toBe(field);
		dispatchEscape(field, "keyup");
		expect(session.panel).toBe("btw");
		expect(dialog.open).toBe(true);
		expect(document.activeElement).toBe(field);
		dispatchEscape(field, "keydown");
		expect(session.panel).toBeNull();
		await syncFromSession(view, session);
		expect(dialog.open).toBe(false);
		expect(document.activeElement).toBe(opener);
	});

	test("restores the exact opener when closed from inside the drawer", async () => {
		const session = fakeSession();
		const { view, dialog } = await renderDrawer(session);
		const opener = externalButton("Open side question");
		opener.focus();
		expect(document.activeElement).toBe(opener);
		await openDrawer(view, session, dialog);
		const field = screen.getByLabelText("Side question");
		expect(document.activeElement).toBe(field);
		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(session.panel).toBeNull();
		await syncFromSession(view, session);
		expect(dialog.open).toBe(false);
		expect(document.activeElement).toBe(opener);
	});

	test("does not steal focus from an external target when the drawer closes for another reason", async () => {
		const session = fakeSession();
		const { view, dialog } = await renderDrawer(session);
		const opener = externalButton("Original opener");
		opener.focus();
		await openDrawer(view, session, dialog);
		const elsewhere = externalButton("Elsewhere");
		stubRect(elsewhere, { left: 1050, top: 400, right: 1200, bottom: 500 });
		elsewhere.focus();
		expect(document.activeElement).toBe(elsewhere);
		expect(session.panel).toBe("btw");
		expect(dialog.open).toBe(true);
		session.closePanel();
		expect(session.panel).toBeNull();
		await syncFromSession(view, session);
		expect(dialog.open).toBe(false);
		expect(document.activeElement).toBe(elsewhere);
	});

	test("falls back to the message field when opened without a focusable opener", async () => {
		const session = fakeSession();
		const prompt = document.createElement("input");
		prompt.id = "prompt";
		prompt.type = "text";
		document.body.append(prompt);
		const { view, dialog } = await renderDrawer(session);
		await openDrawer(view, session, dialog);
		const field = screen.getByLabelText("Side question");
		expect(document.activeElement).toBe(field);
		dispatchEscape(field, "keydown");
		expect(session.panel).toBeNull();
		await syncFromSession(view, session);
		expect(dialog.open).toBe(false);
		expect(document.activeElement).toBe(prompt);
	});
});

describe("BtwDrawer pending answer", () => {
	test("keeps text typed while an answer is pending and clears the asked question", async () => {
		const session = fakeSession();
		const reply = Promise.withResolvers<{ answer: string }>();
		vi.spyOn(session, "askBtw").mockReturnValue(reply.promise);
		const { view, dialog } = await renderDrawer(session);
		await openDrawer(view, session, dialog);
		const field = screen.getByLabelText<HTMLInputElement>("Side question");
		await fireEvent.input(field, { target: { value: "first question" } });
		await fireEvent.click(screen.getByRole("button", { name: "Ask" }));
		await fireEvent.input(field, { target: { value: "follow-up draft" } });
		reply.resolve({ answer: "first answer" });
		expect(await screen.findByText("first answer")).toBeTruthy();
		expect(field.value).toBe("follow-up draft");

		const second = Promise.withResolvers<{ answer: string }>();
		vi.spyOn(session, "askBtw").mockReturnValue(second.promise);
		await fireEvent.click(screen.getByRole("button", { name: "Ask" }));
		second.resolve({ answer: "second answer" });
		expect(await screen.findByText("second answer")).toBeTruthy();
		expect(field.value).toBe("");
	});
});
