import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import NoticeStack from "#lib/components/NoticeStack.svelte";
import Transcript from "#lib/components/Transcript.svelte";
import { RpcError } from "#lib/protocol.ts";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type {
	JsonValue,
	Notice,
	NoticeTone,
	TranscriptItem,
	WaitingElsewhere,
} from "#lib/types.ts";

const none: WaitingElsewhere = { count: 0, threadId: null };

function notice(id: number, tone: NoticeTone, text: string): Notice {
	return { id, tone, text, actions: [] };
}

function failingSendPort(sends: JsonValue[]): RpcPort {
	return {
		open: () => Promise.resolve(),
		call: <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => {
			if (method === "initialize") {
				return Promise.resolve(
					parse({
						userAgent: "dalgona/0.1.0",
						codexHome: "/home/dev/.codex",
						platformFamily: "linux",
						platformOs: "linux",
					}),
				);
			}
			if (method === "dalgona/capabilities/read") {
				return Promise.resolve(
					parse({
						features: { mutationReceipts: 1, nonNativeOperationIds: 1 },
						receiptMethods: ["turn/start", "turn/steer"],
					}),
				);
			}
			if (method === "dalgona/operation/read") {
				return Promise.reject(new RpcError(-32020, "not_found"));
			}
			if (method !== "turn/start") {
				return Promise.withResolvers<T>().promise;
			}
			sends.push(params);
			return Promise.reject(new Error("network down"));
		},
		notify: () => undefined,
		respond: () => true,
		close: () => undefined,
	};
}

describe("notice regions", () => {
	afterEach(() => {
		cleanup();
		vi.unstubAllGlobals();
		document.getElementById("prompt")?.remove();
	});

	test("keeps the alert region mounted before an error arrives", async () => {
		const view = render(NoticeStack, {
			props: {
				notices: [],
				waiting: none,
				onDismiss: vi.fn(),
				onOpenWaiting: vi.fn(),
			},
		});
		const region = screen.getByRole("alert");
		await view.rerender({
			notices: [notice(1, "error", "Unable to load threads: timeout.")],
			waiting: none,
			onDismiss: vi.fn(),
			onOpenWaiting: vi.fn(),
		});
		expect(screen.getByRole("alert")).toBe(region);
		expect(region.textContent).toContain("Unable to load threads: timeout.");
	});

	test.each(["Dismiss", "Try again"])(
		"returns focus to the message field when %s removes a notice",
		async (action) => {
			const prompt = document.createElement("textarea");
			prompt.id = "prompt";
			document.body.append(prompt);
			const user = userEvent.setup();
			const onDismiss = (): void => {
				void view.rerender({ notices: [] });
			};
			const notices: readonly Notice[] = [
				{
					...notice(1, "error", "Unable to load more threads."),
					actions: [{ label: "Try again", run: onDismiss }],
				},
			];
			const view = render(NoticeStack, {
				props: { notices, waiting: none, onDismiss, onOpenWaiting: vi.fn() },
			});
			screen.getByRole("button", { name: action }).focus();
			await user.keyboard("{Enter}");
			await vi.waitFor(() => {
				expect(document.activeElement).toBe(prompt);
			});
		},
	);

	test("a double click on Try again sends once and a new failure offers a new retry", async () => {
		const sends: JsonValue[] = [];
		const session = new Session(() => failingSendPort(sends));
		session.start({
			hash: "#token=abc",
			host: "localhost:7437",
			pathname: "/",
			protocol: "http:",
			search: "",
		});
		await vi.waitFor(() => expect(session.connection).toBe("connected"));
		session.activeThreadId = "t1";
		expect(await session.sendMessage("hello")).toBe(false);
		const failed = session.notices;
		const user = userEvent.setup();
		const view = render(NoticeStack, {
			props: { ...stack(""), notices: failed },
		});

		await user.dblClick(screen.getByRole("button", { name: "Try again" }));
		expect(sends).toHaveLength(2);

		await vi.waitFor(() => expect(session.notices).toHaveLength(1));
		expect(session.notices[0]?.id).not.toBe(failed[0]?.id);
		await view.rerender({ notices: session.notices });
		await user.click(screen.getByRole("button", { name: "Try again" }));
		expect(sends).toHaveLength(3);
		session.stop();
	});

	test("adding a notice does not announce earlier notices again", async () => {
		const first = [notice(1, "error", "Failed."), notice(2, "info", "Saved.")];
		const view = render(NoticeStack, {
			props: { ...stack("Working"), notices: first },
		});
		await view.rerender({
			notices: [
				...first,
				notice(3, "error", "Offline."),
				notice(4, "info", "Ready."),
			],
		});
		for (const role of ["alert", "status"]) {
			const region = screen.getByRole(role);
			expect(region.getAttribute("aria-atomic")).toBe("false");
		}
	});

	test("routes warnings and info to the status region", () => {
		render(NoticeStack, {
			props: {
				notices: [
					notice(1, "error", "Failed to save."),
					notice(2, "info", "Signed in."),
					notice(3, "warning", "Turn interrupted."),
				],
				waiting: none,
				onDismiss: vi.fn(),
				onOpenWaiting: vi.fn(),
			},
		});
		const alert = screen.getByRole("alert").textContent;
		const status = screen.getByRole("status").textContent;
		expect(alert).toContain("Failed to save.");
		expect(alert).not.toContain("Turn interrupted.");
		expect(alert).not.toContain("Signed in.");
		expect(status).toContain("Turn interrupted.");
		expect(status).toContain("Signed in.");
		expect(status).not.toContain("Failed to save.");
	});
});

describe("status announcement", () => {
	afterEach(() => {
		cleanup();
		vi.unstubAllGlobals();
	});

	test("shows the announcement in the status region and not in the alert region", () => {
		render(NoticeStack, { props: stack("Waiting for your reply") });
		expect(announced()).toBe("Waiting for your reply");
		expect(screen.getByRole("alert").textContent).toBe("");
	});

	test("keeps an empty announcement node when none is given", () => {
		render(NoticeStack, { props: stack("") });
		expect(announced()).toBe("");
		expect(screen.getByRole("status")).toBeTruthy();
	});

	test("replaces the announcement when the prop changes", async () => {
		const view = render(NoticeStack, { props: stack("Working") });
		await view.rerender(stack("Done"));
		expect(announced()).toBe("Done");
	});

	test("suppresses an announcement that repeats a live error", () => {
		render(NoticeStack, {
			props: {
				...stack("Saved failed."),
				notices: [notice(1, "error", "Saved failed.")],
			},
		});
		const status = screen.getByRole("status");
		const alert = screen.getByRole("alert");
		expect(announced()).toBe("");
		expect(status.textContent).not.toContain("Saved failed.");
		expect(alert.textContent).toContain("Saved failed.");
		expect(screen.getAllByText("Saved failed.")).toHaveLength(1);
	});

	test("suppresses an announcement that repeats a live warning", () => {
		render(NoticeStack, {
			props: {
				...stack("Turn interrupted."),
				notices: [notice(1, "warning", "Turn interrupted.")],
			},
		});
		const status = screen.getByRole("status");
		expect(announced()).toBe("");
		expect(status.textContent).toContain("Turn interrupted.");
		expect(screen.getAllByText("Turn interrupted.")).toHaveLength(1);
	});

	test.each<NoticeTone>(["warning", "info"])(
		"keeps a collapsed %s notice announced once in status until its row is shown",
		async (tone) => {
			const setNarrow = stubWidth(true);
			render(NoticeStack, {
				props: {
					...stack("Heads up."),
					notices: [notice(1, tone, "Heads up.")],
				},
			});
			const textEl = screen.getByText("Heads up.");
			expect(screen.getByRole("status").contains(textEl)).toBe(true);
			expect(announced()).toBe("");
			expect(screen.getAllByText("Heads up.")).toHaveLength(1);
			expect(textEl.classList.contains("sr-only")).toBe(true);
			expect(textEl.parentElement?.classList.contains("sr-only")).toBe(true);
			expect(screen.queryAllByRole("button", { name: "Dismiss" })).toHaveLength(
				0,
			);
			setNarrow(false);
			await tick();
			expect(screen.getByText("Heads up.")).toBe(textEl);
			expect(announced()).toBe("");
			expect(screen.getAllByText("Heads up.")).toHaveLength(1);
			expect(textEl.classList.contains("sr-only")).toBe(false);
			expect(screen.getAllByRole("button", { name: "Dismiss" })).toHaveLength(
				1,
			);
			setNarrow(true);
			await tick();
			expect(screen.getByText("Heads up.")).toBe(textEl);
			expect(announced()).toBe("");
			expect(screen.getAllByText("Heads up.")).toHaveLength(1);
			expect(textEl.classList.contains("sr-only")).toBe(true);
			expect(screen.queryAllByRole("button", { name: "Dismiss" })).toHaveLength(
				0,
			);
		},
	);

	test("keeps a collapsed waiting announcement once in status through width changes", async () => {
		const setNarrow = stubWidth(true);
		const waitingText = "1 request waiting on another thread.";
		render(NoticeStack, {
			props: {
				...stack(waitingText),
				waiting: { count: 1, threadId: "thread-2" },
			},
		});
		const waitingEl = screen.getByText(waitingText);
		expect(screen.getByRole("status").contains(waitingEl)).toBe(true);
		expect(announced()).toBe("");
		expect(screen.getAllByText(waitingText)).toHaveLength(1);
		expect(waitingEl.classList.contains("sr-only")).toBe(true);
		expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
		setNarrow(false);
		await tick();
		expect(screen.getByText(waitingText)).toBe(waitingEl);
		expect(announced()).toBe("");
		expect(screen.getAllByText(waitingText)).toHaveLength(1);
		expect(waitingEl.classList.contains("sr-only")).toBe(false);
		expect(screen.getByRole("button", { name: "Open thread" })).toBeTruthy();
		setNarrow(true);
		await tick();
		expect(screen.getByText(waitingText)).toBe(waitingEl);
		expect(announced()).toBe("");
		expect(screen.getAllByText(waitingText)).toHaveLength(1);
		expect(waitingEl.classList.contains("sr-only")).toBe(true);
		expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
		setNarrow(false);
		await vi.waitFor(() => {
			expect(announced()).toBe("");
			expect(screen.getAllByText(waitingText)).toHaveLength(1);
			expect(screen.getByText(waitingText)).toBe(waitingEl);
			expect(waitingEl.classList.contains("sr-only")).toBe(false);
			expect(screen.getByRole("button", { name: "Open thread" })).toBeTruthy();
			expect(
				screen.queryAllByRole("button", { name: /(show|hide).*notices/i }),
			).toHaveLength(0);
		});
		setNarrow(true);
		await vi.waitFor(() => {
			expect(announced()).toBe("");
			expect(screen.getAllByText(waitingText)).toHaveLength(1);
			expect(screen.getByText(waitingText)).toBe(waitingEl);
			expect(waitingEl.classList.contains("sr-only")).toBe(true);
			expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
			expect(screen.queryByRole("button")).toBeNull();
		});
	});

	test("does not repeat a collapsed error announcement in the status region", async () => {
		const setNarrow = stubWidth(true);
		render(NoticeStack, {
			props: {
				...stack("Saved failed."),
				notices: [notice(1, "error", "Saved failed.")],
			},
		});
		expect(announced()).toBe("");
		expect(screen.getAllByText("Saved failed.")).toHaveLength(1);
		expect(
			screen.getByText("Saved failed.").classList.contains("sr-only"),
		).toBe(true);
		setNarrow(false);
		await tick();
		expect(announced()).toBe("");
		expect(screen.getAllByText("Saved failed.")).toHaveLength(1);
		expect(
			screen.getByText("Saved failed.").classList.contains("sr-only"),
		).toBe(false);
		setNarrow(false);
		await vi.waitFor(() => {
			expect(announced()).toBe("");
			expect(screen.getAllByText("Saved failed.")).toHaveLength(1);
			expect(
				screen.queryAllByRole("button", { name: /(show|hide).*notices/i }),
			).toHaveLength(0);
		});
	});

	test("keeps distinct notices that repeat the same text", async () => {
		const onDismiss = vi.fn();
		render(NoticeStack, {
			props: {
				notices: [
					notice(1, "error", "Save failed."),
					notice(2, "error", "Save failed."),
				],
				waiting: none,
				onDismiss,
				onOpenWaiting: vi.fn(),
			},
		});
		expect(screen.getAllByText("Save failed.")).toHaveLength(2);
		const dismiss = screen.getAllByRole("button", { name: "Dismiss" });
		expect(dismiss).toHaveLength(2);
		const first = dismiss.at(0);
		expect(first).toBeDefined();
		if (first) {
			await fireEvent.click(first);
		}
		expect(onDismiss).toHaveBeenCalledTimes(1);
		expect(onDismiss).toHaveBeenCalledWith(1);
	});

	test("announces a collapsed newly arrived waiting thread without a matching announcement", async () => {
		const setNarrow = stubWidth(true);
		const view = render(NoticeStack, { props: stack("") });
		expect(
			screen.queryByText("1 request waiting on another thread."),
		).toBeNull();
		await view.rerender({
			...stack(""),
			waiting: { count: 1, threadId: "thread-2" },
		});
		const waitingEl = screen.getByText("1 request waiting on another thread.");
		expect(screen.getByRole("status").contains(waitingEl)).toBe(true);
		expect(
			screen.getAllByText("1 request waiting on another thread."),
		).toHaveLength(1);
		expect(waitingEl.classList.contains("sr-only")).toBe(true);
		expect(waitingEl.parentElement?.classList.contains("sr-only")).toBe(true);
		expect(announced()).toBe("");
		expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
		await view.rerender({
			...stack("Working"),
			waiting: { count: 1, threadId: "thread-2" },
		});
		expect(screen.getByText("1 request waiting on another thread.")).toBe(
			waitingEl,
		);
		expect(
			screen.getAllByText("1 request waiting on another thread."),
		).toHaveLength(1);
		expect(announced()).toBe("Working");
		expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
		setNarrow(false);
		await tick();
		expect(screen.getByText("1 request waiting on another thread.")).toBe(
			waitingEl,
		);
		expect(waitingEl.classList.contains("sr-only")).toBe(false);
		expect(announced()).toBe("Working");
		expect(screen.getByRole("button", { name: "Open thread" })).toBeTruthy();
		setNarrow(true);
		await tick();
		expect(screen.getByText("1 request waiting on another thread.")).toBe(
			waitingEl,
		);
		expect(waitingEl.classList.contains("sr-only")).toBe(true);
		expect(announced()).toBe("Working");
		expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
	});

	test("announces a collapsed non-error notice that arrives without an announcement", async () => {
		const setNarrow = stubWidth(true);
		const run = vi.fn();
		const arrival: Notice = {
			...notice(1, "warning", "Turn interrupted."),
			actions: [{ label: "Try again", run }],
		};
		const view = render(NoticeStack, { props: stack("") });
		expect(screen.queryByText("Turn interrupted.")).toBeNull();
		await view.rerender({ ...stack(""), notices: [arrival] });
		const textEl = screen.getByText("Turn interrupted.");
		expect(screen.getByRole("status").contains(textEl)).toBe(true);
		expect(screen.getAllByText("Turn interrupted.")).toHaveLength(1);
		expect(textEl.classList.contains("sr-only")).toBe(true);
		expect(textEl.parentElement?.classList.contains("sr-only")).toBe(true);
		expect(announced()).toBe("");
		expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
		expect(screen.queryAllByRole("button", { name: "Dismiss" })).toHaveLength(
			0,
		);
		setNarrow(false);
		await tick();
		expect(screen.getByText("Turn interrupted.")).toBe(textEl);
		expect(textEl.classList.contains("sr-only")).toBe(false);
		expect(announced()).toBe("");
		expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
		expect(screen.getByRole("button", { name: "Dismiss" })).toBeTruthy();
		setNarrow(true);
		await tick();
		expect(screen.getByText("Turn interrupted.")).toBe(textEl);
		expect(textEl.classList.contains("sr-only")).toBe(true);
		expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
		expect(screen.queryAllByRole("button", { name: "Dismiss" })).toHaveLength(
			0,
		);
		expect(run).not.toHaveBeenCalled();
	});

	test("keeps compact live rows stable and restores their actions at desktop widths", async () => {
		const setNarrow = stubWidth(true);
		const run = vi.fn();
		const onDismiss = vi.fn();
		const onOpenWaiting = vi.fn();
		const errorNotice: Notice = {
			...notice(1, "error", "Failed to save."),
			actions: [{ label: "Try again", run }],
		};
		const view = render(NoticeStack, {
			props: {
				notices: [
					errorNotice,
					notice(2, "warning", "Turn interrupted."),
					notice(3, "info", "Signed in."),
				],
				waiting: { count: 1, threadId: "thread-2" },
				onDismiss,
				onOpenWaiting,
			},
		});
		const alert = screen.getByRole("alert");
		expect(alert.textContent).toContain("Failed to save.");
		const collapsedError = screen.getByText("Failed to save.");
		expect(screen.getAllByText("Failed to save.")).toHaveLength(1);
		expect(collapsedError.classList.contains("sr-only")).toBe(true);
		expect(collapsedError.parentElement?.classList.contains("sr-only")).toBe(
			true,
		);
		expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
		expect(screen.queryAllByRole("button", { name: "Dismiss" })).toHaveLength(
			0,
		);
		const collapsedWaiting = screen.getByText(
			"1 request waiting on another thread.",
		);
		const collapsedWarning = screen.getByText("Turn interrupted.");
		const collapsedInfo = screen.getByText("Signed in.");
		expect(
			screen.getAllByText("1 request waiting on another thread."),
		).toHaveLength(1);
		expect(screen.getAllByText("Turn interrupted.")).toHaveLength(1);
		expect(screen.getAllByText("Signed in.")).toHaveLength(1);
		expect(screen.getByRole("status").contains(collapsedWaiting)).toBe(true);
		expect(screen.getByRole("status").contains(collapsedWarning)).toBe(true);
		expect(screen.getByRole("status").contains(collapsedInfo)).toBe(true);
		expect(collapsedWaiting.classList.contains("sr-only")).toBe(true);
		expect(collapsedWarning.classList.contains("sr-only")).toBe(true);
		expect(collapsedInfo.classList.contains("sr-only")).toBe(true);
		expect(collapsedWaiting.parentElement?.classList.contains("sr-only")).toBe(
			true,
		);
		expect(collapsedWarning.parentElement?.classList.contains("sr-only")).toBe(
			true,
		);
		expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
		expect(screen.queryByRole("button")).toBeNull();
		setNarrow(false);
		await tick();
		expect(screen.getByText("Failed to save.")).toBe(collapsedError);
		expect(screen.getByText("1 request waiting on another thread.")).toBe(
			collapsedWaiting,
		);
		expect(screen.getByText("Turn interrupted.")).toBe(collapsedWarning);
		expect(screen.getByText("Signed in.")).toBe(collapsedInfo);
		expect(screen.getAllByText("Failed to save.")).toHaveLength(1);
		expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
		expect(
			screen.getByText("1 request waiting on another thread."),
		).toBeTruthy();
		await fireEvent.click(screen.getByRole("button", { name: "Open thread" }));
		expect(onOpenWaiting).toHaveBeenCalledTimes(1);
		expect(onOpenWaiting).toHaveBeenCalledWith("thread-2");
		expect(screen.getByText("Turn interrupted.")).toBeTruthy();
		expect(screen.getByText("Signed in.")).toBeTruthy();
		await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
		expect(run).toHaveBeenCalledTimes(1);
		setNarrow(true);
		await tick();
		expect(screen.getByText("Failed to save.")).toBe(collapsedError);
		expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
		expect(screen.getByText("1 request waiting on another thread.")).toBe(
			collapsedWaiting,
		);
		expect(screen.getByText("Turn interrupted.")).toBe(collapsedWarning);
		expect(screen.getByText("Signed in.")).toBe(collapsedInfo);
		expect(collapsedWarning.classList.contains("sr-only")).toBe(true);
		expect(screen.queryByRole("button", { name: "Open thread" })).toBeNull();
		expect(screen.queryAllByRole("button", { name: "Dismiss" })).toHaveLength(
			0,
		);
		await view.rerender({
			notices: [errorNotice],
			waiting: none,
			onDismiss,
			onOpenWaiting,
		});
		expect(screen.queryByRole("button")).toBeNull();
		await view.rerender({
			notices: [],
			waiting: none,
			onDismiss,
			onOpenWaiting,
		});
		expect(
			screen.queryAllByRole("button", { name: /(show|hide).*notices/i }),
		).toHaveLength(0);
		vi.unstubAllGlobals();
	});

	test("More prioritizes errors, routes actions and tracks changing waiting requests outside live regions", async () => {
		stubWidth(true);
		const run = vi.fn();
		const onOpenWaiting = vi.fn();
		const onDismiss = vi.fn();
		const props = {
			inMore: true,
			onDismiss,
			onOpenWaiting,
			waiting: { count: 1, threadId: "thread-2" },
			notices: [
				notice(1, "warning", "Turn interrupted."),
				{
					...notice(2, "error", "Failed to save."),
					actions: [{ label: "Try again", run }],
				},
				notice(3, "info", "Signed in."),
			],
		};
		const view = render(NoticeStack, { props });
		expect(screen.queryByRole("alert")).toBeNull();
		expect(screen.queryByRole("status")).toBeNull();
		expect(
			Array.from(view.container.querySelectorAll("p"), (p) => p.textContent),
		).toEqual([
			"Failed to save.",
			"1 request waiting on another thread.",
			"Turn interrupted.",
			"Signed in.",
		]);
		await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
		expect(run).toHaveBeenCalledOnce();
		const [dismiss] = screen.getAllByRole("button", { name: "Dismiss" });
		if (!dismiss) throw new Error("Missing error dismissal");
		await fireEvent.click(dismiss);
		expect(onDismiss).toHaveBeenCalledWith(2);
		await view.rerender({
			...props,
			waiting: { count: 2, threadId: "thread-3" },
		});
		expect(
			screen.getByText("2 requests waiting on another thread."),
		).toBeTruthy();
		await fireEvent.click(screen.getByRole("button", { name: "Open thread" }));
		expect(onOpenWaiting).toHaveBeenCalledWith("thread-3");
		await view.rerender({ ...props, waiting: none, notices: [] });
		expect(screen.queryByRole("button")).toBeNull();
		expect(view.container.textContent?.trim()).toBe("");
		await view.rerender({
			...props,
			waiting: none,
			notices: [notice(7, "warning", "Storage full.")],
		});
		expect(
			screen.getByText("Storage full.").classList.contains("sr-only"),
		).toBe(false);
		expect(screen.getByRole("button", { name: "Dismiss" })).toBeTruthy();
	});

	test("the transcript adds no status region of its own", () => {
		render(NoticeStack, { props: stack("Working") });
		expect(screen.getAllByRole("status")).toHaveLength(1);
		render(Transcript, {
			props: transcript([reply("m1", "partial answer", false)]),
		});
		expect(screen.getAllByRole("status")).toHaveLength(1);
	});
});

function stubWidth(startsNarrow: boolean): (narrow: boolean) => void {
	let narrow = startsNarrow;
	const listeners = new Set<(event: Event) => void>();
	vi.stubGlobal(
		"matchMedia",
		vi.fn((query: string) => ({
			get matches() {
				return query === "(max-width: 52rem)" ? narrow : false;
			},
			media: query,
			onchange: null,
			addEventListener: (
				_type: string,
				listener: (event: Event) => void,
			): void => {
				listeners.add(listener);
			},
			removeEventListener: (
				_type: string,
				listener: (event: Event) => void,
			): void => {
				listeners.delete(listener);
			},
			addListener: vi.fn(),
			removeListener: vi.fn(),
			dispatchEvent: vi.fn(),
		})),
	);
	return (next: boolean): void => {
		narrow = next;
		for (const listener of listeners) {
			listener(new Event("change"));
		}
	};
}

function stack(announcement: string) {
	return {
		notices: [],
		waiting: none,
		onDismiss: vi.fn(),
		onOpenWaiting: vi.fn(),
		announcement,
	};
}

function transcript(items: readonly TranscriptItem[]) {
	return {
		threadId: "thread-1",
		items,
		turnStatus: "inProgress" as const,
		error: null,
		plan: null,
		turnReview: null,
		connected: true,
		childThreadIds: [],
		threads: [],
		userAgent: null,
		starting: false,
		onOpenThread: () => undefined,
		onStart: () => undefined,
		readOutput: vi.fn(),
		loading: false,
		awaitingApproval: new Set<string>(),
	};
}

function reply(id: string, text: string, complete: boolean): TranscriptItem {
	return { id, kind: "agentMessage", text, complete };
}

function announced(): string | null {
	return (
		screen.getByRole("status").querySelector(".sr-only")?.textContent ?? null
	);
}
