<script lang="ts">
import type { ComponentProps } from "svelte";
import EscapedText from "#lib/components/EscapedText.svelte";
import StateTag from "#lib/components/StateTag.svelte";
import StatusBand from "#lib/components/StatusBand.svelte";
import type { StateKey } from "#lib/labels.ts";
import { countLabel } from "#lib/labels.ts";
import type { ThreadIdentityView } from "#lib/sidebar.ts";

type Props = ComponentProps<typeof StatusBand> & {
	identity: ThreadIdentityView;
	state: StateKey;
	startedAtMs?: number | null;
	tick?: number;
	point?: boolean;
	retryRemainingMs?: number | null;
	onOpenWaiting: () => void;
	waitingCount: number;
	showBand?: boolean;
};

let {
	identity,
	state,
	startedAtMs = null,
	tick = 0,
	point = false,
	retryRemainingMs = null,
	onOpenWaiting,
	waitingCount,
	showBand = true,
	...band
}: Props = $props();

const title = $derived(
	identity.title === "" ? "Untitled thread" : identity.title,
);
const directWaiting = $derived(
	state === "awaitingApproval" ||
		identity.state === "awaitingApproval" ||
		identity.reason !== null,
);
const showWaiting = $derived(waitingCount > 0 || directWaiting);
const countText = $derived(
	waitingCount > 0
		? countLabel(waitingCount, "waiting thread", "waiting threads")
		: null,
);
const remainingText = $derived(
	directWaiting && identity.remaining > 0
		? countLabel(identity.remaining, "more reason", "more reasons")
		: null,
);
const waitingLabel = $derived(
	[
		"Waiting",
		...(identity.reason !== null ? [identity.reason] : []),
		...(countText !== null ? [countText] : []),
		...(remainingText !== null ? [remainingText] : []),
	].join(" · "),
);
</script>

<div class="thread-header">
	<div class="identity-row">
		<h2 class="title" title={title}>
			<bdi><EscapedText text={title} /></bdi>
			{#if identity.suffix !== ""}
				<span class="collision">
					{#if identity.project !== ""}
						<bdi><EscapedText text={identity.project} /></bdi>
						<span aria-hidden="true">·</span>
					{/if}
					<span class="suffix">#<bdi><EscapedText text={identity.suffix} /></bdi></span>
				</span>
			{/if}
		</h2>
		<StateTag {state} mark={state === "awaitingApproval" ? "?" : ""} {startedAtMs} {tick} {point} {retryRemainingMs} />
		{#if showWaiting}
			<button
				type="button"
				class="quiet waiting-button"
				aria-label={waitingLabel}
				title={waitingLabel}
				onclick={() => onOpenWaiting()}
			>
				<span class="waiting-head">
					{#if state !== "awaitingApproval"}
						<span class="waiting-mark" aria-hidden="true">?</span>
						<span class="waiting-word">Waiting</span>
					{/if}
					{#if identity.reason !== null}
						<span class="waiting-reason">· {identity.reason}</span>
					{/if}
				</span>
				{#if waitingCount > 0}
					<span class="waiting-count">· {waitingCount}<span class="waiting-count-words"><span class="waiting-count-filler" class:waiting-count-filler-hidden={!directWaiting}>{" waiting"}</span>{waitingCount === 1 ? " thread" : " threads"}</span></span>
				{/if}
				{#if remainingText !== null}
					<span class="waiting-remaining">· {remainingText}</span>
				{/if}
			</button>
		{/if}
		{#if identity.bubbled && !directWaiting}
			<span class="ancestry">Subagent waiting</span>
		{/if}
	</div>
	{#if showBand}
		<StatusBand {...band} />
	{/if}
</div>

<style>
	.thread-header {
		container: thread / inline-size;
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		column-gap: var(--space-2);
		width: 100%;
		min-width: 0;
	}

	.identity-row {
		display: flex;
		align-items: center;
		flex: 1 1 100%;
		gap: var(--space-2);
		min-width: 0;
	}

	.title {
		display: flex;
		align-items: baseline;
		flex: 1 1 0%;
		gap: var(--space-2);
		min-width: 0;
		margin: 0;
		overflow: hidden;
		font-size: var(--size-heading);
		font-weight: var(--weight-strong);
		letter-spacing: var(--tracking-title);
		line-height: var(--leading-card-title);
	}

	.title > bdi {
		display: -webkit-box;
		min-width: 0;
		overflow: hidden;
		overflow-wrap: anywhere;
		-webkit-box-orient: vertical;
		-webkit-line-clamp: 2;
		line-clamp: 2;
	}

	.title:has(.collision) {
		flex-direction: column;
		align-items: stretch;
		gap: 0;
		font-size: var(--size-body);
		line-height: var(--leading-tight);
	}

	.collision {
		display: flex;
		align-items: baseline;
		flex-wrap: nowrap;
		flex: 0 0 auto;
		gap: var(--space-1);
		min-width: 0;
		max-width: 100%;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
	}

	.collision bdi,
	.suffix {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.suffix {
		flex: none;
		font-family: var(--face-mono);
		font-variant-numeric: tabular-nums;
	}

	.waiting-button.quiet {
		flex: 0 1 auto;
		max-width: 55%;
		min-width: 0;
		padding: var(--space-1) var(--space-2);
		justify-content: flex-start;
		gap: var(--space-1);
		white-space: normal;
		overflow-wrap: anywhere;
		text-align: start;
		font-variant-numeric: tabular-nums;
	}

	.waiting-mark {
		color: var(--text);
		font-weight: var(--weight-strong);
	}

	.waiting-head {
		display: inline-flex;
		align-items: baseline;
		gap: var(--space-1);
		min-width: 0;
	}

	.ancestry {
		flex: 0 1 auto;
		min-width: 0;
		color: var(--text);
		font-size: var(--size-small);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		overflow-wrap: anywhere;
	}

	.identity-row :global(.tag) {
		flex: none;
		max-width: max(6rem, 40%);
	}

	.thread-header :global(.status-band) {
		flex: 1 1 100%;
		min-width: 0;
	}

	@container thread (29rem <= width < 64rem) {
		.identity-row:not(:has(.collision)) {
			flex-basis: 0;
		}

		.identity-row:not(:has(.collision)) + :global(.status-band) {
			flex: 0 0 clamp(12rem, 36%, 22rem);
		}

		.identity-row:not(:has(.collision)) .waiting-button:has(.waiting-reason):has(.waiting-remaining) {
			grid-template-columns: minmax(0, 1fr);
			line-height: round(down, var(--control-height-coarse) / 3, 1px);
		}

		.identity-row:not(:has(.collision)) .waiting-button:has(.waiting-reason):has(.waiting-remaining) .waiting-count-filler {
			display: none;
		}
	}

	@container thread (min-width: 64rem) {
		.identity-row {
			flex-basis: 0;
		}

		.thread-header :global(.status-band) {
			flex: 0 0 46%;
		}
	}

	@container thread (width < 64rem) {
		.title {
			min-width: min(7em, 36%);
		}

		.waiting-button.quiet {
			display: grid;
			grid-template-columns: minmax(0, 1fr);
			align-content: center;
			row-gap: 0;
			padding: 0;
			border-width: 0;
			font-size: var(--size-caption);
			line-height: var(--leading-code);
			letter-spacing: var(--tracking-body);
		}

		.waiting-button:has(.waiting-reason):has(.waiting-remaining) {
			grid-template-columns: auto auto;
		}

		.waiting-button:has(.waiting-reason) .waiting-remaining {
			grid-column: 1 / -1;
		}

		.waiting-head {
			flex-wrap: wrap;
			row-gap: 0;
		}

		.ancestry {
			max-width: 20%;
			font-size: var(--size-caption);
		}
	}

	@container thread (width < 40rem) {
		.identity-row {
			gap: var(--space-1);
		}

		.collision > bdi,
		.collision > [aria-hidden="true"],
		.waiting-count-filler-hidden {
			display: none;
		}
	}

	@container thread (width < 29rem) {
		.title {
			font-size: var(--size-body);
		}
	}

	@container thread (width < 26rem) {
		.waiting-button.quiet {
			line-height: round(down, var(--control-height-coarse) / 3, 1px);
		}

		.waiting-button:has(.waiting-reason):has(.waiting-remaining) {
			grid-template-columns: minmax(0, 1fr);
		}

		.waiting-count-filler {
			display: none;
		}

		.waiting-head {
			column-gap: 0;
		}
	}

	@container thread (width < 18rem) {
		.identity-row:has(.waiting-button) {
			display: grid;
			grid-template-columns: minmax(max(var(--tag-min-width), 7em), 1fr) minmax(0, 1fr);
			row-gap: 0;
		}

		.identity-row:has(.waiting-button) .title {
			min-width: 0;
			line-height: var(--leading-tight);
		}

		.waiting-button.quiet {
			grid-column: 2;
			grid-row: 1 / 3;
			max-width: none;
		}

		.waiting-head {
			display: block;
		}

		.ancestry {
			grid-column: 1 / -1;
			max-width: none;
		}
	}

	@container thread (width < 12rem) {
		.identity-row,
		.identity-row:has(.waiting-button) {
			display: grid;
			grid-template-columns: minmax(0, 1fr);
			row-gap: 0;
		}

		.waiting-button.quiet {
			grid-column: auto;
			grid-row: auto;
		}
	}
</style>
