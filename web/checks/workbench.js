import { createHash } from "node:crypto";
import process from "node:process";
import { evaluate } from "./browser.mjs";

function report(message) {
	process.stdout.write(`${message}\n`);
}

const themes = ["day", "soft-day", "night", "soft-night"];
const sizes = [
	[320, 568],
	[768, 1024],
	[1280, 800],
];
const extraSizes = [
	[375, 812],
	[667, 375],
	[320, 320],
	[1920, 1080],
	...[28, 40, 52, 70].flatMap((rem) => [
		[rem * 16 - 1, 800],
		[rem * 16 + 1, 800],
	]),
];
const panels = {
	model: "/model",
	settings: "/settings",
	usage: "Usage and quotas",
	resume: "Open an earlier thread",
	tree: "Move to another branch",
	preset: "Presets",
	keys: "Keys",
};
const indexNamesAndSizes =
	"8c4debd212d2ac69c2600e1edb0227f42d91cb58afe1d25a08e26812b261a7ab";

function checkIndex(frames) {
	const digest = createHash("sha256")
		.update(
			frames
				.sort((left, right) => (left < right ? -1 : Number(left > right)))
				.join("\n"),
		)
		.digest("hex");
	if (frames.length !== 138 || digest !== indexNamesAndSizes)
		throw new Error(
			`web-atlas/INDEX.md mismatch: expected 138 sorted <frame.png> <width>x<height> entries, got ${frames.length} (${digest})`,
		);
}

async function key(tab, key, code, windowsVirtualKeyCode) {
	for (const type of ["keyDown", "keyUp"]) {
		await tab.send("Input.dispatchKeyEvent", {
			type,
			key,
			code,
			windowsVirtualKeyCode,
			modifiers: key === "k" ? 2 : 0,
		});
	}
}

function inspectFrame({ width, height, theme, stage }) {
	const root = document.documentElement;
	const failures = [];
	if (innerWidth !== width || innerHeight !== height || devicePixelRatio !== 1)
		failures.push(
			`viewport ${innerWidth}x${innerHeight} DPR ${devicePixelRatio}`,
		);
	if (root.scrollWidth > root.clientWidth)
		failures.push(`page overflow ${root.scrollWidth}/${root.clientWidth}`);
	if (root.dataset.theme !== theme)
		failures.push(`theme ${root.dataset.theme}`);
	const scope =
		document.querySelector('dialog[open], #sidebar-nav[aria-modal="true"]') ??
		document;
	const transcript = document.querySelector("#transcript");
	const readingTop =
		document.querySelector(".thread-head")?.getBoundingClientRect().bottom ?? 0;
	const readingBottom =
		document.querySelector(".dock")?.getBoundingClientRect().top ?? height;
	const controls = [
		...scope.querySelectorAll("button, input, select, textarea, a[href]"),
	]
		.filter((node) => node.checkVisibility() && !node.closest("[inert]"))
		.map((node) => ({ node, box: node.getBoundingClientRect() }))
		.filter(
			({ box }) =>
				box.width > 1 &&
				box.height > 1 &&
				box.bottom > 0 &&
				box.top < height &&
				box.left < width &&
				box.right > 0,
		);
	if (!controls.length) failures.push("no visible controls");
	for (const { node, box } of controls) {
		const label =
			node.getAttribute("aria-label") ||
			node.textContent.trim() ||
			node.id ||
			node.tagName;
		if (box.left < -1 || box.right > width + 1)
			failures.push(`${label} outside viewport`);
		const x = box.left + box.width / 2;
		const y = box.top + box.height / 2;
		if (y < 0 || y >= height) continue;
		if (transcript?.contains(node) && (y < readingTop || y >= readingBottom))
			continue;
		let clipped = false;
		for (
			let ancestor = node.parentElement;
			ancestor;
			ancestor = ancestor.parentElement
		) {
			const style = getComputedStyle(ancestor);
			const rect = ancestor.getBoundingClientRect();
			if (
				(/(hidden|clip|scroll|auto)/.test(style.overflowX) &&
					(x < rect.left || x > rect.right)) ||
				(/(hidden|clip|scroll|auto)/.test(style.overflowY) &&
					(y < rect.top || y > rect.bottom))
			) {
				clipped = true;
				break;
			}
		}
		if (clipped) continue;
		const hit = document.elementFromPoint(x, y);
		if (transcript?.contains(node) && !node.contains(hit)) {
			failures.push(
				`${label} obscured by ${hit?.outerHTML.slice(0, 90) ?? "no hit target"}`,
			);
			continue;
		}
		const other = hit?.closest("button, input, select, textarea, a[href]");
		if (
			other &&
			other !== node &&
			!node.contains(other) &&
			!other.contains(node)
		)
			failures.push(`${label} obscured by ${other.outerHTML.slice(0, 90)}`);
		else if (
			!other &&
			hit &&
			!node.contains(hit) &&
			!node.disabled &&
			node.closest("dialog[open] .panel-foot, .request-actions, .brand-actions")
		)
			failures.push(`${label} blocked by ${hit.outerHTML.slice(0, 90)}`);
	}
	if (stage === "02-threads" && width <= 832) {
		const drawer = document.querySelector('#sidebar-nav[aria-modal="true"]');
		if (!drawer?.contains(document.activeElement))
			failures.push("drawer did not take focus");
		const bounds = drawer?.getBoundingClientRect();
		if (
			bounds &&
			controls.some(
				({ box }) =>
					box.left < bounds.left + 15 || box.right > bounds.right - 15,
			)
		)
			failures.push("drawer controls breach 16px inset");
	}
	if (
		scope instanceof HTMLDialogElement &&
		!scope.contains(document.activeElement)
	)
		failures.push("focus outside modal");
	return {
		failures,
		width: innerWidth,
		height: innerHeight,
		dpr: devicePixelRatio,
		input: matchMedia("(pointer: coarse)").matches ? "coarse" : "fine",
	};
}

async function capture(run, stage) {
	const indexed =
		run.indexed &&
		!(
			run.theme.startsWith("soft-") &&
			["09-approval", "11-running"].includes(stage)
		);
	const { tab, theme, width, height } = run;
	const name = `${theme}-${width}-${stage}.png`;
	await run.act(tab, name, run.settle);
	const state = await evaluate(
		tab,
		`(${inspectFrame})(${JSON.stringify({ width, height, theme, stage })})`,
	);
	const { nodes } = await tab.send("Accessibility.getFullAXTree");
	for (const node of nodes) {
		if (
			!node.ignored &&
			[
				"button",
				"textbox",
				"combobox",
				"checkbox",
				"radio",
				"link",
				"dialog",
				"searchbox",
			].includes(node.role.value) &&
			!node.name?.value?.trim()
		)
			state.failures.push(
				`unnamed ${node.role.value} at DOM node ${node.backendDOMNodeId}`,
			);
	}
	state.failures.push(...tab.errors);
	if (state.failures.length)
		throw new Error(`${name}: ${JSON.stringify(state)}`);
	if (indexed) run.frames.push(`${name} ${state.width}x${state.height}`);
	report(`ok ${indexed ? "atlas" : "extra"} ${name} ${JSON.stringify(state)}`);
}

async function measureReading(position) {
	const transcript = document.querySelector("#transcript");
	let owner;
	for (let node = transcript; node; node = node.parentElement) {
		if (
			node.scrollHeight > node.clientHeight &&
			/(auto|scroll)/.test(getComputedStyle(node).overflowY)
		) {
			owner = node;
			break;
		}
	}
	owner ??= document.scrollingElement;
	const narrow = matchMedia("(max-width: 52rem)").matches;
	if (narrow && owner !== document.scrollingElement)
		throw new Error("expected document scrolling at 52rem or narrower");
	const max = owner.scrollHeight - owner.clientHeight;
	owner.scrollTo({ top: max * position, behavior: "instant" });
	await new Promise((resolve) =>
		requestAnimationFrame(() => requestAnimationFrame(resolve)),
	);
	const header = document.querySelector(".thread-head").getBoundingClientRect();
	const dock = document.querySelector(".dock").getBoundingClientRect();
	const prompt = document.querySelector("#prompt").getBoundingClientRect();
	const body = transcript.getBoundingClientRect();
	const top = Math.max(0, header.bottom, body.top);
	const bottom = Math.min(innerHeight, dock.top, body.bottom);
	const clear = bottom - top;
	const reading = {
		position,
		max,
		at: owner.scrollTop,
		clear,
		header: header.height,
		dock: dock.height,
	};
	if (max <= 0 || Math.abs(owner.scrollTop - max * position) > 2)
		throw new Error(`reading position unreachable: ${JSON.stringify(reading)}`);
	if (prompt.height <= 0 || prompt.bottom > innerHeight + 1 || prompt.top < 0)
		throw new Error(`composer obscured: ${JSON.stringify(reading)}`);
	const compact = innerWidth === 320 && innerHeight === 568;
	if (
		clear < 96 ||
		(compact &&
			(clear < innerHeight * 0.6 || header.height > 88 || dock.height > 136))
	)
		throw new Error(`reading budget: ${JSON.stringify(reading)}`);
	if (narrow && position === 0)
		reading.wheel = { x: body.left + body.width / 2, y: top + clear / 2 };
	return reading;
}

function checkLastRow() {
	const rows = document.querySelectorAll("#transcript .transcript-inner > *");
	const last = [...rows].findLast(
		(node) => node.getBoundingClientRect().height > 0,
	);
	if (!last) return "no last transcript row";
	const dock = document.querySelector(".dock").getBoundingClientRect();
	if (last.getBoundingClientRect().bottom > dock.top + 1)
		return "last transcript row covered by dock";
	const top = document
		.querySelector(".thread-head")
		.getBoundingClientRect().bottom;
	for (const control of last.querySelectorAll(
		"button, input, select, textarea, a[href], summary",
	)) {
		if (!control.checkVisibility()) continue;
		const box = control.getBoundingClientRect();
		const y = box.top + box.height / 2;
		if (y < top && last.getBoundingClientRect().top < top) continue;
		const hit = document.elementFromPoint(box.left + box.width / 2, y);
		if (y >= dock.top || !control.contains(hit))
			return `last row control obscured: ${control.outerHTML.slice(0, 90)}`;
	}
	return true;
}

async function openSeed(run) {
	const { tab, indexed } = run;
	if (indexed) await capture(run, "01-start");
	await run.act(tab, "open Threads", run.showThreads);
	if (indexed) await capture(run, "02-threads");
	await run.act(tab, "choose long thread", run.openFirstThread);
	await run.until(tab, "long transcript", run.seeded);
	await capture(run, "03-thread");
	for (const position of [0, 0.5, 1]) {
		const reading = await evaluate(tab, `(${measureReading})(${position})`);
		if (reading.wheel) {
			await tab.send("Input.dispatchMouseEvent", {
				type: "mouseWheel",
				...reading.wheel,
				deltaX: 0,
				deltaY: 100,
			});
			await run.act(
				tab,
				"wheel over transcript",
				() =>
					document.scrollingElement.scrollTop > 0 || "document did not scroll",
			);
		}
		if (position === 1) await run.act(tab, "last transcript row", checkLastRow);
		report(`reading ${run.width}x${run.height} ${JSON.stringify(reading)}`);
	}
}

async function closeDialog(run) {
	await key(run.tab, "Escape", "Escape", 27);
	await run.act(
		run.tab,
		"dismiss dialog",
		() => !document.querySelector("dialog[open]") || "dialog still open",
	);
}

async function commands(run) {
	const { tab } = run;
	await key(tab, "k", "KeyK", 75);
	await run.act(
		tab,
		"palette",
		() =>
			!!document.querySelector(".palette-dialog[open] [role=option]") ||
			"no results",
	);
	await capture(run, "04-palette");
	await closeDialog(run);
	await run.act(tab, "focus Message", run.focusComposer);
	await tab.send("Input.insertText", { text: "/" });
	await run.act(
		tab,
		"slash",
		() =>
			!!document.querySelector(
				'.completion[aria-label="Commands"] [role=option]',
			) || "no commands",
	);
	await capture(run, "05-slash");
	for (const [command, title] of Object.entries(panels)) {
		if (command === "settings") await run.act(tab, title, run.openSettings);
		else {
			await run.act(tab, "focus Message", run.focusComposer);
			await tab.send("Input.insertText", {
				text: command === "model" ? command : `/${command}`,
			});
			await key(tab, "Enter", "Enter", 13);
		}
		await run.act(
			tab,
			title,
			() =>
				!!document.querySelector("dialog[open] .panel-head h2") || "no panel",
		);
		const actual = await evaluate(
			tab,
			'document.querySelector("dialog[open] .panel-head h2").textContent.trim()',
		);
		if (actual !== title)
			throw new Error(`/${command}: expected ${title}, opened ${actual}`);
		const number = { model: "06", settings: "07" }[command] ?? "08";
		await capture(run, `${number}-${command}`);
		await closeDialog(run);
		if (command === "settings" && run.theme.startsWith("soft-")) break;
	}
}

function observeDecisions({ browser, tab }) {
	const pending = new Map();
	const receipts = [];
	browser.listen(({ method, params }) => {
		if (
			method !== "Network.webSocketFrameSent" &&
			method !== "Network.webSocketFrameReceived"
		)
			return;
		if (!tab.sockets.has(params.requestId) || params.response.opcode !== 1)
			return;
		const frame = JSON.parse(params.response.payloadData);
		if (method === "Network.webSocketFrameReceived") {
			if (frame.method === "item/commandExecution/requestApproval")
				pending.set(params.requestId, frame.id);
			return;
		}
		if (!frame.result?.decision) return;
		const expected = pending.get(params.requestId);
		pending.delete(params.requestId);
		if (expected === undefined || expected !== frame.id)
			tab.errors.push(`reply ID ${frame.id}, expected ${expected}`);
		receipts.push(frame.result.decision);
	});
	return receipts;
}

async function turns(run) {
	const { tab } = run;
	const full = !run.theme.startsWith("soft-");
	await run.act(tab, "open Threads", run.showThreads);
	await run.act(tab, "new thread", run.startThread);
	await run.until(tab, "empty thread", run.opened);
	if (full) await capture(run, "12-newthread");
	await run.say(tab, "approve a long command");
	await run.until(tab, "approval", (page) => page.deciding || page.word);
	await capture(run, "09-approval");
	await run.decide(tab, "Decline");
	await run.until(
		tab,
		"declined",
		(page) =>
			(!page.deciding && ["Done", "Declined", "Ready"].includes(page.word)) ||
			page.word,
	);
	await run.act(
		tab,
		"decline evidence",
		() =>
			document.querySelector("#transcript")?.textContent.includes("Declined") ||
			"no declined tool",
	);
	if (run.receipts.length !== 1 || run.receipts.pop() !== "decline")
		throw new Error("expected one decline for the delivered approval");
	if (full) await capture(run, "10-declined");
	await run.say(tab, "take your time");
	await run.act(
		tab,
		"running",
		() =>
			(document
				.querySelector("#transcript")
				?.textContent.includes("Starting.") &&
				[...document.querySelectorAll(".dock button")].some(
					(button) =>
						button.textContent.trim() === "Interrupt" && !button.disabled,
				)) ||
			"no running turn",
	);
	await capture(run, "11-running");
	await run.act(tab, "interrupt", () => {
		const button = [...document.querySelectorAll(".dock button")].find(
			(node) => node.textContent.trim() === "Interrupt",
		);
		if (!button || button.disabled) return "Interrupt unavailable";
		button.click();
		return true;
	});
	await run.until(
		tab,
		"interrupted",
		(page) => page.word === "Stopped" || page.word,
	);
	if (run.width === 320 && run.height === 568 && run.theme === "day")
		await compactHeader(run);
}

function draftIntact() {
	const prompt = document.querySelector("#prompt");
	return (
		(prompt?.value === "abcd" &&
			prompt.selectionStart === 2 &&
			prompt.selectionEnd === 2) || {
			fail: "header action changed the draft or caret",
		}
	);
}

function checkCompactHeader() {
	const header = document.querySelector(".thread-head");
	const threads = header.querySelector(".sidebar-toggle");
	const more = header.querySelector('[popovertarget="thread-actions"]');
	const bounds = header.getBoundingClientRect();
	for (const [label, button] of [
		["Threads", threads],
		["More", more],
	]) {
		if (
			!button?.checkVisibility({
				checkVisibilityCSS: true,
				checkOpacity: true,
			}) ||
			!button.textContent.trim().startsWith(label)
		)
			return { fail: `${label} missing from compact header` };
		const box = button.getBoundingClientRect();
		if (
			box.width < 44 ||
			box.height < 44 ||
			box.left < Math.max(0, bounds.left) ||
			box.right > Math.min(innerWidth, bounds.right) ||
			box.top < Math.max(0, bounds.top) ||
			box.bottom > Math.min(innerHeight, bounds.bottom)
		)
			return {
				fail: `${label} hit area ${JSON.stringify(box)} outside header or below 44px`,
			};
	}
	if (
		threads.getBoundingClientRect().bottom > more.getBoundingClientRect().top ||
		bounds.bottom >
			document.querySelector(".composer").getBoundingClientRect().top
	)
		return { fail: "expected Threads above More above composer" };
	if (
		threads.getAttribute("aria-expanded") !== "false" ||
		document.querySelector("#thread-actions:popover-open") ||
		[
			...document.querySelectorAll(".notice:not(.sr-only), .subagent-dock"),
		].some((node) => node.checkVisibility())
	)
		return {
			fail: "drawer, notices or Agents visible before opening header actions",
		};
	return true;
}

function headerPoint(label) {
	const selector =
		label === "Threads"
			? ".sidebar-toggle"
			: '[popovertarget="thread-actions"]';
	const button = document.querySelector(`.thread-head ${selector}`);
	if (!(button instanceof HTMLButtonElement))
		throw new Error(`${label} button missing`);
	const box = button.getBoundingClientRect();
	const x = box.left + box.width / 2;
	const y = box.top + box.height / 2;
	if (!button.contains(document.elementFromPoint(x, y)))
		throw new Error(`${label} button obscured`);
	return { x, y };
}

async function openHeaderAction(tab, label) {
	const point = await evaluate(
		tab,
		`(${headerPoint})(${JSON.stringify(label)})`,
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

async function compactHeader(run) {
	const { tab } = run;
	await run.say(tab, "spawn a helper");
	await run.until(
		tab,
		"helper done",
		(page) => page.word === "Done" || page.word,
	);
	await run.act(tab, "focus Message", run.focusComposer);
	await tab.send("Input.insertText", { text: "/clear" });
	await key(tab, "Enter", "Enter", 13);
	await run.act(tab, "confirm clear", () => {
		const clear = document.querySelector("dialog[open] button.point");
		if (clear?.textContent.trim() !== "Clear context") return "no confirmation";
		clear.click();
		return true;
	});
	await run.act(
		tab,
		"clear notice",
		() =>
			(!document.querySelector("dialog[open]") &&
				document
					.querySelector(".dock .notices[role=status]")
					?.textContent.includes("Context cleared")) ||
			"no context cleared announcement",
	);
	await run.act(tab, "focus Message", run.focusComposer);
	await tab.send("Input.insertText", { text: "abcd" });
	await key(tab, "ArrowLeft", "ArrowLeft", 37);
	await key(tab, "ArrowLeft", "ArrowLeft", 37);
	await run.act(tab, "initial draft", draftIntact);
	await run.act(tab, "320px header", checkCompactHeader);
	await openHeaderAction(tab, "Threads");
	await run.act(tab, "Threads drawer", () => {
		const drawer = document.querySelector('#sidebar-nav[aria-modal="true"]');
		return (
			(drawer?.checkVisibility() && drawer.contains(document.activeElement)) ||
			"drawer did not take focus"
		);
	});
	await run.act(tab, "Threads draft", draftIntact);
	await key(tab, "Escape", "Escape", 27);
	await run.act(
		tab,
		"Threads closed",
		() =>
			!!document.querySelector('.sidebar-toggle[aria-expanded="false"]') ||
			"drawer still open",
	);
	await openHeaderAction(tab, "More");
	await run.act(tab, "More contents", () => {
		const panel = document.querySelector("#thread-actions:popover-open");
		if (!panel) return "More did not open";
		const notice = [...panel.querySelectorAll(".notice:not(.sr-only)")].find(
			(row) => row.textContent.includes("Context cleared"),
		);
		if (
			!notice?.checkVisibility() ||
			!notice.querySelector("button")?.checkVisibility()
		)
			return "no actionable notice in More";
		const agents = panel.querySelector(".subagent-dock button");
		if (
			!agents?.checkVisibility() ||
			!agents.textContent.trim().startsWith("Agents")
		)
			return "no Agents in More";
		agents.click();
		return true;
	});
	await run.act(
		tab,
		"expanded Agents",
		() =>
			document
				.querySelector("#thread-actions:popover-open .subagent-dock .dock-list")
				?.checkVisibility() || "Agents did not expand inside More",
	);
	await run.act(tab, "More draft", draftIntact);
}

function changeTheme(theme) {
	const select = document.querySelector('[data-setting-row="theme"] select');
	select.value = theme;
	if (select.value !== theme) throw new Error(`missing theme option: ${theme}`);
	select.dispatchEvent(new Event("change", { bubbles: true }));
}

async function selectTheme(run, theme) {
	const { tab } = run;
	await run.act(tab, "theme settings", run.openSettings);
	await evaluate(tab, `(${changeTheme})(${JSON.stringify(theme)})`);
	await run.act(tab, "save theme", () => {
		document.querySelector("dialog[open] button[type=submit]").click();
		return true;
	});
	await run.act(tab, "theme saved", () => {
		const panel = document.querySelector("dialog[open]");
		if (!panel) return true;
		const error = panel.querySelector(".problem")?.textContent.trim();
		return error ? { fail: error } : "settings still open";
	});
	await run.load(tab, run.url);
	await run.act(tab, theme, run.settle);
	const actual = await evaluate(tab, "document.documentElement.dataset.theme");
	if (actual !== theme)
		throw new Error(`theme after reload: ${actual}, expected ${theme}`);
}

async function preferences(run) {
	const { tab } = run;
	const palettes = new Map();
	for (const theme of themes) {
		await selectTheme(run, theme);
		palettes.set(
			theme,
			await evaluate(
				tab,
				'getComputedStyle(document.documentElement).getPropertyValue("--canvas")',
			),
		);
	}
	if (new Set(palettes.values()).size !== 4)
		throw new Error("four distinct palettes required");
	for (const setting of ["auto", "auto-soft"]) {
		await selectTheme(run, setting);
		for (const value of ["dark", "light"]) {
			await tab.send("Emulation.setEmulatedMedia", {
				features: [{ name: "prefers-color-scheme", value }],
			});
			await run.act(tab, setting, run.settle);
			const theme =
				(setting === "auto-soft" ? "soft-" : "") +
				(value === "dark" ? "night" : "day");
			const actual = await evaluate(
				tab,
				'getComputedStyle(document.documentElement).getPropertyValue("--canvas")',
			);
			if (actual !== palettes.get(theme))
				throw new Error(`${setting} did not switch to ${theme}`);
		}
	}
	await tab.send("Emulation.setEmulatedMedia", {
		features: [{ name: "prefers-reduced-transparency", value: "reduce" }],
	});
	await run.act(tab, "reduced transparency", () => {
		const style = getComputedStyle(document.documentElement);
		return (
			(matchMedia("(prefers-reduced-transparency: reduce)").matches &&
				style.getPropertyValue("--chrome-blur").trim() === "0px" &&
				style.getPropertyValue("--chrome-opacity").trim() === "1") ||
			"chrome still translucent"
		);
	});
	if (tab.errors.length)
		throw new Error(`theme preferences: ${tab.errors.join("; ")}`);
	report(
		"ok four palettes, automatic light/dark changes, reduced transparency",
	);
}

async function visit(run, action) {
	const { tab, width, height, theme } = run;
	try {
		await run.emulate(
			tab,
			{ width, height, mobile: width <= 667, touch: width <= 667 },
			false,
		);
		await run.load(tab, run.url);
		const applied = await evaluate(
			tab,
			"document.documentElement.dataset.theme",
		);
		if (applied !== theme) await selectTheme(run, theme);
		await action(run);
		if (tab.errors.length) throw new Error(tab.errors.join("; "));
	} catch (error) {
		throw new Error(
			`${theme} ${width}x${height} ${action.name}: ${error.message}; page errors: ${tab.errors.join("; ")}`,
			{ cause: error },
		);
	}
}

async function browse(run) {
	await openSeed(run);
	await commands(run);
}

export async function replayWorkbench(driver) {
	const frames = [];
	const runs = themes.flatMap((theme) =>
		sizes.map(([width, height]) => ({
			...driver,
			frames,
			theme,
			width,
			height,
			indexed: true,
		})),
	);
	report(
		"Not certified by headless replay: native zoom, real IME, reader speech, Safari, live pinch, physical touch",
	);
	for (const run of runs) await visit(run, browse);
	for (const [width, height] of extraSizes)
		await visit(
			{ ...driver, frames, theme: "day", width, height, indexed: false },
			openSeed,
		);
	await preferences(driver);
	await driver.liveChecks(driver.tab, driver.url);
	const receipts = observeDecisions(driver);
	for (const run of runs) await visit({ ...run, receipts }, turns);
	checkIndex(frames);
	report("ok web-atlas/INDEX.md: 138 names and viewport dimensions");
}
