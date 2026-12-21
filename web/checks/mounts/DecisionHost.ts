import { mount, tick } from "svelte";
import "../../src/app.css";
import "#lib/theme/fonts.css";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import {
	applyTheme,
	installTokens,
	parseThemeSetting,
	themeStorageKey,
} from "#lib/theme/theme.ts";
import type {
	AppNotification,
	ApprovalRequest,
	JsonValue,
	RpcHandlers,
} from "#lib/types.ts";
import { parseNotification } from "#lib/validation.ts";
import Fixture from "./DecisionHost.svelte";

installTokens(document);
applyTheme(
	parseThemeSetting(localStorage.getItem(themeStorageKey)),
	document,
	localStorage,
);

type Answer = (params: JsonValue) => JsonValue;

const baseline: Record<string, JsonValue> = {
	approval: "auto",
	"sandbox.mode": "workspace-write",
	"sandbox.writable_roots": [],
	"sandbox.network": "deny",
	"sandbox.on_unavailable": "adaptive",
	tool_mode: "eval-first",
	edit_style: "anchor",
	shell_env: "snapshot",
	usage_reserve_pct: 15,
	verbosity: "medium",
	theme: "auto",
	icons: "auto",
	statusHide: [],
	editReview: false,
	"memory.enabled": true,
	"lsp.enabled": false,
	notifications: true,
	reduce_motion: false,
};

const threadAId = "fixture-a-thread";
const threadBId = "fixture-b-thread";
const threadCId = "fixture-c-thread";

function wireThread(id: string, title: string, cwd: string): JsonValue {
	return {
		id,
		name: title,
		title,
		preview: "",
		status: { type: "idle" },
		updatedAt: 1700000000,
		model: "gpt-fixture",
		cwd,
		ephemeral: false,
		modelProvider: "fixture-provider",
		createdAt: 1700000000,
		path: `/home/fixture/${id}.jsonl`,
		turns: [],
	};
}

const threadA = wireThread(
	threadAId,
	"Parent parser thread",
	"/work/fixture-a",
);
const threadB = wireThread(threadBId, "Child parser thread", "/work/fixture-b");
const threadC = wireThread(threadCId, "Late file thread", "/work/fixture-c");

function threadIdOf(params: JsonValue): string {
	if (
		typeof params !== "object" ||
		params === null ||
		!("threadId" in params)
	) {
		return "";
	}
	const { threadId: id } = params;
	return typeof id === "string" ? id : "";
}

const answers: Record<string, Answer> = {
	initialize: () => ({
		userAgent: "dalgona-fixture/0.1.0",
		codexHome: "/home/fixture",
		platformFamily: "unix",
		platformOs: "linux",
	}),
	"thread/list": () => ({
		data: [threadA, threadB, threadC],
		nextCursor: null,
	}),
	"thread/resume": (params) => {
		const id = threadIdOf(params);
		const base =
			id === threadBId ? threadB : id === threadCId ? threadC : threadA;
		return {
			approvalPolicy: "never",
			approvalsReviewer: "user",
			cwd:
				id === threadBId
					? "/work/fixture-b"
					: id === threadCId
						? "/work/fixture-c"
						: "/work/fixture-a",
			model: "gpt-fixture",
			modelProvider: "fixture-provider",
			sandbox: {
				type: "workspace-write",
				writableRoots: [],
				networkAccess: false,
				excludeTmpdirEnvVar: false,
				excludeSlashTmp: false,
			},
			thread: base,
		};
	},
	"model/list": () => ({ data: [] }),
	"config/read": () => ({ config: { model: "gpt-fixture" }, origins: {} }),
	"dalgona/keywords/list": () => [],
	"dalgona/settings/read": () => ({
		version: "a".repeat(64),
		settings: Object.entries(baseline).map(([key, value]) => ({
			key,
			value,
			defaultValue: value,
			options: key === "icons" ? ["auto", "unicode", "nerd", "ascii"] : [],
		})),
	}),
	"dalgona/capabilities/read": () => ({ sandbox: null }),
	"dalgona/advisor/status": () => [],
};

const responses: [string, JsonValue][] = [];
interface DecisionGlobals {
	__decisionResponses?: [string, JsonValue][];
}

const decisionGlobals = globalThis as DecisionGlobals;
decisionGlobals.__decisionResponses = responses;

class FixturePort implements RpcPort {
	private readonly handlers: RpcHandlers;

	constructor(handlers: RpcHandlers) {
		this.handlers = handlers;
	}

	open(): Promise<void> {
		this.handlers.onStateChange("connected");
		return Promise.resolve();
	}

	call<T>(
		method: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> {
		const answer = answers[method];
		if (answer === undefined) {
			return Promise.reject(new Error(`no fixture answer for ${method}`));
		}
		try {
			return Promise.resolve(parse(answer(params)));
		} catch (error) {
			return Promise.reject(error);
		}
	}

	notify(_method: string, _params: JsonValue): void {}

	respond(id: string, result: JsonValue): boolean {
		responses.push([String(id), result]);
		return true;
	}

	request(request: ApprovalRequest): void {
		this.handlers.onRequest(request);
	}

	deliver(notification: AppNotification): void {
		this.handlers.onNotification(notification);
	}

	close(): void {}
}

class FixtureTransport {
	private port: FixturePort | null = null;

	readonly dial = (_url: string, handlers: RpcHandlers): FixturePort => {
		const port = new FixturePort(handlers);
		this.port = port;
		return port;
	};

	get active(): FixturePort {
		const port = this.port;
		if (port === null) {
			throw new Error("DecisionHost fixture port was never dialed");
		}
		return port;
	}
}

const transport = new FixtureTransport();

const session = new Session(transport.dial, () => undefined);
session.start({
	hash: "#token=dalgona-decisionhost-fixture",
	host: location.host,
	pathname: location.pathname,
	protocol: location.protocol,
	search: location.search,
});
for (
	let attempt = 0;
	attempt < 500 &&
	(session.connection !== "connected" || session.settingValues.length === 0);
	attempt++
) {
	const delay = Promise.withResolvers<void>();
	setTimeout(delay.resolve, 10);
	await delay.promise;
}
if (session.connection !== "connected") {
	throw new Error("DecisionHost fixture session never connected");
}
if (session.settingValues.length === 0) {
	throw new Error("DecisionHost fixture session loaded no settings");
}
await session.selectThread(threadAId);
if (session.activeThreadId !== threadAId) {
	throw new Error("DecisionHost fixture session never selected thread A");
}

const commandLines = Array.from({ length: 40 }, (_entry, index) => {
	const step = index + 1;
	const marker = step === 40 ? "LASTCHILDLINE" : "step";
	return `child-line-${String(step).padStart(2, "0")} npm run parser-check ${marker}`;
});

const requestA: ApprovalRequest = {
	id: "req-a-first",
	method: "item/commandExecution/requestApproval",
	threadId: threadAId,
	turnId: "turn-a",
	itemId: "item-a",
	title: "Run parent command",
	detail: "PARENTLINE1 npm run parent-check",
	reason: null,
};
const requestB: ApprovalRequest = {
	id: "req-b-first",
	method: "item/commandExecution/requestApproval",
	threadId: threadBId,
	turnId: "turn-b",
	itemId: "item-b",
	title: "Run child command",
	detail: commandLines.join("\n"),
	reason: null,
};
const requestLateFile: ApprovalRequest = {
	id: "req-c-late-file",
	method: "item/fileChange/requestApproval",
	threadId: threadCId,
	turnId: "turn-c",
	itemId: "item-c-file",
	title: "Apply file changes?",
	detail: "",
	reason: null,
};

transport.active.request(requestA);
transport.active.request(requestB);
if (!session.requests.some((entry) => entry.id === "req-b-first")) {
	throw new Error("DecisionHost fixture session never received request B");
}
if (!session.requests.some((entry) => entry.id === "req-a-first")) {
	throw new Error("DecisionHost fixture session never received request A");
}

const parsedLatePatch = parseNotification({
	method: "item/fileChange/patchUpdated",
	params: {
		threadId: threadCId,
		turnId: "turn-c",
		itemId: "item-c-file",
		changes: [
			{
				path: "late-file.txt",
				kind: { type: "update" },
				diff: [
					"--- a/late-file.txt",
					"+++ b/late-file.txt",
					"@@ -1 +1 @@",
					"-LATEFILEOLD",
					"+LATEPATCHLINE late file content",
				].join("\n"),
				additions: 1,
				deletions: 1,
			},
		],
	},
});
if (parsedLatePatch === null) {
	throw new Error("DecisionHost fixture late patch notification did not parse");
}
const latePatch: AppNotification = parsedLatePatch;

let lateFileDelivered = false;
const deliverLateFile = (): void => {
	if (lateFileDelivered) {
		return;
	}
	lateFileDelivered = true;
	transport.active.request(requestLateFile);
};

let latePatchDelivered = false;
const deliverLatePatch = (): void => {
	if (latePatchDelivered) {
		return;
	}
	latePatchDelivered = true;
	transport.active.deliver(latePatch);
};

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("DecisionHost mount target #app is missing");
}
mount(Fixture, {
	target,
	props: { session, deliverLateFile, deliverLatePatch },
});
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
