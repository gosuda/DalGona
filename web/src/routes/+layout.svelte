<script lang="ts">
import "../app.css";
import "#lib/theme/fonts.css";
import {
	applyTheme,
	installTokens,
	storedThemeSetting,
	themeStorage,
} from "#lib/theme/theme.ts";
import ErrorPage from "./+error.svelte";

installTokens(document);
const storage = themeStorage();
applyTheme(storedThemeSetting(storage), document, storage);

let { children } = $props();
</script>

<svelte:window
	onkeydowncapture={() =>
		document.documentElement.toggleAttribute("data-keyboard", true)}
	onpointerdowncapture={() =>
		document.documentElement.toggleAttribute("data-keyboard", false)}
/>

<svelte:boundary>
	{@render children()}
	{#snippet failed()}
		<ErrorPage />
	{/snippet}
</svelte:boundary>
