import { mount, tick } from "svelte";
import "../../src/app.css";
import "#lib/theme/fonts.css";
import { projectThreads } from "#lib/sidebar.ts";
import {
	applyTheme,
	installTokens,
	parseThemeSetting,
	themeStorageKey,
} from "#lib/theme/theme.ts";
import type {
	ServerRequest,
	ThreadSummary,
	ThreadTurnOutcomes,
} from "#lib/types.ts";
import Fixture from "./ThreadIdentity.svelte";

installTokens(document);
applyTheme(
	parseThemeSetting(localStorage.getItem(themeStorageKey)),
	document,
	localStorage,
);

const baseSec = 1_700_000_000;
const nowMs = (baseSec + 7200) * 1000;

const collisionAId = "019c0ffee0alpha가sharedcommonending737";
const collisionBId = "019c0ffee0beta나sharedcommonending737";
const uniqueId = "019c0ffee0unique1";
const longId = "019c0ffee0long001";
const parentId = "019c0ffee0parent1";
const childId = "019c0ffee0child01";
const questionId = "019c0ffee0quest01";
const doneId = "019c0ffee0done001";
const requestOnlyId = "019c0ffee0reqonly";

const longLatin =
	"Parsercleanupwithoutanyspacesinvestigatingtokenizerregressionsacrosslargedirectories";
const longHangul =
	"한국어긴제목입니다이것은줄바꿈이필요한아주긴스레드제목입니다";
const longProject = "dalgonaVeryLongUnbrokenProjectNameThatKeepsGoingOnAndOn";
const longModel =
	"local/very-long-unbroken-model-name-for-wrappable-testing-0123456789";
const collisionTitle = `${longLatin} ${longHangul}`;

const threads: readonly ThreadSummary[] = [
	{
		id: collisionAId,
		title: collisionTitle,
		preview: "",
		status: "idle",
		updatedAt: baseSec + 3600,
		model: longModel,
		cwd: `/work/${longProject}`,
	},
	{
		id: collisionBId,
		title: collisionTitle,
		preview: "",
		status: "idle",
		updatedAt: baseSec + 3600,
		model: longModel,
		cwd: `/work/${longProject}`,
	},
	{
		id: uniqueId,
		title: "Unique parser thread",
		preview: "",
		status: "unknown",
		activeFlags: ["waitingOnApproval", "waitingOnUserInput"],
		updatedAt: baseSec + 7000,
		model: null,
		cwd: "/work/parser",
	},
	{
		id: longId,
		title: `${longLatin} ${longHangul} ${longLatin}`,
		preview: "",
		status: "idle",
		updatedAt: baseSec + 7100,
		model: "gpt-test",
		cwd: "/work/parser",
	},
	{
		id: parentId,
		title: "Parent parser work",
		preview: "",
		status: "active",
		updatedAt: baseSec + 7050,
		model: "gpt-test",
		cwd: "/work/parser",
	},
	{
		id: childId,
		title: "Child approval work",
		preview: "",
		status: "active",
		updatedAt: baseSec + 7150,
		model: longModel,
		cwd: "/work/parser",
	},
	{
		id: questionId,
		title: "Question for parser",
		preview: "",
		status: "active",
		activeFlags: ["waitingOnUserInput"],
		updatedAt: baseSec + 7120,
		model: "gpt-test",
		cwd: "/work/parser",
	},
	{
		id: doneId,
		title: "Finished parser work",
		preview: "",
		status: "idle",
		updatedAt: baseSec + 6900,
		model: "gpt-test",
		cwd: "/work/parser",
	},
];

function approvalRequest(
	id: string,
	threadId: string,
	itemId: string,
): ServerRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId,
		turnId: "turn-fixture",
		itemId,
		title: "Run the parser tests",
		detail: "npm test",
		reason: null,
	};
}

function questionRequest(
	id: string,
	threadId: string,
	itemId: string,
): ServerRequest {
	return {
		id,
		method: "item/tool/requestUserInput",
		threadId,
		turnId: "turn-fixture",
		itemId,
		questions: [
			{
				id: "q-scope",
				header: "Scope",
				question: "Which parser scope should this use?",
				options: [],
				multiSelect: false,
				isOther: true,
			},
		],
	};
}

const requests: readonly ServerRequest[] = [
	approvalRequest("req-child-1", childId, "item-child-1"),
	questionRequest("req-child-2", childId, "item-child-2"),
	approvalRequest("req-child-3", childId, "item-child-3"),
	approvalRequest("req-child-4", childId, "item-child-4"),
	questionRequest("req-question-1", questionId, "item-question-1"),
	approvalRequest("req-only-1", requestOnlyId, "item-only-1"),
];

const knownChildren = { [parentId]: [childId] };
const outcomes: ThreadTurnOutcomes = new Map([[doneId, "completed"]]);

const projected = projectThreads({
	threads,
	requests,
	knownChildren,
	outcomes,
});

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("ThreadIdentity mount target #app is missing");
}
mount(Fixture, {
	target,
	props: { rows: projected.rows, counts: projected.counts, now: nowMs },
});
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
