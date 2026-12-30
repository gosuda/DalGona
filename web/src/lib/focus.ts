import type { Attachment } from "svelte/attachments";

interface FieldSelection {
	readonly field: HTMLInputElement | HTMLTextAreaElement;
	readonly start: number;
	readonly end: number;
	readonly direction: "forward" | "backward" | "none";
}

interface Layer {
	readonly node: () => Element | null | undefined;
	readonly openers: () => readonly (Element | null | undefined)[];
}

const layers: Layer[] = [];
let lastFocused: HTMLElement | null = null;

const controls =
	"button, a[href], input, select, textarea, summary, [tabindex]:not([tabindex='-1'])";

export function messageOrTranscript(): HTMLElement | undefined {
	const prompt = document.getElementById("prompt");
	if (
		prompt !== null &&
		!prompt.matches(":disabled") &&
		prompt.inert !== true &&
		prompt.closest("[inert]") === null
	)
		return prompt;
	return document.getElementById("transcript") ?? undefined;
}

export function isDrafting(): boolean {
	const active = document.activeElement;
	return (
		active instanceof HTMLTextAreaElement &&
		active.id === "prompt" &&
		active.value.trim() !== ""
	);
}

function takeFocus(control: Element | null | undefined): boolean {
	if (!(control instanceof HTMLElement) || control === document.body) {
		return false;
	}
	control.focus({ preventScroll: true });
	return document.activeElement === control;
}

function takeLeader(target: Element | null | undefined): boolean {
	for (let node = target; node; node = node.parentElement) {
		if (node.id === "") continue;
		const id = CSS.escape(node.id);
		const leaders = document.querySelectorAll(
			`[popovertarget="${id}"], [aria-controls="${id}"]`,
		);
		if ([...leaders].some(takeFocus)) return true;
	}
	return false;
}

function takeTopLayer(): boolean {
	const top = layers.at(-1)?.node();
	return top ? [...top.querySelectorAll(controls)].some(takeFocus) : false;
}

export function restoreFocus(
	openers: readonly (Element | null | undefined)[],
	closed?: Element | null,
): void {
	for (const opener of openers) {
		if (takeFocus(opener) || takeLeader(opener)) return;
	}
	if (takeLeader(closed) || takeTopLayer()) return;
	takeFocus(messageOrTranscript());
}

function focusedElement(): HTMLElement | null {
	const active = document.activeElement;
	return active instanceof HTMLElement &&
		active !== document.body &&
		active.isConnected
		? active
		: null;
}

function fieldSelection(field: Element | null): FieldSelection | null {
	if (
		!(field instanceof HTMLTextAreaElement) &&
		!(field instanceof HTMLInputElement)
	) {
		return null;
	}
	const { selectionStart, selectionEnd, selectionDirection } = field;
	if (selectionStart === null || selectionEnd === null) return null;
	return {
		field,
		start: selectionStart,
		end: selectionEnd,
		direction: selectionDirection ?? "none",
	};
}

function restoreSelection(saved: FieldSelection | null): void {
	if (saved === null || document.activeElement !== saved.field) return;
	const end = Math.min(saved.end, saved.field.value.length);
	const start = Math.min(saved.start, end);
	saved.field.setSelectionRange(start, end, saved.direction);
}

export function openLayer(
	node: Layer["node"],
	home?: () => Element | null | undefined,
): (hide?: () => void) => void {
	const active = focusedElement();
	const parent =
		active === null
			? layers.at(-1)
			: layers.findLast((layer) => layer.node()?.contains(active));
	const selection = fieldSelection(active);
	const captured = [...(active ? [active] : []), ...(parent?.openers() ?? [])];
	const layer: Layer = {
		node,
		openers: home ? () => [home()] : () => captured,
	};
	layers.push(layer);
	return (hide) => {
		layers.splice(layers.indexOf(layer), 1);
		const closed = layer.node();
		const focused = focusedElement();
		const inside = focused === null || closed?.contains(focused) === true;
		hide?.();
		if (!inside) return;
		restoreFocus(layer.openers(), closed);
		restoreSelection(selection);
	};
}

export function handoffFocus(
	fallback: () => HTMLElement | undefined,
	options?: FocusOptions,
): Attachment<HTMLElement> {
	return (node) => {
		const track = (): void => {
			lastFocused = node;
		};
		node.addEventListener("focusin", track);
		return () => {
			node.removeEventListener("focusin", track);
			if (lastFocused !== node) return;
			queueMicrotask(() => {
				const active = document.activeElement;
				if (active === null || active === document.body) {
					fallback()?.focus(options);
				}
			});
		};
	};
}
