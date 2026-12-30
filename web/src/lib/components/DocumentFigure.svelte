<script lang="ts">
import { untrack } from "svelte";
import DiagramViewer from "#lib/components/DiagramViewer.svelte";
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
let viewing = $state(false);

$effect(() => {
	const current = requestKey === null ? null : untrack(() => request);
	const read = reader;
	result = null;
	failed = false;
	viewing = false;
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
	{#if !inline && request?.kind !== "math"}
		<button
			type="button"
			class="quiet doc-preview"
			aria-label={`Enlarge ${request?.kind ?? "rendered"} diagram`}
			onclick={() => (viewing = true)}
		>
			<img
				bind:this={imageEl}
				class="doc-figure-image"
				src={`data:image/png;base64,${result.png}`}
				alt={result.accessibleText || sourceText}
				width={result.width > 0 ? result.width : undefined}
				height={result.height > 0 ? result.height : undefined}
			/>
		</button>
		{#if viewing}
			<DiagramViewer
				open
				png={result.png}
				width={result.width}
				height={result.height}
				alt={result.accessibleText || sourceText}
				label={request?.kind ?? "rendered"}
				onClose={() => (viewing = false)}
			/>
		{/if}
	{:else}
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
	{/if}
{:else}
	<code
		class="doc-figure-source"
		aria-busy={request !== null && !failed ? "true" : undefined}
		title={failed ? "Figure unavailable" : undefined}>{sourceText}</code
	>
{/if}

<style>
	.doc-preview {
		max-width: 100%;
		padding: 0;
		cursor: zoom-in;
	}
</style>
