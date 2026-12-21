import { runMount } from "./browser.mjs";

const collisionBId = "019c00000000beta00shared000737";
const collisionSuffix = collisionBId.slice(-14);
const emptyGroupOrder = ["Thread", "Model", "Review", "Settings", "Threads"];

function check(condition, message) {
	if (!condition) throw new Error(message);
}

const snap = () => {
	const text = (el) => (el?.textContent ?? "").replace(/\s+/g, " ").trim();
	const box = (el) => {
		if (el === null || el === undefined) return null;
		const rect = el.getBoundingClientRect();
		return {
			left: rect.left,
			right: rect.right,
			top: rect.top,
			bottom: rect.bottom,
			width: rect.width,
			height: rect.height,
		};
	};
	const dialog = document.querySelector("dialog.palette-dialog");
	const groups = [...document.querySelectorAll(".palette-group")].map(
		(group) => ({
			label: text(group.querySelector(".palette-group-title")),
			options: [...group.querySelectorAll(".palette-option")].map((option) => {
				const keycap = option.querySelector(".keycap");
				return {
					title: text(option.querySelector(".option-title")),
					text: text(option),
					key: text(keycap),
					keyBox: box(keycap),
					box: box(option),
					selected: option.getAttribute("aria-selected") === "true",
					disabled: option.getAttribute("aria-disabled") === "true",
				};
			}),
		}),
	);
	const status = document.querySelector("[data-fixture-status]");
	const modeButton = document.getElementById("palette-dispatch-mode");
	const runningButton = document.getElementById("palette-running-toggle");
	const active = document.activeElement;
	const animated =
		dialog !== null &&
		typeof dialog.getAnimations === "function" &&
		dialog
			.getAnimations()
			.some(
				(animation) =>
					animation.playState === "running" ||
					animation.playState === "pending",
			);
	return {
		clientWidth: document.documentElement.clientWidth,
		scrollWidth: document.documentElement.scrollWidth,
		innerWidth: window.innerWidth,
		dialogOpen: dialog?.open ?? false,
		dialog:
			dialog === null
				? null
				: {
						modal: dialog.matches(":modal"),
						instant: dialog.classList.contains("instant"),
						opacity: Number(getComputedStyle(dialog).opacity),
						animated,
						box: box(dialog),
					},
		groups,
		activeOption:
			groups.flatMap((group) => group.options).find((o) => o.selected) ?? null,
		marks: [...document.querySelectorAll("mark.palette-match")].map((m) =>
			text(m),
		),
		focusTag: active?.tagName ?? "",
		focusId: active?.id ?? "",
		fixture: {
			lastAction: status?.getAttribute("data-last-action") ?? "",
			actionCount: Number(status?.getAttribute("data-action-count") ?? "0"),
			selectedThread: status?.getAttribute("data-selected-thread") ?? "",
			mode: modeButton?.getAttribute("data-dispatch-mode") ?? "",
			running: runningButton?.getAttribute("data-running") ?? "",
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
		`${label}: timed out, last snapshot ${JSON.stringify(state).slice(0, 400)}`,
	);
}

async function typeText(key, text) {
	for (const char of text) await key(char);
}

function recentsOf(state) {
	const group = state.groups.find((entry) => entry.label === "Recent");
	return group === undefined ? null : group.options.map((o) => o.title);
}

function countTitle(state, title) {
	return state.groups
		.flatMap((group) => group.options)
		.filter((option) => option.title === title).length;
}

function expectAlignedKeys(state, label) {
	const rights = state.groups
		.flatMap((group) => group.options)
		.filter((option) => option.keyBox !== null)
		.map((option) => option.keyBox.right);
	check(
		rights.length >= 2,
		`${label}: only ${rights.length} trailing keys found`,
	);
	const spread = Math.max(...rights) - Math.min(...rights);
	check(
		spread <= 1.5,
		`${label}: trailing keys not aligned, right edges spread ${spread}px in [${rights.join(", ")}]`,
	);
}

await runMount("CommandPalette", async ({ resize, evaluate, key, click }) => {
	const openPalette = async (label) => {
		await click("#palette-opener");
		return until(
			evaluate,
			(state) =>
				state.dialogOpen &&
				state.dialog?.modal === true &&
				state.focusTag === "INPUT",
			`${label}: palette opens`,
		);
	};
	const closeByEscape = async (label) => {
		await key("Escape");
		const state = await until(
			evaluate,
			(after) => !after.dialogOpen,
			`${label}: Escape closes`,
		);
		check(
			state.focusId === "palette-opener",
			`${label}: Escape restored focus to "${state.focusId}" (want palette-opener)`,
		);
	};
	const invokeQuery = async (queryText, title, action, outcome = "closes") => {
		await openPalette(`invoke ${title}`);
		await typeText(key, queryText);
		await until(
			evaluate,
			(state) => state.activeOption?.title === title,
			`invoke ${title}: highlighted first option`,
		);
		const before = (await evaluate(snap)).fixture.actionCount;
		await key("Enter");
		if (outcome === "refused") {
			const state = await until(
				evaluate,
				(after) => after.dialogOpen && after.fixture.actionCount === before + 1,
				`invoke ${title}: refused dispatch`,
			);
			check(
				state.fixture.lastAction === action &&
					state.dialogOpen === true &&
					state.dialog?.modal === true,
				`invoke ${title}: refused dispatch left dialog open=${state.dialogOpen} modal=${state.dialog?.modal} lastAction="${state.fixture.lastAction}" (want open modal, "${action}")`,
			);
			await closeByEscape(`invoke ${title}: refused dispatch`);
			return;
		}
		const state = await until(
			evaluate,
			(after) => !after.dialogOpen && after.fixture.actionCount === before + 1,
			`invoke ${title}: dispatch`,
		);
		check(
			state.fixture.lastAction === action,
			`invoke ${title}: dispatched "${state.fixture.lastAction}" (want "${action}")`,
		);
	};
	const setDispatchMode = async (want) => {
		if ((await evaluate(snap)).fixture.mode === want) return;
		await click("#palette-dispatch-mode");
		await until(
			evaluate,
			(state) => state.fixture.mode === want,
			`dispatch mode ${want}`,
		);
	};
	const expectRecents = async (want, label) => {
		const state = await openPalette(label);
		const got = recentsOf(state);
		check(
			JSON.stringify(got) === JSON.stringify(want),
			`${label}: recents ${JSON.stringify(got)} (want ${JSON.stringify(want)})`,
		);
		return state;
	};

	await resize(1280, 800);
	{
		const label = "initial open at 1280x800";
		const state = await openPalette(label);
		check(
			state.dialog?.instant === true &&
				state.dialog.opacity >= 0.99 &&
				state.dialog.animated === false,
			`${label}: palette is not instant (instant=${state.dialog?.instant}, opacity=${state.dialog?.opacity}, animated=${state.dialog?.animated})`,
		);
		const labels = state.groups.map((group) => group.label);
		check(
			JSON.stringify(labels) === JSON.stringify(emptyGroupOrder),
			`${label}: group order ${JSON.stringify(labels)} (want ${JSON.stringify(emptyGroupOrder)})`,
		);
		for (const group of state.groups) {
			if (group.label === "Threads") continue;
			for (const option of group.options) {
				check(
					option.key !== "",
					`${label}: "${option.title}" in ${group.label} has no trailing key or slash name`,
				);
			}
		}
		expectAlignedKeys(state, label);
		await closeByEscape(label);
	}

	const invocations = [
		["Switch model", "Switch model", "panel:model"],
		["Open settings", "Open settings", "panel:settings"],
		["Search transcript", "Search transcript", "searchTranscript"],
		["Toggle sidebar", "Toggle sidebar", "toggleSidebar"],
		["Toggle changed files", "Toggle changed files", "toggleFilesDrawer"],
		["Exit the web client", "Exit the web client", "exit"],
	];
	for (const [queryText, title, action] of invocations) {
		await invokeQuery(queryText, title, action);
	}
	{
		const want = [
			"Exit the web client",
			"Toggle changed files",
			"Toggle sidebar",
			"Search transcript",
			"Open settings",
		];
		const state = await expectRecents(want, "recents after six accepted");
		const labels = state.groups.map((group) => group.label);
		check(
			labels[0] === "Recent" &&
				JSON.stringify(labels.slice(1)) === JSON.stringify(emptyGroupOrder),
			`recents after six accepted: group order ${JSON.stringify(labels)}`,
		);
		await closeByEscape("recents after six accepted");
	}

	await invokeQuery("Switch model", "Switch model", "panel:model");
	{
		const want = [
			"Switch model",
			"Exit the web client",
			"Toggle changed files",
			"Toggle sidebar",
			"Search transcript",
		];
		const state = await expectRecents(want, "recents after repeat");
		check(
			countTitle(state, "Open settings") === 1,
			`recents after repeat: "Open settings" appears ${countTitle(state, "Open settings")} times (want 1, outside Recent)`,
		);
		expectAlignedKeys(state, "recents after repeat");
		await closeByEscape("recents after repeat");
	}

	await setDispatchMode("refuse");
	await invokeQuery(
		"Open settings",
		"Open settings",
		"panel:settings",
		"refused",
	);
	await invokeQuery(
		"Search transcript",
		"Search transcript",
		"searchTranscript",
		"refused",
	);
	await setDispatchMode("accept");
	{
		const want = [
			"Switch model",
			"Exit the web client",
			"Toggle changed files",
			"Toggle sidebar",
			"Search transcript",
		];
		const state = await expectRecents(
			want,
			"recents after refused new and repeat commands",
		);
		for (const title of ["Open settings", "Search transcript"]) {
			check(
				countTitle(state, title) === 1,
				`recents after refused new and repeat commands: "${title}" appears ${countTitle(state, title)} times (want 1)`,
			);
		}
		await closeByEscape("recents after refused new and repeat commands");
	}

	{
		const label = "query highlight ranking";
		await openPalette(label);
		await typeText(key, "swmo");
		const state = await until(
			evaluate,
			(after) =>
				after.activeOption?.title === "Switch model" &&
				after.marks.join("").toLowerCase() === "swmo",
			`${label}: swmo highlights Switch model`,
		);
		check(
			state.activeOption.title === "Switch model",
			`${label}: active option is "${state.activeOption?.title}"`,
		);
		await closeByEscape(label);
	}

	{
		const label = "precondition while running";
		await click("#palette-running-toggle");
		await until(
			evaluate,
			(state) => state.fixture.running === "true",
			`${label}: running on`,
		);
		await openPalette(label);
		await typeText(key, "Fork thread at a turn");
		const state = await until(
			evaluate,
			(after) => after.activeOption?.title === "Fork thread at a turn",
			`${label}: fork highlighted`,
		);
		check(
			state.activeOption.disabled === true &&
				state.activeOption.text.includes("Needs idle thread"),
			`${label}: active fork reads "${state.activeOption.text}" (want Needs idle thread, disabled)`,
		);
		const before = state.fixture.actionCount;
		await key("Enter");
		const after = await evaluate(snap);
		check(
			after.dialogOpen === true && after.fixture.actionCount === before,
			`${label}: Enter dispatched while blocked (open=${after.dialogOpen}, actions=${after.fixture.actionCount}, want ${before})`,
		);
		await closeByEscape(label);
		await click("#palette-running-toggle");
		await until(
			evaluate,
			(after) => after.fixture.running === "false",
			`${label}: running off`,
		);
	}

	{
		const label = "collision thread selection";
		await openPalette(label);
		await typeText(key, "Beta preview unique");
		const highlighted = await until(
			evaluate,
			(state) =>
				state.activeOption?.title === `Parser cleanup #${collisionSuffix}` &&
				state.activeOption.text.includes("Waiting"),
			`${label}: beta thread highlighted`,
		);
		check(
			countTitle(highlighted, `Parser cleanup #${collisionSuffix}`) === 1,
			`${label}: "Parser cleanup #${collisionSuffix}" appears ${countTitle(highlighted, `Parser cleanup #${collisionSuffix}`)} times (want 1)`,
		);
		await key("Enter");
		const state = await until(
			evaluate,
			(after) => !after.dialogOpen && after.fixture.selectedThread !== "",
			`${label}: thread selected`,
		);
		check(
			state.fixture.selectedThread === collisionBId,
			`${label}: selected "${state.fixture.selectedThread}" (want ${collisionBId})`,
		);
	}

	for (const [width, height] of [
		[320, 568],
		[375, 812],
		[768, 1024],
		[1280, 800],
	]) {
		const label = `geometry at ${width}x${height}`;
		await resize(width, height);
		const state = await openPalette(label);
		const box = state.dialog?.box ?? null;
		check(
			box !== null &&
				box.left >= -0.5 &&
				box.top >= -0.5 &&
				box.right <= width + 0.5 &&
				box.bottom <= height + 0.5,
			`${label}: dialog box ${JSON.stringify(box)} escapes ${width}x${height}`,
		);
		check(
			state.scrollWidth <= state.clientWidth + 1,
			`${label}: sideways overflow scrollWidth ${state.scrollWidth} > clientWidth ${state.clientWidth}`,
		);
		if (width <= 375) {
			const rightInset = state.innerWidth - box.right;
			check(
				Math.abs(box.left - 16) <= 1.5 && Math.abs(rightInset - 16) <= 1.5,
				`${label}: side insets left ${box.left}px right ${rightInset}px (want 16px each)`,
			);
		}
		for (const group of state.groups) {
			for (const option of group.options) {
				check(
					option.box !== null &&
						option.box.left >= box.left - 1 &&
						option.box.right <= box.right + 1,
					`${label}: option "${option.title}" in ${group.label} escapes dialog horizontally`,
				);
			}
		}
		expectAlignedKeys(state, label);
		await closeByEscape(label);
	}

	process.stdout.write(
		"CommandPalette mount: OK groups, recents (accepted/repeat/refused), ranking, precondition, collision thread, geometry 320x568 375x812 768x1024 1280x800\n",
	);
});
