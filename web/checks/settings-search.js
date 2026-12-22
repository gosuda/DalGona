import { runMount } from "./mounts/browser.mjs";

function check(condition, message) {
	if (!condition) throw new Error(message);
}

function sameKeys(left, right) {
	return (
		left.length === right.length &&
		[...left].sort().join("\n") === [...right].sort().join("\n")
	);
}

const probe = async (action, arg) => {
	const text = (el) =>
		el === null || el === undefined
			? ""
			: (el.textContent ?? "").replace(/\s+/g, " ").trim();
	const frames = () =>
		new Promise((done) =>
			requestAnimationFrame(() => requestAnimationFrame(done)),
		);
	const dialog =
		[...document.querySelectorAll("dialog[open]")].find(
			(entry) => text(entry.querySelector("h2")) === "/settings",
		) ?? null;
	if (dialog === null) {
		return { open: false, error: "settings dialog is not open" };
	}
	const frame = dialog.getBoundingClientRect();
	const boxOf = (el) => {
		if (el === null || el === undefined) return null;
		const rect = el.getBoundingClientRect();
		const hit =
			rect.width > 0 && rect.height > 0
				? document.elementFromPoint(
						rect.left + rect.width / 2,
						rect.top + rect.height / 2,
					)
				: null;
		return {
			left: rect.left,
			top: rect.top,
			right: rect.right,
			bottom: rect.bottom,
			width: rect.width,
			height: rect.height,
			visible:
				rect.width > 0 &&
				rect.height > 0 &&
				el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }),
			hit: hit !== null && (hit === el || el.contains(hit)),
			insideDialog:
				rect.left >= frame.left - 0.5 &&
				rect.top >= frame.top - 0.5 &&
				rect.right <= frame.right + 0.5 &&
				rect.bottom <= frame.bottom + 0.5,
			inViewport:
				rect.left >= -0.5 &&
				rect.top >= -0.5 &&
				rect.right <= innerWidth + 0.5 &&
				rect.bottom <= innerHeight + 0.5,
		};
	};
	const nameOf = (el) => {
		if (el === null || el === undefined) return "";
		const labelled = el.getAttribute("aria-labelledby");
		if (labelled !== null && labelled !== "") {
			const joined = labelled
				.split(/\s+/)
				.map((id) => text(document.getElementById(id)))
				.join(" ")
				.trim();
			if (joined !== "") return joined;
		}
		const aria = el.getAttribute("aria-label");
		if (aria !== null && aria.trim() !== "") return aria.trim();
		for (const label of el.labels ?? []) {
			if (text(label) !== "") return text(label);
		}
		return text(el);
	};
	const findSearch = () =>
		[...dialog.querySelectorAll("input, textarea")].find(
			(entry) => nameOf(entry) === "Search settings",
		) ?? null;
	const findSave = () =>
		[...dialog.querySelectorAll("button")].find(
			(entry) => text(entry) === "Save",
		) ?? null;
	const navBoxes = () =>
		[...dialog.querySelectorAll("nav a")].map((entry) => boxOf(entry));
	const rowShown = (row) => {
		const rect = row.getBoundingClientRect();
		return (
			rect.width > 0 &&
			rect.height > 0 &&
			row.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })
		);
	};
	const rows = () =>
		[...dialog.querySelectorAll("[data-setting-row]")].map((row) => {
			const select = row.querySelector("select");
			let current = "";
			if (select !== null && select.selectedIndex >= 0) {
				const option = select.options[select.selectedIndex];
				current = option === undefined ? "" : text(option);
			}
			const section = row.closest("section");
			const visible = rowShown(row);
			const captions = visible
				? [
						...[...row.querySelectorAll('input[type="checkbox"]')].flatMap(
							(input) => [...(input.labels ?? [])].map((label) => text(label)),
						),
						text(row.querySelector(".settings-row-extra")),
						text(row.querySelector(".unit")),
					].filter((caption) => caption !== "")
				: [];
			return {
				key: row.getAttribute("data-setting-row") ?? "",
				title: text(row.querySelector(".settings-row-title")),
				description: text(row.querySelector(".settings-row-description")),
				group: text(section === null ? null : section.querySelector("h3")),
				current,
				captions,
				visible,
			};
		});
	const visibleKeys = () =>
		rows()
			.filter((row) => row.visible)
			.map((row) => row.key);
	const setQuery = (search, value) => {
		search.value = value;
		search.dispatchEvent(new Event("input", { bubbles: true }));
	};
	if (action === "snapshot") {
		return {
			open: true,
			rows: rows(),
			nav: [...dialog.querySelectorAll("nav a")].map((entry) => ({
				text: text(entry),
				...boxOf(entry),
			})),
			search: boxOf(findSearch()),
			save: boxOf(findSave()),
			dialog: { width: frame.width, height: frame.height },
		};
	}
	if (action === "measure") {
		const search = findSearch();
		if (search === null) {
			return { error: "no field with accessible name Search settings" };
		}
		const searchBox = boxOf(search);
		const saveBox = boxOf(findSave());
		if (
			searchBox === null ||
			saveBox === null ||
			!searchBox.visible ||
			!saveBox.visible ||
			!saveBox.hit
		) {
			return {
				error: `settings not settled visible before query: search=${JSON.stringify(searchBox)} save=${JSON.stringify(saveBox)}`,
			};
		}
		search.focus();
		setQuery(search, "");
		await frames();
		const start = performance.now();
		setQuery(search, arg);
		await frames();
		const afterSave = boxOf(findSave());
		return {
			elapsed: performance.now() - start,
			value: search.value,
			visibleKeys: visibleKeys(),
			saveVisible: afterSave?.visible === true,
		};
	}
	if (action === "apply") {
		const search = findSearch();
		if (search === null) {
			return { error: "no field with accessible name Search settings" };
		}
		setQuery(search, arg);
		await frames();
		return {
			value: search.value,
			visibleKeys: visibleKeys(),
			search: boxOf(search),
			save: boxOf(findSave()),
			nav: navBoxes(),
			docScroll: document.documentElement.scrollWidth,
			docClient: document.documentElement.clientWidth,
		};
	}
	if (action === "clear") {
		const button =
			[...dialog.querySelectorAll("button")].find(
				(entry) => nameOf(entry) === "Clear search",
			) ?? null;
		const box = boxOf(button);
		if (button === null || box === null || !box.visible) {
			return { found: false, error: "Clear search is not visible" };
		}
		button.click();
		await frames();
		const search = findSearch();
		return {
			found: true,
			value: search === null ? null : search.value,
			visibleKeys: visibleKeys(),
		};
	}
	return { error: `unknown probe action ${String(action)}` };
};

await runMount("Panel", async ({ resize, evaluate, click }) => {
	await resize(1280, 800);
	await click("#opener-settings");
	let ready = null;
	let previous = null;
	let settled = false;
	for (let attempt = 0; attempt < 400; attempt++) {
		const snap = await evaluate(probe, "snapshot");
		ready = snap;
		if (
			snap.open === true &&
			snap.search !== null &&
			snap.save !== null &&
			previous !== null &&
			previous.save !== null &&
			snap.search.visible &&
			snap.save.visible &&
			snap.save.hit &&
			snap.save.insideDialog &&
			snap.nav.length === 4 &&
			snap.nav.every((entry) => entry.visible && entry.insideDialog) &&
			Math.abs(snap.save.width - previous.save.width) <= 0.01 &&
			Math.abs(snap.save.height - previous.save.height) <= 0.01 &&
			Math.abs(snap.dialog.width - previous.dialog.width) <= 0.01 &&
			Math.abs(snap.dialog.height - previous.dialog.height) <= 0.01
		) {
			settled = true;
			break;
		}
		if (snap.open === true) previous = snap;
		await new Promise((resolve) => setTimeout(resolve, 25));
	}
	check(
		settled,
		`settings never settled visible with Save hit-testable: ${JSON.stringify(ready).slice(0, 600)}`,
	);
	check(
		ready.rows.length > 0 &&
			ready.rows.every((row) => row.title !== "" && row.group !== ""),
		`published settings labels incomplete: ${JSON.stringify(ready.rows).slice(0, 600)}`,
	);
	const navLabels = ready.nav.map((entry) => entry.text);
	const wantedNav = ["Execution", "Appearance", "Features", "Notifications"];
	check(
		sameKeys(navLabels, wantedNav),
		`section navigation differs: ${navLabels.join(",")}`,
	);
	for (const label of wantedNav) {
		check(
			ready.rows.some((row) => row.group === label),
			`no published settings rows in group ${label}`,
		);
	}
	const allRows = ready.rows;
	const expectedKeysFor = (query) => {
		const tokens = query
			.toLowerCase()
			.split(/\s+/)
			.filter((token) => token !== "");
		return allRows
			.filter((row) => {
				const haystack = [
					row.group,
					row.title,
					row.description,
					row.current,
					...row.captions,
				]
					.join("\n")
					.toLowerCase();
				return tokens.every((token) => haystack.includes(token));
			})
			.map((row) => row.key);
	};
	const byQuery = new Map();
	const addQuery = (query, expected) => {
		const key = query.toLowerCase();
		if (query !== "" && !byQuery.has(key))
			byQuery.set(key, { query, expected });
	};
	for (const label of wantedNav) {
		const row = allRows.find((entry) => entry.group === label);
		if (row !== undefined) addQuery(row.title, row.key);
	}
	for (const row of allRows) addQuery(row.title, row.key);
	for (const row of allRows) {
		const words = row.title.split(/\s+/).filter((word) => word !== "");
		if (words.length > 0) {
			addQuery((words[words.length - 1] ?? "").toLowerCase(), row.key);
			addQuery((words[0] ?? "").toLowerCase(), row.key);
		}
	}
	const queries = [...byQuery.values()].slice(0, 20);
	check(
		queries.length === 20,
		`expected 20 distinct queries from published labels, got ${queries.length}: ${queries.map((entry) => entry.query).join(", ")}`,
	);
	const groupsSeen = new Set(
		queries.map(
			(entry) => allRows.find((row) => row.key === entry.expected)?.group ?? "",
		),
	);
	for (const label of wantedNav) {
		check(groupsSeen.has(label), `queries do not exercise group ${label}`);
	}
	const elapsed = [];
	const failures = [];
	for (const { query, expected } of queries) {
		const wanted = expectedKeysFor(query);
		if (!wanted.includes(expected)) {
			failures.push(
				`query "${query}": oracle excludes its own source row ${expected}`,
			);
			continue;
		}
		const hidden = allRows
			.map((row) => row.key)
			.find((key) => !wanted.includes(key));
		const result = await evaluate(probe, "measure", query);
		check(
			result.error === undefined,
			`query "${query}": ${String(result.error)}`,
		);
		elapsed.push(result.elapsed);
		console.log(
			`settings-search ${JSON.stringify(query)}: ${result.elapsed.toFixed(1)}ms`,
		);
		if (result.value !== query) {
			failures.push(`query "${query}": search value is "${result.value}"`);
		}
		if (!result.visibleKeys.includes(expected)) {
			failures.push(
				`query "${query}": expected row ${expected} is not visible`,
			);
		}
		if (hidden !== undefined && result.visibleKeys.includes(hidden)) {
			failures.push(
				`query "${query}": nonmatching row ${hidden} is still visible`,
			);
		}
		const missing = wanted.filter((key) => !result.visibleKeys.includes(key));
		if (missing.length > 0) {
			failures.push(
				`query "${query}": matching rows not visible: ${missing.join(", ")}`,
			);
		}
		const extra = result.visibleKeys.filter((key) => !wanted.includes(key));
		if (extra.length > 0) {
			failures.push(
				`query "${query}": visible rows outside oracle matches: ${extra.join(", ")}`,
			);
		}
		if (result.saveVisible !== true) {
			failures.push(`query "${query}": Save is not visible during search`);
		}
	}
	const sorted = [...elapsed].sort((a, b) => a - b);
	const median = (sorted[9] + sorted[10]) / 2;
	const p95 = sorted[Math.max(0, Math.ceil((95 * sorted.length) / 100) - 1)];
	const p99 = sorted[Math.max(0, Math.ceil((99 * sorted.length) / 100) - 1)];
	const max = sorted[sorted.length - 1];
	console.log(
		`settings-search median over ${elapsed.length} queries: ${median.toFixed(1)}ms p95: ${p95.toFixed(1)}ms p99: ${p99.toFixed(1)}ms max: ${max.toFixed(1)}ms`,
	);
	check(
		elapsed.length === 20,
		`expected 20 measurements, got ${elapsed.length}`,
	);
	const slow = elapsed
		.map((value, index) => ({ query: queries[index].query, value }))
		.filter((entry) => entry.value > 150);
	check(
		slow.length === 0,
		`queries over 150ms: ${slow.map((entry) => `${JSON.stringify(entry.query)} ${entry.value.toFixed(1)}ms`).join(", ")}`,
	);
	check(median < 100, `median ${median.toFixed(1)}ms is not under 100ms`);
	check(failures.length === 0, failures.join("; "));
	const noMatch = await evaluate(probe, "apply", "zzsettingssearchnomatch");
	check(
		noMatch.error === undefined &&
			noMatch.visibleKeys.length === 0 &&
			noMatch.search?.visible === true,
		`nonmatching query did not clear visible rows: ${JSON.stringify(noMatch).slice(0, 400)}`,
	);
	const cleared = await evaluate(probe, "clear");
	check(
		cleared.found === true,
		`Clear search action not found visible while a query was active: ${JSON.stringify(cleared)}`,
	);
	check(
		cleared.value === "" &&
			sameKeys(
				cleared.visibleKeys,
				allRows.map((row) => row.key),
			),
		`Clear search did not restore the full list: ${JSON.stringify(cleared).slice(0, 400)}`,
	);
	console.log(
		`settings-search clear: value=${JSON.stringify(cleared.value)} visibleRows=${cleared.visibleKeys.length}`,
	);
	await resize(320, 568);
	let narrowSettled = false;
	for (let attempt = 0; attempt < 160; attempt++) {
		const snap = await evaluate(probe, "snapshot");
		if (
			snap.open === true &&
			snap.save !== null &&
			snap.save.visible &&
			snap.save.hit &&
			snap.save.insideDialog &&
			snap.save.inViewport &&
			snap.nav.length === 4 &&
			snap.nav.every((entry) => entry.visible && entry.insideDialog)
		) {
			narrowSettled = true;
			break;
		}
		await new Promise((resolve) => setTimeout(resolve, 25));
	}
	check(narrowSettled, "settings never settled visible at 320 width");
	const themeRow = allRows.find((row) => row.title.toLowerCase() === "theme");
	check(themeRow !== undefined, 'no published row titled "Theme"');
	const wantedNarrow = expectedKeysFor(themeRow.title);
	const narrow = await evaluate(probe, "apply", themeRow.title);
	check(
		narrow.error === undefined,
		`narrow settings search: ${String(narrow.error)}`,
	);
	check(
		sameKeys(narrow.visibleKeys, wantedNarrow),
		`narrow query "${themeRow.title}": visible rows ${narrow.visibleKeys.join(", ")} differ from oracle ${wantedNarrow.join(", ")}`,
	);
	check(
		narrow.save !== null &&
			narrow.save.visible === true &&
			narrow.save.hit === true &&
			narrow.save.insideDialog === true &&
			narrow.save.inViewport === true,
		`narrow Save is not visible, hit-testable and inside the dialog: ${JSON.stringify(narrow.save)}`,
	);
	check(
		narrow.search !== null &&
			narrow.search.visible === true &&
			narrow.search.insideDialog === true,
		`narrow Search settings field is not visible inside the dialog: ${JSON.stringify(narrow.search)}`,
	);
	check(
		narrow.nav.length === 4 &&
			narrow.nav.every(
				(entry) => entry?.visible === true && entry?.insideDialog === true,
			),
		`narrow navigation escapes the dialog: ${JSON.stringify(narrow.nav)}`,
	);
	check(
		narrow.docScroll <= narrow.docClient + 1,
		`narrow page overflows sideways: ${narrow.docScroll} in ${narrow.docClient}`,
	);
	console.log(
		`settings-search narrow 320x568: saveHit=${narrow.save.hit} saveInDialog=${narrow.save.insideDialog} doc=${narrow.docScroll}/${narrow.docClient}`,
	);
	console.log("settings-search ok");
});
