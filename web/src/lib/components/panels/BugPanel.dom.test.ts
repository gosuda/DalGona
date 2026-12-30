import { createHash } from "node:crypto";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import BugPanel from "#lib/components/panels/BugPanel.svelte";
import { RpcError } from "#lib/protocol.ts";
import { Session } from "#lib/session.svelte.ts";
import type { JsonValue } from "#lib/types.ts";

const issueUrl = "https://github.com/gosuda/dalgona/issues/1";
const refused = "preview bundle changed, nothing sent: build a new preview";
const waiting = "Submit waits until the running request ends.";

const sha256 = (content: string): string =>
	createHash("sha256").update(content).digest("hex");

type Answer = (params: Record<string, JsonValue>) => object;

function report(note: string): string {
	return `# [dalgona test] bug report: ${note}\n- Redacted values: 0\n- Product: dalgona\n\n## Note\n\n${note}`;
}

function bugDaemon() {
	const files = new Map<string, string>();
	const sent: string[] = [];
	const answer: Answer = (params) => {
		if (params["submit"] !== true) {
			const note = String(params["note"] ?? "");
			const content = report(note);
			const bundlePath = `/home/bug-bundles/bug-${files.size + 1}.md`;
			files.set(bundlePath, content);
			return {
				bundlePath,
				title: `[dalgona test] bug report: ${note}`,
				body: content,
				digest: sha256(content),
				redactedCount: 0,
			};
		}
		const content = files.get(String(params["bundlePath"]));
		if (content === undefined || params["digest"] !== sha256(content)) {
			throw new RpcError(-32600, refused);
		}
		sent.push(content);
		return { bundlePath: params["bundlePath"], issueUrl, redactedCount: 0 };
	};
	return { files, sent, answer };
}

function bugSession(answer: Answer): Session {
	const port = {
		open: () => Promise.resolve(),
		notify: () => undefined,
		call: async <T>(
			_method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => parse(await answer(params as Record<string, JsonValue>)),
		respond: () => true,
		close: () => undefined,
	};
	const session = new Session(
		() => port,
		() => undefined,
	);
	vi.spyOn(session["conn"], "requireClient").mockReturnValue(port);
	return session;
}

const build = () =>
	fireEvent.click(
		screen.getByRole("button", { name: "Build redacted preview" }),
	);
const submit = () =>
	fireEvent.click(screen.getByRole("button", { name: "Submit report" }));
const edit = (value: string) =>
	fireEvent.input(screen.getByRole("textbox"), { target: { value } });
const shownBody = (): string => {
	const label = screen.getByText("Issue body");
	return label.nextElementSibling?.textContent ?? "";
};

async function previewAndConsent(): Promise<void> {
	await fireEvent.click(
		screen.getByRole("button", { name: "Build redacted preview" }),
	);
	await fireEvent.click(await screen.findByRole("checkbox"));
}

describe("BugPanel sends only the approved report", () => {
	afterEach(() => {
		cleanup();
		vi.restoreAllMocks();
	});

	test("an unchanged preview arrives byte for byte under its shown title", async () => {
		const daemon = bugDaemon();
		render(BugPanel, {
			props: { session: bugSession(daemon.answer), open: true },
		});
		await edit("dock drift");
		await previewAndConsent();
		const previewed = [...daemon.files.values()];
		expect(shownBody()).toBe(previewed[0]);
		expect(
			screen.getByText("[dalgona test] bug report: dock drift"),
		).toBeTruthy();
		await submit();
		await waitFor(() => {
			expect(daemon.sent).toEqual(previewed);
		});
		expect(await screen.findByRole("link", { name: issueUrl })).toBeTruthy();
		expect(screen.getByRole("alert").textContent).toBe("");
	});

	test("a changed file is not sent and the reason stays visible", async () => {
		const daemon = bugDaemon();
		render(BugPanel, {
			props: { session: bugSession(daemon.answer), open: true },
		});
		await previewAndConsent();
		const previewedBody = shownBody();
		for (const path of daemon.files.keys()) {
			daemon.files.set(path, "unreviewed bytes");
		}
		await submit();
		await waitFor(() => {
			expect(screen.getByRole("alert").textContent).toContain(refused);
		});
		expect(screen.getByRole("alert").textContent).toContain("Report not sent");
		expect(screen.getByRole("alert").textContent).not.toContain(
			"The result is unknown",
		);
		expect(screen.queryByRole("button", { name: "Check again" })).toBeNull();
		expect(daemon.sent).toEqual([]);
		expect(shownBody()).toBe(previewedBody);
		await fireEvent.click(
			screen.getByRole("button", { name: "Rebuild preview" }),
		);
		await fireEvent.click(await screen.findByRole("checkbox"));
		await submit();
		await waitFor(() => {
			expect(daemon.sent).toEqual([report("")]);
		});
	});

	test("a note edit while the preview loads discards that preview", async () => {
		const daemon = bugDaemon();
		const stale = Promise.withResolvers<object>();
		let first = true;
		const session = bugSession((params) => {
			if (!first) return daemon.answer(params);
			first = false;
			return stale.promise;
		});
		render(BugPanel, { props: { session, open: true } });
		await edit("dock drift");
		await build();
		await edit("edited note");
		stale.resolve({
			bundlePath: "/home/bug-bundles/stale.md",
			title: "stale title",
			body: "stale body",
			digest: "a".repeat(64),
			redactedCount: 1,
		});
		await waitFor(() => {
			expect(
				screen.getByRole("button", { name: "Build redacted preview" }),
			).toBeTruthy();
		});
		expect(screen.queryByText("stale title")).toBeNull();
		expect(screen.queryByRole("checkbox")).toBeNull();
		await build();
		expect(
			await screen.findByText("[dalgona test] bug report: edited note"),
		).toBeTruthy();
	});

	test("the note cannot change while the report is being sent", async () => {
		const daemon = bugDaemon();
		const session = bugSession(daemon.answer);
		render(BugPanel, { props: { session, open: true } });
		await edit("dock drift");
		await previewAndConsent();
		const port = session["conn"].requireClient();
		const held = Promise.withResolvers<object>();
		vi.spyOn(port, "call")
			.mockReturnValueOnce(held.promise)
			.mockImplementationOnce(port.call);
		await submit();
		expect(screen.getByRole<HTMLTextAreaElement>("textbox").disabled).toBe(
			true,
		);
		await waitFor(() => {
			expect(screen.getByText(waiting)).toBeTruthy();
		});
		held.resolve({ bundlePath: "/x", issueUrl, redactedCount: 0 });
		expect(await screen.findByRole("link", { name: issueUrl })).toBeTruthy();
		expect(screen.getByRole("alert").textContent).toBe("");
	});

	test.each(["sent", "refused"] as const)(
		"the result of a %s report stays visible after an edit or a thread switch",
		async (outcome) => {
			const daemon = bugDaemon();
			const session = bugSession((params) => {
				if (params["submit"] !== true) return daemon.answer(params);
				if (outcome === "refused") throw new RpcError(-32600, refused);
				return { bundlePath: "x", issueUrl, redactedCount: 0 };
			});
			render(BugPanel, { props: { session, open: true } });
			await previewAndConsent();
			await submit();
			const outcomeVisible = () =>
				outcome === "sent"
					? screen.queryByRole("link", { name: issueUrl }) !== null
					: (screen.getByRole("alert").textContent?.includes(refused) ?? false);
			await waitFor(() => {
				expect(outcomeVisible()).toBe(true);
			});
			session.activeThreadId = "t-2";
			await edit("edited");
			expect(outcomeVisible()).toBe(true);
		},
	);

	test.each([
		{ name: "no title and no body", partial: {} },
		{ name: "no title", partial: { body: "# body" } },
		{ name: "no body", partial: { title: "title" } },
	])("a preview with $name is refused", async ({ partial }) => {
		const session = bugSession(() => ({
			bundlePath: "/tmp/old.md",
			digest: "a".repeat(64),
			redactedCount: 1,
			...partial,
		}));
		render(BugPanel, { props: { session, open: true } });
		await build();
		await waitFor(() => {
			expect(screen.getByRole("alert").textContent).toContain("Update dalgona");
		});
		expect(screen.queryByText("/tmp/old.md")).toBeNull();
		expect(screen.queryByRole("checkbox")).toBeNull();
		expect(screen.queryByRole("button", { name: "Submit report" })).toBeNull();
	});

	test("a disabled submit explains itself", async () => {
		const daemon = bugDaemon();
		render(BugPanel, {
			props: { session: bugSession(daemon.answer), open: true },
		});
		const submitButton = () =>
			screen.getByRole("button", { name: "Submit report" });
		await build();
		const reason = await screen.findByText(
			"Submit is unavailable until you consent to sending the report above.",
		);
		expect(submitButton().getAttribute("aria-disabled")).toBe("true");
		expect(submitButton().getAttribute("aria-describedby")).toBe(reason.id);
		await fireEvent.click(screen.getByRole("checkbox"));
		expect(submitButton().hasAttribute("aria-disabled")).toBe(false);
		expect(
			screen.queryByText(
				"Submit is unavailable until you consent to sending the report above.",
			),
		).toBeNull();
	});

	test("a lost reply is unknown, keeps the report and checks the same digest", async () => {
		const daemon = bugDaemon();
		const checked: (JsonValue | undefined)[] = [];
		const session = bugSession((params) => {
			if (params["submit"] !== true) return daemon.answer(params);
			checked.push(params["digest"]);
			if (checked.length === 1) throw new Error("connection lost");
			return { bundlePath: "x", issueUrl, redactedCount: 0 };
		});
		render(BugPanel, { props: { session, open: true } });
		await edit("dock drift");
		await previewAndConsent();
		await submit();
		await waitFor(() => {
			expect(screen.getByRole("alert").textContent).toContain(
				"The result is unknown",
			);
		});
		expect(screen.getByRole("alert").textContent).not.toContain("not sent");
		expect(shownBody()).toBe(report("dock drift"));
		expect(screen.queryByRole("button", { name: "Submit report" })).toBeNull();
		await fireEvent.click(screen.getByRole("button", { name: "Check again" }));
		expect(await screen.findByRole("link", { name: issueUrl })).toBeTruthy();
		expect(checked).toEqual([
			sha256(report("dock drift")),
			sha256(report("dock drift")),
		]);
		expect(shownBody()).toBe(report("dock drift"));
		expect(screen.getByRole("alert").textContent).toBe("");
	});

	test.each(["sent", "unknown"] as const)(
		"closing and reopening keeps a %s report",
		async (outcome) => {
			const daemon = bugDaemon();
			const session = bugSession((params) => {
				if (params["submit"] !== true) return daemon.answer(params);
				if (outcome === "unknown") throw new Error("connection lost");
				return { bundlePath: "x", issueUrl, redactedCount: 0 };
			});
			const view = render(BugPanel, { props: { session, open: true } });
			await previewAndConsent();
			await submit();
			const kept = () =>
				outcome === "sent"
					? screen.queryByRole("link", { name: issueUrl }) !== null
					: screen.queryByRole("button", { name: "Check again" }) !== null;
			await waitFor(() => {
				expect(kept()).toBe(true);
			});
			await view.rerender({ session, open: false });
			await view.rerender({ session, open: true });
			expect(kept()).toBe(true);
			expect(shownBody()).toBe(report(""));
		},
	);

	test("a new preview clears the earlier send result", async () => {
		const daemon = bugDaemon();
		const session = bugSession((params) => {
			if (params["submit"] !== true) return daemon.answer(params);
			throw new Error("connection lost");
		});
		render(BugPanel, { props: { session, open: true } });
		await previewAndConsent();
		await submit();
		await screen.findByRole("button", { name: "Check again" });
		await build();
		expect(await screen.findByRole("checkbox")).toBeTruthy();
		expect(screen.getByRole("alert").textContent).toBe("");
		expect(screen.queryByRole("button", { name: "Check again" })).toBeNull();
	});
});
