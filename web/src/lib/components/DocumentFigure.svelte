<script lang="ts">
import type { FigureReadParams, FigureReadResult } from "#lib/types.ts";

interface Props {
	readonly request: FigureReadParams | null;
	readonly sourceText: string;
	readonly onReadFigure?:
		| ((params: FigureReadParams) => Promise<FigureReadResult>)
		| undefined;
}

let { request, sourceText, onReadFigure }: Props = $props();
let result = $state<FigureReadResult | null>(null);
let failed = $state(false);

$effect(() => {
	const current = request;
	result = null;
	failed = false;
	if (current === null || onReadFigure === undefined) {
		return;
	}
	let cancelled = false;
	let pending: Promise<FigureReadResult>;
	try {
		pending = onReadFigure(current);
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
</script>

{#if result !== null && result.png !== ""}
	<img
		class="doc-figure-image"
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
