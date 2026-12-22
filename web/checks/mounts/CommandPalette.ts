import { mount, tick } from "svelte";
import "../../src/app.css";
import "#lib/theme/fonts.css";
import {
	applyTheme,
	installTokens,
	parseThemeSetting,
	themeStorageKey,
} from "#lib/theme/theme.ts";
import Fixture from "./CommandPalette.svelte";

installTokens(document);
applyTheme(
	parseThemeSetting(localStorage.getItem(themeStorageKey)),
	document,
	localStorage,
);

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("CommandPalette mount target #app is missing");
}
mount(Fixture, { target });
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
