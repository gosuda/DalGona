<script lang="ts">
import ThreadIdentity from "#lib/components/ThreadIdentity.svelte";
import type { ThreadIdentityView } from "#lib/sidebar.ts";

interface FixtureCounts {
	readonly all: number;
	readonly waiting: number;
	readonly working: number;
	readonly done: number;
}

interface Props {
	rows: readonly ThreadIdentityView[];
	counts: FixtureCounts;
	now: number;
}

let { rows, counts, now }: Props = $props();
</script>

<main
	class="fixture"
	data-fixture-counts
	data-counts-all={counts.all}
	data-counts-waiting={counts.waiting}
	data-counts-working={counts.working}
	data-counts-done={counts.done}
>
	<p class="fixture-counts">
		All {counts.all} · Waiting {counts.waiting} · Working {counts.working} · Done {counts.done}
	</p>
	<ul class="fixture-list">
		{#each rows as row (row.id)}
			<li>
				<button
					type="button"
					class="fixture-row"
					data-thread-row={row.id}
					data-suffix={row.suffix}
					data-project={row.project}
					data-state={row.state ?? ""}
					data-reason={row.reason ?? ""}
					data-remaining={row.remaining}
					data-bubbled={row.bubbled ? "true" : "false"}
					data-model={row.model ?? ""}
					data-updated-at={row.updatedAt ?? ""}
				>
					<ThreadIdentity identity={row} {now} />
				</button>
			</li>
		{/each}
	</ul>
</main>

<style>
	.fixture {
		min-height: 100%;
		padding: var(--space-4);
		background: var(--canvas);
		color: var(--text);
	}

	.fixture-counts {
		margin: 0 0 var(--space-3);
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.fixture-list {
		display: grid;
		gap: var(--space-2);
		margin: 0;
		padding: 0;
		list-style: none;
	}

	.fixture-row {
		display: block;
		width: 100%;
		min-width: 0;
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		background: var(--surface);
		color: var(--text);
		text-align: start;
		white-space: nowrap;
	}
</style>
