<script lang="ts">
import { MediaQuery } from "svelte/reactivity";
import {
	buildSubagentDockSnapshot,
	createDockThrottler,
	SUBAGENT_DOCK_THROTTLE_MS,
	type SubagentDockSnapshot,
} from "#lib/subagent-dock.ts";
import type { ThreadSummary, TopologyReadResult } from "#lib/types.ts";

interface Props {
	readonly childIds: readonly string[];
	readonly threads: readonly ThreadSummary[];
	readonly waitingThreadIds: ReadonlySet<string>;
	readonly topology?: TopologyReadResult | null;
	readonly onOpenTopology: () => void;
	readonly onOpenThread?: (threadId: string) => void;
}

let {
	childIds,
	threads,
	waitingThreadIds,
	topology = null,
	onOpenTopology,
	onOpenThread,
}: Props = $props();

const uid = $props.id();
const listId = `${uid}-list`;
const compact = new MediaQuery("(max-width: 52rem)");
let expanded = $state(false);
const children = $derived(new Set(childIds));

const liveSnapshot = $derived(
	buildSubagentDockSnapshot(childIds, threads, waitingThreadIds, topology),
);

let displayed = $state<SubagentDockSnapshot>({
	entries: [],
	waiting: 0,
	working: 0,
	failed: 0,
	done: 0,
});

const throttler = createDockThrottler<SubagentDockSnapshot>((next) => {
	displayed = next;
}, SUBAGENT_DOCK_THROTTLE_MS);

let prevWaiting = 0;
let prevCount = 0;

$effect(() => {
	const next = liveSnapshot;
	const urgent =
		next.waiting > prevWaiting ||
		(next.entries.length === 0) !== (prevCount === 0);
	prevWaiting = next.waiting;
	prevCount = next.entries.length;
	if (next.entries.length === 0) {
		expanded = false;
	}
	throttler.push(next, urgent);
});

$effect(() => {
	return () => {
		throttler.cancel();
	};
});

function openChild(threadId: string): void {
	if (onOpenThread) {
		onOpenThread(threadId);
	} else {
		onOpenTopology();
	}
}
</script>

{#if displayed.entries.length > 0}
	<section class="subagent-dock" aria-label="Subagent activity">
		<button
			type="button"
			class="quiet"
			aria-expanded={compact.current ? expanded : undefined}
			aria-controls={compact.current && expanded ? listId : undefined}
			onclick={() => {
				if (compact.current) {
					expanded = !expanded;
				} else {
					onOpenTopology();
				}
			}}
		>
			<span>Agents</span>
			<span class="dock-sep" aria-hidden="true">·</span>
			<span class="dock-slot" data-state="waiting">{displayed.waiting} waiting</span>
			<span class="dock-sep" aria-hidden="true">·</span>
			<span class="dock-slot" data-state="working">{displayed.working} working</span>
			{#if displayed.failed > 0}
				<span class="dock-sep" aria-hidden="true">·</span>
				<span class="dock-slot dock-failed" data-state="failed">{displayed.failed} failed</span>
			{/if}
		</button>
		{#if compact.current && expanded}
			<ul class="dock-list" id={listId}>
				{#each displayed.entries as entry (entry.id)}
					{@const status = entry.state === "unknown" ? (entry.rawStatus ?? "Status unavailable") : entry.state}
					<li>
						{#if children.has(entry.id)}
							<button type="button" class="quiet" onclick={() => openChild(entry.id)}>
								{entry.label} · {status}
							</button>
						{:else}
							<span>{entry.label} · {status}</span>
						{/if}
					</li>
				{/each}
				<li>
					<button type="button" class="quiet" onclick={onOpenTopology}>
						Subagent topology
					</button>
				</li>
			</ul>
		{/if}
	</section>
{/if}

<style>
	.subagent-dock {
		display: flex;
		align-items: center;
		min-width: 0;
		height: var(--control-height);
		min-height: var(--control-height);
		padding: 0 var(--space-4);
		border-block-start: var(--border-width) solid var(--line);
		background: var(--surface);
		color: var(--dim);
		overflow: hidden;
	}

	button {
		gap: var(--space-2);
		min-width: var(--control-height);
		max-width: 100%;
		overflow: hidden;
	}

	.dock-sep {
		color: var(--faint);
	}

	.dock-slot {
		color: var(--dim);
		font-variant-numeric: tabular-nums;
	}

	.dock-failed {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.dock-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
		margin: 0;
		padding: var(--space-2) 0;
		list-style: none;
	}

	.dock-list button {
		overflow-wrap: anywhere;
	}

	@media (pointer: coarse) {
		.subagent-dock {
			height: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}

		button {
			min-width: var(--control-height-coarse);
		}
	}

	@media (max-width: 52rem) {
		.subagent-dock {
			height: auto;
			flex-direction: column;
			align-items: stretch;
			overflow: visible;
		}
	}
</style>
