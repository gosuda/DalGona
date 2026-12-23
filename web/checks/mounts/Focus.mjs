import { runMount } from "./browser.mjs";

const narrow = [768, 1024];
const wide = [1280, 800];
const ctrl = 2;
const ctrlShift = 10;

await runMount("Focus", async ({ resize, evaluate, key, click }) => {
	const failures = [];

	const type = async (text) => {
		for (const character of text) await key(character);
	};
	const settle = () =>
		evaluate(async () => {
			for (let frame = 0; frame < 3; frame += 1) {
				await new Promise((done) => requestAnimationFrame(done));
			}
		});
	const press = async (selector) => {
		await click(selector);
		await settle();
	};
	const stroke = async (name, modifiers = 0) => {
		await key(name, modifiers);
		await settle();
	};
	const run = async (command) => {
		await type(command);
		await settle();
		await stroke("Enter");
	};
	const focusOn = async (label, selector) => {
		const state = await evaluate((wanted) => {
			const active = document.activeElement;
			const name =
				active === document.body
					? "body"
					: `${active.tagName.toLowerCase()}.${active.className}#${active.id}`;
			return { ok: active.matches(wanted), name };
		}, selector);
		if (!state.ok) {
			failures.push(`${label}: focus on ${state.name}, want ${selector}`);
		}
	};
	const scenario = async (label, [width, height], steps) => {
		try {
			await resize(width, height);
			await evaluate(() => window.focusFixture.remount());
			await settle();
			await steps(`${label} at ${width}px`);
		} catch (error) {
			failures.push(`${label} at ${width}px: ${error.message}`);
		}
	};

	await scenario("More, Settings, Escape", narrow, async (at) => {
		await press(".more-trigger");
		await press(".settings-trigger");
		await stroke("Escape");
		await focusOn(at, ".more-trigger");
	});
	await scenario("More, Commands, Escape", narrow, async (at) => {
		await press(".more-trigger");
		await press(".palette-trigger");
		await stroke("Escape");
		await focusOn(at, ".more-trigger");
	});
	await scenario("palette toggles the sidebar", narrow, async (at) => {
		await press(".more-trigger");
		await press(".palette-trigger");
		await run("toggle sidebar");
		await focusOn(`${at}, drawer open`, "#sidebar-nav *");
		await stroke("Escape");
		await focusOn(`${at}, drawer closed`, ".more-trigger");
	});
	await scenario("opener removed under the drawer", narrow, async (at) => {
		await press(".sidebar-toggle");
		await evaluate(() => {
			const row = document.createElement("button");
			row.id = "doomed-row";
			document.querySelector("#sidebar-nav").append(row);
			row.focus();
		});
		await stroke(",", ctrl);
		await evaluate(() => document.querySelector("#doomed-row").remove());
		await stroke("Escape");
		await focusOn(at, "#sidebar-nav *");
	});
	await scenario("Commands, Usage, Settings, Escape", wide, async (at) => {
		await press(".palette-trigger");
		await run("usage");
		await stroke(",", ctrl);
		await stroke("Escape");
		await focusOn(at, ".palette-trigger");
	});
	await scenario("find bar from the palette", narrow, async (at) => {
		await press(".more-trigger");
		await press(".palette-trigger");
		await run("search transcript");
		await focusOn(`${at}, find bar open`, ".transcript-search input");
		await stroke("Escape");
		await focusOn(`${at}, find bar closed`, ".more-trigger");
	});
	await scenario("Ctrl+K over the side question", wide, async (at) => {
		await press(".palette-trigger");
		await run("btw");
		await press("#prompt");
		await type("draft");
		await stroke("k", ctrl);
		await stroke("Escape");
		await focusOn(at, "#prompt");
	});

	for (const [width, height, back] of [
		[375, 812, ".more-trigger"],
		[768, 1024, ".more-trigger"],
		[960, 800, ".files-trigger"],
		[1280, 800, ".files-trigger"],
	]) {
		const openings = {
			"the Files button": async () => {
				if (back === ".more-trigger") await press(".more-trigger");
				await press(".files-trigger");
			},
			"the shortcut from the message box": async () => {
				await press("#prompt");
				await stroke("D", ctrlShift);
			},
		};
		for (const [opening, open] of Object.entries(openings)) {
			await scenario(
				`Ctrl+Shift+D after ${opening}`,
				[width, height],
				async (at) => {
					await open();
					await evaluate(() =>
						document
							.querySelector('[aria-label="Filter changed files"]')
							.focus(),
					);
					await stroke("D", ctrlShift);
					await focusOn(at, back);
				},
			);
		}
	}

	if (failures.length > 0) {
		throw new Error(`Focus mount:\n${failures.join("\n")}`);
	}
	console.log(
		"Focus mount ok: menu return, drawer, removed opener, dialog chain, find bar, side question, Ctrl+Shift+D table",
	);
});
