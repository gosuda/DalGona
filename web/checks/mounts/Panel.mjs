import { runMount } from "./browser.mjs";

function check(ok, message) {
	if (!ok) throw new Error(message);
}
const inside = (box, outer) =>
	box !== null &&
	outer !== null &&
	box.left >= outer.left - 1 &&
	box.top >= outer.top - 1 &&
	box.right <= outer.right + 1 &&
	box.bottom <= outer.bottom + 1;
const inView = (box, w, h) =>
	box !== null &&
	box.left >= -0.5 &&
	box.top >= -0.5 &&
	box.right <= w + 0.5 &&
	box.bottom <= h + 0.5;
const snap = () => {
	const box = (el) => {
		if (el === null) return null;
		const r = el.getBoundingClientRect();
		const hit = document.elementFromPoint(
			r.left + r.width / 2,
			r.top + r.height / 2,
		);
		return {
			left: r.left,
			top: r.top,
			right: r.right,
			bottom: r.bottom,
			width: r.width,
			height: r.height,
			hit: hit === el || el.contains(hit),
			visible:
				el.checkVisibility?.({
					checkOpacity: true,
					checkVisibilityCSS: true,
				}) ?? false,
		};
	};
	const text = (el) => (el?.textContent ?? "").replace(/\s+/g, " ").trim();
	const running = (animations) =>
		animations.some(
			(a) => a.playState === "running" || a.playState === "pending",
		);
	const settled = (dialog) => {
		if (dialog === null) return false;
		const style = getComputedStyle(dialog);
		if (Number(style.opacity) < 0.99) return false;
		if (typeof dialog.getAnimations !== "function") return true;
		const animations = dialog.getAnimations();
		let backdrop = [];
		try {
			backdrop = dialog.getAnimations({ pseudoElement: "::backdrop" });
		} catch {
			backdrop = [];
		}
		return !running(animations) && !running(backdrop);
	};
	const byTitle = (title) =>
		[...document.querySelectorAll("dialog[open]")].find(
			(d) => text(d.querySelector("h2")) === title,
		) ?? null;
	const panel = (dialog) =>
		dialog === null
			? null
			: {
					modal: dialog.matches(":modal"),
					title: text(dialog.querySelector("h2")),
					opacity: Number(getComputedStyle(dialog).opacity),
					settled: settled(dialog),
					box: box(dialog),
					bodyScroll: dialog.querySelector(".panel-body")?.scrollTop ?? null,
					foot: [...dialog.querySelectorAll(".panel-foot button")].map((b) => ({
						text: text(b),
						...box(b),
					})),
				};
	const field = (id) => {
		const el = document.getElementById(id);
		return el === null
			? null
			: { start: el.selectionStart, end: el.selectionEnd };
	};
	const settingsDialog = byTitle("/settings");
	const loginDialog = byTitle("Log in");
	const loginPanel = panel(loginDialog);
	const btwDialog = document.querySelector(".btw-drawer");
	const active = document.activeElement;
	return {
		docClient: document.documentElement.clientWidth,
		docScroll: document.documentElement.scrollWidth,
		focus: {
			id: active?.id ?? "",
			tag: active?.tagName ?? "",
			type: active?.getAttribute?.("type") ?? "",
			dialogTitle: text(active?.closest?.("dialog")?.querySelector("h2")),
		},
		prompt: field("prompt"),
		outerField: field("outer-field"),
		behind: box(document.getElementById("behind-btw")),
		settings:
			settingsDialog === null
				? null
				: {
						...panel(settingsDialog),
						rows: settingsDialog.querySelectorAll("[data-setting-row]").length,
					},
		login:
			loginPanel === null
				? null
				: {
						...loginPanel,
						filter: box(loginDialog.querySelector("input[type='search']")),
						providerRow: box(loginDialog.querySelector(".provider-row")),
						password: box(loginDialog.querySelector("input[type='password']")),
					},
		outer: panel(byTitle("Outer panel")),
		inner: panel(byTitle("Inner panel")),
		btw: {
			open: btwDialog?.open ?? false,
			modal: btwDialog?.matches(":modal") ?? false,
			opacity:
				btwDialog === null || btwDialog === undefined
					? 0
					: Number(getComputedStyle(btwDialog).opacity),
			settled: settled(btwDialog ?? null),
			box: box(btwDialog),
			heading: text(btwDialog?.querySelector("h2")),
			close: box(btwDialog?.querySelector(".btw-head button") ?? null),
			input: box(
				btwDialog?.querySelector("input[aria-label='Side question']") ?? null,
			),
			ask: box(btwDialog?.querySelector(".btw-form button") ?? null),
			answer: (btwDialog?.textContent ?? "").includes("Fixture side answer"),
		},
	};
};
async function until(evaluate, ready, label) {
	let state = null;
	for (let attempt = 0; attempt < 80; attempt++) {
		state = await evaluate(snap);
		if (ready(state)) return state;
		await new Promise((resolve) => setTimeout(resolve, 25));
	}
	throw new Error(
		`${label}: timed out, last snapshot ${JSON.stringify(state).slice(0, 300)}`,
	);
}
function footButton(panelState, text, label) {
	const button = panelState?.foot.find((entry) => entry.text === text);
	check(
		button !== undefined,
		`${label}: footer button "${text}" missing in [${(panelState?.foot ?? []).map((e) => e.text).join(", ")}]`,
	);
	check(
		button.hit &&
			button.visible === true &&
			button.width >= 24 &&
			button.height >= 24,
		`${label}: footer "${text}" is not hit-testable at ${JSON.stringify(button)}`,
	);
	check(
		inside(button, panelState.box),
		`${label}: footer "${text}" escapes its dialog`,
	);
}
const sheetReady = (panelState, title, w, h) =>
	panelState?.title === title &&
	panelState?.modal === true &&
	panelState?.settled === true &&
	panelState.opacity >= 0.99 &&
	inView(panelState.box, w, h);
const selectRange = (id, start, end, direction) => {
	const el = document.getElementById(id);
	if (el === null) return null;
	el.setSelectionRange(start, end, direction);
	return {
		start: el.selectionStart,
		end: el.selectionEnd,
		direction: el.selectionDirection,
	};
};
const setOuterScroll = () => {
	const dialog = [...document.querySelectorAll("dialog[open]")].find(
		(d) => (d.querySelector("h2")?.textContent ?? "").trim() === "Outer panel",
	);
	const body = dialog?.querySelector(".panel-body") ?? null;
	if (body === null) return null;
	body.scrollTop = 160;
	return body.scrollTop;
};
await runMount("Panel", async ({ resize, evaluate, key, click }) => {
	for (const [width, height] of [
		[320, 568],
		[768, 1024],
		[1280, 800],
	]) {
		const at = (label) => `${label} at ${width}x${height}`;
		await resize(width, height);
		let state = await evaluate(snap);
		check(
			state.docScroll <= state.docClient + 1,
			`${at("page")}: sideways overflow ${state.docScroll} in ${state.docClient}`,
		);
		check(
			state.behind?.hit === true,
			`${at("page")}: behind-btw target is covered before any panel opens`,
		);
		await click("#prompt");
		const promptSelection = await evaluate(
			selectRange,
			"prompt",
			8,
			15,
			"backward",
		);
		check(
			promptSelection?.start === 8 &&
				promptSelection?.end === 15 &&
				promptSelection?.direction === "backward",
			`${at("prompt selection setup")}: ${JSON.stringify(promptSelection)}`,
		);
		await click("#opener-settings");
		state = await until(
			evaluate,
			(s) =>
				sheetReady(s.settings, "/settings", width, height) &&
				(s.settings?.rows ?? 0) >= 10,
			at("settings open"),
		);
		check(
			state.settings.modal && inView(state.settings.box, width, height),
			`${at("settings")}: not a modal inside the viewport at ${JSON.stringify(state.settings.box)}`,
		);
		check(
			state.docScroll <= state.docClient + 1 && state.settings.rows >= 10,
			`${at("settings")}: sideways overflow or only ${state.settings.rows} loaded rows`,
		);
		footButton(state.settings, "Close", at("settings footer"));
		footButton(state.settings, "Save", at("settings footer"));
		for (let tab = 0; tab < 3; tab++) {
			await key("Tab");
			state = await until(
				evaluate,
				(s) => s.focus.dialogTitle === "/settings",
				at("settings tab trap"),
			);
			check(
				state.focus.dialogTitle === "/settings",
				`${at("settings tab trap")}: Tab ${tab + 1} landed in "${state.focus.dialogTitle}"`,
			);
		}
		await click(".panel-foot .actions button.quiet");
		state = await until(
			evaluate,
			(s) =>
				s.settings === null &&
				s.focus.id === "opener-settings" &&
				s.prompt?.start === 8 &&
				s.prompt?.end === 15,
			at("settings return"),
		);
		check(
			state.settings === null &&
				state.focus.id === "opener-settings" &&
				state.prompt?.start === 8 &&
				state.prompt?.end === 15,
			`${at("settings return")}: focus ${state.focus.id}, prompt selection ${JSON.stringify(state.prompt)}`,
		);
		await click("#opener-login");
		state = await until(
			evaluate,
			(s) =>
				sheetReady(s.login, "Log in", width, height) &&
				s.login?.providerRow?.hit === true &&
				s.login?.providerRow?.visible === true,
			at("login providers"),
		);
		check(
			state.login.modal && inView(state.login.box, width, height),
			`${at("login")}: not a modal inside the viewport at ${JSON.stringify(state.login.box)}`,
		);
		check(
			state.login.filter?.hit === true &&
				inside(state.login.filter, state.login.box),
			`${at("login filter")}: filter field is missing, covered, or outside the dialog`,
		);
		check(
			state.login.providerRow?.hit === true &&
				state.login.providerRow?.visible === true &&
				inside(state.login.providerRow, state.login.box),
			`${at("login provider")}: provider row is missing, covered, or outside the dialog at ${JSON.stringify(state.login.providerRow)}`,
		);
		check(
			state.focus.tag === "INPUT" &&
				state.focus.type === "search" &&
				state.focus.dialogTitle === "Log in",
			`${at("login initial focus")}: ${JSON.stringify(state.focus)}`,
		);
		footButton(state.login, "Close", at("login footer"));
		await click("label.provider-row");
		state = await until(
			evaluate,
			(s) =>
				s.login !== null &&
				s.login.password !== null &&
				s.login.settled === true &&
				s.login.title === "Log in",
			at("login api key field"),
		);
		await click("dialog[open] input[type='password']");
		state = await evaluate(snap);
		check(
			state.login.password?.hit === true &&
				state.login.password?.visible === true &&
				inside(state.login.password, state.login.box),
			`${at("login api key field")}: field is covered or outside the dialog at ${JSON.stringify(state.login.password)}`,
		);
		await key("Escape");
		state = await until(
			evaluate,
			(s) => s.login === null && s.focus.id === "opener-login",
			at("login escape return"),
		);
		check(
			state.login === null && state.focus.id === "opener-login",
			`${at("login escape return")}: focus ${state.focus.id} (want opener-login)`,
		);
		await click("#opener-outer");
		state = await until(
			evaluate,
			(s) => sheetReady(s.outer, "Outer panel", width, height),
			at("outer open"),
		);
		check(
			state.outer.modal && inView(state.outer.box, width, height),
			`${at("outer")}: not a modal inside the viewport`,
		);
		footButton(state.outer, "Close outer", at("outer footer"));
		await click("#outer-field");
		check(
			(await evaluate(setOuterScroll)) === 160,
			`${at("outer scroll setup")}: panel body did not scroll to 160`,
		);
		const outerSelection = await evaluate(
			selectRange,
			"outer-field",
			4,
			11,
			"forward",
		);
		check(
			outerSelection?.start === 4 && outerSelection?.end === 11,
			`${at("outer field selection setup")}: ${JSON.stringify(outerSelection)}`,
		);
		await click("#opener-inner");
		state = await until(
			evaluate,
			(s) =>
				sheetReady(s.inner, "Inner panel", width, height) && s.outer !== null,
			at("inner open"),
		);
		check(
			state.inner.modal &&
				inView(state.inner.box, width, height) &&
				state.outer !== null,
			`${at("inner")}: not a modal inside the viewport, or the outer panel closed`,
		);
		footButton(state.inner, "Close inner", at("inner footer"));
		await key("Escape");
		state = await until(
			evaluate,
			(s) =>
				s.inner === null &&
				s.outer?.bodyScroll === 160 &&
				s.focus.id === "opener-inner" &&
				s.outerField?.start === 4 &&
				s.outerField?.end === 11,
			at("nested return"),
		);
		check(
			state.inner === null &&
				state.outer?.bodyScroll === 160 &&
				state.focus.id === "opener-inner" &&
				state.outerField?.start === 4 &&
				state.outerField?.end === 11,
			`${at("nested return")}: outer scroll ${state.outer?.bodyScroll}, focus ${state.focus.id}, outer selection ${JSON.stringify(state.outerField)}`,
		);
		await key("Escape");
		state = await until(
			evaluate,
			(s) => s.outer === null && s.focus.id === "opener-outer",
			at("outer escape return"),
		);
		check(
			state.outer === null && state.focus.id === "opener-outer",
			`${at("outer escape return")}: focus ${state.focus.id} (want opener-outer)`,
		);
		await click("#opener-btw");
		state = await until(
			evaluate,
			(s) =>
				s.btw.open &&
				s.btw.modal === false &&
				s.btw.heading === "Side question (/btw)" &&
				s.btw.settled === true &&
				s.btw.opacity >= 0.99 &&
				inView(s.btw.box, width, height) &&
				["close", "input", "ask"].every(
					(part) => s.btw[part]?.hit === true && s.btw[part]?.visible === true,
				),
			at("btw open"),
		);
		check(
			state.btw.modal === false &&
				state.btw.heading === "Side question (/btw)" &&
				inView(state.btw.box, width, height),
			`${at("btw")}: drawer is modal, mis-titled "${state.btw.heading}", or outside the viewport`,
		);
		for (const part of ["close", "input", "ask"])
			check(
				state.btw[part]?.hit === true && inside(state.btw[part], state.btw.box),
				`${at(`btw ${part}`)}: missing, covered, or outside the drawer at ${JSON.stringify(state.btw[part])}`,
			);
		await click(".btw-drawer input[aria-label='Side question']");
		for (const ch of "Fixture question") await key(ch);
		await click(".btw-drawer .btw-form button[type='submit']");
		state = await until(
			evaluate,
			(s) => s.btw.open && s.btw.answer && s.btw.settled === true,
			at("btw answer"),
		);
		check(
			inView(state.btw.box, width, height),
			`${at("btw with answer")}: drawer escapes the viewport`,
		);
		await key("Tab");
		state = await until(
			evaluate,
			(s) =>
				s.btw.open === false &&
				s.focus.id === "behind-btw" &&
				s.behind?.hit === true,
			at("btw tab behind"),
		);
		check(
			state.btw.open === false &&
				state.focus.id === "behind-btw" &&
				state.behind?.hit === true,
			`${at("btw tab behind")}: drawer open=${state.btw.open}, focus ${state.focus.id}, behind hit ${state.behind?.hit}`,
		);
		await click("#opener-btw");
		await until(
			evaluate,
			(s) =>
				s.btw.open &&
				s.btw.settled === true &&
				s.btw.close?.hit === true &&
				s.btw.close?.visible === true,
			at("btw reopen"),
		);
		await click(".btw-drawer .btw-head button");
		state = await until(
			evaluate,
			(s) => s.btw.open === false && s.focus.id === "opener-btw",
			at("btw close return"),
		);
		check(
			state.btw.open === false && state.focus.id === "opener-btw",
			`${at("btw close return")}: focus ${state.focus.id} (want opener-btw)`,
		);
	}
	console.log(
		"Panel mount ok at 320x568, 768x1024, 1280x800: settings footer and focus return, login provider field and escape return, nested panel scroll and selection return, btw tab uncover and close return",
	);
});
