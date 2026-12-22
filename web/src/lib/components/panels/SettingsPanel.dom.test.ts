import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import SettingsPanel from "#lib/components/panels/SettingsPanel.svelte";
import { RpcError } from "#lib/protocol.ts";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type { JsonValue, RpcHandlers } from "#lib/types.ts";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

type Answer = (params: JsonValue) => JsonValue;

interface Call {
	readonly method: string;
	readonly params: JsonValue;
}

class RecordingPort implements RpcPort {
	private readonly log: Call[] = [];
	private readonly handlers: RpcHandlers;
	private readonly table: Record<string, Answer>;

	constructor(handlers: RpcHandlers, table: Record<string, Answer>) {
		this.handlers = handlers;
		this.table = table;
	}

	get calls(): readonly Call[] {
		return this.log;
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
		this.log.push({ method, params });
		const answer = this.table[method];
		if (answer === undefined) {
			return Promise.reject(new Error(`no answer for ${method}`));
		}
		return Promise.resolve(parse(answer(params)));
	}

	notify(_method: string, _params: JsonValue): void {}
	respond(_id: string, _result: JsonValue): boolean {
		return true;
	}
	close(): void {}
}

interface RawEditsParams {
	readonly edits?: JsonValue;
}

interface RawEdit {
	readonly keyPath?: JsonValue;
	readonly value?: JsonValue;
}

function isRecord<T extends object>(value: unknown): value is T {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isList(value: JsonValue | undefined): value is readonly JsonValue[] {
	return Array.isArray(value);
}

function editsOf(params: JsonValue): { keyPath: string; value: JsonValue }[] {
	if (!isRecord<RawEditsParams>(params)) return [];
	const { edits } = params;
	if (!isList(edits)) return [];
	return edits.flatMap((edit) => {
		if (!isRecord<RawEdit>(edit)) return [];
		const { keyPath, value } = edit;
		if (typeof keyPath !== "string") return [];
		return [{ keyPath, value: value ?? null }];
	});
}

function settingsRead(
	values: Record<string, JsonValue>,
	version?: string,
	iconOptions: readonly string[] = ["auto", "unicode", "nerd", "ascii"],
): JsonValue {
	return {
		...(version === undefined ? {} : { version }),
		settings: Object.entries(values).map(([key, value]) => ({
			key,
			value,
			defaultValue: value,
			options: key === "icons" ? iconOptions : [],
		})),
	};
}

function savedSettings(
	saved: Record<string, JsonValue>,
	reads: Record<string, JsonValue> = saved,
): Record<string, Answer> {
	return {
		initialize: () => ({
			userAgent: "dalgona/0.1.0",
			codexHome: "/home/dev/.codex",
			platformFamily: "linux",
			platformOs: "linux",
		}),
		"dalgona/settings/read": () => settingsRead(reads),
		"config/batchWrite": (params) => {
			for (const edit of editsOf(params)) saved[edit.keyPath] = edit.value;
			return { filePath: "/home/settings.toml", status: "ok", version: "v2" };
		},
	};
}

async function openSettings(
	initial: Record<string, JsonValue>,
	options: {
		readonly answers?: Record<string, Answer>;
		readonly staleRead?: boolean;
		readonly desktopNotifications?: "off" | "on" | "blocked" | "unsupported";
	} = {},
): Promise<{
	readonly session: Session;
	readonly ports: RecordingPort[];
	readonly applied: string[];
}> {
	const saved = { ...initial };
	const reads = options.staleRead === true ? { ...initial } : saved;
	const ports: RecordingPort[] = [];
	const applied: string[] = [];
	const dial = (_url: string, handlers: RpcHandlers): RpcPort => {
		const port = new RecordingPort(handlers, {
			...savedSettings(saved, reads),
			...options.answers,
		});
		ports.push(port);
		return port;
	};
	const session = new Session(dial, (setting) => applied.push(setting));
	if (options.desktopNotifications !== undefined) {
		session.desktopNotifications = options.desktopNotifications;
	}
	session.start({
		hash: "#token=test",
		host: "127.0.0.1:1",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	await vi.waitFor(() => {
		expect(session.settingValues).toHaveLength(Object.keys(initial).length);
	});
	renderSettings(session);
	return { session, ports, applied };
}

function renderSettings(session: Session): void {
	session.openPanel("settings");
	render(SettingsPanel, {
		props: {
			session,
			open: true,
			onClose: () => session.closePanel(),
		},
	});
}

const dalgonaBaseline: Record<string, JsonValue> = {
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

const dalBaseline: Record<string, JsonValue> = {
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
	notifications: true,
	reduce_motion: false,
};

function batchCalls(port: RecordingPort | undefined): JsonValue[] {
	return (port?.calls ?? [])
		.filter((call) => call.method === "config/batchWrite")
		.map((call) => call.params);
}

function renderedSettingKeys(): string[] {
	return Array.from(
		document.querySelectorAll<HTMLElement>("[data-setting-row]"),
	).map((node) => node.getAttribute("data-setting-row") ?? "");
}

function visibleSettingKeys(): string[] {
	return Array.from(
		document.querySelectorAll<HTMLElement>("[data-setting-row]"),
	)
		.filter(
			(node) => !node.hidden && !node.closest<HTMLElement>("section")?.hidden,
		)
		.map((node) => node.getAttribute("data-setting-row") ?? "");
}

describe("settings panel", () => {
	test("renders dalgona settings in server order and keeps desktop permission with Notifications", async () => {
		await openSettings(dalgonaBaseline, { desktopNotifications: "off" });
		const keys = renderedSettingKeys();
		expect(keys).toEqual([
			"approval",
			"sandbox.mode",
			"sandbox.writable_roots",
			"sandbox.network",
			"sandbox.on_unavailable",
			"tool_mode",
			"edit_style",
			"shell_env",
			"usage_reserve_pct",
			"verbosity",
			"theme",
			"icons",
			"statusHide",
			"editReview",
			"memory.enabled",
			"lsp.enabled",
			"notifications",
			"reduce_motion",
		]);
		expect(screen.getByLabelText("Language server")).toBeTruthy();
		const notificationsRow = document.querySelector<HTMLElement>(
			'[data-setting-row="notifications"]',
		);
		expect(
			notificationsRow?.querySelector(".desktop-notifications"),
		).not.toBeNull();
		expect(
			screen.getByRole("button", { name: "Allow desktop notifications" }),
		).toBeTruthy();
	});

	test("search finds the desktop permission action inside server notifications", async () => {
		await openSettings(dalgonaBaseline, { desktopNotifications: "off" });
		const name = "Allow desktop notifications";
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await fireEvent.input(search, { target: { value: name } });
		expect(screen.getByRole("button", { name })).toBeTruthy();
	});

	test("renders dal settings without the dalgona-only features", async () => {
		await openSettings(dalBaseline, { desktopNotifications: "off" });
		const keys = renderedSettingKeys();
		expect(keys).toEqual([
			"approval",
			"sandbox.mode",
			"sandbox.writable_roots",
			"sandbox.network",
			"sandbox.on_unavailable",
			"tool_mode",
			"edit_style",
			"shell_env",
			"usage_reserve_pct",
			"verbosity",
			"theme",
			"icons",
			"statusHide",
			"notifications",
			"reduce_motion",
		]);
		expect(screen.queryByLabelText("Review edits")).toBeNull();
		expect(screen.queryByLabelText("Memory")).toBeNull();
		expect(screen.queryByLabelText("Language server")).toBeNull();
		expect(
			screen.getByRole("checkbox", { name: "Notifications" }),
		).toBeTruthy();
	});

	test.each([false, true])(
		"saves ASCII and changes terminal motion from %s without changing browser preferences",
		async (reduced) => {
			const { session, ports, applied } = await openSettings(
				{ icons: "unicode", notifications: true, reduce_motion: reduced },
				{ desktopNotifications: "off" },
			);
			const permission = vi.spyOn(session, "requestDesktopNotifications");
			const icons = screen.getByRole<HTMLSelectElement>("combobox", {
				name: "Icons",
				description: /terminal/i,
			});
			expect(Array.from(icons.options, (option) => option.textContent)).toEqual(
				["Auto", "Unicode", "Nerd", "ASCII"],
			);
			const motion = screen.getByRole("checkbox", {
				name: "Reduce motion",
				description: /terminal/i,
				checked: reduced,
			});
			const user = userEvent.setup();
			await user.selectOptions(icons, "ascii");
			await user.click(motion);
			await user.click(screen.getByRole("button", { name: "Save" }));
			await vi.waitFor(() => expect(session.panel).toBeNull());
			expect(batchCalls(ports[0])).toEqual([
				{
					edits: [
						{ keyPath: "icons", value: "ascii", mergeStrategy: "replace" },
						{
							keyPath: "reduce_motion",
							value: !reduced,
							mergeStrategy: "replace",
						},
					],
				},
			]);
			expect(permission).not.toHaveBeenCalled();
			expect(session.desktopNotifications).toBe("off");
			expect(session.notificationsEnabled).toBe(true);
			expect(applied).toEqual([]);
			cleanup();
			renderSettings(session);
			expect(screen.getByLabelText("Icons")).toHaveProperty("value", "ascii");
			expect(screen.getByLabelText("Reduce motion")).toHaveProperty(
				"checked",
				!reduced,
			);
		},
	);

	test.each([{}, { options: [] }])(
		"keeps legacy icon choices when no choices are advertised: %j",
		async (metadata) => {
			const { ports } = await openSettings(
				{ icons: "nerd" },
				{
					answers: {
						"dalgona/settings/read": () => ({
							settings: [
								{
									key: "icons",
									value: "nerd",
									defaultValue: "auto",
									...metadata,
								},
							],
						}),
					},
				},
			);
			const icons = screen.getByRole<HTMLSelectElement>("combobox", {
				name: "Icons",
			});
			expect(Array.from(icons.options, (option) => option.value)).toEqual([
				"auto",
				"unicode",
				"nerd",
			]);
			expect(icons.value).toBe("nerd");
			expect(screen.queryByLabelText("Reduce motion")).toBeNull();
			await fireEvent.change(icons, { target: { value: "unicode" } });
			await fireEvent.click(screen.getByRole("button", { name: "Save" }));
			expect(batchCalls(ports[0])).toEqual([
				{
					edits: [
						{ keyPath: "icons", value: "unicode", mergeStrategy: "replace" },
					],
				},
			]);
		},
	);

	test("a refresh withdrawing ASCII prevents saving it and preserves other dirty fields", async () => {
		const initial = { icons: "auto", reduce_motion: false };
		const version = "b".repeat(64);
		let current = settingsRead(initial, "a".repeat(64));
		const { session, ports } = await openSettings(initial, {
			answers: {
				"dalgona/settings/read": () => current,
				"dalgona/preset/set": () => ({}),
			},
		});
		const icons = screen.getByRole<HTMLSelectElement>("combobox", {
			name: "Icons",
		});
		await fireEvent.change(icons, { target: { value: "ascii" } });
		await fireEvent.click(screen.getByLabelText("Reduce motion"));
		current = settingsRead(initial, version, ["nerd", "auto"]);
		await session.setPreset("balanced", "global");
		const save = screen.getByRole("button", { name: "Save" });
		await fireEvent.click(save);
		expect(batchCalls(ports[0])).toEqual([]);
		expect(document.activeElement).toBe(icons);
		expect(
			Array.from(icons.options)
				.filter((option) => !option.disabled)
				.map((option) => option.value),
		).toEqual(["nerd", "auto"]);
		await fireEvent.change(icons, { target: { value: "auto" } });
		await fireEvent.click(save);
		expect(batchCalls(ports[0])).toEqual([
			{
				expectedVersion: version,
				edits: [
					{ keyPath: "reduce_motion", value: true, mergeStrategy: "replace" },
				],
			},
		]);
	});

	test("does not expose model roles or approval deciders as settings", async () => {
		await openSettings({
			theme: "auto",
			"roles.smol": "provider/model",
			"approval_decider.decider": "llm:smol",
		});
		expect(screen.getByLabelText("Theme")).toBeTruthy();
		expect(screen.queryAllByRole("textbox")).toEqual([]);
		expect(screen.queryAllByRole("combobox")).toHaveLength(1);
	});

	test("approval choices explain who decides before selection", async () => {
		await openSettings({ approval: "auto" });
		const approval = screen.getByRole("combobox", { name: "Approval" });
		for (const [mode, consequence] of [
			["auto", /automatic|decider/i],
			["ask", /you|your/i],
			["yolo", /(?:without|no|skip\w*) (?:approval )?prompts/i],
		] as const) {
			const option = approval.querySelector(`option[value="${mode}"]`);
			expect.soft(option?.textContent).toMatch(consequence);
		}
	});

	test("saving approval explains that open threads keep their policies", async () => {
		const { session } = await openSettings({ approval: "auto" });
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "ask" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => expect(session.panel).toBeNull());
		expect(session.notices.at(-1)?.text).toBe(
			"Settings saved. Open threads keep their approval and sandbox.",
		);
	});

	test("a refresh during editing cannot turn untouched fields into writes", async () => {
		const initial = { approval: "auto", theme: "auto", usage_reserve_pct: 15 };
		const updated = { ...initial, theme: "night", usage_reserve_pct: 35 };
		const version = "b".repeat(64);
		let current = settingsRead(initial, "a".repeat(64));
		const { session, ports } = await openSettings(initial, {
			answers: {
				"dalgona/settings/read": () => current,
				"dalgona/preset/set": () => ({}),
			},
		});
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "ask" },
		});
		current = settingsRead(updated, version);
		await session.setPreset("balanced", "global");
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => expect(session.panel).toBeNull());
		expect(batchCalls(ports[0])).toEqual([
			{
				expectedVersion: version,
				edits: [
					{ keyPath: "approval", value: "ask", mergeStrategy: "replace" },
				],
			},
		]);
	});

	test("invalid reserve does not acknowledge a competing verbosity edit", async () => {
		const initial = { usage_reserve_pct: 15, verbosity: "medium" };
		let current = settingsRead(initial, "a".repeat(64));
		const { session, ports } = await openSettings(initial, {
			answers: { "dalgona/settings/read": () => current },
		});
		const reserve = screen.getByLabelText("Usage reserve");
		await fireEvent.input(reserve, { target: { value: "101" } });
		await fireEvent.change(screen.getByLabelText("Verbosity"), {
			target: { value: "high" },
		});
		current = settingsRead({ ...initial, verbosity: "low" }, "b".repeat(64));
		await session.connect();
		const save = screen.getByRole("button", { name: "Save" });
		await fireEvent.click(save);
		await screen.findByText(/Enter a whole number/);
		await fireEvent.input(reserve, { target: { value: "20" } });
		await fireEvent.click(save);
		expect(batchCalls(ports[1])).toEqual([]);
		expect(screen.getByRole("alert").textContent).toContain(
			"Verbosity changed elsewhere",
		);
	});

	test("a competing change to the same setting requires review before overwrite", async () => {
		const initial = { approval: "auto" };
		let current = settingsRead(initial, "a".repeat(64));
		const { session, ports } = await openSettings(initial, {
			answers: {
				"dalgona/settings/read": () => current,
				"dalgona/preset/set": () => ({}),
			},
		});
		const approval = screen.getByRole("combobox", { name: "Approval" });
		await fireEvent.change(approval, { target: { value: "ask" } });
		current = settingsRead({ approval: "yolo" }, "b".repeat(64));
		await session.setPreset("balanced", "global");
		const save = screen.getByRole("button", { name: "Save" });
		await fireEvent.click(save);
		await screen.findByText(/changed elsewhere/);
		expect(approval).toHaveProperty("value", "ask");
		expect(document.activeElement).toBe(approval);
		expect(batchCalls(ports[0])).toEqual([]);
		await fireEvent.change(approval, { target: { value: "yolo" } });
		await fireEvent.click(save);
		expect(session.panel).toBeNull();
		expect(batchCalls(ports[0])).toEqual([]);
	});

	test("saves only changed keys without expectedVersion for an older daemon", async () => {
		const initial = { approval: "auto", icons: "nerd" };
		const { session, ports } = await openSettings(initial, {
			answers: {
				"dalgona/settings/read": () =>
					settingsRead(initial, undefined, ["nerd", "auto", "unicode"]),
			},
		});
		const icons = screen.getByRole<HTMLSelectElement>("combobox", {
			name: "Icons",
		});
		expect(Array.from(icons.options, (option) => option.value)).toEqual([
			"nerd",
			"auto",
			"unicode",
		]);
		expect(screen.queryByLabelText("Reduce motion")).toBeNull();
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "yolo" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{ keyPath: "approval", value: "yolo", mergeStrategy: "replace" },
				],
			},
		]);
		expect(session.panel).toBeNull();
	});

	test("a stale save reloads untouched values and retains edits for an explicit retry", async () => {
		const initial = {
			approval: "auto",
			theme: "auto",
			notifications: true,
			icons: "auto",
			reduce_motion: true,
		};
		const before = "a".repeat(64);
		const after = "b".repeat(64);
		let current = settingsRead(initial, before);
		let stale = true;
		const { session, ports } = await openSettings(initial, {
			answers: {
				"dalgona/settings/read": () => current,
				"config/batchWrite": () => {
					if (stale) {
						stale = false;
						throw new RpcError(-32600, "version mismatch");
					}
					return { status: "ok", version: "c".repeat(64) };
				},
			},
		});
		const approval = screen.getByRole("combobox", { name: "Approval" });
		await fireEvent.change(approval, { target: { value: "ask" } });
		await fireEvent.click(screen.getByLabelText("Reduce motion"));
		await fireEvent.change(screen.getByLabelText("Icons"), {
			target: { value: "ascii" },
		});
		await fireEvent.click(
			screen.getByRole("checkbox", { name: "Notifications" }),
		);
		current = settingsRead(
			{ ...initial, theme: "night", approval: "yolo", icons: "nerd" },
			after,
		);
		const save = screen.getByRole("button", { name: "Save" });
		await fireEvent.click(save);
		await screen.findByText(
			/Settings changed elsewhere\. Review your edits and save again\./,
		);
		expect(session.panel).toBe("settings");
		expect(screen.getByLabelText("Theme")).toHaveProperty("value", "night");
		expect(approval).toHaveProperty("value", "ask");
		expect(screen.getByLabelText("Icons")).toHaveProperty("value", "ascii");
		expect(screen.getByLabelText("Reduce motion")).toHaveProperty(
			"checked",
			false,
		);
		expect(
			screen.getByRole("checkbox", { name: "Notifications" }),
		).toHaveProperty("checked", false);
		const edits = [
			{ keyPath: "approval", value: "ask", mergeStrategy: "replace" },
			{ keyPath: "icons", value: "ascii", mergeStrategy: "replace" },
			{ keyPath: "notifications", value: false, mergeStrategy: "replace" },
			{ keyPath: "reduce_motion", value: false, mergeStrategy: "replace" },
		];
		expect(batchCalls(ports[0])).toEqual([{ expectedVersion: before, edits }]);
		await fireEvent.click(save);
		await vi.waitFor(() => expect(session.panel).toBeNull());
		expect(batchCalls(ports[0])).toEqual([
			{ expectedVersion: before, edits },
			{ expectedVersion: after, edits },
		]);
	});

	test("retry sends the corrected value rather than replaying a rejected write", async () => {
		const initial = { "sandbox.writable_roots": ["/original"] };
		const { session, ports } = await openSettings(initial, {
			answers: {
				"config/batchWrite": (params) => {
					const value = editsOf(params)[0]?.value;
					if (Array.isArray(value) && value.includes("relative")) {
						throw new RpcError(-32602, "Use an absolute path");
					}
					return { status: "ok", version: "b".repeat(64) };
				},
			},
		});
		const roots = screen.getByLabelText("Sandbox writable roots");
		await fireEvent.input(roots, { target: { value: "relative" } });
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await screen.findByText(/absolute path/);
		expect(session.panel).toBe("settings");
		expect(roots).toHaveProperty("value", "relative");
		await fireEvent.input(roots, { target: { value: "/corrected" } });
		await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
		await vi.waitFor(() => expect(session.panel).toBeNull());
		expect(editsOf(batchCalls(ports[0])[1] ?? null)).toEqual([
			{ keyPath: "sandbox.writable_roots", value: ["/corrected"] },
		]);
	});

	test("writes usage_reserve_pct as an integer and updates expanded settings keys", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		await fireEvent.change(screen.getByLabelText("Tool mode"), {
			target: { value: "eval-only" },
		});
		await fireEvent.change(screen.getByLabelText("Edit style"), {
			target: { value: "hashline" },
		});
		await fireEvent.change(screen.getByLabelText("Shell environment"), {
			target: { value: "inherit" },
		});
		await fireEvent.input(screen.getByLabelText("Usage reserve"), {
			target: { value: "25" },
		});
		await fireEvent.click(screen.getByLabelText("Memory"));
		await fireEvent.click(screen.getByLabelText("Language server"));
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		const edits = editsOf(batchCalls(ports[0])[0] ?? null);
		const reserve = edits.find((edit) => edit.keyPath === "usage_reserve_pct");
		expect(typeof reserve?.value).toBe("number");
		expect(Number.isInteger(reserve?.value)).toBe(true);
		expect(reserve?.value).toBe(25);
		expect(edits).toEqual([
			{ keyPath: "tool_mode", value: "eval-only" },
			{ keyPath: "edit_style", value: "hashline" },
			{ keyPath: "shell_env", value: "inherit" },
			{ keyPath: "usage_reserve_pct", value: 25 },
			{ keyPath: "memory.enabled", value: false },
			{ keyPath: "lsp.enabled", value: true },
		]);
	});

	test("rejects non-integer or out-of-range usage_reserve_pct without saving", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		const input = screen.getByLabelText("Usage reserve");
		for (const bad of ["12.5", "101", "-5", ""]) {
			await fireEvent.input(input, { target: { value: bad } });
			await fireEvent.click(screen.getByRole("button", { name: "Save" }));
			expect(
				await screen.findByText(
					"Enter a whole number from 0 to 100 for usage reserve.",
				),
			).toBeTruthy();
			expect(batchCalls(ports[0])).toHaveLength(0);
		}
	});

	test("a completed save keeps Search settings focused until composition ends", async () => {
		const { session } = await openSettings(dalgonaBaseline);
		cleanup();
		render(App, { props: { session } });
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "yolo" },
		});
		const pending = Promise.withResolvers<void>();
		const save = session.saveSettings.bind(session);
		const saving = vi
			.spyOn(session, "saveSettings")
			.mockImplementation(async (...args) => {
				await pending.promise;
				return save(...args);
			});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		expect(saving).toHaveBeenCalledOnce();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		search.focus();
		await fireEvent.compositionStart(search);
		await fireEvent.input(search, { target: { value: "theme" } });
		pending.resolve();
		expect(await saving.mock.results[0]?.value).toBe(true);
		expect(document.activeElement === search).toBe(true);
		expect(search).toHaveProperty("value", "theme");
		await fireEvent.compositionEnd(search);
		expect(session.panel).toBeNull();
		expect(search.isConnected).toBe(false);
	});

	test("Save stays focusable and reports aria-disabled while the settings save", async () => {
		const { session, ports } = await openSettings(dalgonaBaseline);
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "yolo" },
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		const answer = Promise.withResolvers<void>();
		const write = vi.fn();
		const call = port.call.bind(port);
		vi.spyOn(port, "call").mockImplementation((method, params, parse) => {
			if (method !== "config/batchWrite") return call(method, params, parse);
			write(params);
			return answer.promise.then(() =>
				parse({ filePath: "/home/config.toml", status: "ok", version: "v2" }),
			);
		});
		const button = screen.getByRole("button", { name: "Save" });
		const user = userEvent.setup();
		button.focus();
		await user.keyboard("{Enter}");
		expect(write).toHaveBeenCalledOnce();
		expect(document.activeElement).toBe(button);
		expect(button.getAttribute("aria-disabled")).toBe("true");
		expect(button.hasAttribute("disabled")).toBe(false);
		await user.keyboard("{Enter}");
		await user.click(button);
		expect(write).toHaveBeenCalledOnce();
		answer.resolve();
		await vi.waitFor(() => {
			expect(session.panel).toBeNull();
		});
	});

	test("applies the theme after save", async () => {
		const { ports, applied } = await openSettings(dalgonaBaseline, {
			staleRead: true,
		});
		await fireEvent.change(screen.getByLabelText("Theme"), {
			target: { value: "night" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(applied).toContain("night");
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [{ keyPath: "theme", value: "night", mergeStrategy: "replace" }],
			},
		]);
	});

	test("Save submits the settings form from outside the scrolling list", async () => {
		await openSettings(dalgonaBaseline);
		const save = screen.getByRole<HTMLButtonElement>("button", {
			name: "Save",
		});
		const folder = screen.getByRole<HTMLInputElement>("checkbox", {
			name: "Folder",
		});
		expect(folder.form).toBeTruthy();
		expect(save.form).toBe(folder.form);
		expect(save.closest(".panel-body")).toBeNull();
	});

	test("hides a status item under the statusHide wire key", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		await fireEvent.click(screen.getByLabelText("Folder"));
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{
						keyPath: "statusHide",
						value: ["folder"],
						mergeStrategy: "replace",
					},
				],
			},
		]);
	});

	test("turns review edits on under the editReview wire key", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		await fireEvent.click(screen.getByLabelText("Review edits"));
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{ keyPath: "editReview", value: true, mergeStrategy: "replace" },
				],
			},
		]);
	});

	test("names the review recipient as the checkbox description", async () => {
		await openSettings(dalgonaBaseline);
		const review = screen.getByLabelText("Review edits");
		const describedBy = review.getAttribute("aria-describedby") ?? "";
		expect(describedBy).not.toBe("");
		expect(document.getElementById(describedBy)?.textContent?.trim()).toBe(
			"Sends each edit's masked diff to the decider model.",
		);
		expect(
			screen.getByLabelText("Folder").getAttribute("aria-describedby"),
		).toBeNull();
	});

	test("rejects an empty choice with a message", async () => {
		const { ports } = await openSettings({ ...dalgonaBaseline, approval: "" });
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		expect(
			await screen.findByText("Choose a policy for approvals."),
		).toBeTruthy();
		expect(batchCalls(ports[0])).toHaveLength(0);
	});

	test("reads and saves the 4-key sandbox settings under sandbox.* keys", async () => {
		const { ports } = await openSettings({
			...dalgonaBaseline,
			"sandbox.writable_roots": ["/tmp/cache"],
		});
		const roots = screen.getByLabelText("Sandbox writable roots");
		expect(roots).toHaveProperty("value", "/tmp/cache");
		await fireEvent.change(screen.getByLabelText("Sandbox mode"), {
			target: { value: "read-only" },
		});
		await fireEvent.change(screen.getByLabelText("Sandbox network"), {
			target: { value: "allow" },
		});
		await fireEvent.change(
			screen.getByLabelText("When sandbox is unavailable"),
			{
				target: { value: "fail" },
			},
		);
		await fireEvent.input(roots, {
			target: { value: "/tmp/cache\n/var/tmp/out\n" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{
						keyPath: "sandbox.mode",
						value: "read-only",
						mergeStrategy: "replace",
					},
					{
						keyPath: "sandbox.writable_roots",
						value: ["/tmp/cache", "/var/tmp/out"],
						mergeStrategy: "replace",
					},
					{
						keyPath: "sandbox.network",
						value: "allow",
						mergeStrategy: "replace",
					},
					{
						keyPath: "sandbox.on_unavailable",
						value: "fail",
						mergeStrategy: "replace",
					},
				],
			},
		]);
	});

	test("each hidden status item is named by its clickable label", async () => {
		await openSettings(dalgonaBaseline);
		const group = screen.getByRole("group", { name: "Hidden status items" });
		for (const name of [
			"Effort",
			"Approval",
			"Sandbox",
			"Folder",
			"Queue",
			"Cost",
			"Context",
			"Product mark",
		]) {
			const box = screen.getByRole<HTMLInputElement>("checkbox", { name });
			expect(group.contains(box)).toBe(true);
			await fireEvent.click(
				screen.getByText(name, { selector: "label.check" }),
			);
			expect(box.checked).toBe(true);
		}
	});

	test("preserves valid configured edit_style values outside interactive choices during unrelated saves", async () => {
		for (const style of ["hashline-enhanced", "replace", "apply_patch"]) {
			const { ports } = await openSettings({
				...dalgonaBaseline,
				edit_style: style,
			});
			const editStyleSelect = screen.getByLabelText(
				"Edit style",
			) as HTMLSelectElement;
			expect(editStyleSelect.value).toBe(style);
			await fireEvent.change(
				screen.getByRole("combobox", { name: "Approval" }),
				{
					target: { value: "yolo" },
				},
			);
			await fireEvent.click(screen.getByRole("button", { name: "Save" }));
			await vi.waitFor(() => {
				expect(batchCalls(ports[0])).toHaveLength(1);
			});
			expect(batchCalls(ports[0])).toEqual([
				{
					edits: [
						{ keyPath: "approval", value: "yolo", mergeStrategy: "replace" },
					],
				},
			]);
			cleanup();
			document.body.replaceChildren();
		}
	});

	test("section links scroll and focus their heading, and search across groups keeps the same control and draft", async () => {
		await openSettings(dalgonaBaseline, { desktopNotifications: "off" });
		for (const name of [
			"Execution",
			"Appearance",
			"Features",
			"Notifications",
		]) {
			expect(screen.getByRole("link", { name })).toBeTruthy();
		}
		const appearance = screen.getByRole("heading", { name: "Appearance" });
		const reveal = vi.spyOn(appearance, "scrollIntoView");
		await fireEvent.click(screen.getByRole("link", { name: "Appearance" }));
		expect(reveal).toHaveBeenCalledWith({ block: "start" });
		expect(document.activeElement).toBe(appearance);
		const theme = screen.getByLabelText("Theme") as HTMLSelectElement;
		await fireEvent.change(theme, { target: { value: "night" } });
		const user = userEvent.setup();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await user.type(search, "sandbox");
		expect(visibleSettingKeys()).toEqual([
			"sandbox.mode",
			"sandbox.writable_roots",
			"sandbox.network",
			"sandbox.on_unavailable",
			"statusHide",
		]);
		expect(screen.getByLabelText("Theme")).toBe(theme);
		expect(theme.value).toBe("night");
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(document.activeElement).toBe(search);
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
		await user.type(search, "terminal");
		expect(visibleSettingKeys()).toEqual(["icons", "reduce_motion"]);
	});

	test("search matches visible status checkbox labels without matching hidden select options, and a toggle while filtered saves only after explicit change", async () => {
		const { ports } = await openSettings(dalgonaBaseline, {
			desktopNotifications: "off",
		});
		const theme = screen.getByLabelText("Theme") as HTMLSelectElement;
		await fireEvent.change(theme, { target: { value: "night" } });
		const user = userEvent.setup();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await user.type(search, "approval");
		expect(visibleSettingKeys()).toContain("approval");
		expect(visibleSettingKeys()).toContain("statusHide");
		expect(visibleSettingKeys()).not.toContain("theme");
		expect(visibleSettingKeys()).not.toContain("icons");
		expect(visibleSettingKeys()).not.toContain("verbosity");
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		await user.type(search, "sandbox");
		expect(visibleSettingKeys()).toEqual([
			"sandbox.mode",
			"sandbox.writable_roots",
			"sandbox.network",
			"sandbox.on_unavailable",
			"statusHide",
		]);
		const sandbox = screen.getByRole<HTMLInputElement>("checkbox", {
			name: "Sandbox",
		});
		expect(sandbox).toHaveProperty("checked", false);
		expect(batchCalls(ports[0])).toEqual([]);
		await user.click(sandbox);
		expect(sandbox).toHaveProperty("checked", true);
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
		expect(screen.getByLabelText("Theme")).toBe(theme);
		expect(theme.value).toBe("night");
		expect(sandbox).toHaveProperty("checked", true);
		await user.type(search, "appearance sandbox");
		expect(visibleSettingKeys()).toEqual(["statusHide"]);
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		await user.type(search, "unicode");
		expect(visibleSettingKeys()).not.toContain("icons");
		const save = screen.getByRole("button", { name: "Save" });
		expect(save.hasAttribute("disabled")).toBe(false);
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(theme.value).toBe("night");
		expect(sandbox).toHaveProperty("checked", true);
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(editsOf(batchCalls(ports[0])[0] ?? null)).toEqual([
			{ keyPath: "theme", value: "night" },
			{ keyPath: "statusHide", value: ["sandbox"] },
		]);
	});

	test.each(["paste", "drop"])(
		"Search settings refuses multiline %s without replacing the selection",
		async (action) => {
			await openSettings(dalgonaBaseline);
			const search = screen.getByRole<HTMLInputElement>("searchbox", {
				name: "Search settings",
			});
			await fireEvent.input(search, { target: { value: "theme" } });
			search.focus();
			search.setSelectionRange(1, 4, "backward");
			const data = {
				getData: (type: string) => (type === "text/plain" ? "a\r\nb" : ""),
			};
			const accepted =
				action === "paste"
					? await fireEvent.paste(search, { clipboardData: data })
					: await fireEvent.drop(search, { dataTransfer: data });
			expect(accepted).toBe(false);
			expect(search.value).toBe("theme");
			expect(search.selectionStart).toBe(1);
			expect(search.selectionEnd).toBe(4);
			expect(search.selectionDirection).toBe("backward");
			expect(search.getAttribute("aria-invalid")).toBe("true");
			const error = document.getElementById(
				search.getAttribute("aria-describedby") ?? "",
			);
			expect(error?.textContent).toMatch(/one line/);
			expect(error?.getAttribute("role")).toBe("alert");
			await fireEvent.input(search, { target: { value: "icons" } });
			expect(search.hasAttribute("aria-invalid")).toBe(false);
			expect(screen.queryByText(/one line/)).toBeNull();
		},
	);

	test("search shows a query-specific zero state while Save stays available, and clearing restores every group", async () => {
		await openSettings(dalgonaBaseline, { desktopNotifications: "off" });
		const user = userEvent.setup();
		await user.type(
			screen.getByRole("searchbox", { name: "Search settings" }),
			"zzznomatch",
		);
		expect(screen.getByText("No settings match “zzznomatch”")).toBeTruthy();
		expect(visibleSettingKeys()).toEqual([]);
		const save = screen.getByRole("button", { name: "Save" });
		expect(save.hasAttribute("disabled")).toBe(false);
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(screen.queryByText(/No settings match/)).toBeNull();
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
	});

	test("search uses only the displayed boolean state and follows a live toggle until explicit save", async () => {
		const { ports } = await openSettings(dalgonaBaseline, {
			desktopNotifications: "off",
		});
		const theme = screen.getByLabelText("Theme") as HTMLSelectElement;
		await fireEvent.change(theme, { target: { value: "night" } });
		const memory = screen.getByLabelText("Memory") as HTMLInputElement;
		const notifications = screen.getByRole<HTMLInputElement>("checkbox", {
			name: "Notifications",
		});
		const user = userEvent.setup();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await user.type(search, "memory off");
		expect(visibleSettingKeys()).toEqual([]);
		expect(screen.getByText("No settings match “memory off”")).toBeTruthy();
		expect(memory).toHaveProperty("checked", true);
		expect(batchCalls(ports[0])).toEqual([]);
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		await user.type(search, "memory on");
		expect(visibleSettingKeys()).toEqual(["memory.enabled"]);
		expect(screen.getByLabelText("Memory")).toBe(memory);
		await user.click(memory);
		expect(memory).toHaveProperty("checked", false);
		expect(visibleSettingKeys()).toEqual([]);
		expect(screen.getByText("No settings match “memory on”")).toBeTruthy();
		expect(batchCalls(ports[0])).toEqual([]);
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(document.activeElement).toBe(search);
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
		expect(screen.getByLabelText("Memory")).toBe(memory);
		expect(memory).toHaveProperty("checked", false);
		expect(screen.getByLabelText("Theme")).toBe(theme);
		expect(theme.value).toBe("night");
		await user.type(search, "notifications off");
		expect(visibleSettingKeys()).toEqual([]);
		expect(
			screen.getByText("No settings match “notifications off”"),
		).toBeTruthy();
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		await user.click(notifications);
		expect(notifications).toHaveProperty("checked", false);
		await user.type(search, "notifications off");
		expect(visibleSettingKeys()).toEqual(["notifications"]);
		expect(screen.getByRole("checkbox", { name: "Notifications" })).toBe(
			notifications,
		);
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
		expect(screen.getByLabelText("Theme")).toBe(theme);
		expect(theme.value).toBe("night");
		expect(memory).toHaveProperty("checked", false);
		expect(notifications).toHaveProperty("checked", false);
		expect(batchCalls(ports[0])).toEqual([]);
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(editsOf(batchCalls(ports[0])[0] ?? null)).toEqual([
			{ keyPath: "theme", value: "night" },
			{ keyPath: "memory.enabled", value: false },
			{ keyPath: "notifications", value: false },
		]);
	});

	test("search uses the displayed desktop notification state for the fallback-only row", async () => {
		const { notifications: omittedNotifications, ...fallbackBaseline } =
			dalgonaBaseline;
		expect(omittedNotifications).toBe(true);
		const { ports } = await openSettings(fallbackBaseline, {
			desktopNotifications: "off",
		});
		expect(renderedSettingKeys()).toContain("notifications");
		const desktopText = screen.getByText("Desktop notifications are off");
		const user = userEvent.setup();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await user.type(search, "notifications off");
		expect(visibleSettingKeys()).toEqual(["notifications"]);
		expect(screen.queryByText(/No settings match/)).toBeNull();
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
		expect(screen.getByText("Desktop notifications are off")).toBe(desktopText);
		await user.type(search, "desktop blocked");
		expect(visibleSettingKeys()).toEqual([]);
		expect(
			screen.getByText("No settings match “desktop blocked”"),
		).toBeTruthy();
		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
		expect(screen.getByText("Desktop notifications are off")).toBe(desktopText);
		expect(batchCalls(ports[0])).toEqual([]);
	});

	test("section navigation from a no-match search clears the query, focuses the now-visible heading, and preserves an unsaved edit without saving; a visible target keeps its matching filter", async () => {
		const { ports } = await openSettings(dalgonaBaseline, {
			desktopNotifications: "off",
		});
		const heading = screen.getByRole("heading", { name: "Appearance" });
		const theme = screen.getByLabelText("Theme") as HTMLSelectElement;
		await fireEvent.change(theme, { target: { value: "night" } });
		const user = userEvent.setup();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await user.type(search, "zzznomatch");
		expect(visibleSettingKeys()).toEqual([]);
		expect(heading.closest<HTMLElement>("section")?.hidden).toBe(true);
		await fireEvent.click(screen.getByRole("link", { name: "Appearance" }));
		await vi.waitFor(() => {
			expect(document.activeElement).toBe(heading);
		});
		expect(search).toHaveProperty("value", "");
		expect(heading.closest<HTMLElement>("section")?.hidden).toBe(false);
		expect(visibleSettingKeys()).toEqual(renderedSettingKeys());
		expect(screen.getByLabelText("Theme")).toBe(theme);
		expect(theme.value).toBe("night");
		expect(batchCalls(ports[0])).toEqual([]);
		await user.type(search, "theme");
		expect(visibleSettingKeys()).toEqual(["theme"]);
		await fireEvent.click(screen.getByRole("link", { name: "Appearance" }));
		await vi.waitFor(() => {
			expect(document.activeElement).toBe(heading);
		});
		expect(search).toHaveProperty("value", "theme");
		expect(visibleSettingKeys()).toEqual(["theme"]);
		expect(theme.value).toBe("night");
		expect(batchCalls(ports[0])).toEqual([]);
	});

	test("reveals and focuses the first invalid field hidden by search without saving", async () => {
		const { ports } = await openSettings({
			...dalgonaBaseline,
			approval: "",
		});
		const approval = screen.getByRole<HTMLSelectElement>("combobox", {
			name: "Approval",
		});
		await fireEvent.input(screen.getByLabelText("Usage reserve"), {
			target: { value: "101" },
		});
		const user = userEvent.setup();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await user.type(search, "theme");
		expect(visibleSettingKeys()).toEqual(["theme"]);
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(document.activeElement).toBe(approval);
		});
		expect(search).toHaveProperty("value", "");
		expect(visibleSettingKeys()).toContain("approval");
		expect(screen.getByRole("alert").textContent).toContain(
			"Choose a policy for approvals.",
		);
		expect(batchCalls(ports[0])).toEqual([]);
	});

	test("labels a configured apply_patch edit style as Apply patch without making it a saved change", async () => {
		const { ports } = await openSettings({
			...dalgonaBaseline,
			edit_style: "apply_patch",
		});
		const editStyle = screen.getByRole<HTMLSelectElement>("combobox", {
			name: "Edit style",
		});
		expect(editStyle.value).toBe("apply_patch");
		const applyPatch = editStyle.querySelector<HTMLOptionElement>(
			'option[value="apply_patch"]',
		);
		expect(applyPatch?.textContent).toBe("Apply patch");
		expect(applyPatch?.disabled).toBe(true);
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "yolo" },
		});
		expect(editStyle.value).toBe("apply_patch");
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(editsOf(batchCalls(ports[0])[0] ?? null)).toEqual([
			{ keyPath: "approval", value: "yolo" },
		]);
	});

	test("saves an explicit supported edit style chosen instead of configured apply_patch", async () => {
		const { ports } = await openSettings({
			...dalgonaBaseline,
			edit_style: "apply_patch",
		});
		const editStyle = screen.getByRole<HTMLSelectElement>("combobox", {
			name: "Edit style",
		});
		expect(editStyle.value).toBe("apply_patch");
		await fireEvent.change(editStyle, { target: { value: "anchor" } });
		expect(editStyle.querySelector('option[value="apply_patch"]')).toBeNull();
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(editsOf(batchCalls(ports[0])[0] ?? null)).toEqual([
			{ keyPath: "edit_style", value: "anchor" },
		]);
	});

	test("reveals and focuses Usage reserve when it is the hidden invalid field", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		const usage = screen.getByLabelText("Usage reserve") as HTMLInputElement;
		await fireEvent.input(usage, { target: { value: "101" } });
		const user = userEvent.setup();
		const search = screen.getByRole("searchbox", { name: "Search settings" });
		await user.type(search, "theme");
		expect(visibleSettingKeys()).toEqual(["theme"]);
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(document.activeElement).toBe(usage);
		});
		expect(search).toHaveProperty("value", "");
		expect(visibleSettingKeys()).toContain("usage_reserve_pct");
		expect(screen.getByRole("alert").textContent).toContain(
			"Enter a whole number from 0 to 100 for usage reserve.",
		);
		expect(batchCalls(ports[0])).toEqual([]);
	});

	test("focuses the first hidden-status checkbox when a competing statusHide change conflicts", async () => {
		const initial = { statusHide: [] };
		let current = settingsRead(initial, "a".repeat(64));
		const { session, ports } = await openSettings(initial, {
			answers: {
				"dalgona/settings/read": () => current,
				"dalgona/preset/set": () => ({}),
			},
		});
		await fireEvent.click(screen.getByLabelText("Folder"));
		current = settingsRead({ statusHide: ["queue"] }, "b".repeat(64));
		await session.setPreset("balanced", "global");
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await screen.findByText(/Hidden status items changed elsewhere/);
		expect(document.activeElement).toBe(screen.getByLabelText("Effort"));
		expect(batchCalls(ports[0])).toEqual([]);
	});
});
