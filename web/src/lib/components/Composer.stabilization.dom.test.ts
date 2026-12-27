import { waitFor } from "@testing-library/dom";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import Composer from "#lib/components/Composer.svelte";
import { Session } from "#lib/session.svelte.ts";

function baseProps() {
	return {
		disabled: false,
		fileSearchRoot: "/work",
		running: false,
		followups: [] as readonly string[],
		history: [] as readonly string[],
		onEditFollowup: vi.fn(() => undefined),
		onRemoveFollowup: vi.fn(),
		onSend: vi.fn(),
		onSteer: vi.fn(),
		onFollowup: vi.fn(),
		onInterrupt: vi.fn(),
	};
}

function pngFile(name: string): File {
	return new File([new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])], name, {
		type: "image/png",
	});
}

function pastedFiles(files: readonly File[]): DataTransfer {
	const transfer = new DataTransfer();
	for (const file of files) transfer.items.add(file);
	return transfer;
}

describe("pending image reads and cross-thread workbench actions", () => {
	afterEach(() => {
		cleanup();
		localStorage.removeItem("dalgona.draft:img-order");
		localStorage.removeItem("dalgona.draft:draft-a");
		localStorage.removeItem("dalgona.draft:draft-b");
		localStorage.removeItem("dalgona.draft:t1");
		localStorage.removeItem("dalgona.draft:t2");
		vi.unstubAllGlobals();
	});

	test("blocks Enter while deferred image reads finish in reverse order and sends once in original order", async () => {
		const firstRead = Promise.withResolvers<string>();
		const secondRead = Promise.withResolvers<string>();
		const onSend = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				draftKey: "img-order",
				onSend,
				readImage: (file: Blob) =>
					file instanceof File && file.name === "first.png"
						? firstRead.promise
						: secondRead.promise,
			},
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "compare both" } });
		await fireEvent.paste(field, {
			clipboardData: pastedFiles([pngFile("first.png"), pngFile("second.png")]),
		});

		expect(screen.getByText("Reading image · first.png · 8 B")).toBeTruthy();
		expect(screen.getByText("Reading image · second.png · 8 B")).toBeTruthy();
		const sendButton = screen.getByRole("button", { name: "Send" });
		expect(sendButton.getAttribute("aria-disabled")).toBe("true");

		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"Wait for pasted images to finish reading, or remove them before sending.",
		);

		secondRead.resolve("data:image/png;base64,QkJCQg==");
		await screen.findByText("Image · second.png · 8 B");
		expect(sendButton.getAttribute("aria-disabled")).toBe("true");
		expect(onSend).not.toHaveBeenCalled();

		firstRead.resolve("data:image/png;base64,QUFBQQ==");
		await waitFor(() => {
			expect(screen.getByText("Image · first.png · 8 B")).toBeTruthy();
			expect(screen.getByText("Image · second.png · 8 B")).toBeTruthy();
		});
		expect(onSend).not.toHaveBeenCalled();
		expect(sendButton.getAttribute("aria-disabled")).toBeNull();
		expect(document.getElementById("composer-error")?.textContent).toBe("");

		await fireEvent.keyDown(field, { key: "Enter", repeat: true });
		expect(onSend).not.toHaveBeenCalled();
		expect(field.value).toBe("compare both");
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).toHaveBeenCalledExactlyOnceWith("compare both", {
			texts: [],
			images: [
				{
					id: expect.any(Number),
					kind: "image",
					name: "first.png",
					mime: "image/png",
					size: 8,
					dataUrl: "data:image/png;base64,QUFBQQ==",
				},
				{
					id: expect.any(Number),
					kind: "image",
					name: "second.png",
					mime: "image/png",
					size: 8,
					dataUrl: "data:image/png;base64,QkJCQg==",
				},
			],
		});
	});

	test("isolates pending image reads across steer, reader errors, removal, thread switches, oversized data URLs, and model checks", async () => {
		const steerFirst = Promise.withResolvers<string>();
		const steerSecond = Promise.withResolvers<string>();
		const onSteer = vi.fn();
		const steerView = render(Composer, {
			props: {
				...baseProps(),
				running: true,
				onSteer,
				readImage: (file: Blob) =>
					file instanceof File && file.name === "s1.png"
						? steerFirst.promise
						: steerSecond.promise,
			},
		});
		const steerField = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.paste(steerField, {
			clipboardData: pastedFiles([pngFile("s1.png"), pngFile("s2.png")]),
		});
		await fireEvent.keyDown(steerField, { key: "Enter" });
		expect(onSteer).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"Wait for pasted images to finish reading, or remove them before steering.",
		);
		steerSecond.resolve("data:image/png;base64,U1RFRVIy");
		await screen.findByText("Image · s2.png · 8 B");
		expect(onSteer).not.toHaveBeenCalled();
		steerFirst.resolve("data:image/png;base64,U1RFRVIx");
		await waitFor(() => {
			expect(
				screen
					.getByRole("button", { name: "Steer" })
					.getAttribute("aria-disabled"),
			).toBeNull();
		});
		expect(onSteer).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toBe("");
		await fireEvent.keyDown(steerField, { key: "Enter", repeat: true });
		expect(onSteer).not.toHaveBeenCalled();
		await fireEvent.keyDown(steerField, { key: "Enter" });
		expect(onSteer).toHaveBeenCalledExactlyOnceWith("", {
			texts: [],
			images: [
				expect.objectContaining({
					name: "s1.png",
					dataUrl: "data:image/png;base64,U1RFRVIx",
				}),
				expect.objectContaining({
					name: "s2.png",
					dataUrl: "data:image/png;base64,U1RFRVIy",
				}),
			],
		});
		steerView.unmount();

		const badRead = Promise.withResolvers<string>();
		const removedRead = Promise.withResolvers<string>();
		const lateSwitchRead = Promise.withResolvers<string>();
		const hugeRead = Promise.withResolvers<string>();
		const okRead = Promise.withResolvers<string>();
		const onSend = vi.fn();
		const view = render(Composer, {
			props: {
				...baseProps(),
				draftKey: "draft-a",
				acceptsImages: true,
				onSend,
				readImage: (file: Blob) => {
					const name = file instanceof File ? file.name : "";
					if (name === "bad.png") return badRead.promise;
					if (name === "removed.png") return removedRead.promise;
					if (name === "switch.png") return lateSwitchRead.promise;
					if (name === "huge.png") return hugeRead.promise;
					return okRead.promise;
				},
			},
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.paste(field, {
			clipboardData: pastedFiles([
				pngFile("removed.png"),
				pngFile("bad.png"),
				pngFile("huge.png"),
				pngFile("ok.png"),
			]),
		});
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).not.toHaveBeenCalled();
		const removeButtons = screen.getAllByRole("button", { name: "Remove" });
		await fireEvent.click(removeButtons[0] as HTMLElement);
		removedRead.resolve("data:image/png;base64,UkVNT1ZFRA==");
		badRead.reject(new Error("disk unreadable"));
		await waitFor(() => {
			expect(document.getElementById("composer-error")?.textContent).toBe(
				"Unable to read bad.png: disk unreadable. Attach it again or choose another file.",
			);
		});
		hugeRead.resolve(`data:image/png;base64,${"A".repeat(7_000_000)}`);
		await waitFor(() => {
			expect(document.getElementById("composer-error")?.textContent).toBe(
				"Image too large. Choose an image of 5 MiB or less.",
			);
		});
		expect(screen.queryByText(/removed\.png/)).toBeNull();
		expect(screen.getByText("Image read failed · bad.png")).toBeTruthy();
		expect(screen.queryByText(/huge\.png/)).toBeNull();

		okRead.resolve("data:image/png;base64,T0s=");
		await waitFor(() => {
			expect(screen.getByText(/Image · ok\.png/)).toBeTruthy();
		});
		expect(onSend).not.toHaveBeenCalled();
		await view.rerender({ acceptsImages: false });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"This model does not accept images. Choose an image model with /model.",
		);
		await view.rerender({ acceptsImages: true });
		expect(onSend).not.toHaveBeenCalled();
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).toHaveBeenCalledExactlyOnceWith("", {
			texts: [],
			images: [
				expect.objectContaining({
					name: "ok.png",
					dataUrl: "data:image/png;base64,T0s=",
				}),
			],
		});
		expect(screen.queryByRole("list", { name: "Attachments" })).toBeNull();

		await fireEvent.paste(field, {
			clipboardData: pastedFiles([pngFile("switch.png")]),
		});
		expect(screen.getByText("Reading image · switch.png · 8 B")).toBeTruthy();
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).toHaveBeenCalledTimes(1);
		await view.rerender({ draftKey: "draft-b" });
		lateSwitchRead.resolve("data:image/png;base64,TEFURQ==");
		await tick();
		expect(screen.queryByText(/switch\.png/)).toBeNull();
		await view.rerender({ draftKey: "draft-a" });
		expect(screen.queryByText(/switch\.png/)).toBeNull();
		expect(onSend).toHaveBeenCalledTimes(1);
	});

	test("restores the two-press Escape interrupt guard when retry wait clears and interrupts immediately during retry wait", async () => {
		const onInterrupt = vi.fn();
		const view = render(Composer, {
			props: { ...baseProps(), running: true, retrying: true, onInterrupt },
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		field.focus();
		await fireEvent.keyDown(window, { key: "Escape" });
		expect(onInterrupt).toHaveBeenCalledTimes(1);

		await view.rerender({ retrying: false });
		await fireEvent.keyDown(window, { key: "Escape" });
		expect(onInterrupt).toHaveBeenCalledTimes(1);
		expect(document.getElementById("composer-help")?.textContent?.trim()).toBe(
			"Esc again to interrupt",
		);
		await fireEvent.keyDown(window, { key: "Escape" });
		expect(onInterrupt).toHaveBeenCalledTimes(2);
	});

	test("closing a pending rewind panel on t1, choosing t2 in the sidebar, and queueing a follow-up survives t1 revert", async () => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
		const revertGate = Promise.withResolvers<void>();
		const calls: Array<{ method: string; params: unknown }> = [];
		const session = new Session((_url, handlers) => ({
			open: () => {
				handlers.onStateChange("connected");
				return Promise.resolve();
			},
			close: () => undefined,
			notify: () => undefined,
			respond: () => true,
			call: async <T>(
				method: string,
				params: unknown,
				parse: (value: unknown) => T,
			): Promise<T> => {
				calls.push({ method, params });
				const threadId =
					typeof params === "object" &&
					params !== null &&
					"threadId" in params &&
					typeof (params as { threadId?: unknown }).threadId === "string"
						? (params as { threadId: string }).threadId
						: "";
				switch (method) {
					case "initialize":
						return parse({
							userAgent: "dalgona/test",
							codexHome: "/home/dev/.codex",
							platformFamily: "unix",
							platformOs: "linux",
						});
					case "thread/list":
						return parse({
							data: [
								{
									id: "t1",
									name: "Alpha thread",
									updatedAt: 2,
									status: { type: "idle" },
									turns: [],
									cwd: "/work",
								},
								{
									id: "t2",
									name: "Beta thread",
									updatedAt: 1,
									status: { type: "active" },
									turns: [],
									cwd: "/work",
								},
							],
							nextCursor: null,
						});
					case "model/list":
						return parse({ data: [] });
					case "config/read":
						return parse({ config: { model: "gpt-test" }, origins: {} });
					case "dalgona/keywords/list":
					case "dalgona/advisor/status":
						return parse([]);
					case "dalgona/keywords/match":
						return parse({ matches: [] });
					case "dalgona/settings/read":
						return parse({ version: "a".repeat(64), settings: [] });
					case "dalgona/capabilities/read":
						return parse({
							sandbox: {
								available: true,
								backend: "linux",
								outerSandbox: false,
								outerSandboxReason: "",
							},
						});
					case "dalgona/thread/tree":
						return parse({
							turns: [
								{
									turnId: "turn-1",
									parentTurnId: null,
									preview: "First turn",
									active: true,
								},
								{
									turnId: "turn-2",
									parentTurnId: "turn-1",
									preview: "Second turn",
									active: true,
								},
							],
						});
					case "thread/revert":
						await revertGate.promise;
						return parse({});
					case "thread/resume":
						return parse({
							thread: {
								id: threadId,
								name: threadId === "t1" ? "Alpha thread" : "Beta thread",
								updatedAt: 2,
								status: { type: threadId === "t2" ? "active" : "idle" },
								turns:
									threadId === "t2"
										? [{ id: "turn-b1", status: "inProgress", items: [] }]
										: [
												{ id: "turn-1", status: "completed", items: [] },
												{ id: "turn-2", status: "completed", items: [] },
											],
								cwd: "/work",
							},
							model: "gpt-test",
							approvalsReviewer: "user",
							modelProvider: "openai",
							approvalPolicy: "on-request",
							sandbox: "workspace-write",
							cwd: "/work",
						});
					default:
						throw new Error(`unexpected ${method}`);
				}
			},
		}));
		session.start({
			hash: "#token=abc",
			host: "localhost:7437",
			pathname: "/",
			protocol: "http:",
			search: "",
		});
		render(App, { props: { session } });

		await waitFor(() => {
			expect(screen.getByRole("button", { name: /Alpha thread/ })).toBeTruthy();
		});
		await fireEvent.click(screen.getByRole("button", { name: /Alpha thread/ }));
		await waitFor(() => {
			expect(session.activeThreadId).toBe("t1");
			expect(session.loadingTranscript).toBe(false);
		});

		session.openPanel("rewind", "turn-2");
		const dialog = await screen.findByRole("dialog", {
			name: "Rewind to a turn",
		});
		await waitFor(() => {
			expect(
				within(dialog)
					.getByRole("button", { name: "Rewind" })
					.hasAttribute("disabled"),
			).toBe(false);
		});
		await fireEvent.click(
			within(dialog).getByRole("button", { name: "Rewind" }),
		);
		await fireEvent.click(
			within(dialog).getByRole("button", { name: "Close" }),
		);

		await fireEvent.click(screen.getByRole("button", { name: /Beta thread/ }));
		await waitFor(() => {
			expect(session.activeThreadId).toBe("t2");
			expect(session.running).toBe(true);
		});

		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, {
			target: { value: "queued from browser" },
		});
		await fireEvent.click(
			screen.getByRole("button", { name: "Queue follow-up" }),
		);
		expect(
			screen.getByRole("list", { name: "Queued follow-ups" }).textContent,
		).toContain("queued from browser");

		const callCountBeforeRevert = calls.length;
		revertGate.resolve();
		await tick();
		await Promise.resolve();
		await tick();

		expect(session.activeThreadId).toBe("t2");
		expect(session.queuedFollowups).toEqual(["queued from browser"]);
		expect(
			screen.getByRole("list", { name: "Queued follow-ups" }).textContent,
		).toContain("queued from browser");
		expect(
			calls
				.slice(callCountBeforeRevert)
				.filter(
					(entry) =>
						entry.method === "thread/resume" || entry.method === "turn/start",
				),
		).toEqual([]);
		session.stop();
	});

	test("keeps the recovered draft and image until an explicit single-use resend succeeds without receipts", async () => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
		let attempts = 0;
		const session = new Session((_url, handlers) => ({
			open: () => {
				handlers.onStateChange("connected");
				return Promise.resolve();
			},
			close: () => undefined,
			notify: () => undefined,
			respond: () => true,
			call: async <T>(
				method: string,
				params: unknown,
				parse: (value: unknown) => T,
			): Promise<T> => {
				switch (method) {
					case "initialize":
						return parse({
							userAgent: "dalgona/test",
							codexHome: "/home/dev/.codex",
							platformFamily: "unix",
							platformOs: "linux",
						});
					case "thread/list":
						return parse({
							data: [
								{
									id: "t1",
									name: "Alpha thread",
									updatedAt: 1,
									status: { type: "idle" },
									turns: [],
									cwd: "/work",
								},
							],
							nextCursor: null,
						});
					case "model/list":
						return parse({ data: [] });
					case "config/read":
						return parse({ config: { model: "gpt-test" }, origins: {} });
					case "dalgona/keywords/list":
					case "dalgona/advisor/status":
						return parse([]);
					case "dalgona/keywords/match":
						return parse({ matches: [] });
					case "dalgona/settings/read":
						return parse({ version: "a".repeat(64), settings: [] });
					case "dalgona/capabilities/read":
						return parse({
							sandbox: {
								available: true,
								backend: "linux",
								outerSandbox: false,
								outerSandboxReason: "",
							},
						});
					case "thread/resume":
						return parse({
							thread: {
								id: "t1",
								name: "Alpha thread",
								updatedAt: 1,
								status: { type: "idle" },
								turns: [],
								cwd: "/work",
							},
							model: "gpt-test",
							approvalsReviewer: "user",
							modelProvider: "openai",
							approvalPolicy: "on-request",
							sandbox: "workspace-write",
							cwd: "/work",
						});
					case "turn/start":
						attempts += 1;
						expect(params).toMatchObject({ threadId: "t1" });
						if (attempts === 1) {
							throw new Error("temporary outage");
						}
						return parse({
							turn: { id: "turn-ok", status: "inProgress", items: [] },
						});
					default:
						throw new Error(`unexpected ${method}`);
				}
			},
		}));
		session.start({
			hash: "#token=abc",
			host: "localhost:7437",
			pathname: "/",
			protocol: "http:",
			search: "",
		});
		render(App, { props: { session } });

		await waitFor(() => {
			expect(screen.getByRole("button", { name: /Alpha thread/ })).toBeTruthy();
		});
		await fireEvent.click(screen.getByRole("button", { name: /Alpha thread/ }));
		await waitFor(() => {
			expect(session.activeThreadId).toBe("t1");
			expect(session.loadingTranscript).toBe(false);
			expect(session.connection).toBe("connected");
		});

		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "retry with image" } });
		await fireEvent.paste(field, {
			clipboardData: pastedFiles([pngFile("recover.png")]),
		});
		await waitFor(() => {
			expect(screen.getByText("Image · recover.png · 8 B")).toBeTruthy();
		});
		await fireEvent.keyDown(field, { key: "Enter" });

		const retryNotice = await waitFor(() => {
			const alert = Array.from(document.querySelectorAll(".notice")).find(
				(node) =>
					node.textContent?.includes(
						"Unable to send message: temporary outage.",
					),
			);
			if (!alert) throw new Error("missing send failure notice");
			return alert as HTMLElement;
		});
		const retryBtn = within(retryNotice).getByRole("button", {
			name: "Try again",
		});
		await waitFor(() => {
			expect(field.value).toBe("retry with image");
			expect(screen.getByText("Image · recover.png · 8 B")).toBeTruthy();
		});

		await fireEvent.click(retryBtn);
		await fireEvent.click(retryBtn);

		const warning = await screen.findByText(/no operation id was sent/i, {
			selector: ".notice p",
		});
		const notice = warning.closest<HTMLElement>(".notice");
		if (!notice) throw new Error("missing id-less send notice");
		const resendBtn = within(notice).getByRole("button", {
			name: "Send as new message",
		});
		expect(attempts).toBe(1);
		expect(field.value).toBe("retry with image");
		expect(screen.getByText("Image · recover.png · 8 B")).toBeTruthy();

		await fireEvent.click(resendBtn);
		await fireEvent.click(resendBtn);
		await waitFor(() => {
			expect(attempts).toBe(2);
			expect(field.value).toBe("");
			expect(screen.queryByText("Image · recover.png · 8 B")).toBeNull();
		});
		session.stop();
	});
});
