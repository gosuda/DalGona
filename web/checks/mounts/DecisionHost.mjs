import { runMount } from "./browser.mjs";

const actionLabels = [
	"Accept",
	"Accept for thread",
	"Decline",
	"Cancel and interrupt",
];
const sizes = [
	[320, 568],
	[375, 812],
	[667, 375],
	[768, 1024],
	[1280, 800],
];

function check(condition, message) {
	if (!condition) throw new Error(message);
}

const snapshot = (mode, target) => {
	const textOf = (el) => (el?.textContent ?? "").replace(/\s+/g, " ").trim();
	const visible = (el) => {
		const rect = el.getBoundingClientRect();
		return (
			rect.width > 0 &&
			rect.height > 0 &&
			el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })
		);
	};
	const root = document.querySelector(".decision-host");
	const heading =
		[...(root?.querySelectorAll("h2") ?? [])].find((el) =>
			textOf(el).includes("Run this command?"),
		) ?? null;
	const allButtons = [...(root?.querySelectorAll("button") ?? [])].filter(
		visible,
	);
	const labels = [
		"Accept",
		"Accept for thread",
		"Decline",
		"Cancel and interrupt",
	];
	const actionEls = allButtons.filter((el) => {
		const text = textOf(el);
		return labels.some(
			(label) => text === label || text.startsWith(`${label} `),
		);
	});
	const ownerEls = (scope) =>
		scope === null
			? []
			: [scope, ...scope.querySelectorAll("*")].filter((el) => {
					const style = getComputedStyle(el);
					return (
						(style.overflowY === "auto" || style.overflowY === "scroll") &&
						el.scrollHeight > el.clientHeight + 1
					);
				});
	if (mode === 1) {
		for (const owner of ownerEls(root)) owner.scrollTop = owner.scrollHeight;
	} else if (mode === 3) {
		const targetEl = actionEls.find((el) => {
			const text = textOf(el);
			return target !== null && text === target;
		});
		targetEl?.scrollIntoView({ block: "nearest", inline: "nearest" });
	} else if (mode === 0) {
		for (const owner of ownerEls(root)) owner.scrollTop = 0;
	}
	const rangeRects = (needle) => {
		if (root === null) return [];
		const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
		let node = walker.nextNode();
		while (node !== null) {
			const text = node.nodeValue ?? "";
			const index = text.indexOf(needle);
			if (index !== -1) {
				const range = document.createRange();
				range.setStart(node, index);
				range.setEnd(node, index + needle.length);
				return [...range.getClientRects()]
					.filter((rect) => rect.width > 0)
					.map((rect) => ({
						left: rect.left,
						top: rect.top,
						right: rect.right,
						bottom: rect.bottom,
					}));
			}
			node = walker.nextNode();
		}
		return [];
	};
	const rectOf = (el) => {
		if (el === null || el === undefined) return null;
		const rect = el.getBoundingClientRect();
		return {
			left: rect.left,
			top: rect.top,
			right: rect.right,
			bottom: rect.bottom,
			width: rect.width,
			height: rect.height,
		};
	};
	const ownerEl =
		ownerEls(root)[0] ?? root?.querySelector(".request-card") ?? null;
	const ownerRect = rectOf(ownerEl);
	const evidencePre =
		[...(root?.querySelectorAll("pre") ?? [])].find((el) =>
			textOf(el).includes("LASTCHILDLINE"),
		) ?? null;
	const evidenceRects = (() => {
		if (evidencePre === null) return [];
		const range = document.createRange();
		range.selectNodeContents(evidencePre);
		return [...range.getClientRects()]
			.filter((rect) => rect.width > 0 && rect.height > 0)
			.map((rect) => ({
				left: rect.left,
				top: rect.top,
				right: rect.right,
				bottom: rect.bottom,
				width: rect.width,
				height: rect.height,
			}));
	})();
	const rootText = root === null ? "" : textOf(root);
	const fixture = document.querySelector("main.fixture");
	return {
		innerWidth: window.innerWidth,
		innerHeight: window.innerHeight,
		clientWidth: document.documentElement.clientWidth,
		scrollWidth: document.documentElement.scrollWidth,
		hostOpen: root !== null,
		heading: textOf(heading),
		sectionHeading: textOf(root?.querySelector("h2") ?? null),
		focusIsHeading: document.activeElement === heading,
		hostText: rootText.slice(0, 4000),
		hasBTitle: rootText.includes("Child parser thread"),
		hasParentLine: rootText.includes("PARENTLINE1"),
		warning: /survive/i.test(rootText) && /restart/i.test(rootText),
		stale: rootText.includes("Already resolved"),
		owners: ownerEls(root).length,
		ownerRect,
		evidenceRects,
		lateAddedRects: rangeRects("LATEPATCHLINE"),
		lateRemovedRects: rangeRects("LATEFILEOLD"),
		expandText:
			allButtons
				.map((el) => textOf(el))
				.find((text) => /lines/i.test(text) && text.includes("40")) ?? "",
		firstRects: rangeRects("child-line-01"),
		lastRects: rangeRects("LASTCHILDLINE"),
		actions: actionEls.map((el) => {
			const rect = el.getBoundingClientRect();
			const centerX = rect.left + rect.width / 2;
			const centerY = rect.top + rect.height / 2;
			const hit = document.elementFromPoint(centerX, centerY);
			return {
				text: textOf(el),
				disabled: el.disabled,
				left: rect.left,
				top: rect.top,
				right: rect.right,
				bottom: rect.bottom,
				width: rect.width,
				height: rect.height,
				hit: hit === el || el.contains(hit),
			};
		}),
		pending: fixture?.getAttribute("data-pending") ?? "",
		held: fixture?.getAttribute("data-held") ?? "",
		pressBefore: rootText.includes(
			"This press started before the decision became available",
		),
		alertText: textOf(root?.querySelector('[role="alert"]') ?? null),
		backs: fixture?.getAttribute("data-backs") ?? "",
		dispatched: fixture?.getAttribute("data-dispatched") ?? "",
		activeThread: fixture?.getAttribute("data-active-thread") ?? "",
		responses: (globalThis.__decisionResponses ?? []).map(([id, result]) => [
			String(id),
			result,
		]),
	};
};

const inView = (rect, snap) =>
	rect.left >= -0.5 &&
	rect.top >= -0.5 &&
	rect.right <= snap.clientWidth + 0.5 &&
	rect.bottom <= snap.innerHeight + 0.5;

const within = (rect, box) =>
	box !== null &&
	box !== undefined &&
	rect.left >= box.left - 0.5 &&
	rect.top >= box.top - 0.5 &&
	rect.right <= box.right + 0.5 &&
	rect.bottom <= box.bottom + 0.5;

const clipTo = (rect, box) => {
	if (box === null || box === undefined) return { ...rect };
	const left = Math.max(rect.left, box.left);
	const top = Math.max(rect.top, box.top);
	const right = Math.min(rect.right, box.right);
	const bottom = Math.min(rect.bottom, box.bottom);
	if (right <= left || bottom <= top) return null;
	return {
		left,
		top,
		right,
		bottom,
		width: right - left,
		height: bottom - top,
	};
};

const overlaps = (a, b) =>
	Math.min(a.right, b.right) - Math.max(a.left, b.left) > 1 &&
	Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 1;

function checkEvidenceClear(state, at, label) {
	const viewport = {
		left: 0,
		top: 0,
		right: state.clientWidth,
		bottom: state.innerHeight,
		width: state.clientWidth,
		height: state.innerHeight,
	};
	const actions = state.actions.filter((action) => {
		if (
			label !== undefined &&
			label !== null &&
			label !== "" &&
			action.text !== label
		) {
			return false;
		}
		return (
			action.width > 0 && action.height > 0 && clipTo(action, viewport) !== null
		);
	});
	for (const evidenceRect of state.evidenceRects ?? []) {
		let clipped = clipTo(evidenceRect, state.ownerRect);
		if (clipped === null) continue;
		clipped = clipTo(clipped, viewport);
		if (clipped === null || !within(clipped, viewport)) continue;
		for (const action of actions) {
			check(
				!overlaps(clipped, action),
				`${at}: evidence text overlaps action "${action.text}"`,
			);
		}
	}
}

const until = async (snap, ready, label) => {
	let state = null;
	for (let attempt = 0; attempt < 240; attempt++) {
		state = await snap();
		if (ready(state)) return state;
		await new Promise((resolve) => setTimeout(resolve, 25));
	}
	throw new Error(`${label}: timed out ${JSON.stringify(state).slice(0, 600)}`);
};

const acceptOf = (state, at) => {
	const accept = state.actions.find((action) => action.text === "Accept");
	check(accept !== undefined, `${at}: Accept missing`);
	return accept;
};

const centerOf = (rect) => ({
	x: (rect.left + rect.right) / 2,
	y: (rect.top + rect.bottom) / 2,
});

const coversPoint = (point, rect) =>
	point.x >= rect.left &&
	point.x <= rect.right &&
	point.y >= rect.top &&
	point.y <= rect.bottom;

const checkHit = async (evaluate, point, disabled, at) => {
	const hit = await evaluate(
		(x, y) => {
			const el = document.elementFromPoint(x, y);
			if (el === null) return null;
			return {
				text: (el.textContent ?? "").replace(/\s+/g, " ").trim(),
				disabled: el.disabled === true,
			};
		},
		point.x,
		point.y,
	);
	check(
		hit !== null && hit.text === "Accept" && hit.disabled === disabled,
		`${at} ${JSON.stringify(hit)}`,
	);
};

await runMount(
	"DecisionHost",
	async ({ evaluate, key, mouseDown, mouseUp, click }) => {
		const snap = () => evaluate(snapshot, 2, null);

		let state = await snap();
		check(
			state.held === "true" && !state.hostOpen,
			`held press: initial held="${state.held}" hostOpen=${state.hostOpen}`,
		);
		await click("#open-b");
		state = await until(
			snap,
			(next) => next.hostOpen && next.held === "true",
			"held press: opens held",
		);
		const heldAccept = acceptOf(state, "held press: Accept before capture");
		check(
			heldAccept.disabled === true,
			`held press: Accept before capture ${JSON.stringify(heldAccept)}`,
		);
		check(
			state.hostText.includes("Waiting for the decision to become available."),
			"held press: waiting text missing",
		);
		check(
			state.pending.includes("req-b-first") &&
				state.responses.length === 0 &&
				state.dispatched === "",
			"held press: dispatched while held",
		);
		const point = centerOf(heldAccept);
		check(inView(heldAccept, state), "held press: Accept location not in view");
		await mouseDown(point.x, point.y);
		await key("h");
		state = await until(
			snap,
			(next) =>
				next.held === "false" &&
				next.actions.some(
					(action) => action.text === "Accept" && !action.disabled,
				),
			"held press: capture while down",
		);
		const loaded = acceptOf(state, "held press: Accept gone after capture");
		check(
			coversPoint(point, loaded),
			`held press: point (${point.x},${point.y}) left Accept ${JSON.stringify(loaded)}`,
		);
		await checkHit(evaluate, point, false, "held press: hit at point");
		check(
			state.heading === "Run this command?" &&
				state.hasBTitle &&
				!state.hasParentLine &&
				state.firstRects.length > 0,
			"held press: loaded offer is not B",
		);
		check(
			state.pending.includes("req-b-first") &&
				state.responses.length === 0 &&
				state.dispatched === "" &&
				!state.hostText.includes(
					"Waiting for the decision to become available.",
				),
			"held press: capture dispatched or still waiting",
		);
		await mouseUp(point.x, point.y);
		state = await until(
			snap,
			(next) => next.pressBefore || next.responses.length > 0,
			"held press: release settles",
		);
		check(
			state.responses.length === 0 &&
				state.dispatched === "" &&
				state.pending.includes("req-b-first") &&
				state.pending.includes("req-a-first"),
			`held press: release authorized ${JSON.stringify(state.responses)} dispatched="${state.dispatched}" pending="${state.pending}"`,
		);
		check(state.pressBefore, "held press: bound press evidence missing");
		check(state.backs === "0", `held press: backs="${state.backs}"`);
		const fresh = acceptOf(state, "held press: fresh Accept unavailable");
		check(fresh.disabled === false, "held press: fresh Accept unavailable");
		const freshPoint = centerOf(fresh);
		await mouseDown(freshPoint.x, freshPoint.y);
		await mouseUp(freshPoint.x, freshPoint.y);
		state = await until(
			snap,
			(next) => next.responses.length === 1,
			"held press: fresh dispatch",
		);
		check(
			state.responses[0][0] === "req-b-first" &&
				state.responses[0][1]?.decision === "accept",
			`held press: fresh response ${JSON.stringify(state.responses[0])}`,
		);
		check(
			state.dispatched.includes("req-b-first") &&
				!state.pending.includes("req-b-first") &&
				state.pending.includes("req-a-first"),
			`held press: fresh dispatched="${state.dispatched}" pending="${state.pending}"`,
		);
	},
);

await runMount("DecisionHost", async ({ click, evaluate, key }) => {
	const sendEscape = (composing) =>
		evaluate((isComposing) => {
			const target = [...document.querySelectorAll("h2")].find((el) =>
				(el.textContent ?? "").includes("Run this command?"),
			);
			if (target === undefined) {
				throw new Error("Missing Escape target");
			}
			target.focus();
			for (const type of ["keydown", "keyup"]) {
				target.dispatchEvent(
					new KeyboardEvent(type, {
						key: "Escape",
						isComposing,
						bubbles: true,
						cancelable: true,
					}),
				);
			}
			return document.activeElement === target;
		}, composing);
	await key("h");
	await click("#open-b");
	check(await sendEscape(true), "IME: Escape target must have focus");
	const before = await evaluate(snapshot, 0, null);
	check(
		before.hostOpen && before.responses.length === 0,
		"IME: composing Escape dispatched or closed the host",
	);
	await sendEscape(false);
	const after = await evaluate(snapshot, 0, null);
	check(
		after.responses.length === 1 &&
			after.responses[0][0] === "req-b-first" &&
			after.responses[0][1].decision === "cancel",
		"IME control: plain Escape did not cancel B",
	);
});

await runMount("DecisionHost", async ({ resize, evaluate, key, click }) => {
	const snap = (mode = 2, target = null) => evaluate(snapshot, mode, target);
	async function until(ready, label) {
		let state = null;
		for (let attempt = 0; attempt < 120; attempt++) {
			state = await snap();
			if (ready(state)) return state;
			await new Promise((resolve) => setTimeout(resolve, 25));
		}
		throw new Error(
			`${label}: timed out, last snapshot ${JSON.stringify(state).slice(0, 600)}`,
		);
	}
	const clickByText = async (needle, label, match = "starts") => {
		const path = await evaluate(
			(target, how) => {
				const visible = (el) =>
					el.getBoundingClientRect().width > 0 &&
					el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true });
				const found = [...document.querySelectorAll("button")].find((el) => {
					if (!visible(el)) return false;
					const text = (el.textContent ?? "").replace(/\s+/g, " ").trim();
					return how === "starts"
						? text.startsWith(target)
						: text.includes(target);
				});
				if (found === undefined) return null;
				const parts = [];
				for (
					let el = found;
					el !== null && el.nodeType === 1;
					el = el.parentElement
				) {
					const parent = el.parentElement ?? el.parentNode;
					const siblings =
						parent === null || parent === undefined
							? [el]
							: [...parent.children].filter(
									(child) => child.tagName === el.tagName,
								);
					parts.unshift(
						`${el.tagName.toLowerCase()}:nth-of-type(${siblings.indexOf(el) + 1})`,
					);
				}
				return parts.join(" > ");
			},
			needle,
			match,
		);
		check(path !== null, `${label}: no visible button matching "${needle}"`);
		await click(path);
	};
	const settle = () =>
		evaluate(
			async () =>
				await new Promise((resolve) =>
					requestAnimationFrame(() => requestAnimationFrame(resolve)),
				),
		);

	let initial = await snap();
	check(
		initial.held === "true" && !initial.hostOpen,
		`initial: held="${initial.held}" hostOpen=${initial.hostOpen} (want held="true", host closed)`,
	);
	await key("h");
	initial = await until(
		(next) => next.held === "false",
		"fixture shortcut releases initial hold",
	);
	check(
		initial.responses.length === 0 && !initial.hostOpen,
		`initial release: held="${initial.held}" responses=${JSON.stringify(initial.responses)} hostOpen=${initial.hostOpen} (want held="false", no responses, host closed)`,
	);

	for (const [width, height] of sizes) {
		const at = `${width}x${height}`;
		await resize(width, height);
		let state = await snap(0);
		if (!state.hostOpen) {
			await click("#open-b");
			state = await until((next) => next.hostOpen, `${at}: host opens`);
		}
		check(
			state.scrollWidth <= state.clientWidth + 1,
			`${at}: sideways overflow scrollWidth ${state.scrollWidth} > clientWidth ${state.clientWidth}`,
		);
		check(
			state.heading === "Run this command?",
			`${at}: heading is "${state.heading}" (want "Run this command?")`,
		);
		check(
			state.hasBTitle,
			`${at}: host does not name the source thread Child parser thread`,
		);
		check(
			!state.hasParentLine,
			`${at}: host shows the parent thread command instead of B`,
		);
		check(
			state.warning,
			`${at}: persistence warning beside Accept for thread is missing (want survive/restarts wording)`,
		);
		check(
			state.firstRects.length > 0 &&
				state.firstRects.some(
					(rect) => within(rect, state.ownerRect) && inView(rect, state),
				),
			`${at}: first command line is not visible at scroll top`,
		);
		const texts = state.actions.map((action) => action.text);
		check(
			texts.length === 4 &&
				actionLabels.every((label, index) => texts[index] === label),
			`${at}: actions are ${JSON.stringify(texts)} (want ${JSON.stringify(actionLabels)} in order)`,
		);
		if (state.lastRects.length === 0) {
			check(
				state.expandText !== "",
				`${at}: no expand control naming 40 lines before expanding the command`,
			);
			await clickByText("40 lines", `${at}: expand command`, "includes");
			state = await until(
				(next) => next.lastRects.length > 0,
				`${at}: last command line enters the document after expand`,
			);
		}
		state = await snap(1);
		await settle();
		state = await snap(1);
		await settle();
		state = await snap(2);
		check(
			state.owners === 1,
			`${at}: scroll owners ${state.owners} (want exactly 1)`,
		);
		check(
			state.lastRects.length > 0 &&
				state.lastRects.some(
					(rect) => within(rect, state.ownerRect) && inView(rect, state),
				),
			`${at}: last command line is not reachable in the scroll owner`,
		);
		checkEvidenceClear(state, at);
		const bottomTexts = state.actions.map((action) => action.text);
		check(
			bottomTexts.length === 4 &&
				actionLabels.every((label, index) => bottomTexts[index] === label),
			`${at}: actions at scroll end are ${JSON.stringify(bottomTexts)}`,
		);
		const stackedTops = state.actions.map((action) => action.top);
		for (const label of actionLabels) {
			await snap(3, label);
			await settle();
			await snap(3, label);
			await settle();
			const reached = await until(
				(next) =>
					next.actions.some(
						(action) =>
							action.text === label &&
							action.hit &&
							inView(action, next) &&
							action.width > 0 &&
							action.height > 0,
					),
				`${at}: action "${label}" is not hit-testable in view`,
			);
			checkEvidenceClear(reached, at, label);
		}
		if (width === 320) {
			check(
				stackedTops.every(
					(top, index) => index === 0 || top > stackedTops[index - 1] + 4,
				),
				`320x568: actions are not stacked in one column (tops ${JSON.stringify(stackedTops)})`,
			);
		}
	}

	await resize(1280, 800);
	let state = await snap(0);
	check(state.hostOpen, "1280x800: host closed before interaction checks");
	check(
		state.responses.length === 0 && state.pending.includes("req-b-first"),
		"1280x800: a response was dispatched before any user action",
	);

	await clickByText("Back", "Back navigation");
	state = await until((next) => !next.hostOpen, "Back closes the host");
	check(
		state.backs === "1",
		`Back: fixture backs is "${state.backs}" (want 1)`,
	);
	check(
		state.responses.length === 0 &&
			state.pending.includes("req-a-first") &&
			state.pending.includes("req-b-first"),
		`Back: sent a response or dropped a request (responses ${JSON.stringify(state.responses)}, pending "${state.pending}")`,
	);

	await click("#open-b");
	state = await until((next) => next.hostOpen, "host reopens for B after Back");

	state = await snap(0);
	await evaluate(() => {
		const heading = [...document.querySelectorAll("h2")].find((el) =>
			(el.textContent ?? "").includes("Run this command?"),
		);
		if (heading === undefined) return false;
		heading.focus();
		heading.dispatchEvent(
			new KeyboardEvent("keydown", {
				key: "Escape",
				repeat: true,
				bubbles: true,
				cancelable: true,
			}),
		);
		return document.activeElement === heading;
	});
	await settle();
	state = await snap();
	check(
		state.hostOpen && state.responses.length === 0,
		"held Escape: repeated Escape closed the host or dispatched a response",
	);

	await evaluate(() => {
		const heading = [...document.querySelectorAll("h2")].find((el) =>
			(el.textContent ?? "").includes("Run this command?"),
		);
		heading?.focus();
		return document.activeElement === heading;
	});
	await key("y");
	state = await until(
		(next) => next.responses.length === 1,
		"typed y dispatches once",
	);
	check(
		state.responses[0][0] === "req-b-first" &&
			typeof state.responses[0][1] === "object" &&
			state.responses[0][1] !== null &&
			state.responses[0][1].decision === "accept",
		`typed y: response is ${JSON.stringify(state.responses[0])} (want req-b-first accept)`,
	);
	check(
		state.dispatched.includes("req-b-first"),
		`typed y: onDispatched log is "${state.dispatched}" (want req-b-first)`,
	);
	check(
		!state.pending.includes("req-b-first") &&
			state.pending.includes("req-a-first"),
		`typed y: pending is "${state.pending}" (want A open, B settled)`,
	);

	await key("y");
	await settle();
	state = await snap();
	check(
		state.responses.length === 1,
		`duplicate y: responses grew to ${state.responses.length} (want 1)`,
	);

	await click("#open-b");
	state = await until((next) => next.stale, "stale B reports Already resolved");
	check(
		state.actions.every((action) => action.disabled) ||
			state.actions.length === 0,
		`stale B: promoted actions remain ${JSON.stringify(state.actions.map((action) => action.text))}`,
	);
	check(
		state.responses.length === 1,
		"stale B: reopening dispatched another response",
	);
	check(
		state.pending.includes("req-a-first") &&
			!state.pending.includes("req-b-first"),
		`stale B: pending is "${state.pending}" (want only A)`,
	);

	console.log(
		"DecisionHost mount ok at 320x568, 375x812, 667x375, 768x1024, 1280x800 (40-line expand, one scroll owner, Back/IME/held-Escape guards, single typed dispatch, stale B)",
	);
});

const lateUnanswered = (state) =>
	state.responses.length === 0 &&
	state.dispatched === "" &&
	state.pending.includes("req-c-late-file") &&
	state.activeThread === "fixture-a-thread" &&
	state.backs === "0";

function lateRun(evaluate, key, label) {
	return {
		evaluate,
		key,
		label,
		snap: () => evaluate(snapshot, 2, null),
	};
}

async function openLateFile(run) {
	const { key, snap, label } = run;
	let state = await snap();
	check(
		state.held === "true" &&
			!state.hostOpen &&
			state.responses.length === 0 &&
			state.activeThread === "fixture-a-thread",
		`${label}: initial held="${state.held}" hostOpen=${state.hostOpen} openResponses=${state.responses.length}`,
	);
	await key("f");
	state = await until(
		snap,
		(next) => next.hostOpen && next.sectionHeading === "Apply these changes?",
		`${label}: opens request from closed fixture without patch`,
	);
	const waitingAccept = acceptOf(state, `${label}: waiting offer`);
	check(
		state.held === "true" &&
			state.hostText.includes("Late file thread") &&
			state.hostText.includes(
				"Waiting for the decision to become available.",
			) &&
			!state.hostText.includes("Offered changes unavailable.") &&
			waitingAccept.disabled === true &&
			state.lateAddedRects.length === 0 &&
			lateUnanswered(state),
		`${label}: held request did not defer as pending capture: ${state.hostText.slice(0, 400)}`,
	);
}

async function captureMissingEvidence(run, pointOf) {
	const { evaluate, key, snap, label } = run;
	await key("h");
	const state = await until(
		snap,
		(next) =>
			next.held === "false" &&
			next.hostText.includes("Offered changes unavailable."),
		`${label}: release captures offer missing evidence`,
	);
	const accept = acceptOf(state, `${label}: missing-evidence offer`);
	check(
		!state.hostText.includes("Waiting for the decision to become available.") &&
			state.sectionHeading === "Apply these changes?" &&
			state.hostText.includes("Late file thread") &&
			!state.hostText.includes("LATEPATCHLINE") &&
			!state.hostText.includes("LATEFILEOLD") &&
			!state.hostText.includes("late-file.txt") &&
			state.lateAddedRects.length === 0 &&
			state.lateRemovedRects.length === 0 &&
			lateUnanswered(state) &&
			accept.disabled === true &&
			accept.hit === true &&
			inView(accept, state),
		`${label}: missing-evidence offer previewed patch or stayed pending: ${state.hostText.slice(0, 500)}`,
	);
	const point = pointOf(accept);
	await checkHit(evaluate, point, true, `${label}: hit before patch`);
	return point;
}

async function loadLatePatch(run, point) {
	const { key, snap, label } = run;
	await key("p");
	const state = await until(
		snap,
		(next) =>
			next.hostText.includes("late-file.txt") &&
			next.lateAddedRects.length > 0 &&
			next.lateRemovedRects.length > 0 &&
			next.actions.some(
				(action) => action.text === "Accept" && !action.disabled,
			),
		`${label}: matching patch displays diff and enables Accept`,
	);
	check(
		state.sectionHeading === "Apply these changes?" &&
			state.hostText.includes("Late file thread") &&
			!state.hostText.includes("Offered changes unavailable.") &&
			state.hostText.includes("late-file.txt") &&
			state.hostText.includes("LATEPATCHLINE late file content") &&
			state.hostText.includes("LATEFILEOLD") &&
			state.lateAddedRects.some(
				(rect) => within(rect, state.ownerRect) && inView(rect, state),
			) &&
			state.lateRemovedRects.some(
				(rect) => within(rect, state.ownerRect) && inView(rect, state),
			) &&
			lateUnanswered(state),
		`${label}: patched offer changed source, left missing warning, or lost displayed diff added=${JSON.stringify(state.lateAddedRects)} removed=${JSON.stringify(state.lateRemovedRects)}: ${state.hostText.slice(0, 500)}`,
	);
	const patched = acceptOf(state, `${label}: patched offer`);
	check(
		patched.disabled === false &&
			patched.hit === true &&
			coversPoint(point, patched),
		`${label}: patched Accept not enabled at held point (${point.x},${point.y}) ${JSON.stringify(patched)}`,
	);
	return { state, patched };
}

async function settleLateRelease(run, releaseAlert, expectPressBefore) {
	const { snap, label } = run;
	const state = await until(
		snap,
		(next) => next.alertText !== "" || next.responses.length > 0,
		`${label}: release settles without release-based reply`,
	);
	const released = acceptOf(state, `${label}: release settles`);
	check(
		state.alertText.includes(releaseAlert) &&
			state.pressBefore === expectPressBefore &&
			state.hostText.includes("LATEPATCHLINE late file content") &&
			released.disabled === false &&
			released.hit === true &&
			lateUnanswered(state),
		`${label}: release answered before fresh activation alert="${state.alertText}" responses=${JSON.stringify(state.responses)} dispatched="${state.dispatched}" pending="${state.pending}"`,
	);
	return released;
}

async function freshLateAccept(run, released, fresh) {
	const { snap, label } = run;
	const freshPoint = centerOf(released);
	await fresh(freshPoint.x, freshPoint.y);
	const state = await until(
		snap,
		(next) =>
			next.responses.length >= 1 && !next.pending.includes("req-c-late-file"),
		`${label}: fresh native Accept dispatches once`,
	);
	check(
		state.responses.length === 1 &&
			state.responses[0][0] === "req-c-late-file" &&
			state.responses[0][1]?.decision === "accept" &&
			state.dispatched === "req-c-late-file" &&
			state.pending.includes("req-a-first") &&
			state.pending.includes("req-b-first") &&
			!state.pending.includes("req-c-late-file") &&
			state.activeThread === "fixture-a-thread" &&
			state.backs === "0",
		`${label}: fresh dispatch responses=${JSON.stringify(state.responses)} dispatched="${state.dispatched}" pending="${state.pending}" backs="${state.backs}"`,
	);
}

async function lateFileRound(run, options) {
	const { pointOf, press, release, fresh, releaseAlert, expectPressBefore } =
		options;
	await openLateFile(run);
	const point = await captureMissingEvidence(run, pointOf);
	await press(point.x, point.y);
	const { state, patched } = await loadLatePatch(run, point);
	await release(state, patched, point);
	const released = await settleLateRelease(
		run,
		releaseAlert,
		expectPressBefore,
	);
	await freshLateAccept(run, released, fresh);
}

await runMount(
	"DecisionHost",
	async ({ evaluate, key, mouseDown, mouseUp }) => {
		const run = lateRun(evaluate, key, "late file");
		await lateFileRound(run, {
			pointOf: centerOf,
			press: (x, y) => mouseDown(x, y),
			release: async (_state, _patched, point) => {
				await checkHit(evaluate, point, false, `${run.label}: hit after patch`);
				await mouseUp(point.x, point.y);
			},
			fresh: async (x, y) => {
				await mouseDown(x, y);
				await mouseUp(x, y);
			},
			releaseAlert: "This press started before the decision became available",
			expectPressBefore: true,
		});
	},
);

await runMount(
	"DecisionHost",
	async ({ evaluate, key, touchStart, touchMove, touchEnd }) => {
		const run = lateRun(evaluate, key, "late file touch");
		const pointOf = (accept) => {
			const point = { x: accept.right - 2, y: centerOf(accept).y };
			check(
				coversPoint(point, accept),
				`${run.label}: touch start point (${point.x},${point.y}) not covered by Accept ${JSON.stringify(accept)}`,
			);
			return point;
		};
		await lateFileRound(run, {
			pointOf,
			press: (x, y) => touchStart(x, y),
			release: async (state, patched, point) => {
				const outPoint = { x: patched.right + 2, y: point.y };
				check(
					outPoint.x > patched.right &&
						outPoint.y >= patched.top &&
						outPoint.y <= patched.bottom &&
						!coversPoint(outPoint, patched),
					`${run.label}: touch end point (${outPoint.x},${outPoint.y}) not beyond patched Accept ${JSON.stringify(patched)}`,
				);
				check(
					inView(
						{
							left: outPoint.x,
							top: outPoint.y,
							right: outPoint.x,
							bottom: outPoint.y,
							width: 0,
							height: 0,
						},
						state,
					),
					`${run.label}: touch end point (${outPoint.x},${outPoint.y}) not in view`,
				);
				const outHitButtonText = await evaluate(
					(x, y) => {
						const el = document.elementFromPoint(x, y);
						return (el?.closest("button")?.textContent ?? "")
							.replace(/\s+/g, " ")
							.trim();
					},
					outPoint.x,
					outPoint.y,
				);
				check(
					outHitButtonText !== "Accept",
					`${run.label}: touch end point (${outPoint.x},${outPoint.y}) hits Accept button ${JSON.stringify(outHitButtonText)}`,
				);
				await touchMove(outPoint.x, outPoint.y);
				await touchEnd(outPoint.x, outPoint.y);
			},
			fresh: async (x, y) => {
				await touchStart(x, y);
				await touchEnd(x, y);
			},
			releaseAlert:
				"This press could not be matched to a single held press, so nothing was sent.",
			expectPressBefore: false,
		});
	},
);

console.log(
	"DecisionHost held-press mount ok at 1280x800 (native press on disabled Accept, shortcut toggle while down, same-point release sent nothing, fresh Accept sent req-b-first once)",
);
console.log(
	"DecisionHost late-evidence mount ok at 1280x800 (file request opened without patch, held press across matching patch via Session, no release reply, fresh Accept sent req-c-late-file once)",
);
console.log(
	"DecisionHost late-evidence touch mount ok at 1280x800 (emulated touch press near right edge of disabled Accept, patch while down, touch end 2px beyond patched Accept at shared y sent nothing, fresh tap sent req-c-late-file once)",
);
