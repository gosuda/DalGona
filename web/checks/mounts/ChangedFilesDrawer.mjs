import { runMount } from "./browser.mjs";

const threadId = "thread-fixture-a";
const pathA =
	"web/src/veryLongDirectoryNameWithoutAnySpacesForWrappingChecks/pinnedRetry.ts";
const pathB = "web/src/lib/missingCountsFixture.ts";
const pathC = "web/src/lib/deletedLegacyFixture.ts";
const longText = "a long unified line that must wrap inside the narrow drawer";

function pinnedDiffV1() {
	const filler = Array.from(
		{ length: 160 },
		(_, index) =>
			` pinned filler line ${index + 1} with enough plain text to read while scrolling the drawer`,
	).join("\n");
	return [
		`--- a/${pathA}`,
		`+++ b/${pathA}`,
		"@@ -10,161 +10,161 @@ pinned first hunk OLD_FIRST",
		'-const pinnedRetry = "old_first";',
		'+const pinnedRetry = "old_first-changed";',
		filler,
		"@@ -180,2 +180,3 @@ pinned second hunk OLD_SECOND",
		"-await waitForPinnedWork(remainingOldSecond);",
		"+await waitForPinnedWork(remainingNewSecond);",
		'+const LONG_LINE_MARKER = "a long unified line that must wrap inside the narrow drawer without pushing the drawer sideways at all";',
		" pinned tail line",
		"",
	].join("\n");
}

const expectedSource = (hunk) => ({
	threadId,
	turnId: "turn-fixture-a",
	itemId: "item-fixture-a",
	path: pathA,
	hunk,
});

function check(condition, message) {
	if (!condition) throw new Error(message);
}

const snap = (probes) => {
	const textOf = (el) => (el?.textContent ?? "").replace(/\s+/g, " ").trim();
	const boxOf = (el) => {
		if (!el) return null;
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
	const findRanges = (needle) => {
		const walker = document.createTreeWalker(
			document.body,
			NodeFilter.SHOW_TEXT,
		);
		let node = walker.nextNode();
		while (node !== null) {
			const value = node.nodeValue ?? "";
			const index = value.indexOf(needle);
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
						height: rect.height,
						el: node.parentElement,
					}));
			}
			node = walker.nextNode();
		}
		return [];
	};
	const dialog = document.querySelector("dialog.files-drawer");
	const aside = document.querySelector("aside.files-drawer");
	const drawer = dialog?.open ? dialog : aside;
	const scroller = drawer?.querySelector(".drawer-diffs") ?? null;
	const runningAnimations = (drawer?.getAnimations({ subtree: true }) ?? [])
		.filter(
			(animation) =>
				animation.playState === "running" || animation.playState === "pending",
		)
		.map((animation) => {
			const target = animation.effect?.target ?? null;
			const targetClass =
				target?.className &&
				typeof target.className === "string" &&
				target.className.trim()
					? `.${target.className.trim().replace(/\s+/g, ".")}`
					: "";
			return {
				state: animation.playState,
				name: animation.animationName ?? animation.transitionProperty ?? null,
				currentTime: animation.currentTime,
				target: target
					? `${(target.tagName ?? "").toLowerCase()}${target.id ? `#${target.id}` : ""}${targetClass}`
					: null,
				pseudo: animation.effect?.pseudoElement ?? null,
			};
		});
	const activeElement = document.activeElement;
	const focusedInDrawer = drawer?.contains(activeElement) === true;
	const focusedLabel =
		!activeElement || activeElement === document.body
			? (activeElement?.tagName?.toLowerCase() ?? null)
			: activeElement.getAttribute?.("aria-label") ||
				activeElement.title ||
				textOf(activeElement).slice(0, 120) ||
				activeElement.tagName?.toLowerCase() ||
				null;
	const clipBoxOf = (el) => {
		const box = {
			left: 0,
			top: 0,
			right: window.innerWidth,
			bottom: window.innerHeight,
		};
		for (let node = el; node !== null; node = node.parentElement) {
			const style = getComputedStyle(node);
			const rect = node.getBoundingClientRect();
			if (style.overflowX !== "visible") {
				box.left = Math.max(box.left, rect.left);
				box.right = Math.min(box.right, rect.right);
			}
			if (style.overflowY !== "visible") {
				box.top = Math.max(box.top, rect.top);
				box.bottom = Math.min(box.bottom, rect.bottom);
			}
		}
		return box;
	};
	const fullyVisible = (entry) => {
		if (!entry?.el) return false;
		const clip = clipBoxOf(entry.el);
		return (
			entry.left >= clip.left - 1 &&
			entry.right <= clip.right + 1 &&
			entry.top >= clip.top - 1 &&
			entry.bottom <= clip.bottom + 1
		);
	};
	const withinClipX = (entry) => {
		if (!entry?.el) return false;
		const clip = clipBoxOf(entry.el);
		return entry.left >= clip.left - 1 && entry.right <= clip.right + 1;
	};
	const physicallyVisible = (el) => {
		if (!el) return false;
		const rect = el.getBoundingClientRect();
		if (rect.width === 0 || rect.height === 0) return false;
		const clip = clipBoxOf(el);
		return (
			rect.left >= clip.left - 1 &&
			rect.right <= clip.right + 1 &&
			rect.top >= clip.top - 1 &&
			rect.bottom <= clip.bottom + 1
		);
	};
	const firstRects = findRanges(probes.firstText);
	const secondRects = findRanges(probes.secondText);
	const longList = findRanges(probes.longText);
	const filter = drawer?.querySelector(
		"input[aria-label='Filter changed files']",
	);
	const sources = [
		...document.querySelectorAll("[data-fixture-sources] span"),
	].map((el) => {
		try {
			return JSON.parse(textOf(el));
		} catch {
			return null;
		}
	});
	return {
		innerWidth: window.innerWidth,
		innerHeight: window.innerHeight,
		docClient: document.documentElement.clientWidth,
		docScroll: document.documentElement.scrollWidth,
		mode: dialog?.open ? "modal" : aside ? "aside" : "none",
		modal: dialog?.open ? dialog.matches(":modal") : false,
		drawerBox: boxOf(drawer),
		drawerText: textOf(drawer),
		buttons: [...document.querySelectorAll("button")].map((button) => ({
			text: textOf(button),
			disabled: button.disabled,
			pressed: button.getAttribute("aria-pressed"),
			inDrawer:
				drawer?.contains(button) === true &&
				typeof button.checkVisibility === "function" &&
				button.checkVisibility({ checkOpacity: true }),
			visible: physicallyVisible(button),
			box: boxOf(button),
		})),
		paths: [...document.querySelectorAll(".drawer-diff-item .file-path")].map(
			textOf,
		),
		summaries: [
			...document.querySelectorAll(".drawer-diff-item details summary"),
		].map(textOf),
		headerText: textOf(drawer?.querySelector(".drawer-summary")),
		pillTexts: [...document.querySelectorAll(".file-strip button")].map(textOf),
		preSplit: document.querySelectorAll("pre.diff.split").length > 0,
		preCount: document.querySelectorAll("pre.diff").length,
		filterValue: filter?.value ?? null,
		secondVisible: secondRects.some(fullyVisible),
		firstVisible: firstRects.some(fullyVisible),
		firstBox: firstRects[0]
			? {
					left: firstRects[0].left,
					top: firstRects[0].top,
					right: firstRects[0].right,
					bottom: firstRects[0].bottom,
				}
			: null,
		secondBox: secondRects[0]
			? {
					left: secondRects[0].left,
					top: secondRects[0].top,
					right: secondRects[0].right,
					bottom: secondRects[0].bottom,
				}
			: null,
		fixtureBarBox: boxOf(document.querySelector(".fixture-bar")),
		hunkSpan:
			firstRects[0] && secondRects[0]
				? secondRects[0].top - firstRects[0].top
				: 0,
		scrollerClientHeight: scroller?.clientHeight ?? 0,
		diffScrollTop: scroller?.scrollTop ?? null,
		longRects: longList.length,
		longWithinDrawer: longList.length > 0 && longList.every(withinClipX),
		sources,
		lastSource: sources.at(-1) ?? null,
		closes:
			document.querySelector("[data-fixture-closes]")?.textContent?.trim() ??
			"",
		copied: [...(window.__copiedPatches ?? [])],
		runningAnimations,
		focusedInDrawer,
		focusedLabel,
	};
};

const settle = () =>
	new Promise((done) =>
		requestAnimationFrame(() => requestAnimationFrame(done)),
	);

const waitForDrawerSettled = async () => {
	const deadline = Date.now() + 4000;
	const drawerRoot = () => {
		const dialog = document.querySelector("dialog.files-drawer");
		const aside = document.querySelector("aside.files-drawer");
		return dialog?.open ? dialog : aside;
	};
	const boxOf = (el) => {
		if (!el) return null;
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
	const runningAnimationsOf = (root) =>
		(root?.getAnimations({ subtree: true }) ?? []).filter(
			(animation) =>
				animation.playState === "running" || animation.playState === "pending",
		);
	const describeRunning = (animations) =>
		animations.map((animation) => {
			const target = animation.effect?.target ?? null;
			const targetClass =
				target?.className &&
				typeof target.className === "string" &&
				target.className.trim()
					? `.${target.className.trim().replace(/\s+/g, ".")}`
					: "";
			return {
				state: animation.playState,
				name: animation.animationName ?? animation.transitionProperty ?? null,
				currentTime: animation.currentTime,
				target: target
					? `${(target.tagName ?? "").toLowerCase()}${target.id ? `#${target.id}` : ""}${targetClass}`
					: null,
				pseudo: animation.effect?.pseudoElement ?? null,
			};
		});
	while (Date.now() < deadline) {
		const drawer = drawerRoot();
		const running = runningAnimationsOf(drawer);
		if (running.length > 0) {
			await Promise.race([
				Promise.all(
					running.map((animation) => animation.finished.catch(() => undefined)),
				),
				new Promise((done) => setTimeout(done, 50)),
			]);
			continue;
		}
		const before = boxOf(drawer);
		await new Promise((done) =>
			requestAnimationFrame(() => requestAnimationFrame(done)),
		);
		const settledDrawer = drawerRoot();
		const runningAfter = runningAnimationsOf(settledDrawer);
		const after = boxOf(settledDrawer);
		const sameBox =
			before !== null &&
			after !== null &&
			["left", "top", "right", "bottom", "width", "height"].every(
				(key) => Math.abs(before[key] - after[key]) <= 0.5,
			);
		if (runningAfter.length === 0 && sameBox) {
			return {
				stable: true,
				timedOut: false,
				running: describeRunning(runningAfter),
				box: after,
			};
		}
	}
	const drawer = drawerRoot();
	return {
		stable: false,
		timedOut: true,
		running: describeRunning(runningAnimationsOf(drawer)),
		box: boxOf(drawer),
	};
};

await runMount(
	"ChangedFilesDrawer",
	async ({ resize, evaluate, key, click }) => {
		const probes = {
			firstText: "pinned first hunk OLD_FIRST",
			secondText: "pinned second hunk OLD_SECOND",
			longText,
		};
		let state = null;
		const refresh = async () => {
			state = await evaluate(snap, probes);
			return state;
		};
		const describe = (values) =>
			`mode=${values?.mode} paths=${JSON.stringify(values?.paths)} sources=${JSON.stringify(values?.sources)} firstBox=${JSON.stringify(values?.firstBox)} secondBox=${JSON.stringify(values?.secondBox)} buttons=${JSON.stringify(
				(values?.buttons ?? [])
					.filter((button) => button.inDrawer)
					.map((button) => ({
						text: button.text,
						disabled: button.disabled,
						visible: button.visible,
						top: button.box?.top,
					})),
			)} drawerBox=${JSON.stringify(values?.drawerBox)} runningAnimations=${JSON.stringify(values?.runningAnimations)} focusedLabel=${JSON.stringify(values?.focusedLabel)} focusedInDrawer=${JSON.stringify(values?.focusedInDrawer)}`;
		const until = async (ready, label) => {
			for (let attempt = 0; attempt < 80; attempt++) {
				state = await refresh();
				if (ready(state)) return state;
				await new Promise((done) => setTimeout(done, 25));
			}
			throw new Error(
				`${label}: timed out, ${describe(state)} last drawer text "${(state?.drawerText ?? "").slice(0, 240)}"`,
			);
		};
		const checkSame = (condition, message) =>
			check(condition, `${message} ${describe(state)}`);
		const drawerButtons = (values) =>
			(values?.buttons ?? []).filter((button) => button.inDrawer);
		const enabledNamed = (values, name) =>
			drawerButtons(values).filter(
				(button) => button.text === name && !button.disabled,
			).length;
		const visibleNamed = (values, name) =>
			drawerButtons(values).filter(
				(button) => button.text === name && !button.disabled && button.visible,
			).length;
		const clickNamed = async (name) => {
			await refresh();
			const mark = await evaluate((label) => {
				const boxOf = (el) => {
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
				const clipBoxOf = (el) => {
					const box = {
						left: 0,
						top: 0,
						right: window.innerWidth,
						bottom: window.innerHeight,
					};
					for (let node = el; node !== null; node = node.parentElement) {
						const style = getComputedStyle(node);
						const rect = node.getBoundingClientRect();
						if (style.overflowX !== "visible") {
							box.left = Math.max(box.left, rect.left);
							box.right = Math.min(box.right, rect.right);
						}
						if (style.overflowY !== "visible") {
							box.top = Math.max(box.top, rect.top);
							box.bottom = Math.min(box.bottom, rect.bottom);
						}
					}
					return box;
				};
				const candidates = [...document.querySelectorAll("button")].filter(
					(candidate) =>
						(candidate.textContent ?? "").replace(/\s+/g, " ").trim() === label,
				);
				if (candidates.length === 0) return { ok: false, reason: "missing" };
				const button = candidates.find(
					(candidate) =>
						!candidate.disabled &&
						candidate.checkVisibility({ checkOpacity: true }),
				);
				if (!button) {
					return {
						ok: false,
						reason: "disabled-or-not-visible",
						box: boxOf(candidates[0]),
					};
				}
				const rect = button.getBoundingClientRect();
				const box = {
					left: rect.left,
					top: rect.top,
					right: rect.right,
					bottom: rect.bottom,
					width: rect.width,
					height: rect.height,
				};
				const clip = clipBoxOf(button);
				if (rect.width === 0 || rect.height === 0) {
					return { ok: false, reason: "empty-box", box, clip };
				}
				if (
					rect.left < clip.left - 1 ||
					rect.right > clip.right + 1 ||
					rect.top < clip.top - 1 ||
					rect.bottom > clip.bottom + 1
				) {
					return { ok: false, reason: "clipped", box, clip };
				}
				const hit = document.elementFromPoint(
					(rect.left + rect.right) / 2,
					(rect.top + rect.bottom) / 2,
				);
				if (hit !== button && !button.contains(hit)) {
					return { ok: false, reason: "not-hit-at-center", box, clip };
				}
				button.setAttribute("data-check-click", "");
				return { ok: true, reason: "visible", box, clip };
			}, name);
			check(
				mark.ok,
				`button "${name}" is missing, disabled, not visible, clipped, or not hit at center: ${JSON.stringify(mark)} ${describe(state)}`,
			);
			await click("[data-check-click]");
			await evaluate(() => {
				document
					.querySelector("[data-check-click]")
					?.removeAttribute("data-check-click");
			});
		};
		const clickPill = async (path) => {
			await click(`button[title="${path}"]`);
		};
		const focusPill = async (path) => {
			const focused = await evaluate((title) => {
				const button = document.querySelector(`button[title="${title}"]`);
				if (!button) return false;
				button.focus();
				return document.activeElement === button;
			}, path);
			check(focused, `file pill for ${path} did not take focus`);
		};
		const sameSource = (values, want) =>
			values?.lastSource?.threadId === want.threadId &&
			values?.lastSource?.turnId === want.turnId &&
			values?.lastSource?.itemId === want.itemId &&
			values?.lastSource?.path === want.path &&
			values?.lastSource?.hunk === want.hunk;
		const inViewport = (width, height) => {
			const box = state?.drawerBox;
			checkSame(
				box !== null &&
					box.left >= -0.5 &&
					box.top >= -0.5 &&
					box.right <= width + 0.5 &&
					box.bottom <= height + 0.5,
				`drawer geometry at ${width}x${height}: box ${JSON.stringify(box)} escapes viewport`,
			);
			checkSame(
				(state?.docScroll ?? Infinity) <= (state?.docClient ?? 0) + 1,
				`drawer sideways overflow at ${width}x${height}: scrollWidth ${state?.docScroll} exceeds clientWidth ${state?.docClient}`,
			);
		};
		const settledInViewport = async (width, height, label) => {
			let settled = null;
			for (let round = 0; round < 3; round++) {
				settled = await evaluate(waitForDrawerSettled);
				await refresh();
				if (!settled?.stable) {
					throw new Error(
						`${label}: drawer did not settle within bounded wait: ${JSON.stringify(settled)} snapRunning=${JSON.stringify(state?.runningAnimations)} ${describe(state)}`,
					);
				}
				const runningAnimations = state?.runningAnimations ?? [];
				const settledBox = settled.box ?? null;
				const freshBox = state?.drawerBox ?? null;
				const sameBox =
					settledBox !== null &&
					freshBox !== null &&
					["left", "top", "right", "bottom", "width", "height"].every(
						(key) => Math.abs(settledBox[key] - freshBox[key]) <= 0.5,
					);
				if (runningAnimations.length > 0 || !sameBox) {
					continue;
				}
				try {
					inViewport(width, height);
				} catch (error) {
					throw new Error(
						`${label}: settled drawer geometry rejected: ${error?.message ?? String(error)}`,
						{ cause: error },
					);
				}
				return;
			}
			throw new Error(
				`${label}: drawer still-animating/geometry-changing after settled wait: settled=${JSON.stringify(settled)} snapRunning=${JSON.stringify(state?.runningAnimations)} ${describe(state)}`,
			);
		};

		await resize(1280, 800);
		state = await until(
			(s) => s.mode === "aside" && s.paths.length === 3,
			"initial wide drawer",
		);
		await settledInViewport(1280, 800, "initial wide drawer");
		checkSame(state.modal === false, "wide drawer must stay non-modal");
		checkSame(
			state.headerText.includes("3 files") &&
				state.headerText.includes("Counts unavailable") &&
				!state.headerText.includes("+") &&
				!state.headerText.includes("−"),
			`header summary: "${state.headerText}" (want 3 files and Counts unavailable, with no + or − totals)`,
		);
		checkSame(
			state.pillTexts.some(
				(text) => text.includes("+4") && text.includes("−2"),
			) &&
				state.pillTexts.some((text) => text.includes("Counts unavailable")) &&
				state.pillTexts.some(
					(text) => text.includes("+0") && text.includes("−3"),
				),
			`pill counts: ${JSON.stringify(state.pillTexts)} (want a +4/−2 row, a Counts unavailable row, and a +0/−3 row)`,
		);
		checkSame(
			state.paths[0] === pathA &&
				state.summaries[0]?.includes("Changed") &&
				state.summaries[1]?.includes("Added") &&
				state.summaries[1]?.includes("Counts unavailable") &&
				state.summaries[2]?.includes("Deleted"),
			`summaries: ${JSON.stringify(state.summaries)} (want Changed/Added with Counts unavailable/Deleted)`,
		);
		checkSame(
			!state.drawerText.includes("View newer changes"),
			"View newer changes appeared before any replacement input",
		);
		checkSame(
			state.sources.length === 0,
			"a source event fired before any Open source activation",
		);

		await click('input[aria-label="Filter changed files"]');
		for (const char of "pinnedretry") {
			await key(char);
		}
		state = await until(
			(s) => s.paths.length === 1 && s.paths[0] === pathA,
			"filter narrows to the pinned file",
		);
		checkSame(
			state.headerText.includes("1 file") &&
				state.headerText.includes("+4") &&
				state.headerText.includes("−2") &&
				!state.headerText.includes("Counts unavailable"),
			`filtered header: "${state.headerText}" (want 1 file, +4, −2, and no Counts unavailable)`,
		);
		for (let index = 0; index < "pinnedretry".length; index++) {
			await key("Backspace");
		}
		state = await until(
			(s) =>
				s.filterValue === "" &&
				s.paths.length === 3 &&
				s.headerText.includes("Counts unavailable"),
			"clearing the filter restores all files with unavailable header counts",
		);

		await clickPill(pathA);
		state = await until(
			(s) => s.paths.length === 1 && s.paths[0] === pathA,
			"select first file",
		);
		checkSame(
			state.drawerText.includes("OLD_FIRST") &&
				state.drawerText.includes("OLD_SECOND") &&
				!state.drawerText.includes("DELETED_LINE_MARKER"),
			"pinned first file diff is not the shown selection",
		);
		checkSame(
			state.preCount === 1 && !state.preSplit,
			"default diff layout is not unified",
		);

		await clickNamed("Split");
		state = await until(
			(s) => s.preSplit && s.paths[0] === pathA,
			"split layout",
		);
		checkSame(
			state.drawerText.includes("remainingNewSecond"),
			"split layout lost the second hunk line",
		);
		await clickNamed("Unified");
		state = await until(
			(s) =>
				!s.preSplit &&
				s.paths[0] === pathA &&
				s.firstVisible &&
				!s.secondVisible,
			"unified layout reveals the first hunk with the second below the fold",
		);
		checkSame(
			state.hunkSpan > state.scrollerClientHeight,
			`hunk headers span ${state.hunkSpan}px within a ${state.scrollerClientHeight}px scroller, so height does not prove the second hunk starts below the fold`,
		);

		const scrollBeforeNext = state.diffScrollTop;
		checkSame(
			enabledNamed(state, "Next hunk") === 1,
			"Next hunk is not enabled exactly once before first hunk navigation",
		);
		checkSame(
			drawerButtons(state).some(
				(b) => b.text === "Previous hunk" && b.disabled,
			),
			"Previous hunk is not disabled before first hunk navigation",
		);
		await clickNamed("Next hunk");
		state = await until(
			(s) => s.secondVisible && s.paths[0] === pathA,
			"Next hunk reveals second hunk in the drawer scroller",
		);
		checkSame(
			state.diffScrollTop > scrollBeforeNext,
			"Next hunk did not scroll the diff scroller down",
		);

		const copyPatchScrolled = await evaluate(() => {
			const button = [...document.querySelectorAll("button")].find(
				(candidate) =>
					!candidate.disabled &&
					(candidate.textContent ?? "").replace(/\s+/g, " ").trim() ===
						"Copy patch",
			);
			if (!button) return false;
			button.scrollIntoView({ block: "nearest", inline: "nearest" });
			return true;
		});
		check(copyPatchScrolled, "Copy patch button was not found or not enabled");
		await evaluate(settle);
		state = await refresh();
		checkSame(
			visibleNamed(state, "Copy patch") === 1,
			"Copy patch is not physically visible after scrolling the patch to its end",
		);

		await clickNamed("Copy patch");
		state = await until(
			(s) => s.copied.length === 1 && s.paths[0] === pathA,
			"Copy patch writes the pinned patch",
		);
		checkSame(
			state.copied[0] === pinnedDiffV1() && state.sources.length === 0,
			"Copy patch wrote different bytes than the shown pinned patch",
		);
		const fixtureBarHeight = state.fixtureBarBox?.height ?? null;
		checkSame(
			visibleNamed(state, "Open source") === 1 &&
				visibleNamed(state, "Previous hunk") === 1,
			"Open source and Previous hunk are not physically visible after Next and Copy",
		);

		await clickNamed("Open source");
		state = await until(
			(s) => s.sources.length === 1 && sameSource(s, expectedSource(1)),
			"Open source after Next hunk emits exact hunk 1 source",
		);
		checkSame(
			state.mode === "aside" &&
				state.paths[0] === pathA &&
				state.drawerText.includes("Hunk 2 of 2"),
			"Open source did not remain in the aside on Hunk 2 of 2",
		);
		checkSame(
			(state.fixtureBarBox?.height ?? null) === fixtureBarHeight,
			`fixture bar height changed after Open source: before ${fixtureBarHeight}, after ${state.fixtureBarBox?.height ?? null}`,
		);

		const scrollBeforePrev = state.diffScrollTop;
		checkSame(
			enabledNamed(state, "Previous hunk") === 1,
			"Previous hunk is not enabled exactly once before hunk navigation back",
		);
		await clickNamed("Previous hunk");
		state = await until(
			(s) => s.firstVisible && s.paths[0] === pathA,
			"Previous hunk reveals the first hunk again",
		);
		checkSame(
			state.diffScrollTop < scrollBeforePrev,
			"Previous hunk did not scroll the diff scroller up",
		);
		checkSame(
			visibleNamed(state, "Open source") === 1,
			"Open source is not physically visible after Previous hunk",
		);
		await clickNamed("Open source");
		state = await until(
			(s) => s.sources.length === 2 && sameSource(s, expectedSource(0)),
			"Open source after Previous hunk emits exact hunk 0 source",
		);
		checkSame(
			state.mode === "aside" &&
				state.paths[0] === pathA &&
				state.drawerText.includes("Hunk 1 of 2"),
			"Open source did not remain in the aside on Hunk 1 of 2",
		);
		checkSame(
			(state.fixtureBarBox?.height ?? null) === fixtureBarHeight,
			`fixture bar height changed after Open source: before ${fixtureBarHeight}, after ${state.fixtureBarBox?.height ?? null}`,
		);

		const scrollBeforeNext2 = state.diffScrollTop;
		checkSame(
			enabledNamed(state, "Next hunk") === 1,
			"Next hunk is not enabled exactly once before repeat hunk navigation",
		);
		await clickNamed("Next hunk");
		state = await until(
			(s) => s.secondVisible && s.paths[0] === pathA,
			"Next hunk reveals second hunk again",
		);
		checkSame(
			state.diffScrollTop > scrollBeforeNext2,
			"Repeat Next hunk did not scroll the diff scroller down",
		);

		await focusPill(pathA);
		await key("j");
		state = await until(
			(s) => s.paths.length === 1 && s.paths[0] === pathB,
			"j moves to the next filtered file",
		);
		checkSame(
			state.summaries[0]?.includes("Counts unavailable") &&
				state.drawerText.includes("MISSING_COUNTS_LINE"),
			`missing-counts file lacks named counts: ${JSON.stringify(state.summaries)}`,
		);
		const unavailableNamed = drawerButtons(state).some(
			(button) =>
				(button.disabled && /source/i.test(button.text)) ||
				/unavailable/i.test(button.text),
		);
		checkSame(
			enabledNamed(state, "Open source") === 0 && unavailableNamed,
			`missing turn still offers an enabled Open source: ${JSON.stringify(drawerButtons(state).map((b) => `${b.text}:${b.disabled}`))}`,
		);

		await key("j");
		state = await until(
			(s) => s.paths.length === 1 && s.paths[0] === pathC,
			"j moves to the third filtered file",
		);
		await key("j");
		await evaluate(settle);
		state = await refresh();
		checkSame(
			state.paths[0] === pathC,
			"j wrapped past the last filtered file",
		);

		await key("k");
		state = await until(
			(s) => s.paths.length === 1 && s.paths[0] === pathB,
			"k moves back to the previous filtered file",
		);
		await key("k");
		state = await until(
			(s) => s.paths.length === 1 && s.paths[0] === pathA,
			"k moves back to the first filtered file",
		);
		await key("k");
		await evaluate(settle);
		state = await refresh();
		checkSame(
			state.paths[0] === pathA,
			"k wrapped before the first filtered file",
		);

		await click('input[aria-label="Filter changed files"]');
		await key("j");
		state = await until(
			(s) => s.filterValue === "j",
			"j types into the filter instead of navigating",
		);
		checkSame(
			state.drawerText.includes("No files match"),
			"filter did not receive the typed j",
		);
		await key("Backspace");
		state = await until(
			(s) => s.filterValue === "" && s.paths[0] === pathA,
			"clearing the filter restores the pinned selection",
		);

		await focusPill(pathA);
		await key("j", 2);
		await evaluate(settle);
		state = await refresh();
		checkSame(state.paths[0] === pathA, "Ctrl+J moved the selection");

		await clickNamed("Load newer fixture input");
		state = await until(
			(s) =>
				s.paths[0] === pathA && enabledNamed(s, "View newer changes") === 1,
			"replacement input exposes View newer changes",
		);
		checkSame(
			state.paths[0] === pathA &&
				state.drawerText.includes("OLD_FIRST") &&
				!state.drawerText.includes("NEWER_FIRST"),
			"replacement input silently replaced the pinned patch",
		);
		await clickNamed("View newer changes");
		state = await until(
			(s) =>
				s.paths[0] === pathA &&
				s.drawerText.includes("NEWER_FIRST") &&
				enabledNamed(s, "View newer changes") === 0,
			"View newer changes shows the replacement patch for the pinned selection",
		);
		probes.firstText = "pinned first hunk NEWER_FIRST";
		probes.secondText = "pinned second hunk NEWER_SECOND";

		await resize(768, 1024);
		state = await until(
			(s) => s.mode === "modal" && s.modal && s.paths[0] === pathA,
			"768 drawer becomes a modal sheet",
		);
		await settledInViewport(768, 1024, "768 modal transfer");
		checkSame(
			state.focusedInDrawer === true,
			"focus is not inside the settled 768 modal drawer",
		);
		state = await until(
			(s) => s.mode === "modal" && s.paths[0] === pathA && s.secondVisible,
			"replacement second hunk is revealed in the modal at 768",
		);
		const modalScrollBeforePrev = state.diffScrollTop;
		checkSame(
			enabledNamed(state, "Previous hunk") === 1,
			"Previous hunk is not enabled exactly once before modal hunk navigation back",
		);
		await clickNamed("Previous hunk");
		state = await until(
			(s) => s.mode === "modal" && s.paths[0] === pathA && s.firstVisible,
			"Previous hunk reveals the replacement first hunk at 768",
		);
		checkSame(
			state.diffScrollTop < modalScrollBeforePrev,
			"Previous hunk did not scroll the modal diff scroller up",
		);
		const modalScrollBeforeNext = state.diffScrollTop;
		checkSame(
			enabledNamed(state, "Next hunk") === 1,
			"Next hunk is not enabled exactly once before repeat modal hunk navigation",
		);
		await clickNamed("Next hunk");
		state = await until(
			(s) => s.mode === "modal" && s.paths[0] === pathA && s.secondVisible,
			"Next hunk reveals the replacement second hunk at 768",
		);
		checkSame(
			state.diffScrollTop > modalScrollBeforeNext,
			"Repeat Next hunk did not scroll the modal diff scroller down",
		);
		await clickNamed("Open source");
		state = await until(
			(s) => s.sources.length === 3 && sameSource(s, expectedSource(1)),
			"768 Open source emits exact occurrence",
		);
		state = await until(
			(s) => s.mode === "none" && s.closes === "1" && s.sources.length === 3,
			"768 Open source suspends the sheet after emitting",
		);

		await clickNamed("Reopen changed files");
		state = await until(
			(s) => s.mode === "modal" && s.modal && s.paths[0] === pathA,
			"reopened sheet at 768",
		);
		await settledInViewport(768, 1024, "reopened sheet at 768");

		await resize(320, 568);
		state = await until(
			(s) => s.mode === "modal" && s.paths[0] === pathA,
			"320 modal sheet keeps the pinned selection",
		);
		await settledInViewport(320, 568, "320 modal transfer");
		checkSame(
			state.drawerBox.width >= 319,
			`320 sheet is not full width: ${JSON.stringify(state.drawerBox)}`,
		);
		checkSame(
			state.longRects > 1 && state.longWithinDrawer,
			`long unified line at 320 wraps within the drawer (rects=${state.longRects} within=${state.longWithinDrawer})`,
		);

		for (const [width, height, mode] of [
			[1280, 800, "aside"],
			[1121, 800, "aside"],
			[1119, 800, "modal"],
			[667, 375, "modal"],
		]) {
			await resize(width, height);
			state = await until(
				(s) => s.mode === mode && s.paths[0] === pathA,
				`drawer mode at ${width}x${height}`,
			);
			await settledInViewport(
				width,
				height,
				`drawer mode at ${width}x${height}`,
			);
		}

		console.log(
			"ChangedFilesDrawer mount ok at 320x568, 667x375, 768x1024, 1119x800, 1121x800, 1280x800 (pinned snapshot, j/k, hunk, copy, open source)",
		);
	},
);
