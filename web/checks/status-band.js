(async () => {
	const failures = [];
	const threads = 'nav[aria-label="Conversation threads"] button.thread';
	const composer = () =>
		document.querySelector('[aria-label="Message composer"] textarea');
	const first = document.querySelector(threads);
	const current = document.querySelector(`${threads}[aria-current="true"]`);
	if (first && !current) {
		first.click();
		for (let i = 0; i < 100 && composer()?.disabled !== false; i++) {
			await new Promise((resolve) => setTimeout(resolve, 50));
		}
	}
	const band = document.querySelector(".status-band");
	if (!band) return { ok: false, failures: ["status band: not found"] };
	const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
	if (innerWidth > 40 * rem)
		return {
			ok: false,
			failures: [
				`viewport: ${innerWidth}x${innerHeight} (want 40rem or narrower)`,
			],
		};
	const shown = (id) => {
		const item = band.querySelector(`[data-item="${id}"]`);
		return item !== null && getComputedStyle(item).display !== "none";
	};
	const model = band.querySelector(".model-button");
	const summary = band.querySelector(".band-more summary");
	const disclosure = summary?.closest("details");
	const details = [];
	if (disclosure) {
		const wasOpen = disclosure.open;
		if (!wasOpen) summary.click();
		try {
			await new Promise((resolve) => requestAnimationFrame(resolve));
			if (!disclosure.open) failures.push("Status: did not open");
			for (const item of disclosure.querySelectorAll(".band-groups li")) {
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
					details.push(item.textContent.trim());
			}
		} finally {
			if (disclosure.open !== wasOpen) {
				summary.click();
				await new Promise((resolve) => requestAnimationFrame(resolve));
			}
		}
	}
	if (!shown("model") || !model?.getClientRects().length)
		failures.push("model: not visible");
	if (
		!summary?.getClientRects().length ||
		summary.textContent.trim() !== "Status"
	)
		failures.push("Status: disclosure not visible");
	const policy = ["approval", "sandbox", "context"];
	for (const id of policy) {
		if (!band.querySelector(`[data-item="${id}"]`))
			failures.push(`${id}: missing band item`);
	}
	let visible = "";
	for (const id of ["folder", "queue", "effort", "mark", ...policy]) {
		if (!band.querySelector(`[data-item="${id}"]`)) continue;
		if (shown(id)) {
			visible = id;
			continue;
		}
		if (visible && !policy.includes(visible))
			failures.push(`${id}: folded before ${visible}`);
		if (
			!details.some((text) =>
				id === "queue" ? text.endsWith(" queued") : text.startsWith(`${id} `),
			)
		)
			failures.push(`${id}: folded without a Status entry`);
	}
	if (model && !details.includes(`model ${model.textContent.trim()}`))
		failures.push("model: full label missing from Status");
	if (policy.some(shown)) {
		const canvas = document.createElement("canvas").getContext("2d");
		for (const control of band.querySelectorAll("button, summary")) {
			const style = getComputedStyle(control);
			canvas.font = style.font;
			const label = Array.from(control.textContent.trim());
			const prefix = label.slice(0, 8).join("") + (label.length > 8 ? "…" : "");
			const available =
				control.clientWidth -
				parseFloat(style.paddingLeft) -
				parseFloat(style.paddingRight);
			if (
				control.scrollWidth > control.clientWidth + 1 &&
				available + 1 < canvas.measureText(prefix).width
			)
				failures.push(
					`${label.join("")}: shortened below eight characters before policy and context folded`,
				);
		}
	}
	const shell = document.querySelector(".shell");
	if (shell && shell.scrollWidth > window.innerWidth) {
		failures.push(
			`shell: scrollWidth ${shell.scrollWidth} above ${window.innerWidth}`,
		);
	}
	return { ok: failures.length === 0, failures };
})();
