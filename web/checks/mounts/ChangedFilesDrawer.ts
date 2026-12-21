import { mount, tick } from "svelte";
import "../../src/app.css";
import "#lib/theme/fonts.css";
import {
	applyTheme,
	installTokens,
	parseThemeSetting,
	themeStorageKey,
} from "#lib/theme/theme.ts";
import type { ChangedFileEntry } from "#lib/transcript.ts";
import Fixture from "./ChangedFilesDrawer.svelte";

installTokens(document);
applyTheme(
	parseThemeSetting(localStorage.getItem(themeStorageKey)),
	document,
	localStorage,
);

const copiedPatches: string[] = [];
Object.defineProperty(window, "__copiedPatches", {
	value: copiedPatches,
	configurable: true,
});
Object.defineProperty(navigator, "clipboard", {
	value: {
		writeText: (text: string) => {
			copiedPatches.push(text);
			return Promise.resolve();
		},
	},
	configurable: true,
});

const threadId = "thread-fixture-a";
const pathA =
	"web/src/veryLongDirectoryNameWithoutAnySpacesForWrappingChecks/pinnedRetry.ts";
const pathB = "web/src/lib/missingCountsFixture.ts";
const pathC = "web/src/lib/deletedLegacyFixture.ts";

function pinnedDiff(firstMarker: string, secondMarker: string): string {
	const filler = Array.from(
		{ length: 160 },
		(_, index) =>
			` pinned filler line ${index + 1} with enough plain text to read while scrolling the drawer`,
	).join("\n");
	return [
		`--- a/${pathA}`,
		`+++ b/${pathA}`,
		`@@ -10,161 +10,161 @@ pinned first hunk ${firstMarker}`,
		`-const pinnedRetry = "${firstMarker.toLowerCase()}";`,
		`+const pinnedRetry = "${firstMarker.toLowerCase()}-changed";`,
		filler,
		`@@ -180,2 +180,3 @@ pinned second hunk ${secondMarker}`,
		"-await waitForPinnedWork(remainingOldSecond);",
		"+await waitForPinnedWork(remainingNewSecond);",
		'+const LONG_LINE_MARKER = "a long unified line that must wrap inside the narrow drawer without pushing the drawer sideways at all";',
		" pinned tail line",
		"",
	].join("\n");
}

function makeFiles(
	firstMarker: string,
	secondMarker: string,
): ChangedFileEntry[] {
	return [
		{
			path: pathA,
			itemId: "item-fixture-a",
			turnId: "turn-fixture-a",
			editCount: 2,
			change: {
				path: pathA,
				kind: "update",
				diff: pinnedDiff(firstMarker, secondMarker),
				additions: 4,
				deletions: 2,
				diffOmitted: false,
			},
		},
		{
			path: pathB,
			itemId: "item-fixture-b",
			editCount: 1,
			change: {
				path: pathB,
				kind: "add",
				diff: [
					`--- a/${pathB}`,
					`+++ b/${pathB}`,
					"@@ -0,0 +1,2 @@ missing counts hunk",
					'+export const MISSING_COUNTS_LINE = "missing-counts-fixture";',
					"+export const secondMissingCountsLine = 2;",
					"",
				].join("\n"),
				diffOmitted: false,
			},
		},
		{
			path: pathC,
			itemId: "item-fixture-c",
			turnId: "turn-fixture-c",
			editCount: 1,
			change: {
				path: pathC,
				kind: "delete",
				diff: [
					`--- a/${pathC}`,
					`+++ b/${pathC}`,
					"@@ -1,3 +0,0 @@ deleted legacy hunk",
					'-export const DELETED_LINE_MARKER = "deleted-legacy-fixture";',
					"-export const legacyTail = true;",
					"",
				].join("\n"),
				additions: 0,
				deletions: 3,
				diffOmitted: false,
			},
		},
	];
}

const initialFiles = makeFiles("OLD_FIRST", "OLD_SECOND");
const newerFiles = makeFiles("NEWER_FIRST", "NEWER_SECOND");

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("ChangedFilesDrawer mount target #app is missing");
}
mount(Fixture, {
	target,
	props: { initialFiles, newerFiles, threadId },
});
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
