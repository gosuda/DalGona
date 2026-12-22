<script lang="ts">
import BtwDrawer from "#lib/components/panels/BtwDrawer.svelte";
import LoginPanel from "#lib/components/panels/LoginPanel.svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import SettingsPanel from "#lib/components/panels/SettingsPanel.svelte";
import type { Session } from "#lib/session.svelte.ts";

interface Props {
	readonly session: Session;
}

let { session }: Props = $props();
let outerOpen = $state(false);
let innerOpen = $state(false);
</script>

<main class="fixture">
	<h1>Panel fixture</h1>
	<p class="dim">Synthetic panel checks. No account or network is used.</p>
	<div class="openers">
		<button
			id="opener-settings"
			type="button"
			onclick={() => session.openPanel("settings")}
		>
			Open settings
		</button>
		<button
			id="opener-login"
			type="button"
			onclick={() => session.openPanel("login")}
		>
			Open login
		</button>
		<button
			id="opener-btw"
			type="button"
			onclick={() => session.openPanel("btw")}
		>
			Open side question
		</button>
		<button
			id="opener-outer"
			type="button"
			onclick={() => (outerOpen = true)}
		>
			Open outer panel
		</button>
	</div>
	<label class="message-label" for="prompt">Message</label>
	<textarea id="prompt" rows="3"
		>Fixture draft text for selection return</textarea
	>
	<section id="transcript" tabindex="-1">
		<p>Fixture transcript line one for reading position checks.</p>
		<p>Fixture transcript line two for reading position checks.</p>
		<p>Fixture transcript line three for reading position checks.</p>
		<p>Fixture transcript line four for reading position checks.</p>
		<p>Fixture transcript line five for reading position checks.</p>
		<p>Fixture transcript line six for reading position checks.</p>
		<p>Fixture transcript line seven for reading position checks.</p>
		<p>Fixture transcript line eight for reading position checks.</p>
		<p>Fixture transcript line nine for reading position checks.</p>
		<p>Fixture transcript line ten for reading position checks.</p>
	</section>
</main>

<SettingsPanel
	{session}
	open={session.panel === "settings"}
	onClose={() => session.closePanel()}
/>
<LoginPanel
	{session}
	open={session.panel === "login"}
	onClose={() => session.closePanel()}
/>
<Panel title="Outer panel" open={outerOpen} onClose={() => (outerOpen = false)}>
	{#snippet children()}
		<div class="outer-before"></div>
		<label for="outer-field">Outer field</label>
		<input
			id="outer-field"
			type="text"
			value="Outer fixture field text"
		/>
		<button
			id="opener-inner"
			type="button"
			onclick={() => (innerOpen = true)}
		>
			Open inner panel
		</button>
		<div class="outer-after">
			<p>Outer panel filler after the inner opener.</p>
		</div>
	{/snippet}
	{#snippet footer()}
		<button
			type="button"
			class="quiet"
			onclick={() => (outerOpen = false)}
		>
			Close outer
		</button>
	{/snippet}
</Panel>
<Panel title="Inner panel" open={innerOpen} onClose={() => (innerOpen = false)}>
	{#snippet children()}
		<p>Inner panel fixture body.</p>
		<button type="button">Inner action</button>
	{/snippet}
	{#snippet footer()}
		<button
			type="button"
			class="quiet"
			onclick={() => (innerOpen = false)}
		>
			Close inner
		</button>
	{/snippet}
</Panel>
<BtwDrawer {session} open={session.panel === "btw"} />
<button id="behind-btw" type="button" class="behind">
	Behind drawer target
</button>

<style>
	.fixture {
		padding: var(--space-4);
		background: var(--canvas);
		color: var(--text);
	}

	.fixture h1 {
		margin: 0 0 var(--space-2);
		font-family: var(--face-title);
		font-size: var(--size-title);
	}

	.dim {
		margin: 0 0 var(--space-3);
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.openers {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-3);
		margin-block-end: var(--space-4);
	}

	.message-label {
		display: block;
		margin-block-end: var(--space-2);
		font-size: var(--size-label);
		font-weight: var(--weight-control);
	}

	#prompt {
		box-sizing: border-box;
		width: 100%;
		min-width: 0;
		padding: var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
	}

	#transcript {
		margin-block-start: var(--space-4);
	}

	#transcript p {
		margin: 0 0 var(--space-3);
	}

	.outer-before {
		height: 18rem;
	}

	.outer-after {
		height: 36rem;
		min-block-size: 100dvh;
	}

	.behind {
		position: fixed;
		inset-inline-end: var(--space-4);
		inset-block-end: var(--space-4);
		z-index: 1;
	}
</style>
