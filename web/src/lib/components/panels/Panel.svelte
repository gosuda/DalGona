<script lang="ts">
import { getContext, onDestroy, type Snippet } from "svelte";
import { messageOrTranscript } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";
import { Session } from "#lib/session.svelte.ts";

interface Props {
	readonly title: string;
	readonly open: boolean;
	readonly onClose: () => void;
	readonly children: Snippet<[boolean]>;
	readonly footer?: Snippet;
	readonly instant?: boolean;
	readonly wide?: boolean;
}

interface FieldSelection {
	readonly start: number;
	readonly end: number;
	readonly direction: "forward" | "backward" | "none" | null;
}

let {
	title,
	open,
	onClose,
	children,
	footer,
	instant = false,
	wide = false,
}: Props = $props();
const titleId = $props.id();
let dialog = $state<HTMLDialogElement>();
let opener: HTMLElement | null = null;
let openerSelection: FieldSelection | null = null;
let composing = $state(false);
const visible = $derived(open || composing);
let heldEscape = false;
const currentSession = getContext<(() => Session) | undefined>(Session);
let releasePanel: (() => void) | undefined;
let fieldObserver: MutationObserver | undefined;

function startComposition(event: CompositionEvent): void {
	const field = event.target;
	const node = dialog;
	if (composing || !node || !(field instanceof Node)) return;
	fieldObserver = new MutationObserver(() => {
		if (!node.contains(field)) endComposition();
	});
	fieldObserver.observe(node, { childList: true, subtree: true });
	composing = true;
	releasePanel = currentSession?.().holdPanelForComposition();
}

function endComposition(): void {
	if (!composing) return;
	fieldObserver?.disconnect();
	fieldObserver = undefined;
	composing = false;
	releasePanel?.();
	releasePanel = undefined;
}

onDestroy(endComposition);

function fieldSelection(node: HTMLElement): FieldSelection | null {
	if (
		!(node instanceof HTMLTextAreaElement) &&
		!(node instanceof HTMLInputElement)
	)
		return null;
	const { selectionStart, selectionEnd, selectionDirection } = node;
	if (selectionStart === null || selectionEnd === null) return null;
	return {
		start: selectionStart,
		end: selectionEnd,
		direction: selectionDirection,
	};
}

function restoreSelection(node: HTMLElement): void {
	if (openerSelection === null) return;
	if (
		!(node instanceof HTMLTextAreaElement) &&
		!(node instanceof HTMLInputElement)
	)
		return;
	const end = Math.min(openerSelection.end, node.value.length);
	const start = Math.min(openerSelection.start, end);
	node.setSelectionRange(start, end, openerSelection.direction ?? "none");
}

function topmostOpenDialog(): HTMLDialogElement | null {
	const dialogs = document.querySelectorAll<HTMLDialogElement>("dialog[open]");
	return dialogs[dialogs.length - 1] ?? null;
}

function usableOpener(
	node: HTMLElement | null,
	top: HTMLDialogElement | null,
): node is HTMLElement {
	if (node === null) return false;
	const ancestorDialog = node.closest("dialog");
	if (
		ancestorDialog !== null &&
		!(ancestorDialog instanceof HTMLDialogElement && ancestorDialog.open)
	)
		return false;
	return (
		node !== document.body &&
		node.isConnected &&
		!node.matches(":disabled") &&
		node.inert !== true &&
		node.closest("[inert]") === null &&
		(top === null || top.contains(node))
	);
}

$effect(() => {
	const node = dialog;
	if (node === undefined) return;
	if (visible && !node.open) {
		heldEscape = false;
		opener =
			document.activeElement instanceof HTMLElement
				? document.activeElement
				: null;
		openerSelection = opener === null ? null : fieldSelection(opener);
		node.showModal();
		(
			node.querySelector<HTMLElement>(
				".panel-body button:not(:disabled), .panel-body a[href], .panel-body input:not(:disabled), .panel-body select:not(:disabled), .panel-body textarea:not(:disabled), .panel-body summary, .panel-body [tabindex]:not([tabindex='-1'])",
			) ?? node
		)?.focus();
	} else if (!visible && node.open) {
		const selection = document.getSelection();
		if (selection && node.contains(selection.anchorNode)) {
			selection.removeAllRanges();
		}
		node.close();
		const top = topmostOpenDialog();
		const active = document.activeElement;
		const inTop =
			top !== null &&
			active instanceof HTMLElement &&
			active !== top &&
			top.contains(active);
		if (!inTop || active === opener) {
			if (usableOpener(opener, top)) {
				opener.focus({ preventScroll: true });
				restoreSelection(opener);
			} else {
				const fallback = messageOrTranscript();
				if (
					fallback !== undefined &&
					(top === null || top.contains(fallback))
				) {
					fallback.focus({ preventScroll: true });
				}
			}
		}
		opener = null;
		openerSelection = null;
	}
});

function onKey(event: KeyboardEvent): void {
	if (event.key !== "Escape") return;
	if (composing || isImeKey(event)) {
		if (isImeKey(event)) heldEscape = true;
		return;
	}
	if (event.repeat) return;
	event.preventDefault();
	onClose();
}

function onRelease(event: KeyboardEvent): void {
	if (event.key === "Escape") heldEscape = false;
}

function onCancel(event: Event): void {
	event.preventDefault();
	if (composing || heldEscape) return;
	onClose();
}
</script>

<dialog
	bind:this={dialog}
	class="panel"
	class:instant
	class:wide
	aria-labelledby={visible ? titleId : undefined}
	onkeydown={onKey}
	onkeyup={onRelease}
	oncancel={onCancel}
	oncompositionstart={startComposition}
	oncompositionend={endComposition}
	onfocusout={endComposition}
>
	{#if visible}
		<header class="panel-head">
			<h2 id={titleId}>{title}</h2>
		</header>
	{/if}
	<div class="panel-body">
		{@render children(visible)}
	</div>
	{#if open && footer}
		<footer class="panel-foot">
			{@render footer()}
		</footer>
	{/if}
</dialog>

<style>
	.panel {
		--safe-end: env(safe-area-inset-right, 0px);
		--panel-available: calc(
			100dvw - env(safe-area-inset-left, 0px) -
				env(safe-area-inset-right, 0px)
		);
		--dialog-origin: right center;
		box-sizing: border-box;
		width: min(36rem, calc(var(--panel-available) - var(--space-8)));
		max-width: 100%;
		max-height: calc(
			100dvh - env(safe-area-inset-top, 0px) -
				env(safe-area-inset-bottom, 0px) - var(--space-8)
		);
		margin-inline-start: auto;
		margin-inline-end: calc(var(--space-4) + var(--safe-end));
		padding: var(--space-4);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		background: var(--surface);
		color: var(--text);
	}

	.panel.wide {
		width: min(70rem, calc(var(--panel-available) - var(--space-8)));
	}

	@media (max-width: 20rem) {
		.panel,
		.panel.wide {
			width: var(--panel-available);
			margin-inline-end: var(--safe-end);
		}
	}

	:global(html[dir="rtl"]) .panel {
		--safe-end: env(safe-area-inset-left, 0px);
		--dialog-origin: left center;
	}

	.panel[open] {
		display: flex;
		flex-direction: column;
	}

	.panel-head {
		flex: none;
		min-width: 0;
	}

	.panel-head h2 {
		margin: 0 0 var(--space-3);
		font-family: var(--face-title);
		font-size: var(--size-title);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-display);
		line-height: var(--leading-card-title);
		text-wrap-style: stable;
	}

	.panel-body {
		flex: 0 1 auto;
		min-height: 0;
		min-width: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.panel-foot {
		flex: none;
		display: flex;
		flex-wrap: wrap;
		justify-content: flex-end;
		gap: var(--space-3);
		margin-block-start: var(--space-3);
		min-width: 0;
	}

	.panel-foot :global(button) {
		max-width: 100%;
		white-space: normal;
		overflow-wrap: anywhere;
	}
</style>
