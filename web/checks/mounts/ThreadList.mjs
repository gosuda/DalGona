import { setTimeout as sleep } from "node:timers/promises";
import { runMount } from "./browser.mjs";

const workingId = "019c0ffee0working01";
const childId = "019c0ffee0child01";
const questionId = "019c0ffee0quest01";
const filterKey = "dalgona.threadFilter";
const titles = {
	collision: "Parser cleanup",
	working: "Working tokenizer run",
	done: "Finished parser work",
	parent: "Parent parser work",
	child: "Child approval work",
	question: "Question for parser",
	flagOnly: "Undelivered approval work",
	paged: "Paged parser result",
};

function check(condition, message) {
	if (!condition) throw new Error(message);
}

const snapshot = () => {
	const textOf = (el) => (el?.textContent ?? "").replace(/\s+/g, " ").trim();
	const boxOf = (el) => {
		if (!el) return null;
		const r = el.getBoundingClientRect();
		return {
			left: r.left,
			top: r.top,
			right: r.right,
			bottom: r.bottom,
			width: r.width,
			height: r.height,
		};
	};
	const hitOf = (el) => {
		const r = el.getBoundingClientRect();
		if (r.width === 0 || r.height === 0) return false;
		const hit = document.elementFromPoint(
			r.left + r.width / 2,
			r.top + r.height / 2,
		);
		return hit === el || el.contains(hit);
	};
	const root = document.querySelector("#sidebar-nav");
	const rows = root
		? [...root.querySelectorAll("li[data-thread-id]")].map((li) => ({
				text: textOf(li),
				id: li.getAttribute("data-thread-id") ?? "",
				box: boxOf(li),
				buttons: [...li.querySelectorAll("button")].map((b) => ({
					text: textOf(b),
					cls: b.classList.contains("review-request")
						? "review-request"
						: b.classList.contains("thread")
							? "thread"
							: "",
					pressed: b.getAttribute("aria-pressed") ?? "",
					current: b.getAttribute("aria-current") ?? "",
					disabled: b.disabled,
					box: boxOf(b),
					hit: hitOf(b),
				})),
			}))
		: [];
	const controls = root
		? [...root.querySelectorAll("button")]
				.filter((b) => b.closest("li") === null)
				.map((b) => ({
					text: textOf(b),
					label: b.getAttribute("aria-label") ?? "",
					pressed: b.getAttribute("aria-pressed") ?? "",
					current: b.getAttribute("aria-current") ?? "",
					disabled: b.disabled,
					box: boxOf(b),
					hit: hitOf(b),
				}))
		: [];
	const input = root?.querySelector(
		'input[aria-label="Filter sidebar threads"]',
	);
	let list = null;
	let listStyle = null;
	for (
		let el = root?.querySelector("li[data-thread-id]") ?? null;
		el && el !== root;
		el = el.parentElement
	) {
		const style = getComputedStyle(el);
		if (style.overflowY === "auto" || style.overflowY === "scroll") {
			list = el;
			listStyle = style;
			break;
		}
	}
	const rootStyle = root ? getComputedStyle(root) : null;
	const listBorderRightWidth = listStyle
		? Number.parseFloat(listStyle.borderRightWidth) || 0
		: 0;
	const rootBorderRightWidth = rootStyle
		? Number.parseFloat(rootStyle.borderRightWidth) || 0
		: 0;
	return {
		innerWidth: window.innerWidth,
		innerHeight: window.innerHeight,
		docClient: document.documentElement.clientWidth,
		docScroll: document.documentElement.scrollWidth,
		rootBox: boxOf(root),
		loadingShown: textOf(root).includes("Loading threads"),
		rows,
		controls,
		inputBox: boxOf(input),
		inputHit: input ? hitOf(input) : false,
		listBox: boxOf(list),
		listClientWidth: list?.clientWidth ?? 0,
		listClientLeft: list?.clientLeft ?? 0,
		listBorderRightWidth,
		rootBorderRightWidth,
		loadMorePresent: controls.some((b) => b.text.includes("Load more")),
		events: document.querySelector("[data-fixture-events]")?.textContent ?? "",
	};
};

const pathFor = (kind, needle, label) => {
	const textOf = (el) => (el?.textContent ?? "").replace(/\s+/g, " ").trim();
	const root = document.querySelector("#sidebar-nav");
	if (!root) return null;
	if (kind === "filter") {
		const buttons = [
			...root.querySelectorAll(".state-filters button.state-filter"),
		];
		const index = buttons.findIndex((b) =>
			new RegExp(`^${needle}\\b`).test(textOf(b)),
		);
		return index === -1
			? null
			: `#sidebar-nav .state-filters button:nth-of-type(${index + 1})`;
	}
	if (kind === "new" || kind === "close") {
		const wanted = kind === "new" ? "New thread" : "Close";
		const buttons = [...root.querySelectorAll(".brand-actions button")];
		const index = buttons.findIndex((b) => textOf(b) === wanted);
		return index === -1
			? null
			: `#sidebar-nav .brand-actions button:nth-of-type(${index + 1})`;
	}
	if (kind === "loadmore") {
		const button = [...root.querySelectorAll("nav > button.quiet")].find((b) =>
			textOf(b).includes("Load more threads"),
		);
		return button ? "#sidebar-nav nav > button.quiet" : null;
	}
	const row = [...root.querySelectorAll("li[data-thread-id]")].find((li) =>
		textOf(li).includes(needle),
	);
	if (!row) return null;
	const id = row.getAttribute("data-thread-id");
	if (!id) return null;
	const rowSelector = `#sidebar-nav li[data-thread-id="${CSS.escape(id)}"]`;
	if (label === "" && row.querySelector("button.thread")) {
		return `${rowSelector} button.thread`;
	}
	if (
		label !== "" &&
		[...row.querySelectorAll("button.review-request")].some((b) =>
			textOf(b).includes(label),
		)
	) {
		return `${rowSelector} button.review-request`;
	}
	return null;
};

const rowPresent = (title) =>
	[...document.querySelectorAll("#sidebar-nav li[data-thread-id]")].some((li) =>
		(li.textContent ?? "").includes(title),
	);

const eventCountAtLeast = (needle, min) => {
	const text =
		document.querySelector("[data-fixture-events]")?.textContent ?? "";
	return text.split(needle).length - 1 >= min;
};

const focusRowButton = (title) => {
	const li = [
		...document.querySelectorAll("#sidebar-nav li[data-thread-id]"),
	].find((el) => (el.textContent ?? "").includes(title));
	const button = li?.querySelector("button.thread");
	if (!button) return false;
	button.scrollIntoView({ block: "nearest" });
	button.focus();
	return document.activeElement === button;
};

async function waitFor(evaluate, fn, args, message) {
	const deadline = Date.now() + 6000;
	for (;;) {
		const value = await evaluate(fn, ...args);
		if (value) return value;
		if (Date.now() > deadline) throw new Error(message);
		await sleep(100);
	}
}

function rowsWith(snap, title) {
	return snap.rows.filter((row) => row.text.includes(title));
}

function onlyRow(snap, title, label) {
	const rows = rowsWith(snap, title);
	check(
		rows.length === 1,
		`${label}: expected one row for "${title}", found ${rows.length}`,
	);
	return rows[0];
}

function filterButton(snap, name, label) {
	const button = snap.controls.find((b) =>
		new RegExp(`^${name}\\b`).test(b.text),
	);
	check(button !== undefined, `${label}: ${name} filter button is missing`);
	return button;
}

function countIn(button, label) {
	const match = /\b(\d+)\b/.exec(button.text);
	check(
		match !== null,
		`${label}: filter button "${button.text}" shows no count`,
	);
	return Number(match[1]);
}

function checkGeometry(snap, label, counts) {
	check(
		snap.rootBox !== null,
		`${label}: ThreadList root (#sidebar-nav) is missing`,
	);
	check(
		snap.docScroll <= snap.docClient + 1,
		`${label}: sideways overflow, scrollWidth ${snap.docScroll} over clientWidth ${snap.docClient}`,
	);
	check(
		snap.rootBox.left >= -0.5 && snap.rootBox.right <= snap.docClient + 0.5,
		`${label}: root spans ${snap.rootBox.left}..${snap.rootBox.right} outside ${snap.docClient}`,
	);
	check(
		snap.inputBox !== null && snap.inputHit,
		`${label}: Filter sidebar threads input is not a visible hit target`,
	);
	const inputLeft = snap.inputBox.left - snap.rootBox.left;
	check(
		inputLeft >= 14.5 && inputLeft <= 17.5,
		`${label}: list left inset is ${inputLeft}px (want 16)`,
	);
	for (const [name, want] of Object.entries(counts)) {
		const button = filterButton(snap, name, label);
		const shown = countIn(button, label);
		check(
			shown === want,
			`${label}: ${name} count is ${shown} in "${button.text}" (want ${want})`,
		);
		check(
			button.hit,
			`${label}: ${name} filter button center is not hit-testable`,
		);
		check(
			button.box.height >= 24 && button.box.width > 0,
			`${label}: ${name} filter button is ${button.box.width}x${button.box.height}`,
		);
		check(
			button.box.left >= snap.rootBox.left - 0.5 &&
				button.box.right <= snap.rootBox.right + 0.5,
			`${label}: ${name} filter button spills outside the root`,
		);
	}
	const named = ["All", "Waiting", "Working", "Done"].map((name) =>
		filterButton(snap, name, label),
	);
	for (let i = 0; i < named.length; i += 1) {
		for (let j = i + 1; j < named.length; j += 1) {
			const a = named[i].box;
			const b = named[j].box;
			const overlap =
				a.left < b.right - 0.5 &&
				b.left < a.right - 0.5 &&
				a.top < b.bottom - 0.5 &&
				b.top < a.bottom - 0.5;
			check(
				!overlap,
				`${label}: filter buttons ${i} and ${j} overlap (${a.left},${a.top}) and (${b.left},${b.top})`,
			);
		}
	}
	check(
		snap.rows.length === 0 || snap.listBox !== null,
		`${label}: list scroll owner is missing`,
	);
	const listScrollbarRight = snap.listBox
		? snap.listBox.right -
			snap.listBorderRightWidth -
			(snap.listBox.left + snap.listClientLeft + snap.listClientWidth)
		: 0;
	const usableRight =
		snap.rootBox.right -
		snap.rootBorderRightWidth -
		snap.listBorderRightWidth -
		listScrollbarRight;
	for (const row of snap.rows) {
		const left = row.box.left - snap.rootBox.left;
		const right = usableRight - row.box.right;
		check(
			left >= 14.5 && left <= 17.5,
			`${label}: row "${row.text.slice(0, 40)}" left inset is ${left}px (want 16)`,
		);
		check(
			right >= 14.5 && right <= 17.5,
			`${label}: row "${row.text.slice(0, 40)}" right inset is ${right}px (want 16, root right ${snap.rootBox.right}, usable right ${usableRight}, scrollbar ${listScrollbarRight}px, list right border ${snap.listBorderRightWidth}px, root right border ${snap.rootBorderRightWidth}px, row right ${row.box.right})`,
		);
	}
}

function checkPressed(snap, name, label) {
	const button = filterButton(snap, name, label);
	check(
		button.pressed === "true" || button.current === "true",
		`${label}: ${name} filter is not pressed (aria-pressed "${button.pressed}", aria-current "${button.current}")`,
	);
}

function occurrenceCount(text, needle) {
	return text.split(needle).length - 1;
}

await runMount("ThreadList", async ({ resize, evaluate, key, click }) => {
	const snap = () => evaluate(snapshot);
	const pathTo = async (kind, needle, label, action) => {
		const selector = await evaluate(pathFor, kind, needle, label);
		check(
			selector !== null,
			`${action}: no button found for ${kind} "${needle}" "${label}"`,
		);
		return selector;
	};
	const clickPath = async (kind, needle, label, action) => {
		await click(await pathTo(kind, needle, label, action));
	};

	for (const [width, height] of [
		[320, 568],
		[768, 1024],
		[1280, 800],
	]) {
		const label = `${width}px`;
		await resize(width, height);
		const s = await snap();
		checkGeometry(s, label, {
			All: 8,
			Waiting: 2,
			Working: 3,
			Done: 1,
		});
		checkPressed(s, "All", label);
		for (const title of Object.values(titles)) {
			if (title === titles.paged) continue;
			check(
				rowsWith(s, title).length >= 1,
				`${label}: row "${title}" is missing in All`,
			);
		}
		const collisions = rowsWith(s, titles.collision);
		check(
			collisions.length === 2,
			`${label}: duplicate titles show ${collisions.length} rows (want 2)`,
		);
		check(
			collisions.some((row) => row.text.includes("#ha-shared-737")),
			`${label}: first duplicate title lacks suffix #ha-shared-737 in "${collisions[0]?.text}"`,
		);
		check(
			collisions.some((row) => row.text.includes("#ta-shared-737")),
			`${label}: second duplicate title lacks suffix #ta-shared-737 in "${collisions[1]?.text}"`,
		);
		check(
			collisions.every((row) => row.text.includes("parser")),
			`${label}: duplicate titles do not name their project`,
		);
		const question = onlyRow(s, titles.question, label);
		check(
			question.buttons.some(
				(b) => b.cls === "thread" && b.text.includes(titles.question),
			),
			`${label}: question source row has no primary thread button`,
		);
		check(
			question.buttons.some(
				(b) => b.cls === "review-request" && b.text.includes("Answer question"),
			),
			`${label}: question source row has no Answer question action`,
		);
		const flagOnly = onlyRow(s, titles.flagOnly, label);
		check(
			!flagOnly.buttons.some((b) =>
				/Review approval|Answer question/.test(b.text),
			),
			`${label}: undelivered flag-only row offers a review action it cannot answer`,
		);
		const parent = onlyRow(s, titles.parent, label);
		check(
			!parent.buttons.some((b) =>
				/Review approval|Answer question/.test(b.text),
			),
			`${label}: parent row offers a source review action`,
		);
	}

	await resize(768, 1024);

	await clickPath("new", "New thread", "", "new thread");
	await waitFor(
		evaluate,
		eventCountAtLeast,
		["new", 1],
		"New thread never called onNew",
	);

	await clickPath("close", "Close", "", "close drawer");
	await waitFor(
		evaluate,
		eventCountAtLeast,
		["close", 1],
		"Close never called onCloseDrawer",
	);

	await clickPath("row", titles.working, "", "select working row");
	await waitFor(
		evaluate,
		eventCountAtLeast,
		[`select:${workingId}`, 1],
		"clicking the working row never called onSelect with its id",
	);

	await clickPath(
		"review",
		titles.question,
		"Answer question",
		"answer question",
	);
	await waitFor(
		evaluate,
		eventCountAtLeast,
		["review-identical:question", 1],
		"Answer question did not pass the identical question request",
	);
	let s = await snap();
	check(
		!s.events.includes(`select:${questionId}`),
		`Answer question also called onSelect for the question thread: "${s.events}"`,
	);

	await clickPath("filter", "Working", "", "Working filter");
	await waitFor(
		evaluate,
		(key) => localStorage.getItem(key) === "working",
		[filterKey],
		"Working filter was not persisted",
	);
	s = await snap();
	checkGeometry(s, "Working filter", {
		All: 8,
		Waiting: 2,
		Working: 3,
		Done: 1,
	});
	checkPressed(s, "Working", "Working filter");
	for (const title of [
		titles.working,
		titles.parent,
		titles.question,
		titles.flagOnly,
		titles.child,
	]) {
		check(
			rowsWith(s, title).length === 1,
			`Working filter: "${title}" should stay visible (waiting pinned), rows ${rowsWith(s, title).length}`,
		);
	}
	for (const title of [titles.done, titles.collision]) {
		check(
			rowsWith(s, title).length === 0,
			`Working filter: "${title}" should be filtered out`,
		);
	}

	await click('[data-fixture-control="remount"]');
	await waitFor(
		evaluate,
		rowPresent,
		[titles.working],
		"remounted list never showed the working row",
	);
	s = await snap();
	checkPressed(s, "Working", "after remount");
	check(
		rowsWith(s, titles.done).length === 0 &&
			rowsWith(s, titles.working).length === 1,
		"after remount: persisted Working filter was not restored",
	);

	await click('[data-fixture-control="corrupt"]');
	await click('[data-fixture-control="remount"]');
	await waitFor(
		evaluate,
		rowPresent,
		[titles.done],
		"corrupt saved filter never fell back to All rows",
	);
	s = await snap();
	checkPressed(s, "All", "corrupt saved filter");
	check(
		rowsWith(s, titles.collision).length === 2 &&
			rowsWith(s, titles.done).length === 1,
		"corrupt saved filter: All rows are not shown",
	);

	await click('input[aria-label="Filter sidebar threads"]');
	for (const ch of "tokenizer") {
		await key(ch);
	}
	await waitFor(
		evaluate,
		rowPresent,
		[titles.working],
		"query tokenizer never showed the working row",
	);
	s = await snap();
	check(
		rowsWith(s, titles.working).length === 1,
		`query: tokenizer match is missing, rows ${JSON.stringify(s.rows.map((r) => r.text))}`,
	);
	check(
		rowsWith(s, titles.done).length === 0 &&
			rowsWith(s, titles.child).length === 0 &&
			rowsWith(s, titles.collision).length === 0,
		"query: nonmatching nonwaiting rows stayed visible",
	);
	const questionIndex = s.rows.findIndex((r) =>
		r.text.includes(titles.question),
	);
	const workingIndexQuery = s.rows.findIndex((r) =>
		r.text.includes(titles.working),
	);
	check(
		questionIndex !== -1 &&
			workingIndexQuery !== -1 &&
			questionIndex < workingIndexQuery,
		`query: waiting question (index ${questionIndex}) is not pinned above the tokenizer match (index ${workingIndexQuery})`,
	);
	check(
		rowsWith(s, titles.flagOnly).length === 1,
		"query: undelivered waiting row is not pinned above matches",
	);

	await click('[data-fixture-control="add-child"]');
	await waitFor(
		evaluate,
		rowPresent,
		[titles.child],
		"added waiting child never appeared outside the query",
	);
	s = await snap();
	checkGeometry(s, "waiting child added", {
		All: 8,
		Waiting: 3,
		Working: 2,
		Done: 1,
	});
	const childIndex = s.rows.findIndex((r) => r.text.includes(titles.child));
	const workingIndexAdded = s.rows.findIndex((r) =>
		r.text.includes(titles.working),
	);
	check(
		childIndex !== -1 &&
			workingIndexAdded !== -1 &&
			childIndex < workingIndexAdded,
		`waiting child (index ${childIndex}) is not pinned above the tokenizer match (index ${workingIndexAdded})`,
	);
	const parent = onlyRow(s, titles.parent, "waiting child added");
	check(
		parent.text.includes("Subagent waiting"),
		`waiting child added: parent reads "${parent.text}" without the bubble cue`,
	);
	check(
		!parent.buttons.some((b) => /Review approval|Answer question/.test(b.text)),
		"waiting child added: parent offers a source review action",
	);
	const child = onlyRow(s, titles.child, "waiting child added");
	check(
		child.buttons.some(
			(b) => b.cls === "review-request" && b.text.includes("Review approval"),
		),
		"waiting child added: child source row has no Review approval action",
	);

	await clickPath("review", titles.child, "Review approval", "review approval");
	await waitFor(
		evaluate,
		eventCountAtLeast,
		["review-identical:child", 1],
		"Review approval did not pass the identical child request",
	);
	s = await snap();
	check(
		!s.events.includes(`select:${childId}`),
		`Review approval also called onSelect for the child thread: "${s.events}"`,
	);

	await click('input[aria-label="Filter sidebar threads"]');
	for (let i = 0; i < 12; i += 1) {
		await key("Backspace");
	}
	await waitFor(
		evaluate,
		rowPresent,
		[titles.done],
		"clearing the query never restored filtered rows",
	);

	await click('[data-fixture-control="pending"]');
	await waitFor(
		evaluate,
		() =>
			(document.querySelector("#sidebar-nav")?.textContent ?? "").includes(
				"Loading threads",
			),
		[],
		"pending page showed no loading indicator",
	);
	s = await snap();
	const loadMoreBefore = occurrenceCount(s.events, "load-more");
	const pendingPath = await evaluate(pathFor, "loadmore", "", "");
	if (pendingPath !== null) {
		await click(pendingPath);
	}
	s = await snap();
	check(
		occurrenceCount(s.events, "load-more") === loadMoreBefore,
		`pending page: Load more called onLoadMore while loading (events "${s.events}")`,
	);
	await click('[data-fixture-control="pending"]');
	await waitFor(
		evaluate,
		() =>
			!(document.querySelector("#sidebar-nav")?.textContent ?? "").includes(
				"Loading threads",
			),
		[],
		"loading indicator never cleared after the pending page",
	);
	s = await snap();
	check(
		s.loadMorePresent,
		"after pending page: Load more control is missing for retry",
	);

	await click('[data-fixture-control="fail-page"]');
	await clickPath("loadmore", "", "", "first page attempt");
	await waitFor(
		evaluate,
		eventCountAtLeast,
		["load-more", loadMoreBefore + 1],
		"first page attempt never called onLoadMore",
	);
	s = await snap();
	check(
		rowsWith(s, titles.paged).length === 0 && s.loadMorePresent,
		"failed page: paged row appeared or Load more vanished before retry",
	);
	await clickPath("loadmore", "", "", "page retry");
	await waitFor(
		evaluate,
		rowPresent,
		[titles.paged],
		"page retry never appended the paged row",
	);
	s = await snap();
	checkGeometry(s, "after page retry", {
		All: 9,
		Waiting: 3,
		Working: 2,
		Done: 2,
	});
	check(
		!s.loadMorePresent,
		"after page retry: Load more remains after the last page loaded",
	);

	const focused = await evaluate(focusRowButton, titles.working);
	check(focused, "keyboard: working row button could not take focus");
	await key("Enter");
	await waitFor(
		evaluate,
		eventCountAtLeast,
		[`select:${workingId}`, 2],
		"Enter on the focused working row never called onSelect",
	);

	for (const [width, height] of [
		[320, 568],
		[1280, 800],
	]) {
		const label = `final ${width}px`;
		await resize(width, height);
		const finalSnap = await snap();
		checkGeometry(finalSnap, label, {
			All: 9,
			Waiting: 3,
			Working: 2,
			Done: 2,
		});
		checkPressed(finalSnap, "All", label);
		check(
			rowsWith(finalSnap, titles.paged).length === 1 &&
				rowsWith(finalSnap, titles.child).length === 1,
			`${label}: paged or waiting child row is missing after retry`,
		);
		const collisions = rowsWith(finalSnap, titles.collision);
		check(
			collisions.length === 2 &&
				collisions.some((row) => row.text.includes("#ha-shared-737")) &&
				collisions.some((row) => row.text.includes("#ta-shared-737")),
			`${label}: duplicate title suffixes are not distinct after retry`,
		);
	}

	console.log(
		"ThreadList mount ok at 320x568, 768x1024, 1280x800 (counts, pinning, distinct select/review intents, persisted and corrupt filter, pending guard, page retry, 16px inset)",
	);
});
