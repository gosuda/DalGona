import { describe, expect, test } from "vitest";
import {
	familyHeads,
	forgetPatchChanges,
	itemDisplayStatus,
	itemsAwaitingApproval,
	type KnownChildThreads,
	patchChangesFor,
	recordChildThread,
	recordPatchChanges,
	transcriptForThread,
} from "./reducer";
import { Session } from "./session.svelte";
import type { ApprovalRequest, FileChange, ThreadDetail } from "./types";

const childRequest: ApprovalRequest = {
	id: "child-request-1",
	method: "item/commandExecution/requestApproval",
	threadId: "child-9",
	turnId: "turn-9",
	itemId: "cmd-9",
	title: "Run ls",
	detail: "ls",
	reason: null,
};

function parentDetail(id: string): ThreadDetail {
	return {
		summary: {
			id,
			title: "notes",
			preview: "notes",
			status: "idle",
			updatedAt: 10,
			model: "gpt",
			cwd: "/work",
		},
		turns: [],
	};
}

function parentSession(known: KnownChildThreads): Session {
	const session = new Session(() => {
		throw new Error("unexpected connection");
	});
	session.activeThreadId = "thread-1";
	session.knownChildren = known;
	return session;
}

describe("child approvals", () => {
	test("still hides approvals from unrelated threads", () => {
		const session = parentSession(recordChildThread({}, "thread-1", "child-9"));
		session.requests = [{ ...childRequest, threadId: "thread-2" }];
		expect(session.currentRequest).toBeNull();
		expect(session.openRequests).toEqual([]);
	});

	test("keeps a child approval visible after the parent reopens", () => {
		let known: KnownChildThreads = {};
		known = recordChildThread(known, "thread-1", "child-9");
		const session = parentSession(known);
		session.requests = [childRequest];
		const reopened = transcriptForThread(parentDetail("thread-1"), known);
		expect(session.currentRequest).toBe(childRequest);
		const waiting = itemsAwaitingApproval(
			session.requests,
			reopened.threadId,
			reopened.childThreadIds,
		);
		const item = {
			status: "inProgress",
			id: childRequest.itemId,
			turnId: childRequest.turnId,
		};
		expect(itemDisplayStatus(item, childRequest.threadId, waiting)).toBe(
			"awaitingApproval",
		);
		expect(itemDisplayStatus(item, reopened.threadId, waiting)).toBe(
			"inProgress",
		);
	});

	test("keeps one family head across a parent, child and grandchild and promotes the child after release", () => {
		const known = recordChildThread(
			recordChildThread({}, "thread-1", "child-9"),
			"child-9",
			"grand-3",
		);
		const parentRequest: ApprovalRequest = {
			...childRequest,
			id: "parent-request-1",
			threadId: "thread-1",
		};
		const grandchildRequest: ApprovalRequest = {
			...childRequest,
			id: "grand-request-1",
			threadId: "grand-3",
			itemId: "cmd-grand",
		};
		const session = parentSession(known);
		session.requests = [grandchildRequest, childRequest, parentRequest];
		expect(session.openRequests).toEqual([
			grandchildRequest,
			childRequest,
			parentRequest,
		]);
		expect(session.decisionHeads).toEqual([grandchildRequest]);
		expect(session.currentRequest).toBe(grandchildRequest);
		session.requests = [childRequest, parentRequest];
		expect(session.decisionHeads).toEqual([childRequest]);
		expect(session.currentRequest).toBe(childRequest);
	});

	test("preserves a pinned child request over an older parent request in the same family", () => {
		const known = recordChildThread({}, "thread-1", "child-9");
		const parentRequest: ApprovalRequest = {
			...childRequest,
			id: "parent-request-1",
			threadId: "thread-1",
		};
		const requests = [parentRequest, childRequest];
		const heads = familyHeads(requests, known, childRequest);
		expect(heads).toEqual([childRequest]);
		expect(heads[0]).toBe(childRequest);
	});

	test("keeps patch changes for a child request separate from the parent request with the same turn and item", () => {
		const changesA: FileChange[] = [
			{ path: "a.ts", diff: "diff a", kind: "modified", diffOmitted: false },
		];
		const changesB: FileChange[] = [
			{ path: "b.ts", diff: "diff b", kind: "modified", diffOmitted: false },
		];
		let patches = recordPatchChanges(
			{},
			"thread-1",
			childRequest.turnId,
			childRequest.itemId,
			changesA,
		);
		patches = recordPatchChanges(
			patches,
			childRequest.threadId,
			childRequest.turnId,
			childRequest.itemId,
			changesB,
		);
		expect(
			patchChangesFor(
				patches,
				"thread-1",
				childRequest.turnId,
				childRequest.itemId,
			),
		).toStrictEqual(changesA);
		expect(
			patchChangesFor(
				patches,
				childRequest.threadId,
				childRequest.turnId,
				childRequest.itemId,
			),
		).toStrictEqual(changesB);
		patches = forgetPatchChanges(patches, childRequest);
		expect(
			patchChangesFor(
				patches,
				childRequest.threadId,
				childRequest.turnId,
				childRequest.itemId,
			),
		).toBeNull();
		expect(
			patchChangesFor(
				patches,
				"thread-1",
				childRequest.turnId,
				childRequest.itemId,
			),
		).toStrictEqual(changesA);
	});

	test("keeps one head when recordChildThread links a shared child into a cycle across two parents", () => {
		let known: KnownChildThreads = {};
		known = recordChildThread(known, "root-1", "child-9");
		known = recordChildThread(known, "root-2", "child-9");
		known = recordChildThread(known, "child-9", "root-1");
		const rootTwoRequest: ApprovalRequest = {
			...childRequest,
			id: "root-2-request",
			threadId: "root-2",
			itemId: "cmd-root-2",
		};
		const rootOneRequest: ApprovalRequest = {
			...childRequest,
			id: "root-1-request",
			threadId: "root-1",
			itemId: "cmd-root-1",
		};
		const heads = familyHeads(
			[rootTwoRequest, childRequest, rootOneRequest],
			known,
			null,
		);
		expect(heads).toEqual([rootTwoRequest, childRequest]);
		expect(heads[0]).toBe(rootTwoRequest);
		expect(heads[1]).toBe(childRequest);
		expect(familyHeads([rootOneRequest, childRequest], known, null)).toEqual([
			rootOneRequest,
		]);
	});

	test("scopes reopened child links to the reopened thread", () => {
		let known: KnownChildThreads = {};
		known = recordChildThread(known, "thread-1", "child-9");
		const reopened = transcriptForThread(parentDetail("thread-2"), known);
		expect(reopened.childThreadIds).toEqual([]);
	});
});
