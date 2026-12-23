<script lang="ts">
import type { OutboxEntry } from "../session/turns";

interface Props {
	items: readonly string[];
	running?: boolean;
	onSteerNow?: ((index: number) => void) | undefined;
	onEdit: (index: number) => void;
	onRemove: (index: number) => void;
	unsent?: readonly OutboxEntry[];
	onSendAsNew?: ((operationId: string) => void) | undefined;
	onCheckAgain?: ((operationId: string) => void) | undefined;
	onDiscardUnsent?: ((operationId: string) => void) | undefined;
}

let {
	items,
	unsent = [],
	running = false,
	onSteerNow,
	onEdit,
	onRemove,
	onSendAsNew,
	onCheckAgain,
	onDiscardUnsent,
}: Props = $props();

function firstLine(text: string): string {
	return text.split("\n", 1)[0] ?? "";
}
</script>

{#if items.length > 0 || unsent.length > 0}
	<div class="queue-tray">
		<div class="queue-head">
			<span class="queue-label">Queued</span>
			{#if items.length > 0}
				<span class="count">{items.length} of 32</span>
			{/if}
			{#if !running && items.length > 0}
				<span class="queue-hint">Enter sends next · {items.length} held</span>
			{/if}
			<span class="queue-hint">Ctrl+↑ recalls latest</span>
		</div>
		{#if items.length > 0}
			<ol class="queue" aria-label="Queued follow-ups">
				{#each items as item, index (index)}
					<li>
						<span class="text">{firstLine(item)}</span>
						<span class="queue-actions">
							{#if running && onSteerNow !== undefined}
								<button
									class="quiet"
									type="button"
									onclick={() => onSteerNow(index)}
								>Steer now</button>
							{/if}
							<button class="quiet" type="button" onclick={() => onEdit(index)}>Edit</button>
							<button class="quiet" type="button" onclick={() => onRemove(index)}>Remove</button>
						</span>
					</li>
				{/each}
			</ol>
		{/if}
		{#if unsent.length > 0}
			<ol class="queue" aria-label="Not sent follow-ups">
				{#each unsent as entry, index (entry.operationId || index)}
					<li>
						<span class="text">{firstLine(entry.text)}</span>
						{#if entry.state === "refused"}
							<span>Refused</span>
						{:else if entry.state === "unknown"}
							<span>Unknown</span>
						{/if}
						<span class="queue-actions">
							{#if entry.state === "refused" && onSendAsNew !== undefined}
								<button
									class="quiet"
									type="button"
									onclick={() => onSendAsNew(entry.operationId)}
								>Send as new message</button>
							{/if}
							{#if entry.state === "unknown" && onCheckAgain !== undefined}
								<button
									class="quiet"
									type="button"
									onclick={() => onCheckAgain(entry.operationId)}
								>Check again</button>
							{/if}
							{#if onDiscardUnsent !== undefined}
								<button
									class="quiet"
									type="button"
									onclick={() => onDiscardUnsent(entry.operationId)}
								>Discard</button>
							{/if}
						</span>
					</li>
				{/each}
			</ol>
		{/if}
	</div>
{/if}

<style>
	.queue-tray {
		border: var(--border-width) solid var(--line);
		border-block-end: 0;
		border-radius: var(--radius-card) var(--radius-card) 0 0;
		background: var(--surface);
		padding: var(--space-2) var(--space-3);
	}

	.queue-head {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-block-end: var(--space-1);
		color: var(--dim);
		font-size: var(--size-caption);
		letter-spacing: var(--tracking-caption);
	}

	.queue-label {
		font-family: var(--face-title);
		font-weight: var(--weight-title);
		text-transform: uppercase;
	}

	.queue-hint {
		margin-inline-start: auto;
	}

	.queue {
		display: grid;
		gap: var(--space-1);
		margin: 0;
		padding: 0;
		list-style: none;
		font-size: var(--size-small);
	}

	li {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		min-width: 0;
	}

	.text {
		flex: 1 1 12rem;
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.queue-actions {
		display: inline-flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-1);
		min-width: 0;
	}

	@media (pointer: coarse), (max-width: 20rem) {
		button {
			min-width: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}
	}
</style>
