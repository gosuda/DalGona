<script lang="ts">
import DiagramViewer from "#lib/components/DiagramViewer.svelte";
import DocumentFigure from "#lib/components/DocumentFigure.svelte";
import { activeConcreteTheme, renderDiagram } from "#lib/diagrams.ts";
import { documentBlockText, isSafeHttpUrl } from "#lib/document.svelte.ts";
import type { ConcreteTheme } from "#lib/theme/palette.ts";
import type {
	DocBlock,
	DocRun,
	DocSpan,
	DocumentStateView,
	FigureInputs,
	FigureKind,
	FigureReadParams,
	FigureReadResult,
} from "#lib/types.ts";

interface Props {
	readonly threadId: string;
	readonly itemId: string;
	readonly document: DocumentStateView | null;
	readonly fallbackText: string;
	readonly onReadFigure?:
		| ((params: FigureReadParams) => Promise<FigureReadResult>)
		| undefined;
	readonly onCopySpan?: ((span: DocSpan) => Promise<string>) | undefined;
}

let {
	threadId,
	itemId,
	document,
	fallbackText,
	onReadFigure,
	onCopySpan,
}: Props = $props();
let copiedBlockId = $state<string | null>(null);
let viewedBlock = $state.raw<DocBlock | null>(null);
const sealedCount = $derived(document?.sealed.length ?? 0);
const generation = $derived(document?.generation);
const dialectRevision = $derived(document?.dialectRevision);
let theme = $state<ConcreteTheme>(activeConcreteTheme());
$effect(() => {
	if (typeof globalThis.document === "undefined") {
		return;
	}
	const syncTheme = () => {
		const nextTheme = activeConcreteTheme();
		if (nextTheme !== theme) {
			theme = nextTheme;
		}
	};
	syncTheme();
	const observer = new MutationObserver(syncTheme);
	observer.observe(globalThis.document.documentElement, {
		attributes: true,
		attributeFilter: ["data-theme"],
	});
	const media = window.matchMedia?.("(prefers-color-scheme: dark)");
	media?.addEventListener?.("change", syncTheme);
	return () => {
		observer.disconnect();
		media?.removeEventListener?.("change", syncTheme);
	};
});
const figureInputs = $derived<FigureInputs>({
	dark: theme === "night" || theme.endsWith("-night"),
	palette: theme,
	scale: 1,
	maxCols: 0,
	maxRows: 0,
	display: true,
});

async function localDiagram(language: "svg" | "nomnoml", source: string) {
	if (typeof window === "undefined") return null;
	const svg = await renderDiagram(language, source);
	const root = new DOMParser()
		.parseFromString(svg, "text/html")
		.querySelector("svg");
	if (root === null) return null;
	const image = new XMLSerializer().serializeToString(root);
	return { svg, src: `data:image/svg+xml,${encodeURIComponent(image)}` };
}

function blockFigureKind(block: DocBlock): FigureKind | null {
	if (block.kind === "formula") {
		return "math";
	}
	return block.language === "mermaid" || block.language === "d2"
		? block.language
		: null;
}

function figureRequest(
	ownerId: string | undefined,
	kind: FigureKind | null,
	runStart: number | undefined,
	display: boolean,
): FigureReadParams | null {
	if (
		!ownerId ||
		kind === null ||
		generation !== itemId ||
		dialectRevision === undefined ||
		onReadFigure === undefined
	) {
		return null;
	}
	return {
		threadId,
		itemId,
		generation,
		dialectRevision,
		block: ownerId,
		...(runStart === undefined ? {} : { runStart }),
		kind,
		inputs: { ...figureInputs, display },
	};
}

function headingLevel(block: DocBlock): number {
	return Math.min(6, Math.max(1, block.level ?? 1));
}

async function copyBlock(block: DocBlock): Promise<void> {
	if (onCopySpan === undefined) {
		return;
	}
	try {
		const text = await onCopySpan(block.span);
		await navigator.clipboard.writeText(text);
		copiedBlockId = block.id ?? null;
		setTimeout(() => {
			if (copiedBlockId === (block.id ?? null)) {
				copiedBlockId = null;
			}
		}, 1800);
	} catch {
		copiedBlockId = null;
	}
}
</script>

{#snippet styledText(run: DocRun)}
	{#if ((run.style ?? 0) & 1) !== 0}
		<strong
			>{#if ((run.style ?? 0) & 2) !== 0}<em
				>{#if ((run.style ?? 0) & 4) !== 0}<s>{run.text}</s>{:else}{run.text}{/if}</em
			>{:else if ((run.style ?? 0) & 4) !== 0}<s>{run.text}</s>{:else}{run.text}{/if}</strong
		>
	{:else if ((run.style ?? 0) & 2) !== 0}
		<em
			>{#if ((run.style ?? 0) & 4) !== 0}<s>{run.text}</s>{:else}{run.text}{/if}</em
		>
	{:else if ((run.style ?? 0) & 4) !== 0}
		<s>{run.text}</s>
	{:else}{run.text}{/if}
{/snippet}

{#snippet runNode(run: DocRun, top: DocBlock | null)}
	{#if run.kind === "soft_break"}
		{run.text}
	{:else if run.kind === "hard_break"}
		<br />{run.text}
	{:else if run.kind === "image"}
		{#if run.imageUrl !== undefined && isSafeHttpUrl(run.imageUrl)}
			{#if run.link !== undefined && isSafeHttpUrl(run.link)}
				<a href={run.link} target="_blank" rel="noopener noreferrer" title={run.title}
					><img src={run.imageUrl} alt={run.text} title={run.title} /></a
				>
			{:else}
				<img src={run.imageUrl} alt={run.text} title={run.title} />
			{/if}
		{:else}<span>{run.text}</span>{/if}
	{:else if run.kind === "formula"}
		{@const ownerId = top?.id}
		{@const runStart = run.span.start}
		{@const display = run.display ?? false}
		<DocumentFigure
			request={figureRequest(ownerId, "math", runStart, display)}
			sourceText={run.text}
			inline
			{onReadFigure}
		/>
	{:else if run.kind === "code"}
		{#if run.link !== undefined && isSafeHttpUrl(run.link)}
			<a href={run.link} target="_blank" rel="noopener noreferrer" title={run.title}
				><code>{@render styledText(run)}</code></a
			>
		{:else}
			<code>{@render styledText(run)}</code>
		{/if}
	{:else if run.link !== undefined && isSafeHttpUrl(run.link)}
		<a href={run.link} target="_blank" rel="noopener noreferrer" title={run.title}
			>{@render styledText(run)}</a
		>
	{:else if run.kind === "text"}
		{@render styledText(run)}
	{:else}
		<span class="doc-unknown-run">{run.text}</span>
	{/if}
{/snippet}

{#snippet runsOf(block: DocBlock, top: DocBlock | null)}
	{#each block.runs ?? [] as run, index (index)}
		{@render runNode(run, top)}
	{/each}
{/snippet}

{#snippet cellRuns(cell: DocBlock, top: DocBlock | null)}
	{@render runsOf(cell, top)}
{/snippet}

{#snippet codeSource(block: DocBlock, top: DocBlock | null, busy = false)}
	<pre aria-busy={busy ? "true" : undefined}><code>{@render runsOf(block, top)}</code></pre>
{/snippet}

{#snippet blockNode(block: DocBlock, top: DocBlock | null)}
	{#if block.kind === "paragraph"}
		<p>{@render runsOf(block, top)}</p>
	{:else if block.kind === "heading"}
		<svelte:element this={`h${headingLevel(block)}`}
			>{@render runsOf(block, top)}</svelte:element
		>
	{:else if block.kind === "rule"}
		<hr />
	{:else if block.kind === "quote"}
		<blockquote
			>{@render runsOf(block, top)}{#each block.children ?? [] as child, index (index)}{@render blockNode(child, top)}{/each}</blockquote
		>
	{:else if block.kind === "unordered_list"}
		<ul>{#each block.children ?? [] as child, index (index)}{@render blockNode(child, top)}{/each}</ul>
	{:else if block.kind === "ordered_list"}
		<ol start={block.startNumber}
			>{#each block.children ?? [] as child, index (index)}{@render blockNode(child, top)}{/each}</ol
		>
	{:else if block.kind === "list_item"}
		{@const isTask = block.task === "open" || block.task === "done"}
		<li class:doc-task={isTask}>
			{#if isTask}
				{@const labelRuns = block.runs?.length ? block.runs : block.children?.[0]?.runs}
				<input
					type="checkbox"
					disabled
					checked={block.task === "done"}
					aria-label={labelRuns?.map((run) => run.text).join("").trim() || "Task"}
				/>
			{/if}{@render runsOf(block, top)}{#each block.children ?? [] as child, index (index)}{@render blockNode(child, top)}{/each}
		</li>
	{:else if block.kind === "code_block"}
		{@const language = block.language}
		{#if top !== null && (language === "svg" || language === "nomnoml")}
			{@const source = documentBlockText(block)}
			{#await localDiagram(language, source)}
				{@render codeSource(block, top, true)}
			{:then preview}
				{#if preview !== null}
					<figure class="doc-diagram">
						<button
							type="button"
							class="quiet doc-preview"
							aria-label={`Enlarge ${language} diagram`}
							onclick={() => (viewedBlock = block)}
						>
							<img class="doc-figure-image" src={preview.src} alt={source} />
						</button>
						<details>
							<summary>Source</summary>
							{@render codeSource(block, top)}
						</details>
					</figure>
					{#if viewedBlock === block}
						<DiagramViewer
							open
							svg={preview.svg}
							label={language}
							onClose={() => (viewedBlock = null)}
						/>
					{/if}
				{:else}
					{@render codeSource(block, top)}
				{/if}
			{:catch}
				{@render codeSource(block, top)}
			{/await}
		{:else}
			{@render codeSource(block, top)}
		{/if}
	{:else if block.kind === "formula" || block.kind === "diagram"}
		{@const ownerId = top?.id}
		{@const runStart = block === top ? undefined : block.span.start}
		{@const kind = blockFigureKind(block)}
		<figure class={block.kind === "formula" ? "doc-formula" : "doc-diagram"}
			><DocumentFigure
				request={figureRequest(ownerId, kind, runStart, kind === "math")}
				sourceText={documentBlockText(block)}
				{onReadFigure}
			/></figure
		>
	{:else if block.kind === "table"}
		<table>
			{#each block.children ?? [] as child, index (index)}
				{#if child.kind === "table_header"}
					<thead><tr
						>{#each child.children ?? [] as cell, cellIndex (cellIndex)}<th
								scope="col"
								align={cell.align}>{@render cellRuns(cell, top)}</th
							>{/each}</tr></thead
					>
				{:else if child.kind === "table_row"}
					<tbody><tr
						>{#each child.children ?? [] as cell, cellIndex (cellIndex)}<td
								align={cell.align}>{@render cellRuns(cell, top)}</td
							>{/each}</tr></tbody
					>
				{:else}
					{@render blockNode(child, top)}
				{/if}
			{/each}
		</table>
	{:else if block.kind === "table_header"}
		<table><thead><tr
			>{#each block.children ?? [] as cell, index (index)}<th scope="col" align={cell.align
				}>{@render cellRuns(cell, top)}</th
			>{/each}</tr></thead></table
		>
	{:else if block.kind === "table_row"}
		<table><tbody><tr
			>{#each block.children ?? [] as cell, index (index)}<td align={cell.align}
				>{@render cellRuns(cell, top)}</td
			>{/each}</tr></tbody></table
		>
	{:else if block.kind === "table_cell"}
		<table><tbody><tr><td align={block.align}>{@render runsOf(block, top)}</td></tr></tbody></table>
	{:else if block.kind === "literal"}
		<pre>{@render runsOf(block, top)}</pre>
	{:else if block.kind === "trivia"}
		{@render runsOf(block, top)}
	{:else}
		<p class="doc-unknown">{documentBlockText(block)}</p>
	{/if}
{/snippet}

{#if document === null}
	<p class="doc-fallback">{fallbackText}</p>
{:else}
	<div class="document">
		{#each [...document.sealed, ...document.tail] as block, index (index < sealedCount ? block.id ?? index : index)}
			<div class="doc-block" data-block-kind={block.kind} data-block-id={block.id}>
				{@render blockNode(block, index < sealedCount ? block : null)}
				{#if onCopySpan !== undefined}
					<button
						type="button"
						class="quiet doc-copy"
						aria-label={`Copy source for ${block.kind} block`}
						onclick={() => void copyBlock(block)}
					>{copiedBlockId === block.id ? "Copied" : "Copy"}</button>
				{/if}
			</div>
		{/each}
	</div>
{/if}

<style>
	.doc-fallback {
		white-space: pre-wrap;
		margin: 0;
	}

	.doc-task {
		list-style-type: none;
		position: relative;
	}

	.doc-task > input {
		position: absolute;
		inset-inline-end: 100%;
		inset-block-start: 0.5lh;
		transform: translateY(-50%);
		margin: 0;
		margin-inline-end: var(--space-2);
		pointer-events: none;
	}

	.doc-formula,
	.doc-diagram {
		margin: 0 0 var(--space-3);
	}

	.doc-preview {
		max-width: 100%;
		cursor: zoom-in;
	}

	.document :global(.doc-figure-image) {
		max-width: 100%;
		height: auto;
	}

	.doc-unknown {
		outline: 1px dashed var(--warning-text, currentColor);
	}

	.doc-copy {
		margin-block-end: var(--space-2);
	}

	:global(body:has(.completion)) .doc-copy { display: none; }
</style>
