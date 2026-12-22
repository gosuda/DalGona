import { runMount } from "./browser.mjs";

const collisionAId = "019c0ffee0alpha가sharedcommonending737";
const collisionBId = "019c0ffee0beta나sharedcommonending737";
const uniqueId = "019c0ffee0unique1";
const longId = "019c0ffee0long001";
const parentId = "019c0ffee0parent1";
const childId = "019c0ffee0child01";
const questionId = "019c0ffee0quest01";
const doneId = "019c0ffee0done001";
const requestOnlyId = "019c0ffee0reqonly";
const expectedIds = [
	collisionAId,
	collisionBId,
	uniqueId,
	longId,
	parentId,
	childId,
	questionId,
	doneId,
	requestOnlyId,
];
const latinChunk = "Parsercleanupwithoutanyspaces";
const hangulChunk = "한국어긴제목입니다이것은줄바꿈";
const longLatin =
	"Parsercleanupwithoutanyspacesinvestigatingtokenizerregressionsacrosslargedirectories";
const longHangul =
	"한국어긴제목입니다이것은줄바꿈이필요한아주긴스레드제목입니다";
const collisionTitle = `${longLatin} ${longHangul}`;
const longTitle = `${longLatin} ${longHangul} ${longLatin}`;
const longProject = "dalgonaVeryLongUnbrokenProjectNameThatKeepsGoingOnAndOn";
const longModel =
	"local/very-long-unbroken-model-name-for-wrappable-testing-0123456789";
const suffixById = {
	[collisionAId]: "가sharedcommonending737",
	[collisionBId]: "나sharedcommonending737",
};

function check(condition, message) {
	if (!condition) throw new Error(message);
}

const snapshot = (probes) => {
	const textOf = (el) => (el.textContent ?? "").replace(/\s+/g, " ").trim();
	const findRange = (rowEl, needle) => {
		const walker = document.createTreeWalker(rowEl, NodeFilter.SHOW_TEXT);
		let node = walker.nextNode();
		while (node !== null) {
			const text = node.nodeValue ?? "";
			const index = text.indexOf(needle);
			if (index !== -1) {
				const range = document.createRange();
				range.setStart(node, index);
				range.setEnd(node, index + needle.length);
				return range;
			}
			node = walker.nextNode();
		}
		return null;
	};
	const counts = document.querySelector("[data-fixture-counts]");
	const rows = [...document.querySelectorAll("[data-thread-row]")].map(
		(rowEl) => {
			const box = rowEl.getBoundingClientRect();
			const withinBox = (rect) =>
				rect.left >= box.left - 1 && rect.right <= box.right + 1;
			const clipped = [];
			for (const el of rowEl.querySelectorAll("*")) {
				if (el.closest(".sr-only")) continue;
				const label = `${el.tagName.toLowerCase()} "${textOf(el).slice(0, 32)}"`;
				if (el.clientWidth > 0 && el.scrollWidth > el.clientWidth + 1) {
					clipped.push(
						`${label} scrolls ${el.scrollWidth} in ${el.clientWidth}`,
					);
				}
				for (const rect of el.getClientRects()) {
					if (rect.width === 0) continue;
					if (!withinBox(rect)) {
						clipped.push(
							`${label} spills ${Math.round(rect.left)}..${Math.round(rect.right)} outside row ${Math.round(box.left)}..${Math.round(box.right)}`,
						);
						break;
					}
				}
			}
			const ranges = (probes[rowEl.getAttribute("data-thread-row")] ?? []).map(
				(needle) => {
					const range = findRange(rowEl, needle);
					const rects = range
						? [...range.getClientRects()].filter((rect) => rect.width > 0)
						: [];
					return {
						needle,
						rects: rects.length,
						within: rects.length > 0 && rects.every(withinBox),
					};
				},
			);
			const whiteSpaceOf = (selector, el = rowEl.querySelector(selector)) =>
				el ? getComputedStyle(el).whiteSpace : "";
			const whiteSpace = {
				button: whiteSpaceOf("button", rowEl),
				identity: whiteSpaceOf(".identity"),
				title: whiteSpaceOf(".title bdi"),
				collision: whiteSpaceOf(".collision"),
				suffix: whiteSpaceOf(".suffix"),
				model: whiteSpaceOf(".model"),
				state: whiteSpaceOf(".state"),
				remaining: whiteSpaceOf(".remaining"),
				time: whiteSpaceOf("time"),
			};
			return {
				id: rowEl.getAttribute("data-thread-row") ?? "",
				suffix: rowEl.getAttribute("data-suffix") ?? "",
				project: rowEl.getAttribute("data-project") ?? "",
				bubbled: rowEl.getAttribute("data-bubbled") ?? "",
				updatedAt: rowEl.getAttribute("data-updated-at") ?? "",
				text: textOf(rowEl),
				box: {
					left: box.left,
					right: box.right,
					width: box.width,
					height: box.height,
				},
				clientWidth: rowEl.clientWidth,
				scrollWidth: rowEl.scrollWidth,
				clipped,
				ranges,
				whiteSpace,
				times: [...rowEl.querySelectorAll("time")].map((el) => ({
					datetime: el.getAttribute("datetime") ?? "",
					text: textOf(el),
				})),
				absolute: [...rowEl.querySelectorAll("[datetime], [title]")].map(
					(el) => el.getAttribute("datetime") ?? el.getAttribute("title") ?? "",
				),
			};
		},
	);
	return {
		innerWidth: window.innerWidth,
		clientWidth: document.documentElement.clientWidth,
		scrollWidth: document.documentElement.scrollWidth,
		countsText: counts ? textOf(counts) : "",
		counts: {
			all: counts?.getAttribute("data-counts-all") ?? "",
			waiting: counts?.getAttribute("data-counts-waiting") ?? "",
			working: counts?.getAttribute("data-counts-working") ?? "",
			done: counts?.getAttribute("data-counts-done") ?? "",
		},
		rows,
	};
};

const focusState = () => {
	const el = document.activeElement;
	const host = el?.closest?.("[data-thread-row]");
	const buttons = [...document.querySelectorAll("button")];
	return {
		tag: el?.tagName ?? "",
		rowId: host?.getAttribute("data-thread-row") ?? "",
		buttonIndex: buttons.indexOf(el),
	};
};

function inspect(snap, width, longHeights) {
	const at = (label) => `${label} at ${width}px`;
	check(
		snap.scrollWidth <= snap.clientWidth + 1,
		`${at("sideways overflow")}: scrollWidth ${snap.scrollWidth} exceeds clientWidth ${snap.clientWidth}`,
	);
	for (const [name, want] of [
		["all", "9"],
		["waiting", "3"],
		["working", "1"],
		["done", "1"],
	]) {
		check(
			snap.counts[name] === want &&
				snap.countsText.includes(
					`${name[0].toUpperCase()}${name.slice(1)} ${want}`,
				),
			`${at("counts")}: ${name} is ${snap.counts[name]} in "${snap.countsText}" (want ${want}, waiting counted at source only)`,
		);
	}
	check(
		snap.rows.length === expectedIds.length,
		`${at("rows")}: found ${snap.rows.length} rows (want ${expectedIds.length})`,
	);
	const byId = new Map(snap.rows.map((row) => [row.id, row]));
	for (const id of expectedIds) {
		check(byId.has(id), `${at("rows")}: missing row ${id}`);
	}
	const checkWhiteSpace = (row, field, want) =>
		check(
			row.whiteSpace[field] === want,
			`${at("white-space")}: ${row.id} ${field} is "${row.whiteSpace[field]}" (want "${want}")`,
		);
	const checkRowGeometry = (row) => {
		check(
			row.box.left >= -0.5 && row.box.right <= width + 0.5,
			`${at("row box")}: ${row.id} spans ${row.box.left}..${row.box.right}`,
		);
		check(
			row.box.width > (width === 320 ? 240 : 400),
			`${at("row box")}: ${row.id} is only ${row.box.width} wide`,
		);
		check(
			row.box.height >= 36,
			`${at("row box")}: ${row.id} is only ${row.box.height} high`,
		);
		check(
			row.scrollWidth <= row.clientWidth + 1,
			`${at("clipped identity")}: ${row.id} scrolls ${row.scrollWidth} in ${row.clientWidth}`,
		);
		check(
			row.clipped.length === 0,
			`${at("clipped identity")}: ${row.id}: ${row.clipped.slice(0, 3).join("; ")}`,
		);
	};
	for (const row of snap.rows) {
		checkRowGeometry(row);
		checkWhiteSpace(row, "button", "nowrap");
		for (const field of ["identity", "title", "model"]) {
			checkWhiteSpace(row, field, "normal");
		}
		for (const field of ["collision", "suffix"]) {
			if (row.whiteSpace[field] !== "") {
				checkWhiteSpace(row, field, "normal");
			}
		}
		if (row.id === childId) {
			for (const field of ["state", "remaining", "time"]) {
				checkWhiteSpace(row, field, "normal");
			}
		}
	}
	const row = (id) => byId.get(id);
	const includes = (id, text, label) =>
		check(
			row(id).text.includes(text),
			`${at(label)}: ${id} reads "${row(id).text}" (missing "${text}")`,
		);
	const monthNames = [
		"Jan",
		"Feb",
		"Mar",
		"Apr",
		"May",
		"Jun",
		"Jul",
		"Aug",
		"Sep",
		"Oct",
		"Nov",
		"Dec",
	];
	const expectDatetime = (id, iso, label) => {
		const found = row(id);
		check(
			found.times.length > 0 && found.times[0].datetime === iso,
			`${at(label)}: ${id} has no absolute datetime "${iso}" in times [${found.times.map((time) => time.datetime).join(", ")}]`,
		);
	};
	const expectAbsolute = (id, iso, label) => {
		const found = row(id);
		const seconds = iso.slice(0, 19);
		const year = iso.slice(0, 4);
		const monthDay = iso.slice(5, 10);
		const pretty = `${monthNames[Number(iso.slice(5, 7)) - 1]} ${Number(iso.slice(8, 10))}`;
		check(
			found.absolute.some(
				(value) =>
					value.startsWith(seconds) ||
					(value.includes(year) &&
						(value.includes(monthDay) || value.includes(pretty))),
			),
			`${at(label)}: ${id} has no absolute time for ${seconds} in [${found.absolute.join(", ")}]`,
		);
	};
	const expectTime = (id, iso, label) => {
		expectDatetime(id, iso, label);
		expectAbsolute(id, iso, label);
	};
	const wrapped = {
		[collisionAId]: [collisionTitle, longModel],
		[collisionBId]: [collisionTitle, longModel],
		[longId]: [longTitle],
		[childId]: [longModel],
	};
	for (const row of snap.rows) {
		for (const range of row.ranges) {
			check(
				range.rects > 0 && range.within,
				`${at("range within row")}: ${row.id} range "${range.needle}" has ${range.rects} rect(s) within=${range.within}`,
			);
			if (width === 320 && wrapped[row.id]?.includes(range.needle)) {
				check(
					range.rects > 1,
					`${at("wrapped range")}: ${row.id} range "${range.needle}" has only ${range.rects} rect(s) at 320px (want > 1)`,
				);
			}
		}
	}

	for (const [id, other] of [
		[collisionAId, collisionBId],
		[collisionBId, collisionAId],
	]) {
		const mine = row(id);
		includes(id, collisionTitle, "collision title");
		check(
			mine.project === longProject && mine.text.includes(longProject),
			`${at("collision project")}: ${id} reads "${mine.text}" (missing project ${longProject})`,
		);
		check(
			mine.suffix === suffixById[id] &&
				Array.from(mine.suffix).length > 8 &&
				mine.suffix !== row(other).suffix,
			`${at("collision suffix")}: ${id} suffix "${mine.suffix}" does not distinctively differ from ${other}`,
		);
		check(
			id.endsWith(mine.suffix) &&
				mine.text.includes(`#${mine.suffix}`) &&
				!mine.text.includes(row(other).suffix),
			`${at("collision suffix")}: ${id} suffix "${mine.suffix}" is not visibly shown in "${mine.text}"`,
		);
		includes(id, longModel, "collision model");
		includes(id, "Ready", "collision state");
		check(
			mine.times.length > 0 && mine.times[0].text !== "",
			`${at("collision age")}: ${id} shows no relative age`,
		);
		expectTime(id, "2023-11-14T23:13:20.000Z", "collision age");
	}

	includes(uniqueId, "Unique parser thread", "absent model title");
	includes(uniqueId, "Model unavailable", "absent model");
	includes(uniqueId, "? Waiting", "absent-state waiting mark");
	includes(uniqueId, "State unavailable", "absent state");
	includes(uniqueId, "needs approval", "absent-state reason");
	includes(uniqueId, "1 more reason", "absent-state remaining");
	check(
		!row(uniqueId).text.includes("more waiting"),
		`${at("absent-state remaining")}: ${uniqueId} reads "${row(uniqueId).text}" (ambiguous "more waiting" wording)`,
	);
	check(
		!row(uniqueId).text.includes("Ready"),
		`${at("absent state")}: ${uniqueId} reads "${row(uniqueId).text}" (missing "State unavailable" or invented "Ready")`,
	);
	check(
		row(uniqueId).suffix === "",
		`${at("unique suffix")}: ${uniqueId} gained suffix "${row(uniqueId).suffix}" without a title collision`,
	);
	expectTime(uniqueId, "2023-11-15T00:10:00.000Z", "absent model age");

	includes(longId, latinChunk, "long Latin title");
	includes(longId, hangulChunk, "long Hangul title");
	includes(longId, longTitle, "long title");
	longHeights[width] = row(longId).box.height;

	includes(childId, "Child approval work", "waiting child title");
	includes(childId, "? Waiting", "waiting child state");
	check(
		row(childId).text.includes("needs approval") ||
			row(childId).text.includes("needs an answer"),
		`${at("waiting child reason")}: ${childId} reads "${row(childId).text}" (missing "needs approval" or "needs an answer")`,
	);
	check(
		row(childId).text.includes("3 more reasons") &&
			!row(childId).text.includes("more waiting"),
		`${at("waiting child remaining")}: ${childId} reads "${row(childId).text}" (missing "3 more reasons" or still says "more waiting")`,
	);
	includes(childId, longModel, "waiting child model");
	expectDatetime(childId, "2023-11-15T00:12:30.000Z", "waiting child age");
	includes(parentId, "Parent parser work", "waiting parent title");
	includes(parentId, "Subagent waiting", "waiting child bubble");
	check(
		row(parentId).bubbled === "true",
		`${at("waiting child bubble")}: ${parentId} is not marked bubbled`,
	);

	includes(questionId, "Waiting", "question state");
	includes(questionId, "needs an answer", "question reason");

	includes(requestOnlyId, "Untitled thread", "request-only title");
	includes(requestOnlyId, "Waiting", "request-only state");
	includes(requestOnlyId, "needs approval", "request-only reason");
	includes(requestOnlyId, "Model unavailable", "request-only absent model");
	check(
		row(requestOnlyId).updatedAt === "" &&
			row(requestOnlyId).times.every(
				(time) => !time.datetime.startsWith("1970"),
			) &&
			!row(requestOnlyId).text.includes("1970"),
		`${at("request-only absent age")}: ${requestOnlyId} invented an age in "${row(requestOnlyId).text}"`,
	);

	includes(doneId, "Finished parser work", "done title");
	includes(doneId, "Done", "done state");
}

const rangeProbes = {
	[collisionAId]: [
		collisionTitle,
		longProject,
		suffixById[collisionAId],
		longModel,
	],
	[collisionBId]: [
		collisionTitle,
		longProject,
		suffixById[collisionBId],
		longModel,
	],
	[longId]: [longTitle],
	[childId]: [longModel, "3 more reasons"],
	[uniqueId]: ["1 more reason"],
};

await runMount("ThreadIdentity", async ({ resize, evaluate, key, click }) => {
	const longHeights = {};
	for (const width of [320, 768, 1280]) {
		await resize(width, 900);
		const snap = await evaluate(snapshot, rangeProbes);
		inspect(snap, width, longHeights);
		await click(`[data-thread-row="${childId}"]`);
		const afterClick = await evaluate(focusState);
		check(
			afterClick.rowId === childId,
			`hit box at ${width}px: clicking waiting child focused row "${afterClick.rowId}"`,
		);
		if (width === 320) {
			await click(`[data-thread-row="${collisionAId}"]`);
			const afterCollisionClick = await evaluate(focusState);
			check(
				afterCollisionClick.rowId === collisionAId,
				`hit box at 320px: clicking collision row focused "${afterCollisionClick.rowId}"`,
			);
		}
	}
	check(
		longHeights[320] > longHeights[1280],
		`long title layout: height at 320px (${longHeights[320]}) does not exceed height at 1280px (${longHeights[1280]})`,
	);

	await resize(768, 900);
	await evaluate(() => {
		document.activeElement?.blur();
	});
	await key("Tab");
	const first = await evaluate(focusState);
	check(
		first.tag === "BUTTON" && first.rowId !== "" && first.buttonIndex >= 0,
		`keyboard focus: first Tab reached ${first.tag} row "${first.rowId}"`,
	);
	await key("Tab");
	const second = await evaluate(focusState);
	check(
		second.tag === "BUTTON" && second.buttonIndex === first.buttonIndex + 1,
		`keyboard focus: second Tab reached button ${second.buttonIndex} (want ${first.buttonIndex + 1})`,
	);
	await key("Tab", 8);
	const back = await evaluate(focusState);
	check(
		back.buttonIndex === first.buttonIndex && back.rowId === first.rowId,
		`keyboard focus: Shift+Tab returned to button ${back.buttonIndex} row "${back.rowId}"`,
	);

	console.log("ThreadIdentity mount ok at 320, 768, 1280 (9 rows)");
});
