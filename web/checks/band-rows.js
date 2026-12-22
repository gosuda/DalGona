(async () => {
	const failures = [];
	const frame = () => new Promise((resolve) => requestAnimationFrame(resolve));
	const text = (node) => node?.textContent.replace(/\s+/g, " ").trim() ?? "";
	function expect(ok, message) {
		if (!ok) throw new Error(message);
	}
	function visible(node, box) {
		return (
			node?.checkVisibility({
				opacityProperty: true,
				visibilityProperty: true,
			}) &&
			box.width > 0 &&
			box.height > 0 &&
			box.left >= -0.5 &&
			box.top >= -0.5 &&
			box.right <= innerWidth + 0.5 &&
			box.bottom <= innerHeight + 0.5 &&
			[box.left + 1, (box.left + box.right) / 2, box.right - 1].every((x) =>
				node.contains(document.elementFromPoint(x, (box.top + box.bottom) / 2)),
			)
		);
	}
	function readable(node, label) {
		const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
		const range = document.createRange();
		let remaining = label.replace(/\s/g, "");
		expect(remaining, "Empty label");
		while (walker.nextNode()) {
			const part = walker.currentNode;
			let offset = 0;
			for (const char of part.data) {
				offset += char.length;
				if (/\s/.test(char)) continue;
				range.setStart(part, offset - char.length);
				range.setEnd(part, offset);
				expect(
					remaining.startsWith(char) &&
						visible(part.parentElement, range.getBoundingClientRect()),
					`Cannot read ${label}`,
				);
				remaining = remaining.slice(char.length);
				if (!remaining) return;
			}
		}
		throw new Error(`Missing text: ${label}`);
	}
	const placed = [];
	const rows = [];
	function place(name, node) {
		const box = node?.getBoundingClientRect();
		expect(visible(node, box), `${name}: missing, clipped or covered`);
		const intersects = (r) =>
			Math.min(r.bottom, box.bottom) > Math.max(r.top, box.top) + 0.5;
		for (const other of placed) {
			expect(
				!intersects(other.box) ||
					box.left >= other.box.right - 0.5 ||
					box.right <= other.box.left + 0.5,
				`${name} overlaps ${other.name}`,
			);
		}
		placed.push({ name, box });
		const row = rows.find(intersects);
		if (row) {
			row.top = Math.max(row.top, box.top);
			row.bottom = Math.min(row.bottom, box.bottom);
		} else rows.push({ top: box.top, bottom: box.bottom });
		return { box, row: row ?? rows.at(-1) };
	}
	function statusLine(item, id) {
		const glyph = item.querySelector('.glyph[role="img"]');
		const label = glyph?.getAttribute("aria-label")?.trim();
		const auto = item.querySelector(".effort-auto");
		const field = (selector) => text(item.querySelector(selector));
		if (id === "model") {
			const button = item.querySelector("button");
			const model = text(button);
			expect(model && model !== "Choose a model", "Missing selected model");
			expect(button.matches(":enabled"), "Selected model is disabled");
			return `model ${model}`;
		}
		if (id === "mark") {
			expect(
				field(".candy-word") && item.querySelector("img, svg"),
				"Missing mark icon or label",
			);
			return `mark dalgona · ${field(".candy-word")}`;
		}
		if (id === "effort" && !glyph) {
			expect(text(auto), "Missing effort");
			return `effort ${text(auto)}`;
		}
		expect(text(glyph) && label, `${id}: missing icon or label`);
		return iconLine(id, glyph, label, field);
	}
	function iconLine(id, glyph, label, field) {
		if (id === "folder") {
			expect(label === glyph.title, "Wrong folder");
			return `folder ${label}`;
		}
		if (id === "queue") {
			const count = field(".count");
			expect(
				/^\d+$/.test(count) &&
					label === `${count} follow-up${count === "1" ? "" : "s"} queued`,
				"Wrong queue count",
			);
			return label;
		}
		if (id === "context") {
			const percent = field(".percent");
			expect(
				/^\d+%$/.test(percent) && label === `Context ${percent} used`,
				"Wrong context percentage",
			);
		}
		if (field(".effort-auto"))
			expect(label === `Effort ${field(".effort-auto")}`, "Wrong auto effort");
		const line = label.replace(/^./, (c) => c.toLowerCase());
		expect(line.startsWith(`${id} `), `Wrong ${id} label`);
		return line;
	}
	function checkFolds(ids, shown, policy) {
		let retained;
		for (const id of ["folder", "queue", "effort", "mark", ...policy]) {
			if (!ids.includes(id)) continue;
			expect(!retained || shown.has(id), `${id} folded before ${retained}`);
			if (shown.has(id) && !policy.includes(id)) retained = id;
		}
	}
	function measureBand(band, title) {
		const order = [
			"model",
			"effort",
			"approval",
			"sandbox",
			"folder",
			"queue",
			"context",
			"mark",
		];
		const items = [...band.querySelectorAll("[data-item]")];
		const ids = items.map((item) => item.dataset.item);
		const shown = new Set(
			items
				.filter((item) => getComputedStyle(item).display !== "none")
				.map((item) => item.dataset.item),
		);
		for (const id of ["model", "approval", "sandbox", "mark"])
			expect(ids.includes(id), `Missing ${id}`);
		expect(shown.has("model"), "Model folded");
		const policy = ["approval", "sandbox", "context"];
		checkFolds(ids, shown, policy);
		const values = new Map([["context", "context unavailable"]]);
		let last;
		for (const [i, item] of items.entries()) {
			const id = ids[i];
			expect(
				order.indexOf(id) > order.indexOf(ids[i - 1]),
				`${id}: unknown, duplicate or reversed`,
			);
			values.set(id, statusLine(item, id));
			if (!shown.has(id)) continue;
			const parts = item.querySelectorAll(
				"dd button, .glyph, .count, .percent, .effort-auto, .candy-word, img, svg",
			);
			for (const part of parts) {
				const { box, row } = place(id, part);
				expect(
					!last ||
						box.top >= last.bottom - 0.5 ||
						(box.bottom > last.top && box.left >= last.right - 0.5),
					`${id}: reversed band`,
				);
				row.right = box.right;
				last = box;
				if (id === "model")
					readable(
						part,
						Array.from(text(part))
							.slice(0, policy.some((key) => shown.has(key)) ? 8 : 1)
							.join(""),
					);
				else if (!part.matches("img, svg")) readable(part, text(part));
			}
		}
		const style = getComputedStyle(band);
		const edge =
			band.getBoundingClientRect().right -
			parseFloat(style.paddingRight) -
			parseFloat(style.borderRightWidth);
		for (const row of rows)
			if (row.right !== undefined)
				expect(Math.abs(row.right - edge) <= 0.5, "Band is not right aligned");
		return [
			`thread ${title}`,
			...order.filter((id) => values.has(id)).map((id) => values.get(id)),
		];
	}
	function measureHeader(header, more, title, state) {
		const wide =
			innerWidth >= 1280 &&
			parseFloat(getComputedStyle(document.documentElement).fontSize) <= 16;
		const bounds = header.getBoundingClientRect();
		expect(
			visible(header, bounds) && (!wide || bounds.height <= 64),
			`Clipped or oversized header: ${bounds.height}px`,
		);
		const heading = header.querySelector(".identity-row .title");
		const tag = header.querySelector(
			".identity-row > .tag, .identity-row > .failed",
		);
		place("title", heading);
		expect(heading.title === title, "Wrong thread title");
		readable(heading, Array.from(title).slice(0, 12).join(""));
		place("state", tag);
		readable(tag, text(tag).startsWith("?") ? `? ${state}` : state);
		place("More", more);
		readable(more, "More");
		expect(rows.length <= (wide ? 1 : 2), `Header: ${rows.length} rows`);
		return wide;
	}
	async function inspectDrawerActions(menu) {
		const buttons = [...menu.querySelectorAll("button")];
		for (const name of ["Commands", "Settings"]) {
			const action = buttons.find((button) => text(button) === name);
			expect(action?.matches(":enabled"), `Missing or disabled ${name}`);
			action.scrollIntoView({ block: "nearest", behavior: "instant" });
			await frame();
			expect(
				visible(action, action.getBoundingClientRect()),
				`${name}: clipped or covered`,
			);
			readable(action, name);
		}
	}
	async function inspectStatus(summary, details, wide, lines) {
		place("Status", summary);
		readable(summary, "Status");
		expect(rows.length <= (wide ? 1 : 2), `Header: ${rows.length} rows`);
		summary.click();
		await frame();
		expect(details.open, "Status did not open");
		const entries = details.querySelectorAll(".band-groups li");
		expect(
			entries.length === lines.length,
			`Status: ${entries.length} entries, expected ${lines.length}`,
		);
		for (const [i, entry] of entries.entries()) {
			entry.scrollIntoView({ block: "center", behavior: "instant" });
			expect(
				text(entry) === lines[i] &&
					visible(entry, entry.getBoundingClientRect()),
				`Status: expected visible ${lines[i]}`,
			);
			readable(entry, lines[i]);
		}
	}
	try {
		expect(
			innerWidth > 640,
			`Viewport ${innerWidth}px: expected wider than 640px`,
		);
		const threads = 'nav[aria-label="Conversation threads"] button.thread';
		if (!document.querySelector(`${threads}[aria-current="true"]`)) {
			document.querySelector(threads)?.click();
			const deadline = performance.now() + 5000;
			while (
				document.querySelector('[aria-label="Message composer"] textarea')
					?.disabled !== false
			) {
				expect(performance.now() < deadline, "Thread did not open");
				await frame();
			}
		}
		await document.fonts.ready;
		await frame();
		const match = document.title.match(
			/^dalgona · (.+) · (?:\?\s*)?(Working|Waiting|Done|Stopped|Failed|Ready|Offline)\b/,
		);
		expect(match, `Unexpected thread title: ${document.title}`);
		const [, title, state] = match;
		const header = document.querySelector(".thread-head");
		const more = header?.querySelector(
			'button[popovertarget="thread-actions"]',
		);
		const menu = more?.popoverTargetElement;
		const band = header?.querySelector(".status-band .band");
		const details = band?.parentElement.querySelector("details.band-more");
		const summary = details?.querySelector("summary");
		expect(
			menu && !more.disabled && text(more) === "More" && summary,
			"Missing More button, actions popover or Status disclosure",
		);
		const wasOpen = menu.matches(":popover-open");
		const statusOpen = details.open;
		const pageScroll = { left: scrollX, top: scrollY, behavior: "instant" };
		const offsets = [menu, ...details.querySelectorAll("ul")].map((node) => ({
			node,
			top: node.scrollTop,
		}));
		try {
			if (wasOpen) menu.hidePopover();
			details.open = false;
			await frame();
			const wide = measureHeader(header, more, title, state);
			more.click();
			await frame();
			expect(menu.matches(":popover-open"), "More did not open");
			if (matchMedia("(max-width: 52rem)").matches) {
				await inspectDrawerActions(menu);
				menu.scrollTop = 0;
				window.scrollTo(pageScroll);
			}
			if (menu.contains(band)) {
				expect(
					matchMedia("(max-height: 28rem)").matches,
					"Band only available in More",
				);
				placed.length = rows.length = 0;
			} else {
				menu.hidePopover();
				await frame();
			}
			const lines = measureBand(band, title);
			await inspectStatus(summary, details, wide, lines);
		} finally {
			for (const { node, top } of offsets) node.scrollTop = top;
			details.open = statusOpen;
			menu.togglePopover(wasOpen);
			await frame();
			for (const { node, top } of offsets) node.scrollTop = top;
			window.scrollTo(pageScroll);
		}
	} catch (error) {
		failures.push(error.message);
	}
	return { ok: failures.length === 0, failures };
})();
