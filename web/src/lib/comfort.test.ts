import { describe, expect, test } from "vitest";
import { NeuroComfortState } from "#lib/comfort.svelte.ts";

describe("NeuroComfortState", () => {
	test("decomposes goals into sequential micro-steps and tracks active step", () => {
		const state = new NeuroComfortState();
		state.steps = [];
		state.decomposeGoal("Read failing test, fix journal tail, run race suite");
		expect(state.steps.map((s) => s.title)).toEqual([
			"Read failing test",
			"fix journal tail",
			"run race suite",
		]);
		expect(state.activeStep?.title).toBe("Read failing test");
		if (state.activeStep) {
			state.toggleStep(state.activeStep.id);
		}
		expect(state.completedSteps).toBe(1);
		expect(state.activeStep?.title).toBe("fix journal tail");
		state.clearCompletedSteps();
		expect(state.steps).toHaveLength(2);
	});

	test("parks thoughts and manages calm non-ticking body-doubling sessions", () => {
		const state = new NeuroComfortState();
		state.parked = [];
		state.parkThought("Check high-contrast border token");
		expect(state.parked).toHaveLength(1);
		expect(state.parked[0]?.text).toBe("Check high-contrast border token");

		state.startBodyDouble("Finish recovery stabilization", 25);
		expect(state.bodyDouble?.goal).toBe("Finish recovery stabilization");
		expect(state.bodyDouble?.durationMinutes).toBe(25);
		state.endBodyDouble();
		expect(state.bodyDouble).toBeNull();
	});
});
