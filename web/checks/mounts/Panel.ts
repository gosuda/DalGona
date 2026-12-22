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
import type { JsonValue, RpcHandlers } from "#lib/types.ts";
import Fixture from "./Panel.svelte";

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

const fixtureThread = {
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

const answers: Record<string, Answer> = {
	initialize: () => ({
		userAgent: "dalgona-fixture/0.1.0",
		codexHome: "/home/fixture",
		platformFamily: "unix",
		platformOs: "linux",
	}),
	"thread/list": () => ({ data: [fixtureThread], nextCursor: null }),
	"thread/resume": () => ({
		approvalPolicy: "never",
		approvalsReviewer: "user",
		cwd: fixtureThread.cwd,
		model: fixtureThread.model,
		modelProvider: fixtureThread.modelProvider,
		sandbox: {
			type: "workspace-write",
			writableRoots: [],
			networkAccess: false,
			excludeTmpdirEnvVar: false,
			excludeSlashTmp: false,
		},
		thread: {
			...fixtureThread,
			turns: [
				{
					id: "fixture-turn-1",
					items: [],
					status: "completed",
					error: null,
					startedAt: 1700000000,
					completedAt: 1700000000,
					durationMs: 0,
				},
			],
		},
	}),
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
	"dalgona/auth/providers": () => ({
		targets: [
			{
				target: { kind: "provider", id: "fixture-provider" },
				displayName: "Fixture Provider",
				signedIn: false,
				flows: ["apiKey"],
			},
		],
	}),
	"dalgona/advisor/status": () => [],
	"dalgona/btw/ask": () => ({
		answer: "Fixture side answer for a synthetic question.",
		model: "gpt-fixture",
	}),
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
	hash: "#token=dalgona-panel-fixture",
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
	throw new Error("Panel fixture session never connected");
}
if (session.settingValues.length === 0) {
	throw new Error("Panel fixture session loaded no settings");
}
await session.selectThread("fixture-thread-1");
if (session.activeThreadId !== "fixture-thread-1") {
	throw new Error("Panel fixture session never selected the fixture thread");
}

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("Panel mount target #app is missing");
}
mount(Fixture, { target, props: { session } });
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
