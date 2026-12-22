import { mount, tick } from "svelte";
import "../../src/app.css";
import "#lib/theme/fonts.css";
import {
	applyTheme,
	installTokens,
	parseThemeSetting,
	themeStorageKey,
} from "#lib/theme/theme.ts";
import Fixture from "./ThreadList.svelte";

installTokens(document);
applyTheme(
	parseThemeSetting(localStorage.getItem(themeStorageKey)),
	document,
	localStorage,
);
localStorage.removeItem("dalgona.threadFilter");

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("ThreadList mount target #app is missing");
}
mount(Fixture, { target, props: {} });
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
