import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { createServer } from "vite";
import { evaluate, findBrowser, launch, openMountTab } from "../browser.mjs";
import { mountConfig } from "./vite.mjs";

const readyLimit = 30_000;
const pollEvery = 100;
const settleExpression = `(async () => {
	await document.fonts.ready;
	await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
	return true;
})()`;
const keyCodes = {
	Enter: 13,
	Escape: 27,
	Tab: 9,
	Backspace: 8,
	Delete: 46,
	ArrowUp: 38,
	ArrowDown: 40,
	ArrowLeft: 37,
	ArrowRight: 39,
	Home: 36,
	End: 35,
	PageUp: 33,
	PageDown: 34,
	" ": 32,
};

function pageErrors(tab, name) {
	return tab.errors.length > 0
		? new Error(`mount ${name}: page errors: ${tab.errors.join("; ")}`)
		: null;
}

function isContextDestroyed(error) {
	const message = String(error?.message ?? error ?? "");
	return /execution context (was |is )?(destroyed|gone)|cannot find.*context|inspected target navigated/i.test(
		message,
	);
}

async function waitReady(tab, name) {
	const deadline = Date.now() + readyLimit;
	let lastContextError = null;
	for (;;) {
		const promptError = pageErrors(tab, name);
		if (promptError !== null) throw promptError;
		let ready = false;
		try {
			ready = await evaluate(
				tab,
				`document.querySelector("[data-mount-ready]") !== null`,
			);
		} catch (error) {
			if (!isContextDestroyed(error)) throw error;
			lastContextError = error;
		}
		if (ready) {
			const readyError = pageErrors(tab, name);
			if (readyError !== null) throw readyError;
			return;
		}
		if (Date.now() > deadline) {
			const detail =
				lastContextError === null
					? ""
					: `: ${String(lastContextError?.message ?? lastContextError)}`;
			throw new Error(
				`mount ${name}: no [data-mount-ready] within ${readyLimit} ms${detail}`,
			);
		}
		await sleep(pollEvery);
	}
}

function mountApi(tab) {
	const settle = async () => {
		await evaluate(tab, settleExpression);
	};
	const resize = async (width, height) => {
		if (
			!Number.isInteger(width) ||
			!Number.isInteger(height) ||
			width < 1 ||
			height < 1
		) {
			throw new Error("resize: width and height must be positive integers");
		}
		await tab.send("Emulation.setDeviceMetricsOverride", {
			width,
			height,
			deviceScaleFactor: 1,
			mobile: false,
		});
		await settle();
	};
	const evaluateArg = async (fn, ...args) => {
		if (typeof fn !== "function")
			throw new Error("evaluate: fn must be a function");
		const encoded = args.map((arg) => {
			const json = JSON.stringify(arg);
			if (json === undefined)
				throw new Error("evaluate: argument is not JSON-serializable");
			return json;
		});
		return evaluate(tab, `(${fn.toString()})(...[${encoded.join(",")}])`);
	};
	const dispatchKey = async (name, modifiers, raw) => {
		if (typeof name !== "string" || name === "") {
			throw new Error("key: name must be a non-empty string");
		}
		if (!Number.isInteger(modifiers) || modifiers < 0 || modifiers > 15) {
			throw new Error(
				"key: modifiers must be an integer in 0..15 (1 Alt, 2 Ctrl, 4 Meta, 8 Shift)",
			);
		}
		const isSingleLetter = /^[a-zA-Z]$/.test(name);
		const isSingleDigit = /^[0-9]$/.test(name);
		const windowsVirtualKeyCode =
			keyCodes[name] ??
			(isSingleLetter || isSingleDigit ? name.toUpperCase().charCodeAt(0) : 0);
		const code =
			name === " "
				? "Space"
				: Object.hasOwn(keyCodes, name)
					? name
					: isSingleLetter
						? `Key${name.toUpperCase()}`
						: isSingleDigit
							? `Digit${name}`
							: "";
		const text = name === "Enter" ? "\r" : name.length === 1 ? name : "";
		const base = {
			key: name,
			modifiers,
			windowsVirtualKeyCode,
			...(code ? { code } : {}),
		};
		await tab.send("Input.dispatchKeyEvent", {
			...base,
			type: raw ? "rawKeyDown" : "keyDown",
			...(text && !raw && !(modifiers & 7)
				? { text, unmodifiedText: text }
				: {}),
		});
		await tab.send("Input.dispatchKeyEvent", { ...base, type: "keyUp" });
	};
	const key = async (name, modifiers = 0) =>
		dispatchKey(name, modifiers, false);
	const rawKey = async (name, modifiers = 0) =>
		dispatchKey(name, modifiers, true);
	const imeSetComposition = async (text, replacementStart, replacementEnd) => {
		if (typeof text !== "string") {
			throw new Error("imeSetComposition: text must be a string");
		}
		const cancel =
			replacementStart === undefined && replacementEnd === undefined;
		if (cancel) {
			if (text !== "") {
				throw new Error(
					"imeSetComposition: replacement range may be omitted only to cancel with empty text",
				);
			}
		} else if (
			!Number.isInteger(replacementStart) ||
			!Number.isInteger(replacementEnd) ||
			replacementStart < 0 ||
			replacementEnd < replacementStart
		) {
			throw new Error(
				"imeSetComposition: replacementStart and replacementEnd must be integers with 0 <= replacementStart <= replacementEnd",
			);
		}
		await tab.send("Input.imeSetComposition", {
			text,
			selectionStart: text.length,
			selectionEnd: text.length,
			...(cancel ? {} : { replacementStart, replacementEnd }),
		});
	};
	const editCommand = async (command) => {
		if (command !== "Copy" && command !== "Paste") {
			throw new Error('editCommand: command must be "Copy" or "Paste"');
		}
		const isCopy = command === "Copy";
		const base = {
			key: isCopy ? "c" : "v",
			code: isCopy ? "KeyC" : "KeyV",
			windowsVirtualKeyCode: isCopy ? 67 : 86,
			modifiers: 2,
		};
		await tab.send("Input.dispatchKeyEvent", {
			...base,
			type: "keyDown",
			commands: [command],
		});
		await tab.send("Input.dispatchKeyEvent", { ...base, type: "keyUp" });
	};
	const dispatchPointer = async (type, x, y) => {
		if (!Number.isFinite(x) || !Number.isFinite(y)) {
			throw new Error("pointer: x and y must be finite numbers");
		}
		await tab.send("Input.dispatchMouseEvent", {
			type,
			x,
			y,
			button: "left",
			clickCount: 1,
		});
	};
	const mouseDown = async (x, y) => dispatchPointer("mousePressed", x, y);
	const mouseUp = async (x, y) => dispatchPointer("mouseReleased", x, y);
	let touchEnabled = false;
	const enableTouch = async () => {
		if (touchEnabled) return;
		await tab.send("Emulation.setTouchEmulationEnabled", {
			enabled: true,
			maxTouchPoints: 1,
		});
		touchEnabled = true;
	};
	const dispatchTouch = async (type, x, y) => {
		if (!Number.isFinite(x) || !Number.isFinite(y)) {
			throw new Error("touch: x and y must be finite numbers");
		}
		await enableTouch();
		await tab.send("Input.dispatchTouchEvent", {
			type,
			touchPoints: type === "touchEnd" ? [] : [{ x, y, id: 0 }],
		});
	};
	const touchStart = async (x, y) => dispatchTouch("touchStart", x, y);
	const touchMove = async (x, y) => dispatchTouch("touchMove", x, y);
	const touchEnd = async (x, y) => dispatchTouch("touchEnd", x, y);
	const click = async (selector) => {
		if (typeof selector !== "string" || selector === "") {
			throw new Error("click: selector must be a non-empty string");
		}
		const point = await evaluate(
			tab,
			`(() => {
				const candidates = document.querySelectorAll(${JSON.stringify(selector)});
				for (const candidate of candidates) {
					candidate.scrollIntoView({ block: "nearest", inline: "nearest" });
					if (!candidate.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) continue;
					const rect = candidate.getBoundingClientRect();
					if (rect.width === 0 || rect.height === 0) continue;
					const x = rect.left + rect.width / 2;
					const y = rect.top + rect.height / 2;
					const hit = document.elementFromPoint(x, y);
					if (hit === null || (hit !== candidate && !candidate.contains(hit))) continue;
					return { x, y };
				}
				return null;
			})()`,
		);
		if (point === null)
			throw new Error(`click: no visible element for ${selector}`);
		await dispatchPointer("mousePressed", point.x, point.y);
		await dispatchPointer("mouseReleased", point.x, point.y);
	};
	return {
		resize,
		evaluate: evaluateArg,
		key,
		rawKey,
		imeSetComposition,
		editCommand,
		mouseDown,
		mouseUp,
		touchStart,
		touchMove,
		touchEnd,
		click,
	};
}

export async function runMount(name, fn) {
	if (typeof name !== "string" || !/^[A-Za-z0-9_-]+$/.test(name)) {
		throw new Error(`runMount: invalid mount name ${String(name)}`);
	}
	if (typeof fn !== "function")
		throw new Error("runMount: fn must be a function");
	const resources = new AsyncDisposableStack();
	let failed = false;
	let primaryError;
	let result;
	try {
		const cache = await mkdtemp(join(tmpdir(), "dalgona-mount-cache-"));
		resources.defer(async () => {
			await rm(cache, { recursive: true, force: true, maxRetries: 3 });
		});
		const server = await createServer(mountConfig(cache));
		resources.defer(async () => {
			await server.close();
		});
		await server.listen(0);
		const address = server.httpServer?.address();
		if (address === null || typeof address !== "object") {
			throw new Error("runMount: vite server has no TCP address");
		}
		const profile = await mkdtemp(join(tmpdir(), "dalgona-mount-"));
		resources.defer(async () => {
			await rm(profile, { recursive: true, force: true, maxRetries: 3 });
		});
		const browser = launch(findBrowser(), profile);
		resources.defer(async () => {
			await browser.close();
		});
		const tab = await openMountTab(browser);
		await tab.send("Emulation.setDeviceMetricsOverride", {
			width: 1280,
			height: 800,
			deviceScaleFactor: 1,
			mobile: false,
		});
		const url = `http://127.0.0.1:${address.port}/checks/mounts/${name}.html`;
		const { errorText } = await tab.send("Page.navigate", { url });
		if (errorText !== undefined)
			throw new Error(`navigate ${url}: ${errorText}`);
		await waitReady(tab, name);
		await evaluate(tab, settleExpression);
		result = await fn(mountApi(tab));
		const failedPage = pageErrors(tab, name);
		if (failedPage !== null) throw failedPage;
	} catch (error) {
		failed = true;
		primaryError = error;
	}
	let cleanupFailed = false;
	let cleanupError;
	try {
		await resources.disposeAsync();
	} catch (error) {
		cleanupFailed = true;
		cleanupError = error;
	}
	if (failed && cleanupFailed) {
		throw new AggregateError(
			[primaryError, cleanupError],
			`mount ${name}: ${primaryError instanceof Error ? primaryError.message : String(primaryError)}; cleanup failed: ${cleanupError instanceof Error ? cleanupError.message : String(cleanupError)}`,
		);
	} else if (failed) {
		throw primaryError;
	} else if (cleanupFailed) {
		throw cleanupError;
	} else {
		return result;
	}
}
