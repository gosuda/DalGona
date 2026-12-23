import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, onTestFinished, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import ApprovalCard from "#lib/components/ApprovalCard.svelte";
import { restoreFocus } from "#lib/focus.ts";
import type { RpcPort } from "#lib/session.svelte.ts";
import { Session } from "#lib/session.svelte.ts";
import type { ApprovalRequest } from "#lib/types.ts";

type Width = 768 | 1280;
type Way = "Escape" | "Close" | "shortcut";

function pendingPort(): RpcPort {
	return {
		call: () => Promise.reject(new Error("no call in this test")),
		notify: (): void => undefined,
		respond: (): boolean => true,
		open: () => new Promise<void>(() => undefined),
		close: (): void => undefined,
	};
}

function renderAt(width: Width): Session {
	window.innerWidth = width;
	vi.stubGlobal("matchMedia", (media: string) => ({
		media,
		matches: width === 768 && /max-width: (52|70)rem/.test(media),
		addEventListener: () => undefined,
		removeEventListener: () => undefined,
	}));
	const session = new Session(() => pendingPort());
	session.start({
		hash: "#token=abc",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	session.connection = "connected";
	session.activeThreadId = "thread-1";
	render(App, { props: { session } });
	return session;
}

function element(id: string): HTMLElement {
	const found = document.getElementById(id);
	if (found === null) throw new Error(`no #${id}`);
	return found;
}

function closeMenu(): void {
	for (const control of element("thread-actions").querySelectorAll("button")) {
		vi.spyOn(control, "focus").mockImplementation(() => undefined);
	}
}

async function chooseFromMore(user: UserEvent, name: string): Promise<void> {
	await user.click(
		within(element("thread-actions")).getByRole("button", { name }),
	);
	closeMenu();
}

async function dismiss(
	user: UserEvent,
	way: Way,
	shortcut: string,
): Promise<void> {
	const open = document.querySelector<HTMLDialogElement>("dialog[open]");
	if (open === null) throw new Error("no open dialog");
	if (way === "Close") {
		await user.click(within(open).getByRole("button", { name: "Close" }));
	} else {
		await user.keyboard(way === "Escape" ? "{Escape}" : shortcut);
	}
	expect(open.hasAttribute("open")).toBe(false);
}

const escapeKey = "{Escape}";

function approval(): ApprovalRequest {
	return {
		id: "req-1",
		method: "item/commandExecution/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "item-1",
		title: "Run command",
		detail: "ls",
		reason: null,
	};
}

async function typeInMessageBox(text: string): Promise<HTMLElement> {
	const prompt = element("prompt");
	prompt.focus();
	await fireEvent.input(prompt, { target: { value: text } });
	return prompt;
}

function cardHeading(): HTMLElement {
	const heading = document.getElementById("request-title");
	if (heading === null) throw new Error("no approval card");
	return heading;
}

const dialogs = [
	{ trigger: "Commands", shortcut: "{Control>}k{/Control}" },
	{ trigger: "Settings", shortcut: "{Control>},{/Control}" },
] as const;

const closings = dialogs.flatMap(({ trigger, shortcut }) =>
	(["Escape", "Close", "shortcut"] as const).map(
		(way) => [trigger, way, shortcut] as const,
	),
);

afterEach(() => {
	cleanup();
	localStorage.clear();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	window.innerWidth = 1024;
});

describe("focus after a layer closes", () => {
	test.each(closings)(
		"More → %s at 768px returns focus to More on %s",
		async (trigger, way, shortcut) => {
			const session = renderAt(768);
			const user = userEvent.setup();
			const more = screen.getByRole("button", { name: "More" });
			await chooseFromMore(user, trigger);

			await dismiss(user, way, shortcut);

			expect(document.activeElement).toBe(more);
			session.stop();
		},
	);

	test.each(closings)(
		"%s at 1280px returns focus to its own trigger on %s",
		async (trigger, way, shortcut) => {
			const session = renderAt(1280);
			const user = userEvent.setup();
			const opener = screen.getByRole("button", { name: trigger });
			await user.click(opener);

			await dismiss(user, way, shortcut);

			expect(document.activeElement).toBe(opener);
			session.stop();
		},
	);

	test("Settings chosen from More → Commands returns focus to More", async () => {
		const session = renderAt(768);
		const user = userEvent.setup();
		const more = screen.getByRole("button", { name: "More" });
		await chooseFromMore(user, "Commands");
		await user.keyboard("settings{Enter}");
		expect(session.panel).toBe("settings");

		await dismiss(user, "Escape", "");

		expect(document.activeElement).toBe(more);
		session.stop();
	});

	test("Commands → Usage → Settings returns to the first opener that still exists", async () => {
		const session = renderAt(1280);
		const user = userEvent.setup();
		const commands = screen.getByRole("button", { name: "Commands" });
		await user.click(commands);
		await user.keyboard("usage{Enter}");
		expect(session.panel).toBe("usage");
		await user.keyboard("{Control>},{/Control}");
		expect(session.panel).toBe("settings");

		await dismiss(user, "Escape", "");

		expect(document.activeElement).toBe(commands);
		session.stop();
	});

	test("Log in opened from the model panel returns to the model panel's opener", async () => {
		const session = renderAt(1280);
		const opener = screen.getByRole("button", { name: "Settings" });
		opener.focus();
		session.openPanel("model");
		await tick();
		session.openPanel("login");
		await tick();

		await dismiss(userEvent.setup(), "Escape", "");

		expect(document.activeElement).toBe(opener);
		session.stop();
	});

	test("Commands opened by shortcut over More → Settings returns focus to More", async () => {
		const session = renderAt(768);
		const user = userEvent.setup();
		const more = screen.getByRole("button", { name: "More" });
		await chooseFromMore(user, "Settings");
		await user.keyboard("{Control>}k{/Control}");
		expect(session.panel).toBeNull();

		await dismiss(user, "Escape", "");

		expect(document.activeElement).toBe(more);
		session.stop();
	});

	test("Ctrl+K over the side question keeps the message box as the way back", async () => {
		const session = renderAt(1280);
		const user = userEvent.setup();
		session.openPanel("btw");
		await tick();
		const prompt = await typeInMessageBox("draft");

		await user.keyboard("{Control>}k{/Control}");
		await dismiss(user, "Escape", "");

		expect(document.activeElement).toBe(prompt);
		session.stop();
	});

	test("closing the side question leaves a user who already moved where they are", async () => {
		const session = renderAt(1280);
		screen.getByRole("button", { name: "Settings" }).focus();
		session.openPanel("btw");
		await tick();
		const prompt = await typeInMessageBox("draft");

		session.closePanel();
		await tick();

		expect(document.activeElement).toBe(prompt);
		session.stop();
	});

	test("Toggle sidebar from More → Commands lands in the drawer, then Escape returns to More", async () => {
		const session = renderAt(768);
		const user = userEvent.setup();
		const more = screen.getByRole("button", { name: "More" });
		await chooseFromMore(user, "Commands");

		await user.keyboard("toggle sidebar{Enter}");

		const drawer = element("sidebar-nav");
		expect(drawer.getAttribute("role")).toBe("dialog");
		expect(drawer.contains(document.activeElement)).toBe(true);
		await user.keyboard(escapeKey);
		expect(drawer.getAttribute("role")).toBe("complementary");
		expect(document.activeElement).toBe(more);
		session.stop();
	});

	test("an opener that vanished under an open drawer yields a drawer control", async () => {
		const session = renderAt(768);
		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: /^Threads/ }));
		const drawer = element("sidebar-nav");
		const row = document.createElement("button");
		drawer.append(row);
		row.focus();
		await user.keyboard("{Control>},{/Control}");
		row.remove();

		await dismiss(user, "Escape", "");

		expect(drawer.contains(document.activeElement)).toBe(true);
		session.stop();
	});

	test("an opener that refuses focus without a menu yields the message box", async () => {
		const session = renderAt(1280);
		const user = userEvent.setup();
		const opener = screen.getByRole("button", { name: "Settings" });
		await user.click(opener);
		vi.spyOn(opener, "focus").mockImplementation(() => undefined);

		await dismiss(user, "Escape", "");

		expect(document.activeElement).toBe(element("prompt"));
		session.stop();
	});

	test("the page body is never accepted as an opener", async () => {
		const session = renderAt(1280);

		restoreFocus([document.body]);

		expect(document.activeElement).toBe(element("prompt"));
		session.stop();
	});

	test.each([
		[1280, "Commands"],
		[768, "More"],
	] as const)(
		"the find bar opened from the palette at %ipx returns focus to %s",
		async (width, name) => {
			const session = renderAt(width);
			const user = userEvent.setup();
			const back = screen.getByRole("button", { name });
			if (width === 768) await chooseFromMore(user, "Commands");
			else await user.click(back);
			await user.keyboard("search transcript{Enter}");
			const search = screen.getByRole("searchbox", {
				name: "Search transcript",
			});
			expect(document.activeElement).toBe(search);

			await user.keyboard(escapeKey);

			expect(document.activeElement).toBe(back);
			session.stop();
		},
	);

	test("a thread switch that closes a review returns to the button that opened it", async () => {
		const session = renderAt(1280);
		session.threads = ["thread-1", "thread-2", "thread-3"].map((id) => ({
			id,
			title: id,
			preview: id,
			status: "idle",
			activeFlags: [],
			updatedAt: 1,
			model: null,
			cwd: "/work/app",
		}));
		session.requests = [{ ...approval(), threadId: "thread-2" }];
		await tick();
		const user = userEvent.setup();
		const review = screen.getByRole("button", { name: /Review approval/ });
		await user.click(review);
		expect(screen.getByRole("dialog", { name: "Review request" })).toBeTruthy();

		session.activeThreadId = "thread-3";
		await tick();

		expect(screen.queryByRole("dialog", { name: "Review request" })).toBeNull();
		expect(document.activeElement).toBe(review);
		session.stop();
	});

	test("Escape in the side question returns focus to its opener", async () => {
		const session = renderAt(1280);
		const opener = screen.getByRole("button", { name: "Settings" });
		opener.focus();
		session.openPanel("btw");
		await tick();

		await userEvent.setup().keyboard(escapeKey);

		expect(session.panel).toBeNull();
		expect(document.activeElement).toBe(opener);
		session.stop();
	});

	test("a stale press on an approval card leaves a composer with text in focus", async () => {
		const prompt = document.createElement("textarea");
		prompt.id = "prompt";
		prompt.value = "half a thought";
		document.body.append(prompt);
		onTestFinished(() => prompt.remove());
		const props = {
			request: approval(),
			changes: [],
			position: 1,
			total: 1,
			subagent: null,
			onDecision: () => true,
		};
		const view = render(ApprovalCard, { props });
		await fireEvent.pointerDown(screen.getByRole("button", { name: "Accept" }));
		await view.rerender({ ...props, request: { ...approval(), id: "req-2" } });
		prompt.focus();

		await fireEvent.click(screen.getByRole("button", { name: "Accept" }));

		expect(view.container.textContent).toContain("Already resolved");
		expect(document.activeElement).toBe(prompt);
	});

	test("an approval card leaves a composer with text in focus", async () => {
		const session = renderAt(1280);
		const prompt = await typeInMessageBox("half a thought");

		session.requests = [approval()];
		await tick();

		expect(cardHeading().textContent).toBe("Run this command?");
		expect(document.activeElement).toBe(prompt);
		session.stop();
	});

	test("an approval card still takes focus from an empty composer", async () => {
		const session = renderAt(1280);
		const prompt = element("prompt");
		prompt.focus();
		expect(document.activeElement).toBe(prompt);

		session.requests = [approval()];
		await vi.waitFor(() => expect(document.activeElement).toBe(cardHeading()));
		session.stop();
	});
});
