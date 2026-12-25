import { setTimeout as sleep } from "node:timers/promises";
import { runMount } from "./browser.mjs";

function check(condition, message) {
	if (!condition) throw new Error(message);
}

const snapshot = () => {
	const header = document.querySelector(".thread-header") ?? null;
	const identityRow = header?.querySelector(".identity-row") ?? null;
	const heading = header?.querySelector("h2.title") ?? null;
	const tag =
		header?.querySelector(".identity-row .tag, .identity-row .failed") ?? null;
	const waitingBtn = header?.querySelector(".waiting-button") ?? null;
	const modelBtn = header?.querySelector(".model-button") ?? null;
	const summary = header?.querySelector(".band-more summary") ?? null;
	const band = header?.querySelector(".status-band") ?? null;
	const details = header?.querySelector("details.band-more") ?? null;
	const reason = header?.querySelector(".waiting-reason") ?? null;
	const collision = header?.querySelector(".identity-row .collision") ?? null;
	const waitingWord = header?.querySelector(".waiting-word") ?? null;
	const waitingCountEl = header?.querySelector(".waiting-count") ?? null;
	const remainingEl = header?.querySelector(".waiting-remaining") ?? null;
	const clean = (value) => (value ?? "").replace(/\s+/g, " ").trim();
	const text = (el) => clean(el?.textContent);
	const group = (name) =>
		text(details?.querySelector(`[data-group="${name}"]`) ?? null);
	const describe = (target) => {
		const classes =
			typeof target.className === "string"
				? target.className.trim().split(/\s+/).filter(Boolean)
				: [];
		return classes.length > 0
			? `${target.tagName.toLowerCase()}.${classes.join(".")}`
			: target.tagName.toLowerCase();
	};
	const box = (el) => {
		if (el === null || el === undefined) return null;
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
	const headerRect = header?.getBoundingClientRect() ?? null;
	const styles = new Map();
	const styleOf = (el) => {
		let style = styles.get(el);
		if (style === undefined) {
			style = getComputedStyle(el);
			styles.set(el, style);
		}
		return style;
	};
	const intersect = (rect, bound) => {
		const left = Math.max(rect.left, bound.left);
		const top = Math.max(rect.top, bound.top);
		const right = Math.min(rect.right, bound.right);
		const bottom = Math.min(rect.bottom, bound.bottom);
		if (right - left <= 0 || bottom - top <= 0) return null;
		return {
			left,
			top,
			right,
			bottom,
			width: right - left,
			height: bottom - top,
		};
	};
	const outside = (rect, bound) =>
		rect.left < bound.left - 1 ||
		rect.right > bound.right + 1 ||
		rect.top < bound.top - 1 ||
		rect.bottom > bound.bottom + 1;
	const rangeOverlaps = (a, b) =>
		Math.min(a.right, b.right) - Math.max(a.left, b.left) > 1 &&
		Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 1;
	const clipBounds = (parent) => {
		const bounds = [headerRect];
		const parentRect = parent.getBoundingClientRect();
		if (parentRect.width > 0 && parentRect.height > 0) bounds.push(parentRect);
		const clipping = [{ rect: headerRect, description: describe(header) }];
		let opacityZero = false;
		let ancestor = parent;
		while (ancestor !== null) {
			const style = styleOf(ancestor);
			if (style.opacity === "0") opacityZero = true;
			const overflow = [style.overflowX, style.overflowY];
			if (
				overflow.some((value) =>
					["hidden", "clip", "auto", "scroll"].includes(value),
				)
			) {
				const rect = ancestor.getBoundingClientRect();
				bounds.push(rect);
				clipping.push({ rect, description: describe(ancestor) });
			}
			if (ancestor === header) break;
			ancestor = ancestor.parentElement;
		}
		return { bounds, clipping, opacityZero };
	};
	const nodeRects = (node, nodeText, bounds, clipping) => {
		const range = document.createRange();
		range.selectNodeContents(node);
		const rects = [];
		const clippedBy = [];
		for (const raw of range.getClientRects()) {
			if (raw.width === 0 || raw.height === 0) continue;
			for (const clip of clipping.filter((entry) => outside(raw, entry.rect))) {
				if (!clippedBy.includes(clip.description)) {
					clippedBy.push(clip.description);
				}
			}
			const visible = bounds.reduce(
				(rect, bound) => (rect === null ? null : intersect(rect, bound)),
				{
					left: raw.left,
					top: raw.top,
					right: raw.right,
					bottom: raw.bottom,
					width: raw.width,
					height: raw.height,
				},
			);
			if (visible !== null) rects.push({ text: nodeText, ...visible });
		}
		return { rects, clippedBy };
	};
	const collectNode = (node) => {
		const parent = node.parentElement;
		const nodeText = clean(node.textContent);
		if (
			nodeText === "" ||
			parent.checkVisibility?.({
				checkOpacity: true,
				checkVisibilityCSS: true,
			}) !== true
		) {
			return null;
		}
		const { bounds, clipping, opacityZero } = clipBounds(parent);
		if (opacityZero) return null;
		const { rects, clippedBy } = nodeRects(node, nodeText, bounds, clipping);
		if (rects.length === 0) return null;
		return { node, parent, text: nodeText, rects, clippedBy };
	};
	let rangesCache = null;
	const visibleRanges = () => {
		if (rangesCache !== null) return rangesCache;
		rangesCache = [];
		if (header === null) return rangesCache;
		const walker = document.createTreeWalker(header, NodeFilter.SHOW_TEXT);
		let node = walker.nextNode();
		while (node !== null) {
			const entry = collectNode(node);
			if (entry !== null) rangesCache.push(entry);
			node = walker.nextNode();
		}
		return rangesCache;
	};
	const entryOverlaps = (entry, rects) => {
		const found = [];
		for (const other of entry.rects) {
			for (const rect of rects) {
				if (rangeOverlaps(other, rect)) {
					found.push(`${describe(entry.parent)} "${entry.text.slice(0, 40)}"`);
				}
			}
		}
		return found;
	};
	const findOverlaps = (el, all, rects) => {
		const overlaps = [];
		const seen = new Set();
		for (const entry of all) {
			if (
				el.contains(entry.node) ||
				el.contains(entry.parent) ||
				entry.parent.contains(el)
			) {
				continue;
			}
			for (const description of entryOverlaps(entry, rects)) {
				if (!seen.has(description)) {
					seen.add(description);
					overlaps.push(description);
				}
			}
		}
		return overlaps;
	};
	const unionClipped = (own) => {
		const clipped = [];
		for (const entry of own) {
			for (const description of entry.clippedBy) {
				if (!clipped.includes(description)) clipped.push(description);
			}
		}
		return clipped;
	};
	const painted = (el) => {
		if (el === null || el === undefined) return null;
		const button = el.closest("button") ?? el.parentElement;
		const all = visibleRanges();
		const own = all.filter((entry) => el.contains(entry.node));
		const rects = own.flatMap((entry) => entry.rects);
		const firstRect = rects[0] ?? null;
		const hitEl =
			firstRect === null
				? null
				: document.elementFromPoint(
						(firstRect.left + firstRect.right) / 2,
						(firstRect.top + firstRect.bottom) / 2,
					);
		const style = getComputedStyle(el);
		const parentEntries =
			button === null ? [] : all.filter((entry) => button.contains(entry.node));
		return {
			paintedText: clean(own.map((entry) => entry.text).join(" ")),
			parentText: clean(parentEntries.map((entry) => entry.text).join(" ")),
			parentVisible:
				button?.checkVisibility?.({
					checkOpacity: true,
					checkVisibilityCSS: true,
				}) ?? false,
			label: button?.getAttribute("aria-label") ?? "",
			visible:
				el.checkVisibility?.({
					checkOpacity: true,
					checkVisibilityCSS: true,
				}) ?? false,
			display: style.display,
			visibility: style.visibility,
			opacity: style.opacity,
			rects,
			clippedBy: unionClipped(own).join(", "),
			overlaps: findOverlaps(el, all, rects),
			hit:
				hitEl !== null &&
				(hitEl === el || el.contains(hitEl) || hitEl === button),
		};
	};
	return {
		docClient: document.documentElement.clientWidth,
		docScroll: document.documentElement.scrollWidth,
		headerBox: box(header),
		identityBox: box(identityRow),
		bandBox: box(band),
		title: {
			text: text(heading),
			titleAttr: heading?.getAttribute("title") ?? "",
			box: box(heading),
		},
		tag: {
			text: text(tag),
			box: box(tag),
			pointClass: tag?.classList.contains("point") ?? false,
		},
		points: header?.querySelectorAll(".point").length ?? -1,
		offline: header?.querySelector(".offline") !== null,
		waiting: {
			text: text(waitingBtn),
			label: waitingBtn?.getAttribute("aria-label") ?? "",
			box: box(waitingBtn),
			bg:
				waitingBtn === null ? "" : getComputedStyle(waitingBtn).backgroundColor,
		},
		reason: {
			text: text(reason),
			box: box(reason),
			painted: painted(reason),
		},
		word: { text: text(waitingWord), painted: painted(waitingWord) },
		count: {
			text: text(waitingCountEl),
			painted: painted(waitingCountEl),
		},
		remaining: {
			text: text(remainingEl),
			painted: painted(remainingEl),
		},
		collision: { text: text(collision), box: box(collision) },
		headerText: text(header),
		model: {
			text: text(modelBtn),
			box: box(modelBtn),
			fit:
				modelBtn !== null && modelBtn.scrollWidth <= modelBtn.clientWidth + 1,
		},
		summary: { text: text(summary), box: box(summary) },
		items: [...(header?.querySelectorAll("[data-item]") ?? [])].map((el) => ({
			id: el.getAttribute("data-item") ?? "",
			...box(el),
		})),
		detailsOpen: details?.open ?? false,
		groupsBox: box(details?.querySelector(".band-groups") ?? null),
		groups: {
			model: group("model"),
			policy: group("policy"),
			context: group("context"),
		},
		sandboxLabel:
			header
				?.querySelector('[data-item="sandbox"] .glyph')
				?.getAttribute("aria-label") ?? "",
		waitingOpens: text(document.querySelector("[data-fixture-waiting-opens]")),
		modelOpens: text(document.querySelector("[data-fixture-model-opens]")),
		activeSummary: document.activeElement === summary,
	};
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

function visibleIds(snap) {
	return snap.items.filter((item) => item.visible).map((item) => item.id);
}

async function checkBandFolds(resize, snap) {
	const order = ["folder", "queue", "effort", "mark"];
	let folded = 0;
	for (let width = 640; width >= 320 && folded < order.length; width -= 16) {
		await resize(width, 800);
		const state = await snap();
		const visible = visibleIds(state);
		for (const id of order) {
			check(
				state.items.some((item) => item.id === id),
				`${width}px: missing band item ${id}`,
			);
		}
		const hidden = order.filter((id) => !visible.includes(id));
		check(
			(hidden.length === folded || hidden.length === folded + 1) &&
				hidden.every((id, index) => id === order[index]),
			`${width}px: folded ${hidden.join(", ")} after ${folded} folds; expected ${order.join(" → ")}`,
		);
		folded = hidden.length;
	}
	check(folded === order.length, `only observed ${folded} band folds`);
}

function checkCommon(snap, label) {
	check(snap.headerBox !== null, `${label}: header is missing`);
	check(
		snap.docScroll <= snap.docClient + 1,
		`${label}: page spills horizontally (${snap.docScroll} > ${snap.docClient})`,
	);
	check(
		snap.headerBox.right <= snap.docClient + 1,
		`${label}: header spills past the viewport`,
	);
	check(
		snap.title.box.right <= snap.headerBox.right + 1,
		`${label}: title spills out of the header`,
	);
	check(
		snap.tag.box !== null && snap.tag.box.right <= snap.headerBox.right + 1,
		`${label}: state tag spills out of the header`,
	);
	check(
		snap.bandBox !== null && snap.bandBox.bottom <= snap.headerBox.bottom + 1,
		`${label}: status band spills out of the header`,
	);
	check(
		snap.model.box?.visible === true && snap.model.box?.hit === true,
		`${label}: model control is not a visible hit target`,
	);
	check(
		snap.model.text === "local/qwen-test",
		`${label}: model label is "${snap.model.text}"`,
	);
	check(
		snap.model.fit === true,
		`${label}: model label is clipped: "${snap.model.text}"`,
	);
	check(
		snap.summary.box?.visible === true && snap.summary.box?.hit === true,
		`${label}: Status control is not a visible hit target`,
	);
	check(
		snap.summary.text === "Status",
		`${label}: Status label is "${snap.summary.text}"`,
	);
	check(
		snap.waiting.box?.visible === true && snap.waiting.box?.hit === true,
		`${label}: Waiting control is not a visible hit target`,
	);
	check(
		snap.waiting.label.includes("Waiting"),
		`${label}: Waiting name is "${snap.waiting.label}"`,
	);
	check(
		!snap.waiting.label.includes("more waiting"),
		`${label}: Waiting name still uses ambiguous "more waiting": "${snap.waiting.label}"`,
	);
	check(
		snap.title.text.includes("Parser cleanup investigation"),
		`${label}: full title is missing from the heading`,
	);
	check(
		snap.title.titleAttr === "Parser cleanup investigation",
		`${label}: title attribute is "${snap.title.titleAttr}"`,
	);
	check(
		snap.title.text.includes("#a1b2c3"),
		`${label}: distinguishing suffix is missing from the heading DOM`,
	);
	check(
		!snap.headerText.includes("50000") && !snap.headerText.includes("200000"),
		`${label}: raw token counts are shown`,
	);
}

function checkTwoRows(snap, label, maxHeight) {
	checkCommon(snap, label);
	check(
		snap.bandBox.top >= snap.identityBox.bottom - 1,
		`${label}: band is not below the title row`,
	);
	if (maxHeight !== null) {
		check(
			snap.headerBox.height <= maxHeight,
			`${label}: header is ${snap.headerBox.height}px tall, over ${maxHeight}px`,
		);
	}
}

function checkAtMostTwoRows(snap, label, maxHeight) {
	checkCommon(snap, label);
	check(
		snap.headerBox.height <= maxHeight,
		`${label}: header is ${snap.headerBox.height}px tall, over ${maxHeight}px`,
	);
}

function checkOneRow(snap, label) {
	checkCommon(snap, label);
	check(
		snap.bandBox.top < snap.identityBox.bottom &&
			snap.identityBox.top < snap.bandBox.bottom,
		`${label}: band is not in the title row`,
	);
	check(
		snap.headerBox.height <= 64,
		`${label}: one-row header is ${snap.headerBox.height}px tall`,
	);
}

function checkPainted(entry, needle, label, namedNeedle = null) {
	const painted = entry?.painted ?? null;
	const textContent = entry?.text ?? painted?.paintedText ?? "";
	const rects = Array.isArray(painted?.rects) ? painted.rects : [];
	const overlaps = Array.isArray(painted?.overlaps) ? painted.overlaps : [];
	const clippedBy = Array.isArray(painted?.clippedBy)
		? painted.clippedBy.join(", ")
		: (painted?.clippedBy ?? "");
	const detail = [
		`present=${painted !== null}`,
		`textContent="${textContent}"`,
		`paintedText="${painted?.paintedText ?? ""}"`,
		`parentText="${painted?.parentText ?? ""}"`,
		`display=${painted?.display ?? ""}`,
		`visibility=${painted?.visibility ?? ""}`,
		`opacity=${painted?.opacity ?? ""}`,
		`rects=${JSON.stringify(painted?.rects ?? [])}`,
		`clippedBy=${clippedBy}`,
		`overlaps=${JSON.stringify(painted?.overlaps ?? [])}`,
		`hit=${painted?.hit ?? false}`,
		`label="${painted?.label ?? ""}"`,
	].join(" ");
	check(
		painted !== null,
		`${label}: painted record is missing for "${needle}" (${detail})`,
	);
	check(
		rects.some((rect) => rect.width > 0 && rect.height > 0) &&
			rects.every((rect) => rect.width > 0 && rect.height > 0),
		`${label}: no nonzero painted rect for "${needle}" (${detail})`,
	);
	check(
		painted.visible === true && painted.parentVisible === true,
		`${label}: painted element or its parent (named target button) is not visible for "${needle}" (${detail})`,
	);
	check(
		(painted.paintedText ?? "").includes(needle),
		`${label}: painted text does not include "${needle}" (${detail})`,
	);
	check(
		(painted.parentText ?? "").includes(needle),
		`${label}: parent text does not include "${needle}" (${detail})`,
	);
	check(
		clippedBy === "",
		`${label}: painted text is clipped by an ancestor for "${needle}" (${detail})`,
	);
	check(
		overlaps.length === 0,
		`${label}: painted text overlaps other header text for "${needle}" (${detail})`,
	);
	check(
		painted.hit === true,
		`${label}: painted text is not the center hit target for "${needle}" (${detail})`,
	);
	if (namedNeedle !== null && namedNeedle !== undefined) {
		check(
			(painted.label ?? "").includes(namedNeedle),
			`${label}: named target aria-label does not include "${namedNeedle}" (${detail})`,
		);
	}
}

function checkElapsedWaitingElsewhere(snap, elapsed) {
	const label = `320px elapsed ${elapsed}`;
	check(
		snap.headerBox.height <= 88,
		`${label}: header is ${snap.headerBox.height}px tall`,
	);
	check(
		snap.tag.box.right <= snap.headerBox.right + 1,
		`${label}: state tag spills out of the header`,
	);
	check(
		snap.tag.text.includes("Working") && snap.tag.text.includes(elapsed),
		`${label}: adjacent status is "${snap.tag.text}"`,
	);
	check(
		snap.waiting.label === "Waiting · 2 waiting threads",
		`${label}: Waiting name is "${snap.waiting.label}"`,
	);
	check(
		snap.reason.text === "" && snap.remaining.text === "",
		`${label}: elsewhere Waiting carries reason="${snap.reason.text}" remaining="${snap.remaining.text}"`,
	);
	checkPainted(
		snap.word,
		"Waiting",
		`${label} waiting word`,
		"Waiting · 2 waiting threads",
	);
	checkPainted(
		snap.count,
		"2 threads",
		`${label} waiting count`,
		"2 waiting threads",
	);
}

await runMount("ThreadHeader", async ({ resize, evaluate, click, key }) => {
	const snap = () => evaluate(snapshot);
	const setDetails = async (open) => {
		const current = await evaluate(
			() => document.querySelector("details.band-more")?.open === true,
		);
		if (current !== open) await click(".band-more summary");
		await waitFor(
			evaluate,
			(want) =>
				(document.querySelector("details.band-more")?.open === true) === want,
			[open],
			"Status details did not settle",
		);
	};
	const waitTag = (needle) =>
		waitFor(
			evaluate,
			(n) =>
				(
					document.querySelector(".thread-header .identity-row .tag")
						?.textContent ?? ""
				).includes(n),
			[needle],
			`state tag never showed ${needle}`,
		);

	await resize(320, 568);
	let s = await snap();
	checkTwoRows(s, "320px", 88);
	check(s.tag.text.includes("Waiting"), `320px: state is "${s.tag.text}"`);
	check(
		s.waiting.label.includes("needs approval") &&
			s.waiting.label.includes("2 waiting threads") &&
			s.waiting.label.includes("1 more reason"),
		`320px: Waiting name is "${s.waiting.label}"`,
	);
	checkPainted(
		s.reason,
		"needs approval",
		"320px approval reason",
		"needs approval",
	);
	checkPainted(s.count, "2", "320px waiting count", "2 waiting threads");
	checkPainted(
		s.remaining,
		"1 more reason",
		"320px additional reasons",
		"1 more reason",
	);
	check(
		s.points === 0,
		"320px: a point fill is present without the point input",
	);
	check(
		s.collision.text.includes("dalgona") &&
			s.collision.text.includes("#a1b2c3"),
		`320px: collision in DOM is "${s.collision.text}"`,
	);
	for (const id of [
		"effort",
		"approval",
		"sandbox",
		"folder",
		"queue",
		"context",
		"mark",
	]) {
		check(
			!visibleIds(s).includes(id),
			`320px: band item ${id} should be folded into Status`,
		);
	}

	await setDetails(true);
	try {
		const entries = await evaluate(() => {
			const reachable = [];
			for (const item of document.querySelectorAll(
				"details.band-more[open] .band-groups li",
			)) {
				item.scrollIntoView({ block: "center", behavior: "instant" });
				const { x, y, width, height } = item.getBoundingClientRect();
				if (
					width > 0 &&
					height > 0 &&
					item.checkVisibility({
						opacityProperty: true,
						visibilityProperty: true,
					}) &&
					item.contains(
						document.elementFromPoint(x + width / 2, y + height / 2),
					)
				)
					reachable.push(item.textContent.trim());
			}
			return reachable;
		});
		for (const expected of [
			"model local/qwen-test",
			"effort high",
			"approval auto",
			"sandbox workspace-write",
			"folder /work/dalgona",
			"1 follow-up queued",
			"context 25% used",
			"mark dalgona · Ready",
		]) {
			check(
				entries.some((entry) => entry.startsWith(expected)),
				`320px: Status entry "${expected}" is unreachable`,
			);
		}
	} finally {
		await setDetails(false);
	}

	await click('[data-control="waiting"]');
	s = await snap();
	checkTwoRows(s, "320px answer", 88);
	checkPainted(
		s.reason,
		"needs an answer",
		"320px answer reason",
		"needs an answer",
	);
	checkPainted(s.count, "3", "320px answer waiting count", "3 waiting threads");
	checkPainted(
		s.remaining,
		"1 more reason",
		"320px answer additional reasons",
		"1 more reason",
	);
	await click('[data-control="waiting"]');
	s = await snap();
	checkPainted(
		s.reason,
		"needs approval",
		"320px approval reason restored",
		"needs approval",
	);

	await checkBandFolds(resize, snap);
	await resize(768, 1024);
	s = await snap();
	checkAtMostTwoRows(s, "768px", 88);
	check(s.reason.box.visible === true, "768px: reason is not visible");
	checkPainted(
		s.reason,
		"needs approval",
		"768px approval reason",
		"needs approval",
	);
	checkPainted(
		s.count,
		"2 waiting threads",
		"768px waiting count",
		"2 waiting threads",
	);
	checkPainted(
		s.remaining,
		"1 more reason",
		"768px additional reasons",
		"1 more reason",
	);
	check(
		s.collision.box.visible === true && s.collision.text.includes("dalgona"),
		"768px: project and suffix are not visible beside the title",
	);
	check(
		s.waiting.text.includes("2 waiting threads"),
		`768px: Waiting count missing in "${s.waiting.text}"`,
	);
	for (const id of [
		"model",
		"effort",
		"approval",
		"sandbox",
		"folder",
		"queue",
		"context",
		"mark",
	]) {
		check(visibleIds(s).includes(id), `768px: band item ${id} is not visible`);
	}
	for (const item of s.items.filter((entry) => entry.visible)) {
		check(
			item.right <= s.headerBox.right + 1,
			`768px: band item ${item.id} spills out of the header`,
		);
	}

	await resize(1280, 800);
	s = await snap();
	checkOneRow(s, "1280px");
	checkPainted(
		s.reason,
		"needs approval",
		"1280px approval reason",
		"needs approval",
	);
	checkPainted(
		s.count,
		"2 waiting threads",
		"1280px waiting count",
		"2 waiting threads",
	);
	checkPainted(
		s.remaining,
		"1 more reason",
		"1280px additional reasons",
		"1 more reason",
	);

	await resize(639, 800);
	s = await snap();
	checkTwoRows(s, "639px", 88);
	checkPainted(
		s.reason,
		"needs approval",
		"639px approval reason",
		"needs approval",
	);
	checkPainted(s.count, "2", "639px waiting count", "2 waiting threads");
	checkPainted(
		s.remaining,
		"1 more reason",
		"639px additional reasons",
		"1 more reason",
	);

	await resize(640, 800);
	s = await snap();
	checkTwoRows(s, "640px", 88);
	checkPainted(
		s.reason,
		"needs approval",
		"640px approval reason",
		"needs approval",
	);
	checkPainted(s.count, "2", "640px waiting count", "2 waiting threads");
	checkPainted(
		s.remaining,
		"1 more reason",
		"640px additional reasons",
		"1 more reason",
	);

	await resize(641, 800);
	s = await snap();
	checkAtMostTwoRows(s, "641px", 88);
	checkPainted(
		s.reason,
		"needs approval",
		"641px approval reason",
		"needs approval",
	);
	checkPainted(
		s.count,
		"2 waiting threads",
		"641px waiting count",
		"2 waiting threads",
	);
	checkPainted(
		s.remaining,
		"1 more reason",
		"641px additional reasons",
		"1 more reason",
	);

	await resize(320, 568);
	const focused = await evaluate(() => {
		const el = document.querySelector(".waiting-button");
		el?.focus();
		return document.activeElement === el;
	});
	check(focused === true, "Waiting button could not take focus");
	await key("Enter");
	await waitFor(
		evaluate,
		() =>
			document
				.querySelector("[data-fixture-waiting-opens]")
				?.textContent.trim() === "1",
		[],
		"keyboard activation of Waiting did not emit once",
	);
	await click(".waiting-button");
	s = await snap();
	check(
		s.waitingOpens === "2" && s.modelOpens === "0",
		`Waiting clicks recorded waiting=${s.waitingOpens} model=${s.modelOpens}`,
	);
	await click(".model-button");
	s = await snap();
	check(
		s.waitingOpens === "2" && s.modelOpens === "1",
		`Model click recorded waiting=${s.waitingOpens} model=${s.modelOpens}`,
	);

	await setDetails(true);
	s = await snap();
	check(
		s.groupsBox !== null && s.groupsBox.visible === true,
		"Status groups are not visible after opening Status",
	);
	for (const expected of [
		"thread Parser cleanup investigation",
		"model local/qwen-test",
	]) {
		check(
			s.groups.model.includes(expected),
			`Status model group is missing "${expected}": ${s.groups.model}`,
		);
	}
	for (const expected of [
		"effort high",
		"approval auto",
		"sandbox workspace-write",
		"fallback: mount fixture unavailable (workspace-write)",
		"folder /work/dalgona",
		"1 follow-up queued",
	]) {
		check(
			s.groups.policy.includes(expected),
			`Status policy group is missing "${expected}": ${s.groups.policy}`,
		);
	}
	for (const expected of ["context 25% used", "mark dalgona · Ready"]) {
		check(
			s.groups.context.includes(expected),
			`Status context group is missing "${expected}": ${s.groups.context}`,
		);
	}
	check(
		s.sandboxLabel.includes("fallback"),
		`sandbox name is "${s.sandboxLabel}"`,
	);

	await resize(768, 1024);
	await click('[data-control="hide"]');
	await waitFor(
		evaluate,
		() =>
			document.querySelector('[data-item="folder"]') === null &&
			document.querySelector('[data-item="queue"]') === null,
		[],
		"hidden items are still rendered in the band",
	);
	s = await snap();
	check(
		s.groups.policy.includes("/work/dalgona") &&
			s.groups.policy.includes("1 follow-up queued"),
		`hidden values left Status: ${s.groups.policy}`,
	);
	await click('[data-control="hide"]');
	await waitFor(
		evaluate,
		() =>
			document.querySelector('[data-item="folder"]') !== null &&
			document.querySelector('[data-item="queue"]') !== null,
		[],
		"hidden items did not return to the band",
	);

	await click('[data-control="usage"]');
	await waitFor(
		evaluate,
		() =>
			document.querySelector('[data-item="context"]') === null &&
			(document
				.querySelector("details.band-more [data-group='context']")
				?.textContent.includes("context unavailable") ??
				false),
		[],
		"unknown context still shows a percent",
	);
	s = await snap();
	check(
		!s.groups.context.includes("% used") &&
			!s.groups.context.includes("NaN") &&
			!s.headerText.includes("NaN"),
		`Status with unknown context: ${s.groups.context}`,
	);
	await click('[data-control="usage"]');
	await waitFor(
		evaluate,
		() => document.querySelector('[data-item="context"]') !== null,
		[],
		"context item did not return",
	);

	await click('[data-control="waiting"]');
	s = await snap();
	check(
		s.reason.text.includes("needs an answer") &&
			s.waiting.label.includes("needs an answer") &&
			s.waiting.label.includes("3 waiting threads") &&
			s.waiting.text.includes("needs an answer") &&
			s.tag.text.includes("Waiting"),
		`answer waiting state is reason="${s.reason.text}" waiting="${s.waiting.text}" label="${s.waiting.label}" tag="${s.tag.text}"`,
	);
	checkPainted(
		s.reason,
		"needs an answer",
		"768px answer reason",
		"needs an answer",
	);
	checkPainted(
		s.count,
		"3 waiting threads",
		"768px answer waiting count",
		"3 waiting threads",
	);
	checkPainted(
		s.remaining,
		"1 more reason",
		"768px answer additional reasons",
		"1 more reason",
	);
	await click('[data-control="waiting"]');
	s = await snap();
	check(
		s.waiting.label.includes("needs approval") &&
			s.waiting.label.includes("2 waiting threads"),
		"approval waiting state did not return",
	);
	checkPainted(
		s.reason,
		"needs approval",
		"768px approval reason restored",
		"needs approval",
	);

	const summaryFocused = await evaluate(() => {
		const el = document.querySelector(".band-more summary");
		el?.focus();
		return document.activeElement === el;
	});
	check(summaryFocused === true, "Status summary could not take focus");
	await key("Escape");
	await waitFor(
		evaluate,
		() =>
			document.querySelector("details.band-more")?.open === false &&
			document.activeElement === document.querySelector(".band-more summary"),
		[],
		"Escape did not close Status and return focus to the summary",
	);

	await resize(320, 568);
	await click('[data-control="elapsed-59"]');
	await waitTag("59s");
	s = await snap();
	checkElapsedWaitingElsewhere(s, "59s");
	await click('[data-control="elapsed-60"]');
	await waitTag("1m 00s");
	s = await snap();
	checkElapsedWaitingElsewhere(s, "1m 00s");

	await resize(768, 1024);
	await click('[data-control="retry"]');
	await waitTag("retrying in");
	s = await snap();
	check(
		s.tag.text.includes("rate limited") && s.tag.text.includes("esc stops"),
		`retry countdown shows "${s.tag.text}"`,
	);
	check(
		s.docScroll <= s.docClient + 1 && s.headerBox.right <= s.docClient + 1,
		"retry countdown spills the header",
	);
	check(
		!s.headerText.includes("50000") && !s.headerText.includes("200000"),
		"retry countdown shows raw token counts",
	);

	await click('[data-control="point"]');
	s = await snap();
	check(
		s.points === 1 && s.tag.pointClass,
		`point input on: header holds ${s.points} point fills`,
	);
	check(
		s.waiting.bg === "rgba(0, 0, 0, 0)",
		`Waiting button background is ${s.waiting.bg}`,
	);
	await click('[data-control="point"]');
	s = await snap();
	check(s.points === 0, "point input off: a point fill remains");

	await click('[data-control="offline"]');
	s = await snap();
	check(
		s.tag.text.includes("Offline") && s.offline,
		`offline shows "${s.tag.text}"`,
	);

	process.stdout.write("ThreadHeader mount checks passed\n");
});
