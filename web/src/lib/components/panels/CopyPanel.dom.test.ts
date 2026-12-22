import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import CopyPanel from "#lib/components/panels/CopyPanel.svelte";
import { Session } from "#lib/session.svelte.ts";
import type { ThreadExportResult } from "#lib/types.ts";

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

afterEach(() => {
	cleanup();
});

describe("CopyPanel export ordering", () => {
	test("an export from the previous thread does not appear after switching threads", async () => {
		const session = fakeSession();
		const exportA = Promise.withResolvers<ThreadExportResult>();
		vi.spyOn(session, "exportThread").mockReturnValue(exportA.promise);
		render(CopyPanel, { props: { session, open: true } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Export Markdown" }),
		);
		expect(screen.getByText("Exporting thread…")).toBeTruthy();
		session.activeThreadId = "t-2";
		await tick();
		exportA.resolve({ content: "thread A body", filename: "thread-a.md" });
		await exportA.promise;
		await tick();
		await tick();
		expect(screen.queryByText("thread-a.md")).toBeNull();
		expect(screen.queryByText("thread A body")).toBeNull();
		expect(screen.queryByText("Exporting thread…")).toBeNull();
	});

	test("the latest requested format wins when an earlier export answers last", async () => {
		const session = fakeSession();
		const markdown = Promise.withResolvers<ThreadExportResult>();
		const json = Promise.withResolvers<ThreadExportResult>();
		vi.spyOn(session, "exportThread").mockImplementation((format) =>
			format === "json" ? json.promise : markdown.promise,
		);
		render(CopyPanel, { props: { session, open: true } });
		await fireEvent.click(
			screen.getByRole("button", { name: "Export Markdown" }),
		);
		await fireEvent.click(screen.getByRole("button", { name: "Export JSON" }));
		json.resolve({ content: '{"json":true}', filename: "thread.json" });
		expect(await screen.findByText("thread.json")).toBeTruthy();
		markdown.resolve({ content: "# markdown", filename: "thread.md" });
		await markdown.promise;
		await tick();
		await tick();
		expect(screen.getByText("thread.json")).toBeTruthy();
		expect(screen.queryByText("thread.md")).toBeNull();
	});
});
