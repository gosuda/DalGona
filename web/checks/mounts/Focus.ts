import { mount, tick, unmount } from "svelte";
import "../../src/app.css";
import "#lib/theme/fonts.css";
import App from "#lib/components/App.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import { installTokens } from "#lib/theme/theme.ts";
import type { JsonValue, RpcHandlers } from "#lib/types.ts";

installTokens(document);

const thread = {
	id: "fixture-thread-1",
	name: "Fixture thread",
	preview: "Fixture thread preview",
	status: { type: "idle" },
	updatedAt: 1700000000,
	model: "gpt-fixture",
	cwd: "/home/fixture",
	ephemeral: false,
	modelProvider: "fixture-provider",
	createdAt: 1700000000,
	path: "/home/fixture/fixture-thread-1.jsonl",
	turns: [],
};

const answers: Record<string, JsonValue> = {
	initialize: {
		userAgent: "dalgona-fixture/0.1.0",
		codexHome: "/home/fixture",
		platformFamily: "unix",
		platformOs: "linux",
	},
	"thread/list": { data: [thread], nextCursor: null },
	"thread/resume": {
		approvalPolicy: "never",
		approvalsReviewer: "user",
		cwd: thread.cwd,
		model: thread.model,
		modelProvider: thread.modelProvider,
		sandbox: {
			type: "workspace-write",
			writableRoots: [],
			networkAccess: false,
			excludeTmpdirEnvVar: false,
			excludeSlashTmp: false,
		},
		thread,
	},
	"model/list": { data: [] },
	"config/read": { config: { model: "gpt-fixture" }, origins: {} },
	"dalgona/keywords/list": [],
	"dalgona/settings/read": { version: "a".repeat(64), settings: [] },
	"dalgona/capabilities/read": { sandbox: null },
	"dalgona/auth/providers": { targets: [] },
	"dalgona/advisor/status": [],
};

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
		_params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> {
		const answer = answers[method];
		if (answer === undefined) {
			return Promise.reject(new Error(`no fixture answer for ${method}`));
		}
		return Promise.resolve(parse(answer));
	}

	notify(_method: string, _params: JsonValue): void {}

	respond(_id: string, _result: JsonValue): boolean {
		return true;
	}

	close(): void {}
}

const session = new Session(
	(_url, handlers) => new FixturePort(handlers),
	() => undefined,
);
session.start({
	hash: "#token=dalgona-focus-fixture",
	host: location.host,
	pathname: location.pathname,
	protocol: location.protocol,
	search: location.search,
});
for (
	let attempt = 0;
	attempt < 500 && session.connection !== "connected";
	attempt++
) {
	const delay = Promise.withResolvers<void>();
	setTimeout(delay.resolve, 10);
	await delay.promise;
}
await session.selectThread(thread.id);
if (session.activeThreadId !== thread.id) {
	throw new Error("Focus fixture session never selected the fixture thread");
}
session.transcript = {
	...session.transcript,
	threadId: thread.id,
	items: [
		{
			kind: "fileChange",
			id: "edit",
			turnId: "turn-1",
			status: "completed",
			review: null,
			changes: [
				{
					path: "notes.ts",
					kind: "update",
					diffOmitted: false,
					diff: "@@ -1 +1 @@\n-old\n+new\n",
				},
			],
		},
	],
};

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("Focus mount target #app is missing");
}

let app = mount(App, { target, props: { session } });

async function remount(): Promise<void> {
	await unmount(app);
	session.closePanel();
	localStorage.clear();
	await tick();
	app = mount(App, { target: target as Element, props: { session } });
	await tick();
}

Object.assign(window, { focusFixture: { remount } });
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
