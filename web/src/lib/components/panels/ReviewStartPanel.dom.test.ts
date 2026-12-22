import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import ReviewStartPanel from "#lib/components/panels/ReviewStartPanel.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type { JsonValue, RpcHandlers } from "#lib/types.ts";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

type Answer = (params: JsonValue) => JsonValue;
type Call = { readonly method: string; readonly params: JsonValue };

function recordingPort(
	answers: Record<string, Answer>,
	held: Record<string, Promise<void>> = {},
): {
	port: RpcPort;
	calls: Call[];
} {
	const calls: Call[] = [];
	const port: RpcPort = {
		call: <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => {
			calls.push({ method, params });
			const answer = answers[method];
			if (answer === undefined) {
				return Promise.reject(new Error(`no answer for ${method}`));
			}
			const hold = held[method];
			if (hold !== undefined) {
				return hold.then(() => parse(answer(params)));
			}
			return Promise.resolve(parse(answer(params)));
		},
		notify: (): void => undefined,
		respond: () => true,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
	return { port, calls };
}

function activeSession(
	answers: Record<string, Answer>,
	held: Record<string, Promise<void>> = {},
): {
	session: Session;
	calls: Call[];
} {
	const { port, calls } = recordingPort(answers, held);
	const session = new Session((_url: string, _handlers: RpcHandlers) => port);
	session.start({
		hash: "#token=abc",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	session.activeThreadId = "thread-1";
	session.openPanel("review");
	return { session, calls };
}

function reviews(calls: readonly Call[]): Call[] {
	return calls.filter((call) => call.method === "review/start");
}

function startButton(): HTMLButtonElement {
	return screen.getByRole("button", { name: "Start review" });
}

describe("ReviewStartPanel", () => {
	test.each([
		{
			radio: "Uncommitted changes",
			field: null,
			value: "",
			target: { type: "uncommittedChanges" },
		},
		{
			radio: "Base branch",
			field: "Base branch name",
			value: "main",
			target: { type: "baseBranch", branch: "main" },
		},
		{
			radio: "Commit",
			field: "Commit id",
			value: "abc123",
			target: { type: "commit", sha: "abc123" },
		},
		{
			radio: "Custom",
			field: "Review instructions",
			value: "check the parser",
			target: { type: "custom", instructions: "check the parser" },
		},
	] as const)(
		"choosing $radio and typing its context sends nothing until Start review sends exactly its typed target",
		async ({ radio, field, value, target }) => {
			const { session, calls } = activeSession({
				"review/start": () => ({}),
			});
			render(ReviewStartPanel, { props: { session, open: true } });
			await tick();
			expect(reviews(calls)).toEqual([]);

			const choice = screen.getByRole("radio", {
				name: radio,
			}) as HTMLInputElement;
			await fireEvent.click(choice);
			expect(choice.checked).toBe(true);
			if (field !== null) {
				const textbox = screen.getByRole("textbox", {
					name: field,
				}) as HTMLInputElement | HTMLTextAreaElement;
				await fireEvent.input(textbox, { target: { value } });
				expect(textbox.value).toBe(value);
			}
			expect(reviews(calls)).toEqual([]);
			expect(session.panel).toBe("review");

			await fireEvent.click(startButton());
			await vi.waitFor(() => expect(session.panel).toBeNull());
			expect(reviews(calls)).toEqual([
				{
					method: "review/start",
					params: { threadId: "thread-1", target },
				},
			]);
		},
	);

	test("a blank commit names the field, sends nothing and stays open until a valid id is submitted", async () => {
		const { session, calls } = activeSession({
			"review/start": () => ({}),
		});
		render(ReviewStartPanel, { props: { session, open: true } });
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		const field = screen.getByRole("textbox", { name: "Commit id" });

		await fireEvent.click(startButton());
		await tick();
		const alert = screen.getByRole("alert");
		expect(alert.textContent).toBe("Enter a commit id.");
		expect(alert.id).not.toBe("");
		expect(field.getAttribute("aria-describedby")).toBe(alert.id);
		expect(field.getAttribute("aria-invalid")).toBe("true");
		expect(reviews(calls)).toEqual([]);
		expect(session.panel).toBe("review");

		await fireEvent.input(field, { target: { value: "abc123" } });
		expect(alert.textContent).toBe("");
		await fireEvent.click(startButton());
		await vi.waitFor(() => expect(session.panel).toBeNull());
		expect(reviews(calls)).toEqual([
			{
				method: "review/start",
				params: {
					threadId: "thread-1",
					target: { type: "commit", sha: "abc123" },
				},
			},
		]);
	});

	test("Escape and Close send nothing, return focus to the opener and clear the stale error on reopen", async () => {
		const opener = document.createElement("button");
		opener.type = "button";
		opener.textContent = "Open review";
		document.body.append(opener);
		opener.focus();

		const { session, calls } = activeSession({
			"review/start": () => ({}),
		});
		const view = render(ReviewStartPanel, {
			props: { session, open: true },
		});
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		await fireEvent.click(startButton());
		await tick();
		expect(screen.getByRole("alert").textContent).toBe("Enter a commit id.");
		expect(reviews(calls)).toEqual([]);

		const dialog = screen.getByRole("dialog", { name: "Review changes" });
		await fireEvent.keyDown(dialog, { key: "Escape" });
		expect(session.panel).toBeNull();
		expect(reviews(calls)).toEqual([]);
		await view.rerender({ session, open: false });
		await tick();
		expect(document.activeElement).toBe(opener);

		session.openPanel("review");
		await view.rerender({ session, open: true });
		await tick();
		expect(screen.getByRole("alert").textContent).toBe("");
		expect(
			screen
				.getByRole("textbox", { name: "Commit id" })
				.getAttribute("aria-invalid"),
		).toBeNull();
		expect(reviews(calls)).toEqual([]);

		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(session.panel).toBeNull();
		expect(reviews(calls)).toEqual([]);
		await view.rerender({ session, open: false });
		await tick();
		expect(document.activeElement).toBe(opener);
	});

	test("while review/start is pending Start review stays focusable with aria-disabled and repeats send nothing", async () => {
		const pending = Promise.withResolvers<void>();
		const { session, calls } = activeSession(
			{ "review/start": () => ({}) },
			{ "review/start": pending.promise },
		);
		render(ReviewStartPanel, { props: { session, open: true } });
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		await fireEvent.input(screen.getByRole("textbox", { name: "Commit id" }), {
			target: { value: "abc123" },
		});
		expect(reviews(calls)).toEqual([]);

		const button = startButton();
		const user = userEvent.setup();
		button.focus();
		await user.keyboard("{Enter}");
		await vi.waitFor(() => expect(reviews(calls)).toHaveLength(1));
		expect(document.activeElement).toBe(button);
		expect(button.getAttribute("aria-disabled")).toBe("true");
		expect(button.hasAttribute("disabled")).toBe(false);

		await user.keyboard("{Enter}");
		await user.click(button);
		await tick();
		expect(reviews(calls)).toHaveLength(1);
		expect(session.panel).toBe("review");

		pending.resolve();
		await pending.promise;
		await vi.waitFor(() => expect(session.panel).toBeNull());
		expect(button.getAttribute("aria-disabled")).toBeNull();
		expect(reviews(calls)).toEqual([
			{
				method: "review/start",
				params: {
					threadId: "thread-1",
					target: { type: "commit", sha: "abc123" },
				},
			},
		]);
	});

	test("a rejection while the dialog is open names the failure and keeps the panel open", async () => {
		const pending = Promise.withResolvers<void>();
		const { session, calls } = activeSession(
			{ "review/start": () => ({}) },
			{ "review/start": pending.promise },
		);
		render(ReviewStartPanel, { props: { session, open: true } });
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		await fireEvent.input(screen.getByRole("textbox", { name: "Commit id" }), {
			target: { value: "abc123" },
		});
		await fireEvent.click(startButton());
		await vi.waitFor(() => expect(reviews(calls)).toHaveLength(1));

		pending.reject(new Error("review refused"));
		await expect(pending.promise).rejects.toThrow("review refused");
		await vi.waitFor(() =>
			expect(screen.getByRole("alert").textContent).toBe("review refused"),
		);
		expect(session.panel).toBe("review");
		expect(reviews(calls)).toHaveLength(1);
		expect(startButton().getAttribute("aria-disabled")).toBeNull();
	});

	test("a review/start resolving after Close and reopening the same panel does not close the reopened dialog", async () => {
		const pending = Promise.withResolvers<void>();
		const { session, calls } = activeSession(
			{ "review/start": () => ({}) },
			{ "review/start": pending.promise },
		);
		const view = render(ReviewStartPanel, {
			props: { session, open: true },
		});
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		await fireEvent.input(screen.getByRole("textbox", { name: "Commit id" }), {
			target: { value: "abc123" },
		});
		await fireEvent.click(startButton());
		await vi.waitFor(() => expect(reviews(calls)).toHaveLength(1));

		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(session.panel).toBeNull();
		await view.rerender({ session, open: false });
		await tick();
		session.openPanel("review");
		await view.rerender({ session, open: true });
		await tick();

		pending.resolve();
		await pending.promise;
		await vi.waitFor(() =>
			expect(startButton().getAttribute("aria-disabled")).toBeNull(),
		);
		expect(session.panel).toBe("review");
		expect(screen.getByRole("dialog", { name: "Review changes" })).toBeTruthy();
		expect(reviews(calls)).toHaveLength(1);
	});

	test("a review/start rejecting after Close and reopening the same panel shows no stale error in the reopened dialog", async () => {
		const pending = Promise.withResolvers<void>();
		const { session, calls } = activeSession(
			{ "review/start": () => ({}) },
			{ "review/start": pending.promise },
		);
		const view = render(ReviewStartPanel, {
			props: { session, open: true },
		});
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		await fireEvent.input(screen.getByRole("textbox", { name: "Commit id" }), {
			target: { value: "abc123" },
		});
		await fireEvent.click(startButton());
		await vi.waitFor(() => expect(reviews(calls)).toHaveLength(1));

		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(session.panel).toBeNull();
		await view.rerender({ session, open: false });
		await tick();
		session.openPanel("review");
		await view.rerender({ session, open: true });
		await tick();

		pending.reject(new Error("review refused"));
		await expect(pending.promise).rejects.toThrow("review refused");
		await vi.waitFor(() =>
			expect(startButton().getAttribute("aria-disabled")).toBeNull(),
		);
		expect(session.panel).toBe("review");
		expect(screen.getByRole("alert").textContent).toBe("");
		expect(
			screen
				.getByRole("textbox", { name: "Commit id" })
				.getAttribute("aria-invalid"),
		).toBeNull();
		expect(startButton().getAttribute("aria-disabled")).toBeNull();
		expect(reviews(calls)).toHaveLength(1);
	});
});
