import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import FollowupQueue from "#lib/components/FollowupQueue.svelte";

afterEach(cleanup);

function queueRowWith(text: string): HTMLElement {
	const row = screen
		.getAllByRole("listitem")
		.find((element) => element.textContent?.includes(text) === true);
	if (row === undefined) {
		throw new Error(`no queue row containing ${JSON.stringify(text)}`);
	}
	return row;
}

describe("queued follow-ups", () => {
	test("queued follow-ups keep exact-index steer, edit and remove after reordering and show first lines only", async () => {
		const onSteerNow = vi.fn();
		const onEdit = vi.fn();
		const onRemove = vi.fn();
		const longFirstLine = "q".repeat(160);
		const long = `${longFirstLine}\nsecond line stays out of the tray`;
		const short = "short follow-up";
		const { rerender } = render(FollowupQueue, {
			props: {
				items: [long, short],
				running: true,
				onSteerNow,
				onEdit,
				onRemove,
			},
		});
		const list = screen.getByRole("list", { name: "Queued follow-ups" });
		expect(list?.textContent).toContain("short follow-up");
		expect(document.body.textContent).not.toContain("second line");
		expect(screen.queryByText(/second line/)).toBeNull();
		await fireEvent.click(
			within(queueRowWith(short)).getByRole("button", { name: "Steer now" }),
		);
		expect(onSteerNow).toHaveBeenCalledTimes(1);
		expect(onSteerNow).toHaveBeenCalledWith(1);
		await fireEvent.click(
			within(queueRowWith(longFirstLine)).getByRole("button", { name: "Edit" }),
		);
		expect(onEdit).toHaveBeenCalledTimes(1);
		expect(onEdit).toHaveBeenCalledWith(0);
		await rerender({
			items: [short, long],
			running: true,
			onSteerNow,
			onEdit,
			onRemove,
		});
		await fireEvent.click(
			within(queueRowWith(short)).getByRole("button", { name: "Remove" }),
		);
		expect(onRemove).toHaveBeenCalledTimes(1);
		expect(onRemove).toHaveBeenCalledWith(0);
		await rerender({
			items: [short, long],
			running: false,
			onSteerNow,
			onEdit,
			onRemove,
		});
		expect(screen.queryAllByRole("button", { name: /steer/i })).toHaveLength(0);
		expect(screen.getAllByRole("button", { name: /edit/i })).toHaveLength(2);
	});
});
