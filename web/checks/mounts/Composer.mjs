import { runMount } from "./browser.mjs";

function check(ok, message) {
	if (!ok) throw new Error(message);
}

const snapshot = () => {
	const norm = (el) => (el?.textContent ?? "").replace(/\s+/g, " ").trim();
	const boxOf = (el) => {
		if (el === null || el === undefined) return null;
		const r = el.getBoundingClientRect();
		let left = Math.max(r.left, 0);
		let top = Math.max(r.top, 0);
		let right = Math.min(r.right, document.documentElement.clientWidth);
		let bottom = Math.min(r.bottom, document.documentElement.clientHeight);
		for (let node = el; node !== null; node = node.parentElement) {
			const style = getComputedStyle(node);
			const box = node.getBoundingClientRect();
			const clipX =
				(node !== el && style.overflowX !== "visible") ||
				style.clipPath !== "none";
			const clipY =
				(node !== el && style.overflowY !== "visible") ||
				style.clipPath !== "none";
			if (clipX) {
				left = Math.max(
					left,
					box.left + (Number.parseFloat(style.borderLeftWidth) || 0),
				);
				right = Math.min(
					right,
					box.right - (Number.parseFloat(style.borderRightWidth) || 0),
				);
			}
			if (clipY) {
				top = Math.max(
					top,
					box.top + (Number.parseFloat(style.borderTopWidth) || 0),
				);
				bottom = Math.min(
					bottom,
					box.bottom - (Number.parseFloat(style.borderBottomWidth) || 0),
				);
			}
		}
		const visible =
			r.width > 0 &&
			r.height > 0 &&
			right > left &&
			bottom > top &&
			el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true });
		return {
			left: r.left,
			top: r.top,
			right: r.right,
			bottom: r.bottom,
			width: r.width,
			height: r.height,
			visible,
		};
	};
	const fields = [...document.querySelectorAll("#prompt")];
	const field = fields[0] ?? null;
	const dock = document.querySelector("[data-dock]");
	const composer = document.querySelector(".composer");
	const pasteSource = document.querySelector("[data-paste-source]");
	const active = document.activeElement;
	return {
		clientWidth: document.documentElement.clientWidth,
		scrollWidth: document.documentElement.scrollWidth,
		promptCount: fields.length,
		label: norm(document.querySelector('label[for="prompt"]')),
		labelBox: boxOf(document.querySelector('label[for="prompt"]')),
		value: field?.value ?? null,
		caret: field === null ? null : field.selectionStart,
		fieldDisabled: field?.disabled ?? null,
		fieldBox: boxOf(field),
		dockBox: boxOf(dock),
		composerBox: boxOf(composer),
		helpBox: boxOf(document.querySelector("#composer-help")),
		helpText: norm(document.querySelector("#composer-help")),
		helpDescribedBy: field?.getAttribute("aria-describedby") ?? "",
		errorText: norm(document.querySelector("#composer-error")),
		errorBox: boxOf(document.querySelector("#composer-error")),
		buttons: [...document.querySelectorAll(".composer button")].map((b) => ({
			text: norm(b),
			disabled: b.disabled === true,
			submit: b.type === "submit",
			box: boxOf(b),
		})),
		menu:
			document.querySelector(".picker-menu") === null
				? null
				: {
						label:
							document
								.querySelector(".picker-menu")
								?.getAttribute("aria-label") ?? "",
						items: [
							...document.querySelectorAll(
								".picker-menu [role='menuitemradio']",
							),
						].map((b) => norm(b)),
					},
		historyOpen:
			boxOf(document.querySelector(".history-search"))?.visible ?? false,
		active: {
			id: active?.id ?? "",
			text: norm(active).slice(0, 60),
			placeholder: active?.getAttribute?.("placeholder") ?? "",
			inMenu: active?.closest?.(".picker-menu") !== null,
		},
		pasteSource:
			pasteSource === null
				? null
				: {
						value: pasteSource.value ?? null,
						selectionStart: pasteSource.selectionStart ?? null,
						selectionEnd: pasteSource.selectionEnd ?? null,
					},
		queue: [...document.querySelectorAll(".queue li")].map((li) => norm(li)),
		chips: [...document.querySelectorAll(".chips .chip")].map((chip) =>
			norm(chip),
		),
		events: [...document.querySelectorAll("[data-event-log] li")].map((li) =>
			norm(li),
		),
	};
};

const findButton = (snap, text) =>
	snap.buttons.find((b) => b.text === text && b.box !== null && b.box.visible);
const buttonByText = (snap, text, label) => {
	const found = findButton(snap, text);
	check(found !== undefined, `${label}: button "${text}" is not visible`);
	return found;
};

const findButtonPrefix = (snap, prefix) =>
	snap.buttons.find((b) => b.text.startsWith(prefix) && b.box?.visible);
const buttonByPrefix = (snap, prefix, label) => {
	const found = findButtonPrefix(snap, prefix);
	check(found !== undefined, `${label}: button "${prefix}…" is not visible`);
	return found;
};

const sameDraft = (snap, value, caret, label) => {
	check(
		snap.promptCount === 1,
		`${label}: expected one Message node, found ${snap.promptCount}`,
	);
	check(
		snap.value === value && snap.caret === caret,
		`${label}: draft/caret changed to ${JSON.stringify(snap.value)}/${snap.caret}, want ${JSON.stringify(value)}/${caret}`,
	);
};

const hasEvent = (snap, entry) => snap.events.includes(entry);
const countEvent = (snap, prefix) =>
	snap.events.filter((e) => e.startsWith(prefix)).length;
const visibleButtons = (snap, text) =>
	snap.buttons.filter((b) => b.text === text && b.box?.visible);
const checkPrimary = (snap, text, label) => {
	const found = buttonByText(snap, text, label);
	check(
		found.submit === true,
		`${label}: button "${text}" is not the submit button`,
	);
	check(
		snap.buttons.filter((b) => b.submit === true && b.box?.visible).length ===
			1,
		`${label}: expected exactly one visible submit button`,
	);
	return found;
};

await runMount(
	"Composer",
	async ({
		resize,
		evaluate,
		key,
		rawKey,
		click,
		imeSetComposition,
		editCommand,
	}) => {
		const snap = () => evaluate(snapshot);
		async function until(ready, label) {
			let state = null;
			for (let attempt = 0; attempt < 100; attempt++) {
				state = await snap();
				if (ready(state)) return state;
				await new Promise((r) => setTimeout(r, 25));
			}
			throw new Error(
				`${label}: timed out, last snapshot ${JSON.stringify(state).slice(0, 400)}`,
			);
		}
		async function typeText(text) {
			for (const ch of text) await key(ch);
		}
		async function moveCaret(position) {
			await key("Home");
			for (let index = 0; index < position; index++) await key("ArrowRight");
		}
		const clickByText = async (prefix, label, scope = null) => {
			const path = await evaluate(
				(needle, scopeSelector) => {
					const root =
						scopeSelector === null
							? document
							: document.querySelector(scopeSelector);
					if (root === null) return null;
					const visible = (b) =>
						b.getBoundingClientRect().width > 0 &&
						b.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true });
					const matches = [...root.querySelectorAll("button")].filter(
						(b) =>
							visible(b) &&
							(b.textContent ?? "")
								.replace(/\s+/g, " ")
								.trim()
								.startsWith(needle),
					);
					if (matches.length !== 1) return null;
					const found = matches[0];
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
						const index = siblings.indexOf(el) + 1;
						parts.unshift(`${el.tagName.toLowerCase()}:nth-of-type(${index})`);
					}
					return parts.join(" > ");
				},
				prefix,
				scope,
			);
			check(
				path !== null,
				`${label}: expected exactly one visible button starting "${prefix}" in scope "${scope ?? "document"}"`,
			);
			await click(path);
		};
		const submitSelector = '.composer .actions button[type="submit"]';

		function restingChecks(state, width, height, label) {
			check(
				state.scrollWidth <= state.clientWidth + 1,
				`${label}: horizontal overflow scrollWidth ${state.scrollWidth} > clientWidth ${state.clientWidth}`,
			);
			check(
				state.promptCount === 1,
				`${label}: expected one Message node, found ${state.promptCount}`,
			);
			check(
				state.fieldBox?.visible === true,
				`${label}: Message field is not visible`,
			);
			check(
				state.dockBox !== null &&
					state.dockBox.left >= -0.5 &&
					state.dockBox.right <= width + 0.5 &&
					state.dockBox.bottom <= height + 0.5,
				`${label}: dock escapes viewport ${JSON.stringify(state.dockBox)}`,
			);
			buttonByText(state, "Send", label);
		}

		for (const [width, height] of [
			[320, 568],
			[375, 812],
			[768, 1024],
			[1280, 800],
			[667, 375],
			[320, 320],
		]) {
			await resize(width, height);
			const state = await snap();
			restingChecks(state, width, height, `size ${width}x${height}`);
			if (width === 1280) {
				buttonByPrefix(state, "Approval ·", "1280 pickers");
				buttonByPrefix(state, "Model ·", "1280 pickers");
			}
			if (width === 768) {
				check(
					findButton(state, "Options") !== undefined ||
						findButtonPrefix(state, "Approval ·") !== undefined,
					"768: neither Options nor pickers are reachable",
				);
			}
		}

		await resize(320, 568);
		{
			const state = await snap();
			const label = "320x568 resting dock";
			check(state.label === "Message", `${label}: label is "${state.label}"`);
			check(
				state.dockBox.height >= 1 && state.dockBox.height <= 136,
				`${label}: height ${state.dockBox.height} exceeds 136px`,
			);
			check(
				(state.fieldBox?.height ?? 99) <= 45,
				`${label}: Message field height ${state.fieldBox?.height} is not one line`,
			);
			check(state.helpBox?.visible !== true, `${label}: hint strip is visible`);
			check(
				state.helpText === "Enter to send · Shift+Enter for a new line" &&
					state.helpDescribedBy.split(/\s+/).includes("composer-help"),
				`${label}: accessible help is "${state.helpDescribedBy}" / "${state.helpText}"`,
			);
			check(
				state.errorText === "" && (state.errorBox?.height ?? 99) <= 1,
				`${label}: empty error strip occupies ${state.errorBox?.height}px`,
			);
			const send = buttonByText(state, "Send", label);
			const options = buttonByText(state, "Options", label);
			for (const [name, b] of [
				["Options", options],
				["Send", send],
			]) {
				check(
					b.box.width >= 44 && b.box.height >= 44,
					`${label}: ${name} hit area ${b.box.width}x${b.box.height} is below 44px`,
				);
			}
			check(
				Math.abs(options.box.top - send.box.top) <= 2,
				`${label}: expected Options and Send in one dock row`,
			);
		}

		await click("#prompt");
		await typeText("!pwd");
		await until(
			(s) =>
				s.helpBox?.visible && s.helpText.includes("Enter runs the command in"),
			"compact shell guidance is visible",
		);
		for (let i = 0; i < 4; i++) await key("Backspace");
		await typeText("abcd");
		await moveCaret(2);
		sameDraft(await snap(), "abcd", 2, "typed draft");

		await clickByText("Options", "open options", ".composer-bar");
		await until(
			(s) => findButtonPrefix(s, "Model ·") !== undefined,
			"options expand",
		);
		await clickByText(
			"Approval ·",
			"open approval picker",
			".composer-pickers",
		);
		await until((s) => s.menu?.label === "Choose approval", "approval menu");
		await key("Escape");
		await until((s) => s.menu === null, "approval menu closes on Escape");
		{
			const state = await snap();
			check(
				state.active.text.startsWith("Approval ·"),
				`approval Escape: focus returned to "${state.active.text}"`,
			);
			sameDraft(state, "abcd", 2, "approval Escape");
		}
		await clickByText(
			"Approval ·",
			"reopen approval picker",
			".composer-pickers",
		);
		await until(
			(s) => s.menu?.label === "Choose approval",
			"approval menu reopen",
		);
		await until((s) => s.active.inMenu, "approval menu focus");
		await key("ArrowDown");
		await key("Enter");
		await until(
			(s) => hasEvent(s, "pick-approval:auto"),
			"approval auto chosen",
		);
		{
			const state = await snap();
			buttonByText(state, "Approval · auto", "approval chosen");
			sameDraft(state, "abcd", 2, "approval chosen");
		}
		await clickByText("Effort ·", "open effort picker", ".composer-pickers");
		await until((s) => s.menu?.label === "Choose effort", "effort menu");
		await key("Escape");
		await until((s) => s.menu === null, "effort menu closes on Escape");
		sameDraft(await snap(), "abcd", 2, "effort Escape");
		await clickByText("Sandbox ·", "open sandbox picker", ".composer-pickers");
		await until((s) => s.menu?.label === "Choose sandbox", "sandbox menu");
		await key("Escape");
		await until((s) => s.menu === null, "sandbox menu closes on Escape");
		sameDraft(await snap(), "abcd", 2, "sandbox Escape");
		await clickByText("Model ·", "open model panel", ".composer-pickers");
		await until((s) => hasEvent(s, "panel:model"), "model panel event");
		sameDraft(await snap(), "abcd", 2, "model panel");
		await clickByText("Options", "close options", ".composer-bar");
		await until(
			(s) =>
				s.buttons.find((b) => b.text.startsWith("Model ·"))?.box.visible !==
				true,
			"options collapse",
		);
		sameDraft(await snap(), "abcd", 2, "options collapsed");

		await click("#prompt");
		await moveCaret(2);
		const beforeIme = await snap();
		sameDraft(beforeIme, "abcd", 2, "before composition");
		const preedit = "x";
		await imeSetComposition(preedit, beforeIme.caret, beforeIme.caret);
		await until((s) => s.value === "abxcd", "composing state");
		{
			const state = await snap();
			check(
				state.active.id === "prompt" && state.promptCount === 1,
				"composing: lost the focused editor",
			);
			check(
				countEvent(state, "send:") === 0,
				`composing: a draft was sent before Enter ${JSON.stringify(state.events)}`,
			);
		}
		await rawKey("Enter");
		{
			const state = await snap();
			check(
				countEvent(state, "send:") === 0 &&
					countEvent(state, "steer:") === 0 &&
					countEvent(state, "queue:") === 0,
				`composing Enter: a draft was dispatched ${JSON.stringify(state.events)}`,
			);
		}
		await imeSetComposition("");
		await until((s) => s.value === "abcd", "composition cancelled");
		const restored = await snap();
		sameDraft(restored, "abcd", 2, "composition restored");
		check(
			restored.active.id === "prompt",
			`composition restored: focus is on "${restored.active.id}", want prompt`,
		);
		check(
			!buttonByText(restored, "Send", "composition ended").disabled,
			"composition ended: Send stays disabled",
		);

		await click("[data-fixture-running]");
		await until(
			(s) => findButton(s, "Steer")?.submit === true,
			"running with draft: Steer primary",
		);
		{
			const state = await snap();
			checkPrimary(state, "Steer", "running with draft");
			check(
				visibleButtons(state, "Interrupt").length === 1 &&
					visibleButtons(state, "Interrupt")[0].submit === false,
				"running with draft: expected exactly one visible Interrupt button that is not the submit button",
			);
			check(
				findButton(state, "Send") === undefined,
				"running with draft: Send button is visible while running with a draft",
			);
			check(
				state.composerBox !== null && state.composerBox.width > 0,
				"running with draft: composer box is missing or has no width",
			);
			check(
				countEvent(state, "interrupt") === 0,
				`running with draft: unexpected interrupt event(s) ${JSON.stringify(state.events)}`,
			);
			sameDraft(state, "abcd", 2, "running with draft");
		}
		await click("#prompt");
		await moveCaret(4);
		await key("Enter", 1);
		await until(
			(s) => hasEvent(s, "queue:abcd") && s.value === "",
			"Alt+Enter queues",
		);
		check((await snap()).queue.length === 0, "queue visible before Options");
		await clickByText("Options", "show queue", ".composer-bar");
		await until(
			(s) => s.queue.some((row) => row.includes("abcd")),
			"queue tray lists draft",
		);
		{
			const state = await snap();
			checkPrimary(state, "Interrupt", "running empty after queue");
			check(
				visibleButtons(state, "Interrupt").length === 1 &&
					findButton(state, "Steer") === undefined,
				"running empty after queue: expected exactly one visible Interrupt button and no Steer button",
			);
			check(
				countEvent(state, "interrupt") === 0,
				`running empty after queue: unexpected interrupt event(s) ${JSON.stringify(state.events)}`,
			);
		}
		await clickByText("Edit", "edit queued item", ".queue");
		await until(
			(s) => s.value === "abcd" && s.queue.length === 0,
			"queued edit restores draft",
		);
		checkPrimary(await snap(), "Steer", "queued edit restores draft");
		await click("#prompt");
		await moveCaret(4);
		await key("Enter", 1);
		await until(
			(s) => countEvent(s, "queue:") >= 2 && s.value === "",
			"second queue",
		);
		await clickByText("Remove", "remove queued item", ".queue");
		await until((s) => s.queue.length === 0, "queued item removed");
		checkPrimary(
			await snap(),
			"Interrupt",
			"running empty after queue removal",
		);
		await clickByText("Options", "hide queue", ".composer-bar");
		await click("#prompt");
		await typeText("abcd");
		await moveCaret(2);
		await click("[data-paste-source]");
		await key("a", 2);
		{
			const state = await snap();
			const source = state.pasteSource;
			check(
				source !== null &&
					source.selectionStart === 0 &&
					source.selectionEnd === source.value.length &&
					source.value ===
						"one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten",
				`paste source: selection ${source?.selectionStart}..${source?.selectionEnd} of ${JSON.stringify(source?.value ?? null)} is not the full ten-line source`,
			);
		}
		await editCommand("Copy");
		await click("#prompt");
		await moveCaret(2);
		sameDraft(await snap(), "abcd", 2, "before paste");
		await editCommand("Paste");
		check((await snap()).chips.length === 0, "chips visible before Options");
		await clickByText("Options", "show chips", ".composer-bar");
		await until(
			(s) => s.chips.some((chip) => chip.includes("Pasted text · 10 lines")),
			"paste chip",
		);
		sameDraft(await snap(), "abcd", 2, "paste chip");
		await evaluate(() => {
			const el = document.getElementById("prompt");
			if (el === null) return false;
			const data = new DataTransfer();
			data.items.add(new File(["x"], "fixture.bmp", { type: "image/bmp" }));
			const event = new ClipboardEvent("paste", {
				bubbles: true,
				cancelable: true,
			});
			Object.defineProperty(event, "clipboardData", { value: data });
			el.dispatchEvent(event);
			return true;
		});
		await until(
			(s) => s.errorText.includes("Unsupported image type"),
			"synthetic unsupported image refused",
		);
		{
			const state = await snap();
			check(
				state.chips.some((chip) => chip.includes("Pasted text · 10 lines")),
				"synthetic refused image: existing chip was lost",
			);
			sameDraft(state, "abcd", 2, "synthetic refused image");
		}
		await clickByText("Remove", "remove chip", ".chips");
		await until(
			(s) => s.chips.length === 0 && s.active.id === "prompt",
			"chip removed",
		);
		{
			const state = await snap();
			check(
				state.active.id === "prompt",
				`chip removed: focus is on "${state.active.id}", want prompt`,
			);
			sameDraft(state, "abcd", 2, "chip removed");
		}
		await clickByText("Options", "hide chips", ".composer-bar");
		{
			const state = await snap();
			checkPrimary(state, "Steer", "steer primary");
			check(
				visibleButtons(state, "Interrupt").length === 1 &&
					visibleButtons(state, "Interrupt")[0].submit === false,
				"steer primary: expected exactly one visible Interrupt button that is not the submit button",
			);
			check(
				countEvent(state, "interrupt") === 0,
				`steer primary: unexpected interrupt event(s) ${JSON.stringify(state.events)}`,
			);
			sameDraft(state, "abcd", 2, "steer primary");
		}
		await click(submitSelector);
		await until(
			(s) => hasEvent(s, "steer:abcd:0:0") && s.value === "",
			"steer sends draft",
		);
		{
			const state = await snap();
			checkPrimary(state, "Interrupt", "interrupt primary");
			check(
				visibleButtons(state, "Interrupt").length === 1 &&
					findButton(state, "Steer") === undefined,
				"interrupt primary: expected exactly one visible Interrupt button and no Steer button",
			);
			check(
				countEvent(state, "interrupt") === 0,
				`interrupt primary: unexpected interrupt event(s) ${JSON.stringify(state.events)}`,
			);
			check(
				state.value === "",
				`interrupt primary: draft is ${JSON.stringify(state.value)}, want ""`,
			);
		}
		await click("#prompt");
		await key("Escape");
		await until(
			(s) => s.helpBox?.visible && s.helpText === "Esc again to interrupt",
			"interrupt guard arms on first Escape",
		);
		{
			const state = await snap();
			check(
				countEvent(state, "interrupt") === 0,
				`interrupt guard armed: unexpected interrupt event(s) ${JSON.stringify(state.events)}`,
			);
			checkPrimary(state, "Interrupt", "interrupt guard armed");
			sameDraft(state, "", 0, "interrupt guard armed");
		}
		await click(submitSelector);
		await until((s) => hasEvent(s, "interrupt"), "interrupt event");
		check(
			countEvent(await snap(), "interrupt") === 1,
			"interrupt event: expected exactly one interrupt event",
		);
		await click("[data-fixture-running]");
		await until(
			(s) => findButton(s, "Send")?.submit === true,
			"idle primary restored",
		);
		{
			const state = await snap();
			checkPrimary(state, "Send", "idle primary restored");
			check(
				findButton(state, "Interrupt") === undefined &&
					findButton(state, "Steer") === undefined,
				"idle primary restored: expected no Interrupt or Steer button",
			);
		}

		await click("[data-fixture-disabled]");
		await until((s) => s.fieldDisabled === true, "disabled state");
		{
			const state = await snap();
			check(
				state.promptCount === 1 &&
					buttonByText(state, "Send", "disabled send").disabled,
				"disabled: expected one editor and a disabled Send button",
			);
		}
		await click("[data-fixture-disabled]");
		await until((s) => s.fieldDisabled === false, "reenabled");

		const sendsBefore = countEvent(await snap(), "send:");
		await click("#prompt");
		await click(submitSelector);
		await until(
			(s) => s.errorText.includes("Enter a message before sending."),
			"empty send refused",
		);
		{
			const state = await snap();
			check(
				countEvent(state, "send:") === sendsBefore && state.value === "",
				"empty send: a send was recorded or the draft changed",
			);
			check(
				state.active.id === "prompt",
				`empty send: focus is on "${state.active.id}", want prompt`,
			);
		}
		await typeText("hello");
		await click(submitSelector);
		await until(
			(s) => hasEvent(s, "send:hello:0:0") && s.value === "",
			"send clears draft",
		);
		await click("#prompt");
		await key("ArrowUp");
		await until((s) => s.value === "hello", "history recalls sent draft");
		await key("ArrowDown");
		await until((s) => s.value === "", "history returns to saved draft");
		await key("r", 2);
		await until((s) => s.historyOpen, "reverse history search opens");
		await until(
			(s) => s.active.placeholder === "Fix the failing test",
			"history search input focused",
		);
		await typeText("hell");
		await key("Enter");
		await until(
			(s) => !s.historyOpen && s.value === "hello",
			"history search applies match",
		);
		await click(submitSelector);
		await until(
			(s) => countEvent(s, "send:hello:") >= 2 && s.value === "",
			"recovered send clears search result",
		);

		await resize(320, 568);
		const finalState = await snap();
		check(
			finalState.dockBox !== null &&
				finalState.dockBox.height >= 1 &&
				finalState.dockBox.height <= 136,
			`final resting dock: height ${finalState.dockBox?.height} exceeds 136px`,
		);
		check(
			finalState.promptCount === 1 &&
				finalState.queue.length === 0 &&
				finalState.chips.length === 0,
			"final resting dock: queue or chips remain",
		);
		console.log(
			"Composer mount: ok at 320x568, 375x812, 768x1024, 1280x800, 667x375, 320x320; resting dock <=136px at 320",
		);
	},
);
