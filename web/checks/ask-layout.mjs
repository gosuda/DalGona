import { readFile } from "node:fs/promises";

const fixture = new URL(
	"../../internal/dal/tool/ask/testdata/transitions/client-batch.json",
	import.meta.url,
);
const views = [
	{
		name: "320x568 coarse",
		view: { width: 320, height: 568, mobile: true, touch: true },
		scale: 1,
	},
	{
		name: "1280x800 at 200% zoom",
		view: { width: 640, height: 400, mobile: false, touch: false },
		scale: 2,
	},
];
const keys = {
	Tab: { code: "Tab", windowsVirtualKeyCode: 9 },
	ArrowDown: { code: "ArrowDown", windowsVirtualKeyCode: 40 },
	Enter: { code: "Enter", windowsVirtualKeyCode: 13, text: "\r" },
	" ": { code: "Space", windowsVirtualKeyCode: 32, text: " " },
};

function tapSocket() {
	window.askCheckKey = (el) => {
		const label = (
			el.getAttribute("aria-label") ??
			el.labels?.[0]?.textContent ??
			el.textContent
		)
			.trim()
			.slice(0, 40);
		return `${el.localName} ${el.id} ${el.type ?? ""} ${label}`;
	};
	const Native = WebSocket;
	window.WebSocket = class extends Native {
		constructor(...args) {
			super(...args);
			window.askCheck = { socket: this, threadId: null };
		}
		send(data) {
			const match = /"threadId":"([^"]+)"/.exec(data);
			if (match) window.askCheck.threadId = match[1];
			super.send(data);
		}
	};
}

function offer(batch) {
	const filler = "Weigh every consequence first. ".repeat(6);
	const long = (text) => `${text} ${filler}`;
	const questions = batch.questions.map((question) => ({
		...question,
		question: long(question.question),
		context: long(question.context ?? "Context."),
		options:
			question.options?.map((option) => ({
				...option,
				label: `${option.label} with a long choice label that wraps`,
				description: long(option.description),
			})) ?? null,
	}));
	const now = Date.now();
	const { socket, threadId } = window.askCheck;
	const params = {
		...batch,
		threadId,
		questions,
		serverTime: now,
		expiresAt: now + 300000,
	};
	const data = JSON.stringify({
		jsonrpc: "2.0",
		id: "ask-layout",
		method: "item/tool/requestUserInput",
		params,
	});
	socket.dispatchEvent(new MessageEvent("message", { data }));
}

function geometry() {
	const card = document.querySelector(".question-card");
	const failures = [];
	const name = (el) =>
		el === document.documentElement
			? "page"
			: `${el.localName}.${[...el.classList].join(".")}`;
	const wide = (el) =>
		/auto|scroll/.test(getComputedStyle(el).overflowX) &&
		el.scrollWidth > el.clientWidth + 1;
	const tall = (el) =>
		/auto|scroll/.test(getComputedStyle(el).overflowY) &&
		el.scrollHeight > el.clientHeight + 1;
	const scrolls = (el) => tall(el) || wide(el);
	const root = document.documentElement;
	if (root.scrollWidth > root.clientWidth) {
		const overflow = root.scrollWidth - root.clientWidth;
		failures.push(`page scrolls sideways by ${overflow}px`);
	}
	const chain = [];
	for (let el = card.parentElement; el; el = el.parentElement) chain.push(el);
	for (const el of [...chain, card, ...card.querySelectorAll("*")]) {
		if (wide(el)) failures.push(`${name(el)} scrolls sideways`);
		if (el === root || !scrolls(el)) continue;
		for (let up = el.parentElement; up && up !== root; up = up.parentElement) {
			if (scrolls(up))
				failures.push(`scroll area ${name(el)} is nested in ${name(up)}`);
		}
	}
	for (const button of card.querySelectorAll("footer button")) {
		const box = button.getBoundingClientRect();
		const hit = document.elementFromPoint(
			box.x + box.width / 2,
			box.y + box.height / 2,
		);
		const clip = {
			left: 0,
			top: 0,
			right: root.clientWidth,
			bottom: root.clientHeight,
		};
		for (
			let el = button.parentElement;
			el && el !== document.body;
			el = el.parentElement
		) {
			const style = getComputedStyle(el);
			const area = el.getBoundingClientRect();
			if (style.overflowX !== "visible") {
				clip.left = Math.max(clip.left, area.left + el.clientLeft);
				clip.right = Math.min(
					clip.right,
					area.left + el.clientLeft + el.clientWidth,
				);
			}
			if (style.overflowY !== "visible") {
				clip.top = Math.max(clip.top, area.top + el.clientTop);
				clip.bottom = Math.min(
					clip.bottom,
					area.top + el.clientTop + el.clientHeight,
				);
			}
		}
		if (
			box.left < clip.left - 1 ||
			box.right > clip.right + 1 ||
			box.top < clip.top - 1 ||
			box.bottom > clip.bottom + 1 ||
			!button.contains(hit)
		) {
			failures.push(`action ${button.textContent.trim()} is not visible`);
		}
	}
	return failures;
}

function focused() {
	const el = document.activeElement;
	const card = document.querySelector(".question-card");
	if (!card.contains(el)) return null;
	const box = el.getBoundingClientRect();
	const body = card.querySelector(".question-body");
	const clip = body.contains(el) ? body.getBoundingClientRect() : box;
	const top = Math.max(box.top, clip.top);
	const bottom = Math.min(box.bottom, clip.bottom);
	const padding = Number.parseFloat(getComputedStyle(body).paddingTop);
	const needed = Math.min(box.height, clip.height - 2 * padding) - 1;
	const inset = Math.min(2, box.height / 4);
	const x = box.x + box.width / 2;
	const hidden = [top + inset, bottom - inset].some(
		(y) => !el.contains(document.elementFromPoint(x, y)),
	);
	const covered = bottom - top < needed || hidden;
	return { key: window.askCheckKey(el), covered };
}

function reachable() {
	const card = document.querySelector(".question-card");
	const controls = card.querySelectorAll("button, input, textarea");
	return [...controls]
		.filter((el) => !el.disabled)
		.map((el) => window.askCheckKey(el));
}

function aim(selector, text) {
	const found = [...document.querySelectorAll(selector)].find(
		(el) => text === null || el.textContent.trim() === text,
	);
	if (!found) throw new Error(`${selector} ${text ?? ""} is missing`);
	found.scrollIntoView({ block: "nearest" });
	const box = found.getBoundingClientRect();
	const x = box.x + box.width / 2;
	const y = box.y + Math.min(box.height / 2, 12);
	if (!found.contains(document.elementFromPoint(x, y)))
		throw new Error(`${selector} ${text ?? ""} is covered`);
	return { x, y };
}

const run = (tab, helpers, body, ...args) =>
	helpers.evaluate(tab, `(${body})(...${JSON.stringify(args)})`);

async function press(tab, key, modifiers = 0) {
	const { text, ...event } = { key, modifiers, ...keys[key] };
	await tab.send("Input.dispatchKeyEvent", {
		type: "keyDown",
		...event,
		...(text && { text }),
	});
	await tab.send("Input.dispatchKeyEvent", { type: "keyUp", ...event });
}

async function activate(tab, helpers, view, selector, text = null) {
	await helpers.act(tab, "settle question", helpers.settle);
	const { x, y } = await run(tab, helpers, aim, selector, text);
	if (view.touch) {
		await tab.send("Input.dispatchTouchEvent", {
			type: "touchStart",
			touchPoints: [{ x, y }],
		});
		await tab.send("Input.dispatchTouchEvent", {
			type: "touchEnd",
			touchPoints: [],
		});
		return;
	}
	for (const type of ["mousePressed", "mouseReleased"])
		await tab.send("Input.dispatchMouseEvent", {
			type,
			x,
			y,
			button: "left",
			clickCount: 1,
		});
}

async function walk(tab, helpers, backwards, seen, failures) {
	for (let step = 0; step < 40; step += 1) {
		await press(tab, "Tab", backwards ? 8 : 0);
		if (!(await visit(tab, helpers, seen, failures))) return;
		const radio = await helpers.evaluate(
			tab,
			'document.activeElement.type === "radio" ? document.querySelectorAll("[name=\'" + document.activeElement.name + "\']").length : 0',
		);
		for (let i = 0; i < radio; i += 1) {
			await press(tab, "ArrowDown");
			await visit(tab, helpers, seen, failures);
		}
	}
	failures.push("focus never leaves the question card");
}

async function visit(tab, helpers, seen, failures) {
	await helpers.act(tab, "settle focus", helpers.settle);
	const state = await run(tab, helpers, focused);
	if (state === null) return false;
	seen.add(state.key);
	if (state.covered) failures.push(`focused control is covered: ${state.key}`);
	return true;
}

async function inspect(tab, helpers, state) {
	await helpers.act(tab, `settle ${state}`, helpers.settle);
	const failures = await run(tab, helpers, geometry);
	const expected = await run(tab, helpers, reachable);
	const seen = new Set();
	for (const backwards of [false, true]) {
		await helpers.evaluate(
			tab,
			'document.querySelector("#question-title").focus()',
		);
		if (backwards)
			await helpers.evaluate(
				tab,
				'[...document.querySelectorAll(".question-card footer button:not(:disabled)")].at(-1).focus()',
			);
		await walk(tab, helpers, backwards, seen, failures);
	}
	for (const key of expected) {
		if (!seen.has(key)) failures.push(`keyboard cannot reach ${key}`);
	}
	failures.push(...(await run(tab, helpers, geometry)));
	return [...new Set(failures)].map((failure) => `${state}: ${failure}`);
}

async function pages(tab, helpers, view) {
	const next = (text) =>
		activate(tab, helpers, view, ".question-card footer button", text);
	const failures = [];
	await activate(tab, helpers, view, ".question-card .option");
	await helpers.act(tab, "open note", () => {
		const note = document.querySelector('[id*=".optionNotes."]');
		if (!note) return "option note is missing";
		note.focus();
		return true;
	});
	await tab.send("Input.insertText", {
		text: "A long note that keeps going. ".repeat(8),
	});
	failures.push(...(await inspect(tab, helpers, "open note")));
	await next("Next");
	failures.push(...(await inspect(tab, helpers, "number page")));
	await next("Next");
	await activate(tab, helpers, view, ".question-card .option");
	failures.push(...(await inspect(tab, helpers, "multiple choice")));
	await next("Review");
	failures.push(...(await inspect(tab, helpers, "review page")));
	await next("Dismiss");
	failures.push(...(await inspect(tab, helpers, "dismissal")));
	return failures;
}

export async function askLayout(tab, url, helpers) {
	const batch = JSON.parse(await readFile(fixture, "utf8"));
	await tab.send("Page.enable");
	const { identifier } = await tab.send(
		"Page.addScriptToEvaluateOnNewDocument",
		{
			source: `(${tapSocket})()`,
		},
	);
	let failed = 0;
	for (const { name, view, scale } of views) {
		await helpers.prepare(tab, url, { view, forced: false });
		await tab.send("Emulation.setDeviceMetricsOverride", {
			width: view.width,
			height: view.height,
			deviceScaleFactor: scale,
			mobile: view.mobile,
		});
		await run(tab, helpers, offer, batch);
		await helpers.act(tab, "question card", () =>
			document.querySelector(".question-card .option") ? true : "no question",
		);
		let failures;
		try {
			failures = await pages(tab, helpers, view);
		} catch (error) {
			failures = [error.message];
		}
		failures.push(...tab.errors.splice(0));
		console.log(`${failures.length === 0 ? "ok" : "FAIL"} ${name} ask-layout`);
		for (const failure of failures) console.log(`  ${failure}`);
		if (failures.length > 0) failed += 1;
	}
	await tab.send("Page.removeScriptToEvaluateOnNewDocument", { identifier });
	return failed;
}
