<script lang="ts">
import { untrack } from "svelte";
import ThreadIdentity from "#lib/components/ThreadIdentity.svelte";
import { handoffFocus, messageOrTranscript, openLayer } from "#lib/focus.ts";
import { threadHue } from "#lib/hue.ts";
import { waitingReason } from "#lib/labels.ts";
import { oneLine } from "#lib/oneLine.ts";
import type { KnownChildThreads } from "#lib/reducer.ts";
import {
	projectKey,
	projectThreads,
	type ThreadIdentityView,
} from "#lib/sidebar.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import { faultNotices, textFault } from "#lib/text/fields.ts";
import {
	QUESTION_METHOD,
	type ServerRequest,
	type ThreadSummary,
	type ThreadTurnOutcomes,
} from "#lib/types.ts";

interface Props {
	threads: readonly ThreadSummary[];
	activeId: string | null;
	loading: boolean;
	hasMore: boolean;
	connected: boolean;
	disabled: boolean;
	starting: boolean;
	waitingThreadIds: ReadonlySet<string>;
	bubbledWaitingIds?: ReadonlySet<string>;
	projection?: ReturnType<typeof projectThreads>;
	requests?: readonly ServerRequest[];
	knownChildren?: KnownChildThreads;
	decisionHeads?: readonly ServerRequest[];
	onReviewRequest?: (request: ServerRequest) => void;
	threadTurnOutcomes: ThreadTurnOutcomes;
	onNew: () => void;
	onSelect: (threadId: string) => void;
	onLoadMore: () => void;
	onCloseDrawer?: () => void;
	drawerOpen?: boolean;
}

const emptySet: ReadonlySet<string> = new Set();

let {
	threads,
	activeId,
	loading,
	hasMore,
	connected,
	disabled,
	starting,
	waitingThreadIds,
	bubbledWaitingIds = emptySet,
	projection: sharedProjection,
	requests,
	knownChildren,
	decisionHeads,
	onReviewRequest,
	threadTurnOutcomes,
	onNew,
	onSelect,
	onLoadMore,
	onCloseDrawer,
	drawerOpen = false,
}: Props = $props();

const uid = $props.id();
let closeButton = $state<HTMLButtonElement>();
let sidebar = $state<HTMLElement>();
function sidebarFocusTarget(): HTMLElement | undefined {
	return drawerOpen ? closeButton : messageOrTranscript();
}
$effect(() => {
	if (!drawerOpen) return;
	return untrack(() => {
		const release = openLayer(() => sidebar);
		closeButton?.focus();
		return () => release();
	});
});
const emptyRequests: readonly ServerRequest[] = [];
const emptyKnownChildren: KnownChildThreads = {};
type StateFilter = "all" | "waiting" | "working" | "done";
type RowSection = "pinned" | "matches";
type RowPartition = "pinned" | "waiting" | "rest";
interface DisplayRow {
	readonly row: ThreadIdentityView;
	readonly section: RowSection;
	readonly partition: RowPartition;
}
interface RowGroup {
	readonly key: string;
	readonly cwd: string;
	readonly label: string;
	readonly rows: readonly DisplayRow[];
}
interface HeldRow {
	readonly id: string;
	readonly section: RowSection;
	readonly partition: RowPartition;
}
const threadFilterKey = "dalgona.threadFilter";
function readStoredFilter(): StateFilter {
	try {
		const value = localStorage.getItem(threadFilterKey);
		return value === "waiting" || value === "working" || value === "done"
			? value
			: "all";
	} catch {
		return "all";
	}
}
let filter = $state("");
let pasteError = $state("");
let stateFilter = $state<StateFilter>(readStoredFilter());
let waitingButton = $state<HTMLButtonElement>();

export function showWaiting(): void {
	stateFilter = "waiting";
	if (!drawerOpen) waitingButton?.focus();
}
let heldId = $state<string | null>(null);
let heldSnapshot = $state<readonly HeldRow[] | null>(null);
let heldByFocus = $state(false);
let heldByPointer = $state(false);
let heldPointerId: number | null = null;
$effect(() => {
	try {
		localStorage.setItem(threadFilterKey, stateFilter);
	} catch {
		return;
	}
});
const filterError = $derived.by(() => {
	const fault = textFault(filter);
	return fault === null ? pasteError : faultNotices[fault];
});
const summaryById = $derived.by(() => {
	const byId = new Map<string, ThreadSummary>();
	for (const thread of threads) {
		if (!byId.has(thread.id)) byId.set(thread.id, thread);
	}
	return byId;
});
const projection = $derived(
	sharedProjection ??
		projectThreads({
			threads,
			requests: requests ?? emptyRequests,
			knownChildren: knownChildren ?? emptyKnownChildren,
			outcomes: threadTurnOutcomes,
		}),
);
const rows = $derived(
	projection.rows.map((row) => {
		const legacyBubbled = bubbledWaitingIds.has(row.id);
		const legacyDirect = waitingThreadIds.has(row.id) && !legacyBubbled;
		let state = row.state;
		let reason = row.reason;
		if (legacyDirect && state !== "awaitingApproval") {
			state = "awaitingApproval";
			reason =
				reason ??
				waitingReason(summaryById.get(row.id)?.activeFlags ?? []) ??
				"details unavailable";
		} else if (state === "awaitingApproval" && reason === null) {
			reason = "details unavailable";
		}
		const bubbled = row.bubbled || legacyBubbled;
		return bubbled === row.bubbled &&
			state === row.state &&
			reason === row.reason
			? row
			: { ...row, state, reason, bubbled };
	}),
);
const knownCounts = $derived.by(() => {
	let waiting = 0;
	let working = 0;
	let done = 0;
	for (const row of rows) {
		if (row.state === "awaitingApproval") waiting += 1;
		else if (row.state === "inProgress") working += 1;
		else if (row.state === "completed") done += 1;
	}
	return { all: rows.length, waiting, working, done };
});
const matches = $derived.by(() => {
	const needle = filter.trim().toLowerCase();
	return rows.filter((row) => {
		if (stateFilter === "waiting" && row.state !== "awaitingApproval")
			return false;
		if (stateFilter === "working" && row.state !== "inProgress") return false;
		if (stateFilter === "done" && row.state !== "completed") return false;
		if (needle === "") return true;
		const summary = summaryById.get(row.id);
		return (
			row.title.toLowerCase().includes(needle) ||
			(summary?.preview.toLowerCase().includes(needle) ?? false) ||
			row.id.toLowerCase().includes(needle) ||
			(summary?.cwd.toLowerCase().includes(needle) ?? false) ||
			row.project.toLowerCase().includes(needle)
		);
	});
});
const matchIds = $derived(new Set(matches.map((row) => row.id)));
const pinnedRows = $derived(
	rows.filter(
		(row) =>
			(row.state === "awaitingApproval" || row.bubbled) &&
			!matchIds.has(row.id),
	),
);
const matchCount = $derived(matches.length);
const pinnedCount = $derived(pinnedRows.length);
function groupKey(row: ThreadIdentityView): string {
	const summary = summaryById.get(row.id);
	return summary === undefined ? "" : projectKey(summary.cwd);
}
function projectGroups(
	items: readonly DisplayRow[],
	partition: RowPartition,
): readonly RowGroup[] {
	const groups = new Map<
		string,
		{ key: string; cwd: string; label: string; rows: DisplayRow[] }
	>();
	for (const item of items) {
		const key = groupKey(item.row);
		const group = groups.get(key);
		if (group === undefined)
			groups.set(key, {
				key: `${partition}:${key}`,
				cwd: key,
				label: item.row.project,
				rows: [item],
			});
		else group.rows.push(item);
	}
	return [...groups.values()];
}
const pinnedGroups = $derived(
	projectGroups(
		pinnedRows.map((row) => ({
			row,
			section: "pinned" as const,
			partition: "pinned" as const,
		})),
		"pinned",
	),
);
const matchGroups = $derived.by(() => {
	const waitingItems = matches
		.filter((row) => row.state === "awaitingApproval")
		.map((row) => ({
			row,
			section: "matches" as const,
			partition: "waiting" as const,
		}));
	const restItems = matches
		.filter((row) => row.state !== "awaitingApproval")
		.map((row) => ({
			row,
			section: "matches" as const,
			partition: "rest" as const,
		}));
	return [
		...projectGroups(waitingItems, "waiting"),
		...projectGroups(restItems, "rest"),
	];
});
const flatRows = $derived<readonly DisplayRow[]>([
	...pinnedGroups.flatMap((group) => group.rows),
	...matchGroups.flatMap((group) => group.rows),
]);
const displayRows = $derived.by(() => {
	if (
		heldId === null ||
		heldSnapshot === null ||
		(!heldByFocus && !heldByPointer)
	)
		return flatRows;
	const byId = new Map(flatRows.map((item) => [item.row.id, item] as const));
	const ordered: DisplayRow[] = [];
	for (const held of heldSnapshot) {
		const item = byId.get(held.id);
		if (item === undefined) continue;
		ordered.push({ ...item, section: held.section, partition: held.partition });
		byId.delete(held.id);
	}
	for (const item of flatRows) {
		if (byId.has(item.row.id)) ordered.push(item);
	}
	return ordered;
});
const displayPinnedGroups = $derived(
	projectGroups(
		displayRows.filter((item) => item.section === "pinned"),
		"pinned",
	),
);
const displayMatchGroups = $derived([
	...projectGroups(
		displayRows.filter(
			(item) => item.section === "matches" && item.partition === "waiting",
		),
		"waiting",
	),
	...projectGroups(
		displayRows.filter(
			(item) => item.section === "matches" && item.partition === "rest",
		),
		"rest",
	),
]);
const filteredActive = $derived(filter.trim() !== "" || stateFilter !== "all");
const known = $derived(hasMore ? "known " : "");
const noMatchesTitle = $derived(
	filter.trim() !== ""
		? `No threads match “${filter}”`
		: stateFilter === "waiting"
			? `No ${known}threads waiting`
			: stateFilter === "working"
				? `No ${known}threads working`
				: stateFilter === "done"
					? `No ${known}threads done`
					: "No threads match the selected filter",
);
function clearFilters(): void {
	filter = "";
	pasteError = "";
	stateFilter = "all";
}
function captureHold(target: EventTarget | null, byPointer: boolean): boolean {
	if (!(target instanceof Element)) return false;
	const holder = target.closest("[data-thread-id]");
	const id = holder?.getAttribute("data-thread-id");
	if (!id) return false;
	if (byPointer) heldByPointer = true;
	else heldByFocus = true;
	if (heldId === id) return true;
	heldId = id;
	heldSnapshot = flatRows.map((item) => ({
		id: item.row.id,
		section: item.section,
		partition: item.partition,
	}));
	return true;
}
function holdFromFocus(event: FocusEvent): void {
	captureHold(event.target, false);
}
function holdFromPointer(event: PointerEvent): void {
	if (event.button !== 0 || heldByPointer) return;
	if (captureHold(event.target, true)) heldPointerId = event.pointerId;
}
function releaseHold(): void {
	heldId = null;
	heldSnapshot = null;
	heldByFocus = false;
	heldByPointer = false;
	heldPointerId = null;
}
function endHeldPointer(): void {
	heldPointerId = null;
	heldByPointer = false;
	if (!heldByFocus) releaseHold();
}
function releasePointer(event: PointerEvent): void {
	if (heldPointerId !== null && event.pointerId === heldPointerId)
		endHeldPointer();
}
function releasePointerAfterLoss(): void {
	if (heldPointerId !== null) endHeldPointer();
}
function releaseFocus(event: FocusEvent): void {
	const target = event.target;
	if (!(target instanceof Element)) return;
	const holder = target.closest("[data-thread-id]");
	const next = event.relatedTarget;
	if (next instanceof Element && holder !== null && holder.contains(next))
		return;
	heldByFocus = false;
	if (!heldByPointer) releaseHold();
}
function reviewHead(row: ThreadIdentityView): ServerRequest | undefined {
	if (row.state !== "awaitingApproval") return undefined;
	if (decisionHeads !== undefined)
		return decisionHeads.find((request) => request.threadId === row.id);
	return requests?.find((request) => request.threadId === row.id);
}
function reviewLabel(head: ServerRequest): string {
	return head.method === QUESTION_METHOD
		? "Answer question"
		: "Review approval";
}
</script>

{#snippet threadRow(item: DisplayRow)}
	{@const row = item.row}
	{@const head = reviewHead(row)}
	{@const review = onReviewRequest}
	{@const summary = summaryById.get(row.id)}
	<li data-thread-id={row.id}>
		<div class="thread-row">
			<button
				type="button"
				class="thread"
				aria-current={row.id === activeId ? "true" : undefined}
				data-attention={row.state === "awaitingApproval" ? "true" : undefined}
				disabled={disabled || starting}
				onclick={() => onSelect(row.id)}
				{@attach handoffFocus(sidebarFocusTarget, { preventScroll: true })}
			>
				<span class="hue-dot" data-hue={threadHue(row.id)} aria-hidden="true"></span>
				<span class="thread-copy">
					<ThreadIdentity identity={row} />
					{#if summary?.preview && summary.preview !== summary.title && summary.preview !== row.title}<span class="preview prose">{summary.preview}</span>{/if}
				</span>
			</button>
			{#if head !== undefined && review !== undefined}
				<button
					type="button"
					class="review-request"
					disabled={disabled || starting}
					onclick={() => { if (!disabled && !starting) review(head); }}
					{@attach handoffFocus(sidebarFocusTarget, { preventScroll: true })}
				>{reviewLabel(head)}</button>
			{/if}
		</div>
	</li>
{/snippet}
<svelte:window onpointerup={releasePointer} onpointercancel={releasePointer} onblur={releasePointerAfterLoss} />
<div bind:this={sidebar} id="sidebar-nav" class="sidebar" role={drawerOpen ? "dialog" : "complementary"} aria-modal={drawerOpen ? "true" : undefined} aria-label="Thread navigation">
	<header class="brand">
		<h1>dalgona</h1>
		<div class="brand-actions">
			<button
				type="button"
				class="quiet"
				aria-disabled={starting ? "true" : undefined}
				onclick={() => {
					if (!starting && connected) onNew();
				}}
			>New thread</button>
			{#if onCloseDrawer !== undefined}
				<button
					type="button"
					class="quiet drawer-close"
					bind:this={closeButton}
					onclick={onCloseDrawer}
				>Close</button>
			{/if}
		</div>
	</header>

	<label class="sidebar-triage">
		Filter sidebar threads
		<input
			type="search"
			class="sidebar-filter"
			bind:value={filter}
			placeholder="e.g. Parser cleanup"
			aria-label="Filter sidebar threads"
			aria-invalid={filterError === "" ? undefined : "true"}
			aria-describedby={filterError === "" ? undefined : `${uid}-error`}
			oninput={() => (pasteError = "")}
			{@attach oneLine((message) => (pasteError = message))}
			{@attach clusterDeletion}
		/>
	</label>
	<div class="state-filters" role="group" aria-label="Filter by state">
		<button type="button" class="state-filter" aria-pressed={stateFilter === "all" ? "true" : "false"} onclick={() => (stateFilter = "all")}>All <span class="filter-count">{knownCounts.all}</span></button>
		<button bind:this={waitingButton} type="button" class="state-filter" aria-pressed={stateFilter === "waiting" ? "true" : "false"} onclick={() => (stateFilter = "waiting")}>Waiting <span class="filter-count">{knownCounts.waiting}</span></button>
		<button type="button" class="state-filter" aria-pressed={stateFilter === "working" ? "true" : "false"} onclick={() => (stateFilter = "working")}>Working <span class="filter-count">{knownCounts.working}</span></button>
		<button type="button" class="state-filter" aria-pressed={stateFilter === "done" ? "true" : "false"} onclick={() => (stateFilter = "done")}>Done <span class="filter-count">{knownCounts.done}</span></button>
	</div>
	{#if filterError !== ""}
		<p id="{uid}-error" class="filter-error" role="alert">{filterError}</p>
	{/if}

	<div class="thread-heading">
		<h2>Threads</h2>
		<span class="count">{matchCount}</span>
	</div>
	{#if hasMore}<p class="coverage">Known threads</p>{/if}

	<p class="loading">{loading ? "Loading threads…" : ""}</p>

	{#if !loading && knownCounts.all === 0 && !connected}
		<div class="empty">
			<p>Threads unavailable</p>
			<p>Connect to dalgona to see your threads.</p>
		</div>
	{:else if !loading && knownCounts.all === 0 && !hasMore}
		<div class="empty">
			<p>No threads yet</p>
			<p>Start a thread to give the agent a task.</p>
		</div>
	{:else}
		<nav aria-label="Conversation threads" onfocusin={holdFromFocus} onfocusout={releaseFocus} onpointerdown={holdFromPointer}>
			{#if displayPinnedGroups.length > 0}
				<section class="project-group pinned-group" aria-label="Pinned waiting threads">
					<div class="project-head">
						<h3 class="project-name">Pinned waiting</h3>
						<span class="project-count">{pinnedCount}</span>
					</div>
					{#each displayPinnedGroups as group (group.key)}
						<div class="project-head">
							<h3 class="project-name" title={group.cwd || group.label}>{group.label}</h3>
							<span class="project-count">{group.rows.length}</span>
						</div>
						<ul>
							{#each group.rows as item (item.row.id)}
								{@render threadRow(item)}
							{/each}
						</ul>
					{/each}
				</section>
			{/if}
			{#each displayMatchGroups as group (group.key)}
				<section class="project-group" aria-label={group.label}>
					<div class="project-head">
						<h3 class="project-name" title={group.cwd || group.label}>{group.label}</h3>
						<span class="project-count">{group.rows.length}</span>
					</div>
					<ul>
						{#each group.rows as item (item.row.id)}
							{@render threadRow(item)}
						{/each}
					</ul>
				</section>
			{/each}
			{#if !loading && matchCount === 0 && filteredActive}
				<div class="empty">
					<p>{noMatchesTitle}</p>
					<p>Clear the filter to see all threads.</p>
					<button
						type="button"
						class="quiet clear-filter"
						onclick={clearFilters}
						{@attach handoffFocus(sidebarFocusTarget, { preventScroll: true })}
					>Clear filter</button>
				</div>
			{/if}
			{#if hasMore}
				<button
					type="button"
					class="quiet"
					aria-disabled={loading || !connected ? "true" : undefined}
					onclick={() => {
						if (!loading && connected) onLoadMore();
					}}
					{@attach handoffFocus(sidebarFocusTarget, { preventScroll: true })}
				>Load more threads</button>
			{/if}
		</nav>
	{/if}
</div>

<style>
	.sidebar {
		display: flex;
		flex-direction: column;
		min-width: 0;
		min-height: 0;
		overflow: hidden;
		padding: var(--space-4);
		background: var(--canvas);
		border-inline-end: var(--border-width) solid var(--line);
	}

	.brand {
		display: flex;
		flex: none;
		align-items: center;
		flex-wrap: wrap;
		justify-content: space-between;
		gap: var(--space-2);
		margin-block-end: var(--space-4);
	}

	.brand-actions {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		flex-wrap: wrap;
	}

	.drawer-close {
		display: none;
	}

	h1 {
		margin: 0;
		font-size: var(--size-title);
		font-weight: var(--weight-control);
		letter-spacing: var(--tracking-display);
		line-height: var(--leading-card-title);
	}

	.sidebar-triage {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		flex: none;
		gap: var(--space-1);
		margin-block-end: var(--space-2);
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
	}

	.sidebar-filter {
		min-width: 0;
		min-height: var(--control-height);
		padding: var(--space-1) var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
	}

	.sidebar-filter[aria-invalid="true"] {
		border-color: var(--failed-text);
	}

	.state-filters {
		display: flex;
		flex-wrap: wrap;
		flex: none;
		gap: var(--space-1);
		margin-block-end: var(--space-3);
	}

	.state-filter {
		flex: 1 1 calc((100% - var(--space-1)) / 2);
		min-width: max-content;
		gap: var(--space-1);
		padding-inline: var(--space-2);
		background: transparent;
		border-color: transparent;
	}

	.state-filter[aria-pressed="true"] {
		background: var(--tone);
		text-decoration: underline;
		text-underline-offset: var(--space-1);
	}

	.filter-count {
		font-variant-numeric: tabular-nums;
		color: var(--dim);
	}

	.coverage {
		flex: none;
		margin: var(--space-1) 0 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.filter-error {
		flex: none;
		margin: 0 0 var(--space-2);
		color: var(--failed-text);
		font-size: var(--size-caption);
	}

	.thread-heading {
		display: flex;
		flex-wrap: wrap;
		gap: 0 var(--space-2);
		margin-block-end: var(--space-2);
		flex: none;
		align-items: baseline;
		justify-content: space-between;
		border-block-end: var(--border-width) solid var(--line);
		padding-block-end: var(--space-2);
	}

	.thread-heading h2 {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.thread-heading span {
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.loading {
		flex: none;
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.loading:not(:empty) {
		margin-block-end: var(--space-2);
	}

	nav {
		flex: 1 1 auto;
		min-height: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.project-group {
		margin-block-end: var(--space-4);
	}

	.project-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-2);
		margin-block-end: var(--space-1);
	}

	.project-name {
		margin: 0;
		min-width: 0;
		overflow-wrap: anywhere;
		color: var(--dim);
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
	}

	.project-count {
		flex: none;
		margin-inline-start: auto;
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	ul {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-1);
		list-style: none;
		margin: 0;
		padding: 0;
	}

	.thread {
		display: flex;
		align-items: flex-start;
		width: 100%;
		min-width: 0;
		gap: var(--space-2);
		border-color: transparent;
		border-inline-start-width: 0;
		background: transparent;
		padding: var(--space-2);
		padding-inline-start: calc(var(--space-2) + var(--selection-bar-width));
		text-align: start;
	}

	.thread-row {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-1);
	}

	.thread-copy {
		display: grid;
		flex: 1 1 auto;
		min-width: 0;
		gap: var(--space-1);
	}

	.review-request {
		justify-self: start;
		margin-inline-start: calc(var(--selection-bar-width) + 2 * var(--space-2) + var(--thread-dot-size));
		white-space: normal;
	}

	.thread:disabled {
		opacity: 0.55;
	}

	.thread[data-attention="true"] {
		background: var(--surface);
	}

	.thread[aria-current="true"] {
		border-inline-start: var(--selection-bar-width) solid var(--text);
		padding-inline-start: var(--space-2);
		background: var(--tone);
	}

	.thread[aria-current="true"] :global(.title) {
		font-weight: var(--weight-strong);
	}

	@media (hover: hover) and (pointer: fine) {
		.thread[aria-current="true"]:not(:disabled):hover {
			border-color: transparent;
			border-inline-start-color: var(--text);
			background: var(--tone);
		}
	}

	@media (forced-colors: active) {
		.state-filter[aria-pressed="true"] {
			border-color: Highlight;
		}

		.thread[aria-current="true"],
		.thread[aria-current="true"]:not(:disabled):hover {
			border-inline-start-color: Highlight;
		}
	}

	.hue-dot {
		flex: none;
		font-size: var(--size-body);
		line-height: var(--leading-label);
		margin-block-start: calc((1lh - var(--thread-dot-size)) / 2);
		width: var(--thread-dot-size);
		height: var(--thread-dot-size);
		border-radius: 50%;
		background: var(--point);
	}

	.preview {
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
		min-width: 0;
		overflow-wrap: anywhere;
		line-height: var(--leading-body);
	}

	.empty {
		padding-block: var(--space-6);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.empty p {
		margin: 0;
	}

	.empty p:first-child {
		color: var(--text);
		font-weight: var(--weight-control);
	}

	.empty p + p {
		margin-block-start: var(--space-1);
	}

	.clear-filter {
		margin-block-start: var(--space-3);
	}

	@media (max-width: 52rem) {
		.sidebar {
			--safe-start: env(safe-area-inset-left, 0px);
			padding-block-start: calc(var(--space-4) + env(safe-area-inset-top, 0px));
			padding-block-end: calc(var(--space-4) + env(safe-area-inset-bottom, 0px));
			padding-inline: calc(var(--space-4) + var(--safe-start)) var(--space-4);
		}

		:global(html[dir="rtl"]) .sidebar {
			--safe-start: env(safe-area-inset-right, 0px);
		}

		.brand {
			flex-direction: column;
			align-items: start;
		}

		nav {
			max-height: 18rem;
		}

		.drawer-close {
			display: inline-flex;
		}
	}

	@media (max-height: 30rem) {
		.sidebar {
			overflow-y: auto;
			overscroll-behavior: contain;
		}

		nav {
			flex-shrink: 0;
			overflow-y: visible;
			max-height: none;
		}
	}

	@media (pointer: coarse) {
		.sidebar-filter,
		.state-filter {
			min-height: var(--control-height-coarse);
		}
	}
</style>
