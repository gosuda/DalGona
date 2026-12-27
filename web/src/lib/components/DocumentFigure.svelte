<script lang="ts">
import { untrack } from "svelte";
import { figureCacheKey } from "#lib/document.svelte.ts";
import type { FigureReadParams, FigureReadResult } from "#lib/types.ts";

interface Props {
	readonly request: FigureReadParams | null;
	readonly sourceText: string;
	readonly inline?: boolean;
	readonly onReadFigure?:
		| ((params: FigureReadParams) => Promise<FigureReadResult>)
		| undefined;
}

let { request, sourceText, inline = false, onReadFigure }: Props = $props();
const requestKey = $derived(request === null ? null : figureCacheKey(request));
const reader = $derived(onReadFigure);
let result = $state<FigureReadResult | null>(null);
let failed = $state(false);
let imageEl = $state<HTMLImageElement | undefined>(undefined);
let renderedHeight = $state(0);

$effect(() => {
	const current = requestKey === null ? null : untrack(() => request);
	const read = reader;
	result = null;
	failed = false;
	if (current === null || read === undefined) {
		return;
	}
	let cancelled = false;
	let pending: Promise<FigureReadResult>;
	try {
		pending = untrack(() => read(current));
	} catch {
		failed = true;
		return () => {
			cancelled = true;
		};
	}
	pending
		.then((value) => {
			if (!cancelled) {
				result = value;
			}
		})
		.catch(() => {
			if (!cancelled) {
				failed = true;
			}
		});
	return () => {
		cancelled = true;
	};
});

$effect(() => {
	if (!inline) {
		return;
	}
	const el = imageEl;
	if (el === undefined) {
		renderedHeight = 0;
		return;
	}
	const fallbackHeight = () =>
		el.clientHeight || el.getBoundingClientRect().height;
	if (typeof ResizeObserver === "undefined") {
		renderedHeight = fallbackHeight();
		return;
	}
	renderedHeight = fallbackHeight();
	const observer = new ResizeObserver((entries) => {
		const entry = entries[0];
		renderedHeight = entry?.contentRect?.height || fallbackHeight();
	});
	observer.observe(el);
	return () => {
		observer.disconnect();
	};
});

const inlineDescent = $derived.by<number | undefined>(() => {
	if (!inline || result === null || result.height <= 0) {
		return undefined;
	}
	const baseline = result.baseline;
	if (
		typeof baseline !== "number" ||
		!Number.isFinite(baseline) ||
		baseline <= 0 ||
		baseline > result.height
	) {
		return undefined;
	}
	const naturalDescent = result.height - baseline;
	const descent =
		renderedHeight > 0
			? naturalDescent * (renderedHeight / result.height)
			: naturalDescent;
	const rounded = Math.round(descent);
	return rounded > 0 ? rounded : undefined;
});
</script>

{#if result !== null && result.png !== ""}
	<img
		bind:this={imageEl}
		class="doc-figure-image"
		style:vertical-align={inlineDescent === undefined
			? undefined
			: `-${inlineDescent}px`}
		src={`data:image/png;base64,${result.png}`}
		alt={result.accessibleText || sourceText}
		width={result.width > 0 ? result.width : undefined}
		height={result.height > 0 ? result.height : undefined}
	/>
{:else}
	<code
		class="doc-figure-source"
		aria-busy={request !== null && !failed ? "true" : undefined}
		title={failed ? "Figure unavailable" : undefined}>{sourceText}</code
	>
{/if}
