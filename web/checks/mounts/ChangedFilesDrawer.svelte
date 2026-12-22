<script lang="ts">
import { untrack } from "svelte";
import ChangedFilesDrawer from "#lib/components/ChangedFilesDrawer.svelte";
import type { ChangedFileEntry } from "#lib/transcript.ts";

interface SourceEvent {
	readonly threadId: string;
	readonly turnId: string;
	readonly itemId: string;
	readonly path: string;
	readonly hunk: number;
}

interface Props {
	readonly initialFiles: readonly ChangedFileEntry[];
	readonly newerFiles: readonly ChangedFileEntry[];
	readonly threadId: string;
}

let { initialFiles, newerFiles, threadId }: Props = $props();

let files: readonly ChangedFileEntry[] = $state(untrack(() => initialFiles));
let open = $state(true);
let closes = $state(0);
let sources: readonly SourceEvent[] = $state([]);

function recordSource(source: SourceEvent): void {
	sources = [...sources, source];
}

function recordClose(): void {
	closes += 1;
	open = false;
}
</script>

<main class="fixture">
	<div class="fixture-bar">
		<p class="fixture-title">ChangedFilesDrawer fixture</p>
		<button
			type="button"
			class="quiet"
			onclick={() => (files = newerFiles)}
		>Load newer fixture input</button>
		<button type="button" class="quiet" onclick={() => (open = true)}>
			Reopen changed files
		</button>
	</div>
	<div class="fixture-log">
		<output data-fixture-closes>{closes}</output>
		<output data-fixture-sources>
			{#each sources as source, index (index)}
				<span>{JSON.stringify(source)}</span>
			{/each}
		</output>
	</div>
	<div class="fixture-body">
		<ChangedFilesDrawer
			{open}
			{threadId}
			{files}
			onClose={recordClose}
			onOpenSource={recordSource}
		/>
	</div>
</main>

<style>
	.fixture {
		position: relative;
		display: flex;
		flex-direction: column;
		height: 100dvh;
		min-height: 0;
		background: var(--canvas);
		color: var(--text);
	}

	.fixture-bar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-4);
		border-block-end: var(--border-width) solid var(--line);
		font-size: var(--size-caption);
	}

	.fixture-title {
		margin: 0;
		color: var(--dim);
	}

	.fixture-log {
		position: absolute;
		inline-size: 1px;
		block-size: 1px;
		width: 1px;
		height: 1px;
		overflow: hidden;
		clip-path: inset(50%);
		white-space: nowrap;
	}

	.fixture-body {
		display: flex;
		flex: 1 1 auto;
		min-height: 0;
		min-width: 0;
	}

	.fixture-body :global(aside.files-drawer) {
		flex: 1 1 auto;
	}
</style>
