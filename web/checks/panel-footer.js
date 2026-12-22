(async () => {
	const failures = [];
	const dialog = document.querySelector("dialog[open]");
	if (!dialog) return { ok: false, failures: ["panel: not open"] };
	const head = dialog.querySelector(".panel-head");
	const body = dialog.querySelector(".panel-body");
	const foot = dialog.querySelector(".panel-foot");
	if (!head || !body)
		return { ok: false, failures: ["panel: head or body not found"] };
	const nextFrame = () =>
		new Promise((resolve) => requestAnimationFrame(resolve));
	const inside = (rect, frame) =>
		rect.top >= frame.top - 0.5 &&
		rect.bottom <= frame.bottom + 0.5 &&
		rect.left >= frame.left - 0.5 &&
		rect.right <= frame.right + 0.5;
	const check = (state) => {
		const fail = (text) => failures.push(`${state}: ${text}`);
		if (body.scrollWidth > body.clientWidth + 1)
			fail(`panel body overflows: ${body.scrollWidth} > ${body.clientWidth}`);
		const frame = dialog.getBoundingClientRect();
		const view = { top: 0, bottom: innerHeight, left: 0, right: innerWidth };
		const rtl = getComputedStyle(dialog).direction === "rtl";
		const endGap = rtl ? frame.left : innerWidth - frame.right;
		if (!inside(frame, view))
			fail(
				`dialog ${Math.round(frame.top)}..${Math.round(frame.bottom)} outside 0..${innerHeight}`,
			);
		if (endGap < -0.5 || endGap > 33)
			fail(
				`dialog is not anchored at the inline-end edge: ${Math.round(endGap)}px from the viewport edge`,
			);
		const rootFontSize =
			parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
		if (
			!dialog.classList.contains("wide") &&
			frame.width > 36 * rootFontSize + 1
		)
			fail(`standard dialog is wider than 36rem: ${Math.round(frame.width)}px`);
		if (!inside(head.getBoundingClientRect(), frame))
			fail("head is not inside the dialog");
		if (foot && !inside(foot.getBoundingClientRect(), frame))
			fail("foot is not inside the dialog");
		if (foot && foot.scrollWidth > foot.clientWidth + 1)
			fail(`panel foot overflows: ${foot.scrollWidth} > ${foot.clientWidth}`);
		const available = document.documentElement.clientWidth;
		if (innerWidth <= 320 && Math.abs(frame.width - available) > 1)
			fail(
				`dialog is ${Math.round(frame.width)}px wide at ${innerWidth}px (want the full ${available}px)`,
			);
		if (foot && innerWidth <= 320) {
			const style = getComputedStyle(dialog);
			const start =
				frame.left + dialog.clientLeft + parseFloat(style.paddingLeft);
			const end =
				frame.left +
				dialog.clientLeft +
				dialog.clientWidth -
				parseFloat(style.paddingRight);
			const span = foot.getBoundingClientRect();
			if (Math.abs(span.left - start) > 1 || Math.abs(span.right - end) > 1)
				fail(
					`foot spans ${Math.round(span.left)}..${Math.round(span.right)} at 320px (want the panel width ${Math.round(start)}..${Math.round(end)})`,
				);
		}
		if (dialog.scrollHeight > dialog.clientHeight + 1)
			fail(
				`dialog scrolls (scrollHeight ${dialog.scrollHeight} over clientHeight ${dialog.clientHeight}); only the body may scroll`,
			);
		if (
			body.scrollHeight > body.clientHeight + 1 &&
			!["auto", "scroll"].includes(getComputedStyle(body).overflowY)
		)
			fail("body is taller than its box but is not a scroll region");
		const title = head.querySelector("h2");
		if (!title || !inside(title.getBoundingClientRect(), frame))
			fail("title is not inside the dialog");
		const buttons = [
			...head.querySelectorAll("button"),
			...(foot ? [...foot.querySelectorAll("button")] : []),
		];
		for (const button of buttons) {
			const rect = button.getBoundingClientRect();
			const label = button.textContent.trim();
			if (!inside(rect, frame) || !inside(rect, view))
				fail(
					`${label}: ${Math.round(rect.top)}..${Math.round(rect.bottom)} is not fully inside the dialog and the viewport`,
				);
			const hit = document.elementFromPoint(
				rect.left + rect.width / 2,
				rect.top + rect.height / 2,
			);
			if (hit !== button && !button.contains(hit)) fail(`${label}: occluded`);
		}
	};
	check("open");
	const save = foot?.querySelector("button.point");
	if (save?.firstChild?.nodeType === Node.TEXT_NODE) {
		const label = save.firstChild;
		const original = label.nodeValue;
		label.nodeValue = "Konfigurationseinstellungenübernehmen";
		check("long label");
		label.nodeValue = original;
	}
	const choices = [
		...dialog.querySelectorAll(
			'fieldset input[type="radio"][name$="-provider"]',
		),
	];
	for (const choice of choices) {
		choice.click();
		await nextFrame();
		await nextFrame();
		check(`provider ${choice.value}`);
	}
	return { ok: failures.length === 0, failures };
})();
