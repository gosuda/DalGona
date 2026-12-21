import { mount, tick } from "svelte";
import "../../src/app.css";
import "#lib/theme/fonts.css";
import {
	applyTheme,
	installTokens,
	parseThemeSetting,
	themeStorageKey,
} from "#lib/theme/theme.ts";
import Fixture from "./ThreadHeader.svelte";

installTokens(document);
applyTheme(
	parseThemeSetting(localStorage.getItem(themeStorageKey)),
	document,
	localStorage,
);

const target = document.querySelector("#app");
if (target === null) {
	throw new Error("ThreadHeader mount target #app is missing");
}
mount(Fixture, {
	target,
	props: {
		identity: {
			id: "019c0ffee0header01",
			title: "Parser cleanup investigation",
			project: "dalgona",
			suffix: "a1b2c3",
			state: "awaitingApproval",
			reason: "needs approval",
			remaining: 1,
			bubbled: false,
			updatedAt: 1_700_000_000,
			model: "local/qwen-test",
		},
		state: "awaitingApproval",
		threadTitle: "Parser cleanup investigation",
		waitingCount: 2,
		status: {
			model: "local/qwen-test",
			approval: "auto",
			sandbox: "workspace-write",
			effort: "high",
			sandboxFallback: {
				cause: "mount fixture unavailable",
				choice: "workspace-write",
			},
		},
		models: [
			{
				id: "local/qwen-test",
				label: "Qwen test",
				description: "Local fixture model",
				hidden: false,
				efforts: ["low", "medium", "high"],
				defaultEffort: "medium",
				presets: [],
				inputModalities: ["text"],
			},
		],
		selectedModel: "local/qwen-test",
		modelDisabled: false,
		usage: {
			last: {
				totalTokens: 50_000,
				inputTokens: 50_000,
				cachedInputTokens: 0,
				cacheWriteInputTokens: 0,
				outputTokens: 0,
				reasoningOutputTokens: 0,
			},
			total: {
				totalTokens: 50_000,
				inputTokens: 50_000,
				cachedInputTokens: 0,
				cacheWriteInputTokens: 0,
				outputTokens: 0,
				reasoningOutputTokens: 0,
			},
			contextWindow: 200_000,
			estimatedContextTokens: null,
		},
		statusHide: [],
		folder: "/work/dalgona",
		queued: 1,
		onOpenModel: () => undefined,
		onOpenWaiting: () => undefined,
	},
});
await tick();
document.documentElement.setAttribute("data-mount-ready", "");
