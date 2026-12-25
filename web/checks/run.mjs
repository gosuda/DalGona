import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, open, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import process from "node:process";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { askLayout } from "./ask-layout.mjs";
import { evaluate, findBrowser, launch, openTab } from "./browser.mjs";
import { quietButtons } from "./quiet-buttons.js";
import { replayWorkbench } from "./workbench.js";

const stateLimit = 30_000;
const turnLimit = 90_000;
const pollEvery = 100;
const seededThreads = 40;
const loopbackHosts = new Set(["127.0.0.1", "localhost", "[::1]"]);
const stopWords = new Set([
	"Failed",
	"Declined",
	"Stopped",
	"Timed out",
	"Offline",
]);
const desktop = { width: 1280, height: 800, mobile: false, touch: false };
const tablet = { width: 768, height: 1024, mobile: false, touch: false };
const phone = { width: 375, height: 812, mobile: true, touch: true };
const landscape = { ...phone, width: 667, height: 375 };
const narrow = { width: 320, height: 568, mobile: true, touch: true };
const scenarios = [
	{
		view: desktop,
		forced: false,
		settings: true,
		checks: [
			"fonts.js",
			"sidebar width cap",
			"layout-320.js",
			"band-rows.js",
			"state-tags.js",
			"quiet-buttons.js",
			"target-size.js",
			"input-size.js",
			"skip-link.js",
		],
	},
	{
		view: tablet,
		forced: false,
		settings: false,
		checks: [
			"layout-320.js",
			"band-rows.js",
			"target-size.js",
			"sidebar width cap",
			"sidebar-cap.js",
		],
	},
	{
		view: landscape,
		forced: false,
		settings: false,
		checks: ["layout-320.js", "band-rows.js", "sidebar width cap"],
	},
	{
		view: { ...landscape, rtl: true },
		forced: false,
		settings: false,
		checks: ["sidebar width cap"],
	},
	{
		view: phone,
		forced: false,
		settings: false,
		checks: [
			"layout-320.js",
			"status-band.js",
			"dock.js",
			"sidebar width cap",
			"target-size.js",
			"input-size.js",
		],
	},
	{
		view: narrow,
		forced: false,
		settings: true,
		checks: [
			"layout-320.js",
			"status-band.js",
			"dock.js",
			"sidebar width cap",
			"sidebar-cap.js",
			"state-tags.js",
			"quiet-buttons.js",
			"target-size.js",
			"input-size.js",
		],
	},
	{
		view: desktop,
		forced: true,
		settings: false,
		checks: ["forced-colors.js", "forced-colors-selection.js"],
	},
	{
		view: narrow,
		forced: true,
		settings: false,
		checks: ["forced-colors.js"],
	},
];

function appUrl(args) {
	if (args.length !== 1) {
		throw new Error("usage: node run.mjs <dalgona web URL>");
	}
	const url = new URL(args[0]);
	const local =
		url.protocol === "http:" &&
		loopbackHosts.has(url.hostname) &&
		url.pathname === "/" &&
		url.search === "" &&
		/^#token=[A-Za-z0-9_-]+$/.test(url.hash);
	if (!local) {
		throw new Error("want the http://127.0.0.1:<port>/#token=<token> URL");
	}
	return url.href;
}

function look(tab) {
	return evaluate(tab, `(${snapshot})()`);
}

async function poll(label, limit, attempt) {
	const deadline = Date.now() + limit;
	let state = "not tried";
	while (Date.now() <= deadline) {
		try {
			state = await attempt();
		} catch (error) {
			if (error.protocol !== true) {
				throw new Error(`${label}: ${error.message}`);
			}
			state = error.message;
		}
		if (state === true) return;
		if (state?.fail !== undefined) {
			throw new Error(`${label}: ${state.fail}`);
		}
		await sleep(pollEvery);
	}
	throw new Error(`${label}: not ready after ${limit} ms: ${state}`);
}

function until(tab, label, ready, limit = stateLimit) {
	return poll(label, limit, async () => ready(await look(tab)));
}

function act(tab, label, action) {
	return poll(label, stateLimit, () => evaluate(tab, `(${action})()`));
}

async function emulate(tab, view, forced) {
	await tab.send("Emulation.setDeviceMetricsOverride", {
		width: view.width,
		height: view.height,
		deviceScaleFactor: 1,
		mobile: view.mobile,
	});
	await tab.send("Emulation.setTouchEmulationEnabled", {
		enabled: view.touch,
	});
	await tab.send("Emulation.setEmulatedMedia", {
		features: [
			{ name: "prefers-color-scheme", value: "light" },
			{ name: "prefers-reduced-motion", value: "no-preference" },
			{ name: "forced-colors", value: forced ? "active" : "none" },
		],
	});
}

async function navigate(tab, url) {
	try {
		return await tab.send("Page.navigate", { url });
	} catch (error) {
		const message = error?.message ?? String(error);
		if (!String(message).includes("no reply within")) {
			throw error;
		}
		await tab.activate().catch(() => {});
		try {
			return await tab.send("Page.navigate", { url });
		} catch (retryError) {
			const retryMessage = retryError?.message ?? String(retryError);
			throw new Error(
				`navigate ${url} for target ${tab.targetId} ` +
					`(dialogSeen: ${tab.dialogSeen}) ${message}; ` +
					`retry: ${retryMessage}`,
			);
		}
	}
}

async function load(tab, url) {
	await navigate(tab, "about:blank");
	tab.sockets.clear();
	const { errorText } = await navigate(tab, url);
	if (errorText !== undefined) {
		throw new Error(`navigate: ${errorText}`);
	}
	await until(tab, "app load", loaded);
}

async function say(tab, text) {
	await act(tab, "composer focus", focusComposer);
	await tab.send("Input.insertText", { text });
	await act(tab, `send ${text}`, submitDraft);
}

async function seed(tab, url) {
	await emulate(tab, desktop, false);
	await load(tab, url);
	for (let count = 1; count < seededThreads; count += 1) {
		await act(tab, `start thread ${count}`, startThread);
		await until(tab, `thread ${count}`, opened);
		await say(tab, "hello");
		await until(tab, `hello turn ${count}`, finished, turnLimit);
	}
	await act(tab, "start long output thread", startThread);
	await until(tab, "long output thread", opened);
	await say(tab, "read a.txt");
	await until(tab, "read turn", finished, turnLimit);
	await say(tab, "long output");
	await until(tab, "long output turn", streamed, turnLimit);
}

async function prepare(tab, url, { view, forced }) {
	await emulate(tab, view, forced);
	await load(tab, url);
	await act(tab, "show threads", showThreads);
	await act(tab, "open thread", openFirstThread);
	await until(tab, "seeded thread", seeded);
	const wrong = mismatches(await look(tab), view, forced);
	if (wrong.length > 0) {
		throw new Error(`emulation: ${wrong.join(", ")}`);
	}
	await act(tab, "settle", settle);
}

async function scenario(tab, url, plan) {
	tab.errors.splice(0);
	const results = [];
	try {
		await prepare(tab, url, plan);
		if (plan.view.rtl)
			await evaluate(tab, 'document.documentElement.dir = "rtl"');
		if (plan.view === landscape) {
			await act(tab, "show status band", () => {
				const more = document.querySelector('[popovertarget="thread-actions"]');
				if (!more) return { fail: "More button missing" };
				more.click();
				return document.querySelector("#thread-actions:popover-open .band")
					? true
					: { fail: "More did not reveal the status band" };
			});
			await act(tab, "settle", settle);
		}
		for (const name of plan.checks) {
			results.push([name, await measure(tab, name)]);
		}
		if (plan.settings) {
			await act(tab, "settings panel", openSettings);
			await act(tab, "settle", settle);
			results.push(["panel-footer.js", await check(tab, "panel-footer.js")]);
		}
	} catch (error) {
		results.push(["setup", [error.message]]);
	}
	if (tab.errors.length > 0) {
		results.push(["page errors", tab.errors.splice(0)]);
	}
	return results;
}

async function measure(tab, name) {
	if (name === "quiet-buttons.js") {
		const failures = await check(tab, name);
		const hasDock = await evaluate(
			tab,
			'!!document.querySelector(".subagent-dock")',
		);
		if (hasDock)
			failures.push("seeded thread without subagents shows an Agents dock");
		return failures;
	}
	if (!["state-tags.js", "sidebar width cap", "sidebar-cap.js"].includes(name))
		return check(tab, name);
	if (name === "sidebar width cap") {
		await tab.send("Emulation.setSafeAreaInsetsOverride", {
			insets: { left: 12, right: 24 },
		});
	}
	await act(tab, "show threads", showThreads);
	await act(tab, "settle", settle);
	const failures =
		name === "sidebar width cap"
			? await evaluate(tab, `(${sidebarWidth})()`)
			: await check(tab, name);
	if (name === "sidebar width cap")
		await tab.send("Emulation.setSafeAreaInsetsOverride", { insets: {} });
	await act(tab, "dismiss drawer", () => {
		const scrim = document.querySelector(".drawer-scrim");
		if (!scrim) return true;
		scrim.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
		return "closing drawer";
	});
	await act(tab, "settle", settle);
	return failures;
}

function sidebarWidth() {
	const sidebar = document.querySelector("#sidebar-nav");
	const box = sidebar?.getBoundingClientRect();
	const rem = Number.parseFloat(
		getComputedStyle(document.documentElement).fontSize,
	);
	const drawer = matchMedia("(max-width: 52rem)").matches;
	const cap = drawer ? Math.min(20 * rem, innerWidth - 2 * rem) : 19 * rem;
	if (!box || box.width <= 0 || box.left < 0 || box.right > innerWidth)
		return ["sidebar is not fully visible"];
	const failures = [];
	if (box.width > cap + 0.5)
		failures.push(`sidebar width ${box.width} exceeds ${cap}`);
	if (!drawer) return failures;
	const style = getComputedStyle(sidebar);
	const outer = rem + (style.direction === "rtl" ? 24 : 12);
	if (Number.parseFloat(style.paddingInlineStart) !== outer)
		failures.push(
			`outer drawer padding ${style.paddingInlineStart}, want ${outer}px`,
		);
	if (Number.parseFloat(style.paddingInlineEnd) !== rem)
		failures.push(
			`inner drawer padding ${style.paddingInlineEnd}, want ${rem}px`,
		);
	const wordmark = document.createRange();
	wordmark.selectNodeContents(sidebar.querySelector(".brand h1"));
	const title = wordmark.getBoundingClientRect();
	const start = sidebar
		.querySelector(".brand-actions button")
		.getBoundingClientRect();
	if (
		title.left < start.right &&
		start.left < title.right &&
		title.top < start.bottom &&
		start.top < title.bottom
	)
		failures.push("New thread overlaps the wordmark");
	return failures;
}

async function check(tab, name) {
	const source =
		name === "quiet-buttons.js"
			? `(${quietButtons})()`
			: await readFile(new URL(name, import.meta.url), "utf8");
	try {
		return verdict(await evaluate(tab, source));
	} catch (error) {
		return [`threw ${error.message}`];
	}
}

function verdict(result) {
	const failures = result?.failures;
	if (typeof result?.ok !== "boolean" || !Array.isArray(failures)) {
		return [`returned ${JSON.stringify(result)}`];
	}
	if (result.ok !== (failures.length === 0)) {
		return ["ok disagrees with failures", ...failures];
	}
	return failures.map(String);
}

function mismatches(page, view, forced) {
	const want = {
		width: view.width,
		height: view.height,
		coarse: view.touch,
		forced,
		light: true,
		motion: true,
		visible: true,
	};
	const wrong = [];
	for (const [key, value] of Object.entries(want)) {
		if (page[key] !== value) {
			wrong.push(`${key} is ${page[key]} (want ${value})`);
		}
	}
	return wrong;
}

function describe({ view, forced }) {
	let label = `${view.width}x${view.height}`;
	if (view.touch) label += " coarse";
	if (view.rtl) label += " rtl";
	if (forced) label += " forced-colors";
	return label;
}

function loaded(page) {
	if (!page.ready) return "Start thread is not enabled";
	if (!page.initialized) return "initialize has not answered";
	return !page.loading || "the thread list is loading";
}

function opened(page) {
	if (!page.current || !page.fresh) return "the new thread is not open";
	if (!page.composer) return "the composer is disabled";
	return page.word === "Ready" || `the header reads ${page.word}`;
}

function finished(page) {
	if (page.deciding) {
		return { fail: "a request card opened" };
	}
	if (stopWords.has(page.word)) {
		return { fail: `the header reads ${page.word}` };
	}
	return page.word === "Done" || `the header reads ${page.word}`;
}

function streamed(page) {
	const state = finished(page);
	if (state !== true) return state;
	return page.long || "line 400 is not in the transcript";
}

function seeded(page) {
	if (page.deciding) {
		return { fail: "a request card is open" };
	}
	if (!page.current || !page.composer) return "the thread is not open";
	if (!page.long) return "the first thread is not the seeded long output";
	if (page.word !== "Done" && page.word !== "Ready") {
		return `the header reads ${page.word}`;
	}
	return true;
}

function snapshot() {
	const one = (selector) => document.querySelector(selector);
	const tag = one(
		".thread-title .identity-row > .tag, .thread-title .identity-row > .failed",
	);
	const start = one("#transcript .empty-state button");
	const enabled = start?.getAttribute("aria-disabled") !== "true";
	const prompt = document.getElementById("prompt");
	const media = (query) => matchMedia(query).matches;
	return {
		word: (tag?.querySelector(".word") ?? tag)?.textContent.trim() ?? "",
		ready: start instanceof HTMLButtonElement && enabled,
		initialized: one("#transcript .empty-state .version") !== null,
		loading: one("#sidebar-nav > p.loading")?.textContent !== "",
		current: one("nav button.thread[aria-current=true]") !== null,
		fresh: one("#new-thread-title") !== null,
		composer: prompt instanceof HTMLTextAreaElement && !prompt.disabled,
		deciding: one(".dock.deciding") !== null,
		long: one("#transcript")?.textContent.includes("line 400") === true,
		width: innerWidth,
		height: innerHeight,
		coarse: media("(pointer: coarse)"),
		forced: media("(forced-colors: active)"),
		light: media("(prefers-color-scheme: light)"),
		motion: media("(prefers-reduced-motion: no-preference)"),
		visible: document.visibilityState === "visible",
	};
}

function startThread() {
	for (const button of document.querySelectorAll(
		"#sidebar-nav .brand-actions button",
	)) {
		if (button.textContent.trim() !== "New thread") continue;
		button.click();
		return true;
	}
	return "New thread is missing";
}

function focusComposer() {
	const prompt = document.getElementById("prompt");
	if (!(prompt instanceof HTMLTextAreaElement) || prompt.disabled) {
		return "the composer is disabled";
	}
	prompt.focus();
	return document.activeElement === prompt || "the composer has no focus";
}

function submitDraft() {
	const prompt = document.getElementById("prompt");
	const send = prompt?.form?.querySelector("button[type=submit]");
	if (!(prompt instanceof HTMLTextAreaElement) || prompt.value === "") {
		return "the draft is empty";
	}
	if (!(send instanceof HTMLButtonElement) || send.disabled) {
		return "Send is disabled";
	}
	const label = prompt.value === "/exit" ? "Exit" : "Send";
	if (send.textContent.trim() !== label) return `${label} is not shown`;
	send.click();
	return true;
}

function showThreads() {
	const toggle = document.querySelector(".sidebar-toggle");
	if (!(toggle instanceof HTMLButtonElement)) return "no sidebar toggle";
	if (toggle.getAttribute("aria-expanded") === "true") return true;
	toggle.click();
	return "opening sidebar";
}

function openFirstThread() {
	const row = document.querySelector("nav button.thread");
	if (!(row instanceof HTMLButtonElement) || row.disabled) {
		return "no enabled thread row";
	}
	row.click();
	return true;
}

function openSettings() {
	const dialog = document.querySelector("dialog[open]");
	if (dialog === null) {
		document.querySelector(".thread-head .settings-trigger")?.click();
		return "the settings panel is not open";
	}
	const title = dialog.querySelector(".panel-head h2")?.textContent;
	if (title !== "/settings") return `the open panel is ${title}`;
	if (dialog.querySelector(".settings-group") === null) {
		return "settings are loading";
	}
	return true;
}

async function settle() {
	const { promise, resolve } = Promise.withResolvers();
	requestAnimationFrame(() => requestAnimationFrame(resolve));
	await promise;
	await document.fonts.ready;
	let moving = 0;
	for (const animation of document.getAnimations()) {
		const timing = animation.effect?.getComputedTiming();
		if (animation.playState !== "running") continue;
		if (timing?.iterations !== Number.POSITIVE_INFINITY) moving += 1;
	}
	return moving === 0 || `${moving} animations are running`;
}

async function approval(tab, decision) {
	const summaries =
		'document.querySelectorAll("#transcript article.tool-item button.summary:has(> .subject > .command.inline)")';
	const before = await evaluate(tab, `${summaries}.length`);
	await say(tab, "approve a long command");
	await until(
		tab,
		`${decision} pending call`,
		(page) => page.deciding || page.word,
	);
	await act(tab, "settle approval", settle);
	await decide(tab, decision);
	await until(
		tab,
		`${decision} result`,
		(page) => {
			if (page.deciding) return "approval still open";
			return finished(page);
		},
		turnLimit,
	);
	const expected = decision === "Accept" ? "Done" : "Declined";
	const actual = await evaluate(
		tab,
		`(() => {
			const rows = ${summaries};
			if (rows.length !== ${before + 1}) return;
			return rows[${before}].querySelector(":scope > .meta > .tag")?.textContent.trim();
		})()`,
	);
	if (actual !== expected)
		throw new Error(`${decision} command: ${actual} (want ${expected})`);
}

async function decide(tab, decision) {
	const point = await evaluate(
		tab,
		`(${approvalPoint})(${JSON.stringify(decision)})`,
	);
	for (const type of ["mousePressed", "mouseReleased"]) {
		await tab.send("Input.dispatchMouseEvent", {
			type,
			...point,
			button: "left",
			clickCount: 1,
		});
	}
}

async function approvalActions(tab) {
	const edits = `[...document.querySelectorAll("#transcript article.tool-item button.summary")]
		.filter(
			(row) =>
				row.querySelector(".item-label")?.textContent.trim() === "Edit" &&
				row.querySelector(".target")?.textContent.trim() === "alpha.md",
		)`;
	const before = await evaluate(tab, `${edits}.length`);
	await say(tab, "edit three files");
	await until(tab, "three-file approval", (page) => page.deciding || page.word);
	const failures = [];
	for (const view of [narrow, landscape, phone]) {
		await emulate(tab, view, false);
		await act(tab, "settle approval", settle);
		for (const failure of await check(tab, "approval-actions.js"))
			failures.push(`${describe({ view, forced: false })}: ${failure}`);
	}
	await decide(tab, "Decline");
	await until(
		tab,
		"three-file decline",
		(page) => (page.deciding ? "approval still open" : finished(page)),
		turnLimit,
	);
	const actual = await evaluate(
		tab,
		`(() => {
			const rows = ${edits};
			if (rows.length !== ${before + 1}) return;
			return rows[${before}].querySelector(":scope > .meta > .tag")?.textContent.trim();
		})()`,
	);
	if (actual !== "Declined")
		failures.push(`three-file edit: ${actual} (want Declined)`);
	if (failures.length > 0)
		throw new Error(`approval-actions.js: ${failures.join("; ")}`);
	console.log("ok 320x568 667x375 375x812 approval-actions.js");
}

function approvalPoint(decision) {
	const buttons = document.querySelectorAll(".request-actions button");
	const button = [...buttons].find(
		(item) => item.textContent.trim() === decision,
	);
	if (!button) throw new Error(`${decision} button missing`);
	const card = button.closest("section.request-card");
	if (!card) throw new Error("approval card missing");
	if (
		card.scrollHeight > card.clientHeight &&
		["auto", "scroll"].includes(getComputedStyle(card).overflowY)
	) {
		const frame = card.getBoundingClientRect();
		const rect = button.getBoundingClientRect();
		card.scrollTop +=
			Math.min(0, rect.top - frame.top) +
			Math.max(0, rect.bottom - frame.bottom);
	}
	const box = button.getBoundingClientRect();
	const x = box.left + box.width / 2;
	const y = box.top + box.height / 2;
	if (!button.contains(document.elementFromPoint(x, y)))
		throw new Error(`${decision} button obscured`);
	return { x, y };
}

async function liveChecks(tab, url) {
	tab.errors.splice(0);
	await prepare(tab, url, { view: landscape, forced: false });
	await approval(tab, "Accept");
	console.log("ok 667x375 coarse approve pending call");
	await emulate(tab, phone, false);
	await approval(tab, "Decline");
	console.log("ok 375x812 coarse decline pending call");
	await approvalActions(tab);
	await reducedMotion(tab);
	await settingsReload(tab, url);
	await controlEdges(tab);
	await modelEffort(tab);
	await modelMentions(tab);
	if (tab.errors.length > 0)
		throw new Error(`page errors: ${tab.errors.join("; ")}`);
}

async function controlEdges(tab) {
	await act(tab, "focus prompt", focusComposer);
	const keys = {
		key: "r",
		code: "KeyR",
		modifiers: 2,
		windowsVirtualKeyCode: 82,
	};
	await tab.send("Input.dispatchKeyEvent", { type: "keyDown", ...keys });
	await tab.send("Input.dispatchKeyEvent", { type: "keyUp", ...keys });
	await checkEdges(tab, ".history-search-input");
	await say(tab, "/preset");
	await checkEdges(
		tab,
		'.scope-btn[aria-pressed="false"]',
		'.preset-row[aria-pressed="false"]',
	);
	await say(tab, "/sandbox");
	await checkEdges(tab, '.mode[aria-checked="false"]');
}

async function checkEdges(tab, ...selectors) {
	for (const selector of selectors) {
		const query = `document.querySelector(${JSON.stringify(selector)})`;
		await poll(selector, stateLimit, () => evaluate(tab, `Boolean(${query})`));
		await act(tab, "settle control", settle);
		const result = await evaluate(tab, `(${strongEdge})(${query})`);
		if (result !== true) throw new Error(`${selector}: ${result}`);
	}
	for (const type of ["keyDown", "keyUp"]) {
		await tab.send("Input.dispatchKeyEvent", {
			type,
			key: "Escape",
			code: "Escape",
			windowsVirtualKeyCode: 27,
		});
	}
	await act(
		tab,
		"close control",
		() => !document.querySelector("dialog[open], .history-search-input"),
	);
}

function strongEdge(control) {
	const style = getComputedStyle(control);
	const context = document.createElement("canvas").getContext("2d");
	context.fillStyle = style.getPropertyValue("--strong");
	const expected = context.fillStyle;
	context.fillStyle = style.borderTopColor;
	return (
		(Number.parseFloat(style.borderTopWidth) > 0 &&
			context.fillStyle === expected) ||
		`border ${style.borderTopWidth} ${context.fillStyle} (want strong ${expected})`
	);
}

function settingsValues() {
	const verbosity = document.querySelector(
		'[data-setting-row="verbosity"] select',
	);
	const review = document.querySelector(
		'[data-setting-row="editReview"] input',
	);
	return { verbosity: verbosity.value, review: review.checked };
}

function editSettings() {
	const verbosity = document.querySelector(
		'[data-setting-row="verbosity"] select',
	);
	const review = document.querySelector(
		'[data-setting-row="editReview"] input',
	);
	const expected = {
		verbosity: verbosity.value === "high" ? "low" : "high",
		review: !review.checked,
	};
	verbosity.value = expected.verbosity;
	verbosity.dispatchEvent(new Event("change", { bubbles: true }));
	review.click();
	return expected;
}

async function savePanel(tab, label) {
	await act(tab, label, () => {
		document.querySelector("dialog[open] button[type=submit]").click();
		return true;
	});
	await act(tab, label, () => {
		const panel = document.querySelector("dialog[open]");
		if (!panel) return true;
		const error = panel.querySelector(".problem")?.textContent.trim();
		return error ? { fail: error } : "panel still open";
	});
}

async function settingsReload(tab, url) {
	await act(tab, "settings panel", openSettings);
	const expected = await evaluate(tab, `(${editSettings})()`);
	await savePanel(tab, "save settings");
	await load(tab, url);
	await act(tab, "start settings thread", startThread);
	await until(tab, "settings thread", opened);
	await act(tab, "reload settings panel", openSettings);
	const actual = await evaluate(tab, `(${settingsValues})()`);
	for (const key of Object.keys(expected)) {
		if (actual[key] !== expected[key])
			throw new Error(
				`settings reload: ${key} ${actual[key]} (want ${expected[key]})`,
			);
	}
	await act(tab, "close settings", () => {
		document.querySelector("dialog[open] .actions button.quiet").click();
		return true;
	});
	console.log("ok settings reload: verbosity and edit review");
}

async function recordedTurn(tab, text) {
	const path =
		process.env.DALGONA_STUB_RECORD ?? "/tmp/dg-dalgona/requests.jsonl";
	await using record = await open(path);
	const { size } = await record.stat();
	await say(tab, text);
	await until(tab, text, finished, turnLimit);
	const lines = record.readLines({ start: size, autoClose: false });
	const { value } = await lines[Symbol.asyncIterator]().next();
	lines.close();
	if (!value) throw new Error("no new stub request");
	return JSON.parse(value);
}

async function modelEffort(tab) {
	await say(tab, "/model");
	await act(tab, "model effort", () => {
		const choice = document.querySelector(
			'dialog[open] input[name$="-effort"]:is([value=high],[value=low]):not(:checked)',
		);
		if (!choice) return "no alternate effort";
		choice.click();
		return true;
	});
	const expected = await evaluate(
		tab,
		`document.querySelector('dialog[open] input[name$="-effort"]:checked').value`,
	);
	await savePanel(tab, "save effort");
	const { turn, body } = await recordedTurn(tab, "hello");
	if (turn !== "t-hello" || body.reasoning_effort !== expected)
		throw new Error(
			`model effort: ${turn} ${body.reasoning_effort} (want t-hello ${expected})`,
		);
	console.log(`ok model effort: ${expected}`);
}

async function modelMentions(tab) {
	await act(tab, "start mention thread", startThread);
	await until(tab, "mention thread", opened);
	const text = "@smol @local/missing @local/missing and then this";
	const { body } = await recordedTurn(tab, text);
	const prompt = body.messages.at(-1).content;
	if (
		!prompt.includes(text) ||
		!prompt.includes('<model-mention ids="local/qwen-small" ')
	)
		throw new Error(
			"model mentions: missing original text or resolved smol role",
		);
	const notices = await evaluate(
		tab,
		`[...document.querySelectorAll(".notice")].filter(node => node.checkVisibility() && node.textContent.includes("@local/missing")).length`,
	);
	if (notices !== 1)
		throw new Error(`model mentions: ${notices} visible notices (want 1)`);
	console.log("ok model mentions: smol resolved and one missing model notice");
}

async function runningExit(tab) {
	await say(tab, "take your time");
	await act(tab, "running /exit turn", () =>
		document.querySelector(".thread-title .tag.live") &&
		document.querySelector("#transcript")?.textContent.includes("Starting.")
			? true
			: "waiting for slow output",
	);
	if (!tab.sockets.size) throw new Error("running /exit: no live socket");
	await say(tab, "/exit");
	await act(tab, "running /exit", () => {
		const controls = document.querySelectorAll(
			"button, input, textarea, a[href], select",
		);
		return (
			(document.querySelector("main h1")?.textContent === "Client closed" &&
				controls.length === 1 &&
				controls[0].textContent.trim() === "Reconnect" &&
				!controls[0].disabled &&
				!document.querySelector("dialog[open]")) ||
			"expected only Client closed and Reconnect"
		);
	});
	await poll("running /exit", stateLimit, () =>
		tab.sockets.size === 0 ? true : "client socket still open",
	);
	console.log("ok running /exit: client closed, socket released");
}

async function reducedMotion(tab) {
	await emulate(tab, desktop, false);
	await tab.send("Emulation.setEmulatedMedia", {
		features: [{ name: "prefers-reduced-motion", value: "reduce" }],
	});
	await say(tab, "take your time");
	await act(tab, "reduced-motion.js live turn", () =>
		matchMedia("(prefers-reduced-motion: reduce)").matches &&
		document.querySelector(".thread-title .tag.live .elapsed") &&
		document.querySelector("#transcript")?.textContent.includes("Starting.")
			? true
			: "waiting for reduced motion and slow output",
	);
	const failures = await check(tab, "reduced-motion.js");
	await act(tab, "stop slow turn", () => {
		const stop = [...document.querySelectorAll(".dock button")].find(
			(button) => button.textContent.trim() === "Interrupt",
		);
		if (!stop) return "Interrupt button missing";
		stop.click();
		return true;
	});
	await until(
		tab,
		"slow turn stopped",
		(page) => page.word === "Stopped" || page.word,
	);
	if (failures.length > 0)
		throw new Error(`reduced-motion.js: ${failures.join("; ")}`);
	console.log("ok 1280x800 reduce reduced-motion.js");
}

async function mountCheck(name, args = []) {
	const child = spawn(
		process.execPath,
		[fileURLToPath(new URL(name, import.meta.url)), ...args],
		{
			cwd: fileURLToPath(new URL("../", import.meta.url)),
			stdio: "inherit",
		},
	);
	const [code, signal] = await once(child, "exit");
	return code === 0 ? [] : [`exited with ${code ?? signal}`];
}

async function run(browser, url) {
	const { product } = await browser.send("Browser.getVersion");
	console.log(`browser ${product}`);
	const tab = await openTab(browser);
	await seed(tab, url);
	if (tab.errors.length > 0) {
		throw new Error(`page errors while seeding: ${tab.errors.join("; ")}`);
	}
	let failed = await askLayout(tab, url, { act, evaluate, prepare, settle });
	for (const plan of scenarios) {
		for (const [name, failures] of await scenario(tab, url, plan)) {
			const status = failures.length === 0 ? "ok" : "FAIL";
			console.log(`${status} ${describe(plan)} ${name}`);
			for (const failure of failures) console.log(`  ${failure}`);
			if (failures.length > 0) failed += 1;
		}
	}
	for (const name of [
		"settings-search.js",
		"mounts/ChangedFilesDrawer.mjs",
		"mounts/CommandPalette.mjs",
		"mounts/Composer.mjs",
		"mounts/DecisionHost.mjs",
		"mounts/Focus.mjs",
		"mounts/Panel.mjs",
		"mounts/ThreadHeader.mjs",
		"mounts/ThreadIdentity.mjs",
		"mounts/ThreadList.mjs",
	]) {
		const failures = await mountCheck(name);
		console.log(`${failures.length === 0 ? "ok" : "FAIL"} ${name}`);
		for (const failure of failures) console.log(`  ${failure}`);
		if (failures.length > 0) failed += 1;
	}
	const dom = await mountCheck("../node_modules/vitest/vitest.mjs", [
		"run",
		"src/lib/components/Workbench.dom.test.ts",
	]);
	if (dom.length) throw new Error(`Workbench DOM: ${dom.join("; ")}`);
	await replayWorkbench({
		browser,
		tab,
		url,
		emulate,
		load,
		act,
		until,
		showThreads,
		openFirstThread,
		seeded,
		settle,
		focusComposer,
		openSettings,
		startThread,
		opened,
		say,
		decide,
		liveChecks,
	});
	await emulate(tab, desktop, false);
	await act(tab, "settle before exit", settle);
	await runningExit(tab);
	if (tab.errors.length > 0)
		throw new Error(`page errors during exit: ${tab.errors.join("; ")}`);
	console.log(`web checks: ${failed} failed`);
	return failed === 0;
}

async function main(args) {
	const url = appUrl(args);
	const browserPath = findBrowser();
	const profile = await mkdtemp(join(tmpdir(), "dalgona-checks-"));
	const browser = launch(browserPath, profile);
	try {
		return await run(browser, url);
	} finally {
		await browser.close();
		await rm(profile, { recursive: true, force: true, maxRetries: 3 });
	}
}

try {
	const passed = await main(process.argv.slice(2));
	process.exitCode = passed ? 0 : 1;
} catch (error) {
	console.error(`web checks: ${error.message}`);
	process.exitCode = 1;
}
