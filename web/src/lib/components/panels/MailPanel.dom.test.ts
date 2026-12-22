import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import MailPanel from "#lib/components/panels/MailPanel.svelte";
import { Session } from "#lib/session.svelte.ts";
import type { MailStatus } from "#lib/types.ts";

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

function mail(runOnMail: boolean): MailStatus {
	return { runOnMail, pending: 0, autoTurns: 0, heldReason: "" };
}

afterEach(() => {
	cleanup();
});

describe("MailPanel thread switches", () => {
	test("a status read for the previous thread does not replace the current thread status", async () => {
		const session = fakeSession();
		const readA = Promise.withResolvers<MailStatus>();
		vi.spyOn(session, "readMail").mockImplementation(() =>
			session.activeThreadId === "t-1"
				? readA.promise
				: Promise.resolve(mail(false)),
		);
		render(MailPanel, { props: { session, open: true } });
		session.activeThreadId = "t-2";
		expect(await screen.findByText("Run-on-mail is off")).toBeTruthy();
		readA.resolve(mail(true));
		await readA.promise;
		await tick();
		await tick();
		expect(screen.getByText("Run-on-mail is off")).toBeTruthy();
		expect(screen.queryByText("Run-on-mail is on")).toBeNull();
	});

	test("the toggle flips the current thread from its own status after a switch", async () => {
		const session = fakeSession();
		vi.spyOn(session, "readMail").mockImplementation(() =>
			Promise.resolve(mail(session.activeThreadId === "t-1")),
		);
		const setRunOnMail = vi
			.spyOn(session, "setRunOnMail")
			.mockImplementation((runOnMail) => Promise.resolve(mail(runOnMail)));
		render(MailPanel, { props: { session, open: true } });
		expect(await screen.findByText("Run-on-mail is on")).toBeTruthy();
		session.activeThreadId = "t-2";
		expect(await screen.findByText("Run-on-mail is off")).toBeTruthy();
		await fireEvent.click(
			screen.getByRole("button", { name: "Turn run-on-mail on" }),
		);
		expect(setRunOnMail).toHaveBeenCalledWith(true);
		expect(setRunOnMail).not.toHaveBeenCalledWith(false);
	});
});
