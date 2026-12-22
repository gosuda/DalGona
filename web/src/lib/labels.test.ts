import { describe, expect, test } from "vitest";
import {
	countLabel,
	requestWaitingReason,
	stateKey,
	waitingFlagReasons,
	waitingReason,
} from "./labels";
import { QUESTION_METHOD } from "./types";

describe("countLabel", () => {
	test("countLabel uses singular and plural forms", () => {
		expect(countLabel(1, "request", "requests")).toBe("1 request");
		expect(countLabel(2, "request", "requests")).toBe("2 requests");
		expect(countLabel(0, "request", "requests")).toBe("0 requests");
	});
});

describe("state words", () => {
	test("maps a thread that is working to Working", () => {
		expect(stateKey("active")).toBe("inProgress");
	});

	test("maps a thread waiting on a user answer or an approval to Waiting", () => {
		expect(stateKey("active", ["waitingOnUserInput"])).toBe("awaitingApproval");
		expect(stateKey("active", ["waitingOnApproval"])).toBe("awaitingApproval");
		expect(stateKey("active", [])).toBe("inProgress");
	});

	test("maps an idle thread to Ready", () => {
		expect(stateKey("idle")).toBe("idle");
	});

	test("leaves unknown unclaimed with null while notLoaded maps to idle", () => {
		expect(stateKey("unknown")).toBeNull();
		expect(stateKey("notLoaded")).toBe("idle");
	});
});

describe("waiting reasons", () => {
	test("waitingFlagReasons returns distinct reasons in flag order and ignores unrelated flags", () => {
		expect(
			waitingFlagReasons([
				"waitingOnApproval",
				"waitingOnUserInput",
				"waitingOnApproval",
				"unrelatedFlag",
			]),
		).toEqual(["needs approval", "needs an answer"]);
		expect(
			waitingFlagReasons(["waitingOnUserInput", "waitingOnApproval"]),
		).toEqual(["needs an answer", "needs approval"]);
		expect(waitingFlagReasons([])).toEqual([]);
	});

	test("waitingReason returns the first flag reason or null", () => {
		expect(waitingReason(["waitingOnApproval", "waitingOnUserInput"])).toBe(
			"needs approval",
		);
		expect(waitingReason(["waitingOnUserInput"])).toBe("needs an answer");
		expect(waitingReason([])).toBeNull();
	});

	test("requestWaitingReason maps approval methods to approval and the question method to an answer", () => {
		expect(
			requestWaitingReason({
				method: "item/commandExecution/requestApproval",
			}),
		).toBe("needs approval");
		expect(
			requestWaitingReason({ method: "item/fileChange/requestApproval" }),
		).toBe("needs approval");
		expect(requestWaitingReason({ method: QUESTION_METHOD })).toBe(
			"needs an answer",
		);
	});
});
