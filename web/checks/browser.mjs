import { Buffer } from "node:buffer";
import { spawn } from "node:child_process";
import { accessSync, constants } from "node:fs";
import { delimiter, isAbsolute, join } from "node:path";
import process from "node:process";

const replyLimit = 30_000;
const browserNames = [
	"google-chrome-stable",
	"google-chrome",
	"chromium",
	"chromium-browser",
	"chrome-headless-shell",
];
const browserFlags = [
	"--headless",
	"--remote-debugging-pipe",
	"--no-first-run",
	"--no-default-browser-check",
	"--disable-background-networking",
	"--disable-component-update",
	"--disable-extensions",
	"--disable-sync",
];

function executable(path) {
	try {
		accessSync(path, constants.X_OK);
		return true;
	} catch {
		return false;
	}
}

export function findBrowser() {
	const chosen = process.env.CHROME_PATH ?? "";
	if (chosen !== "") {
		if (isAbsolute(chosen) && executable(chosen)) return chosen;
		throw new Error("CHROME_PATH must name an executable by absolute path");
	}
	const dirs = (process.env.PATH ?? "").split(delimiter).filter(isAbsolute);
	for (const name of browserNames) {
		const found = dirs.map((dir) => join(dir, name)).find(executable);
		if (found !== undefined) return found;
	}
	throw new Error("no Chrome or Chromium on PATH; set CHROME_PATH");
}

export function launch(path, profile) {
	const args = [...browserFlags, `--user-data-dir=${profile}`];
	const child = spawn(path, args, {
		stdio: ["ignore", "ignore", "pipe", "pipe", "pipe"],
	});
	const pending = new Map();
	const listeners = new Set();
	const exit = Promise.withResolvers();
	let failure = null;
	let partial = [];
	let stderr = "";
	let next = 0;
	const stop = (error) => {
		failure ??= error;
		for (const call of pending.values()) {
			clearTimeout(call.timer);
			call.reject(failure);
		}
		pending.clear();
	};
	const deliver = (message) => {
		if (message.id === undefined) {
			for (const listener of listeners) listener(message);
			return;
		}
		const call = pending.get(message.id);
		if (call === undefined) return;
		pending.delete(message.id);
		clearTimeout(call.timer);
		if (message.error === undefined) {
			call.resolve(message.result);
			return;
		}
		const reason = `${call.method}: ${message.error.message}`;
		call.reject(Object.assign(new Error(reason), { protocol: true }));
	};
	child.stderr.setEncoding("utf8");
	child.stderr.on("data", (text) => {
		stderr = `${stderr}${text}`.slice(-4096);
	});
	child.stdio[3].on("error", stop);
	child.stdio[4].on("error", stop);
	child.stdio[4].on("data", (chunk) => {
		let rest = chunk;
		for (let end = rest.indexOf(0); end !== -1; end = rest.indexOf(0)) {
			partial.push(rest.subarray(0, end));
			deliver(JSON.parse(Buffer.concat(partial).toString("utf8")));
			partial = [];
			rest = rest.subarray(end + 1);
		}
		if (rest.length > 0) partial.push(rest);
	});
	child.on("error", (error) => {
		stop(error);
		exit.resolve();
	});
	child.on("exit", (code, signal) => {
		stop(new Error(`browser exited with ${signal ?? code}\n${stderr}`));
		exit.resolve();
	});
	const send = (method, params, sessionId) => {
		if (failure !== null) return Promise.reject(failure);
		const id = ++next;
		const { promise, resolve, reject } = Promise.withResolvers();
		const timer = setTimeout(() => {
			pending.delete(id);
			reject(new Error(`${method}: no reply within ${replyLimit} ms`));
		}, replyLimit);
		pending.set(id, { method, resolve, reject, timer });
		const message = JSON.stringify({ id, method, params, sessionId });
		child.stdio[3].write(`${message}\0`);
		return promise;
	};
	const close = async () => {
		if (child.exitCode === null && child.signalCode === null) {
			const timer = setTimeout(() => child.kill("SIGKILL"), replyLimit);
			child.kill("SIGTERM");
			await exit.promise;
			clearTimeout(timer);
		}
		child.stdio[3].destroy();
		child.stdio[4].destroy();
		child.stderr.destroy();
	};
	return { send, close, listen: (listener) => listeners.add(listener) };
}

async function attachTab(browser, log) {
	const { targetId } = await browser.send("Target.createTarget", {
		url: "about:blank",
		newWindow: true,
	});
	const { sessionId } = await browser.send("Target.attachToTarget", {
		targetId,
		flatten: true,
	});
	const errors = [];
	const sockets = new Set();
	let dialogSeen = false;
	const send = (method, params) => browser.send(method, params, sessionId);
	browser.listen(({ method, params, sessionId: from }) => {
		if (from !== sessionId) return;
		if (method === "Page.javascriptDialogOpening") {
			dialogSeen = true;
			send("Page.handleJavaScriptDialog", { accept: true }).catch(() => {});
		}
		if (method === "Network.webSocketCreated") sockets.add(params.requestId);
		if (method === "Network.webSocketClosed") sockets.delete(params.requestId);
		if (method === "Runtime.exceptionThrown") {
			const details = params.exceptionDetails;
			errors.push(details.exception?.description ?? details.text);
		}
		if (method === "Runtime.consoleAPICalled" && params.type === "error") {
			const words = params.args.map((arg) => arg.value ?? arg.description);
			errors.push(`console.error ${words.join(" ")}`);
		}
		if (method === "Log.entryAdded" && params.entry.level === "error") {
			errors.push(params.entry.text);
		}
	});
	await send("Runtime.enable");
	if (log) {
		await send("Log.enable");
		await send("Page.enable");
	} else {
		await send("Network.enable");
		await send("Page.enable");
	}
	await send("Emulation.setFocusEmulationEnabled", { enabled: true });
	return {
		send,
		errors,
		sockets,
		targetId,
		activate: () => browser.send("Target.activateTarget", { targetId }),
		get dialogSeen() {
			return dialogSeen;
		},
	};
}

export async function openTab(browser) {
	return attachTab(browser, false);
}

export async function openMountTab(browser) {
	return attachTab(browser, true);
}

export async function evaluate(tab, expression) {
	const reply = await tab.send("Runtime.evaluate", {
		expression,
		awaitPromise: true,
		returnByValue: true,
	});
	const details = reply.exceptionDetails;
	if (details !== undefined) {
		throw new Error(details.exception?.description ?? details.text);
	}
	return reply.result.value;
}
