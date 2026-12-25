<script lang="ts">
import { MediaQuery, SvelteSet } from "svelte/reactivity";
import { handoffFocus, messageOrTranscript } from "#lib/focus.ts";
import { countLabel } from "#lib/labels.ts";
import type { Notice, NoticeAction, WaitingElsewhere } from "#lib/types.ts";

interface Props {
	notices: readonly Notice[];
	waiting: WaitingElsewhere;
	onDismiss: (id: number) => void;
	onOpenWaiting: (threadId: string) => void;
	announcement?: string;
	inMore?: boolean;
}

let {
	notices,
	waiting,
	onDismiss,
	onOpenWaiting,
	announcement = "",
	inMore = false,
}: Props = $props();
const compact = new MediaQuery("(max-width: 52rem)");
const consumedActions = new SvelteSet<NoticeAction>();
let errors = $derived(notices.filter((notice) => notice.tone === "error"));
let others = $derived(notices.filter((notice) => notice.tone !== "error"));
let waitingText = $derived(
	`${countLabel(waiting.count, "request", "requests")} waiting on another thread.`,
);
let showAll = $derived(inMore || !compact.current);
let announcementText = $derived(
	announcement === "" ||
		errors.some((notice) => notice.text === announcement) ||
		others.some((notice) => notice.text === announcement) ||
		(waiting.count > 0 && waitingText === announcement)
		? ""
		: announcement,
);

function runAction(action: NoticeAction): void {
	if (consumedActions.has(action)) return;
	consumedActions.add(action);
	action.run();
}
</script>

<div class="notices" role={inMore ? undefined : "alert"} aria-atomic="false">
	{#each errors as notice (notice.id)}
		{@render row(notice)}
	{/each}
</div>
<div class="notices" role={inMore ? undefined : "status"} aria-atomic="false">
	{#if !inMore}
		<p class="sr-only">{announcementText}</p>
	{/if}
	{#if waiting.count > 0}
		<div class="notice notice-info" class:sr-only={!showAll}>
			<p class:sr-only={!showAll}>{waitingText}</p>
			{#if showAll && waiting.threadId}
				{@const threadId = waiting.threadId}
				<button class="quiet" onclick={() => onOpenWaiting(threadId)}>Open thread</button>
			{/if}
		</div>
	{/if}
	{#each others as notice (notice.id)}
		{@render row(notice)}
	{/each}
</div>

{#snippet row(notice: Notice)}
	{@const hidden = !showAll}
	<div class="notice notice-{notice.tone}" class:sr-only={hidden}>
		<p class:sr-only={hidden}>{notice.text}</p>
		{#if !hidden}
			{#each notice.actions as action}
				{@const consumed = consumedActions.has(action)}
				<button
					class="quiet"
					aria-disabled={consumed ? "true" : undefined}
					onclick={() => runAction(action)}
					{@attach handoffFocus(messageOrTranscript, { preventScroll: true })}
				>{action.label}</button>
			{/each}
			<button class="quiet" onclick={() => onDismiss(notice.id)} {@attach handoffFocus(messageOrTranscript, { preventScroll: true })}>Dismiss</button>
		{/if}
	</div>
{/snippet}

<style>
	.notices {
		min-width: 0;
	}

	.notice {
		display: flex;
		min-width: 0;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-3);
		margin: 0 var(--space-6) var(--space-3);
		border-inline-start: var(--selection-bar-width) solid currentColor;
		padding: var(--space-3);
		font-size: var(--size-small);
	}

	.notice.sr-only {
		margin: 0;
		padding: 0;
		border: 0;
	}

	.notice p {
		min-width: 0;
		margin: 0;
		overflow-wrap: anywhere;
	}

	.notice-error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.notice-warning {
		color: var(--warning-text);
	}

	.notice-info {
		color: var(--dim);
	}

	.notice button {
		flex: none;
		padding: var(--space-1) var(--space-3);
	}

	.notice button[aria-disabled="true"] {
		color: var(--muted);
		cursor: default;
	}

	@media (pointer: coarse) {
		.notice button {
			min-height: var(--control-height-coarse);
		}
	}

	@media (max-width: 52rem) {
		.notice {
			margin-inline: 0;
		}

		.notice button {
			min-height: var(--control-height-coarse);
		}
	}
</style>
