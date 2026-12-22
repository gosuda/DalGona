<script lang="ts">
import { tick } from "svelte";
import ThreadList from "#lib/components/ThreadList.svelte";
import type { KnownChildThreads } from "#lib/reducer.ts";
import type {
	ServerRequest,
	ThreadSummary,
	ThreadTurnOutcomes,
} from "#lib/types.ts";

const baseSec = 1_700_000_000;
const collisionAId = "019c0ffee0alpha-shared-737";
const collisionBId = "019c0ffee0beta-shared-737";
const workingId = "019c0ffee0working01";
const doneId = "019c0ffee0done0001";
const parentId = "019c0ffee0parent1";
const childId = "019c0ffee0child01";
const questionId = "019c0ffee0quest01";
const flagOnlyId = "019c0ffee0flagonly";
const pagedId = "019c0ffee0paged001";

const collisionTitle = "Parser cleanup";
const model = "local/qwen-test";

function summary(
	id: string,
	title: string,
	status: ThreadSummary["status"],
	updatedAt: number,
	cwd: string,
	activeFlags?: readonly string[],
): ThreadSummary {
	return {
		id,
		title,
		preview: "",
		status,
		updatedAt,
		model,
		cwd,
		...(activeFlags === undefined ? {} : { activeFlags }),
	};
}

const initialThreads: readonly ThreadSummary[] = [
	summary(collisionAId, collisionTitle, "idle", baseSec + 3600, "/work/parser"),
	summary(collisionBId, collisionTitle, "idle", baseSec + 3600, "/work/parser"),
	summary(
		workingId,
		"Working tokenizer run",
		"active",
		baseSec + 7000,
		"/work/parser",
	),
	summary(
		doneId,
		"Finished parser work",
		"idle",
		baseSec + 6900,
		"/work/parser",
	),
	summary(
		parentId,
		"Parent parser work",
		"active",
		baseSec + 7050,
		"/work/parser",
	),
	summary(
		childId,
		"Child approval work",
		"active",
		baseSec + 7150,
		"/work/parser",
	),
	summary(
		questionId,
		"Question for parser",
		"active",
		baseSec + 7120,
		"/work/parser",
		["waitingOnUserInput"],
	),
	summary(
		flagOnlyId,
		"Undelivered approval work",
		"unknown",
		baseSec + 7080,
		"/work/other",
		["waitingOnApproval"],
	),
];

const pagedThread: ThreadSummary = summary(
	pagedId,
	"Paged parser result",
	"idle",
	baseSec + 7200,
	"/work/parser",
);

const questionRequest: ServerRequest = {
	id: "req-question-1",
	method: "item/tool/requestUserInput",
	threadId: questionId,
	turnId: "turn-fixture",
	itemId: "item-question-1",
	questions: [
		{
			id: "q-scope",
			header: "Scope",
			question: "Which parser scope should this use?",
			options: [],
			multiSelect: false,
			isOther: true,
		},
	],
};

const childApproval: ServerRequest = {
	id: "req-child-1",
	method: "item/commandExecution/requestApproval",
	threadId: childId,
	turnId: "turn-fixture",
	itemId: "item-child-1",
	title: "Run the parser tests",
	detail: "npm test",
	reason: null,
};

const knownChildren: KnownChildThreads = { [parentId]: [childId] };

let fixtureThreads = $state<readonly ThreadSummary[]>(initialThreads);
let outcomes = $state<ThreadTurnOutcomes>(new Map([[doneId, "completed"]]));
let requests = $state.raw<readonly ServerRequest[]>([questionRequest]);
let decisionHeads = $state.raw<readonly ServerRequest[]>([questionRequest]);
let waitingIds = $state<ReadonlySet<string>>(new Set([questionId, flagOnlyId]));
let bubbledIds = $state<ReadonlySet<string>>(new Set());
let loading = $state(false);
let hasMore = $state(true);
let mounted = $state(true);
let childAdded = $state(false);
let failNextPage = $state(false);
let events = $state<readonly string[]>([]);

function record(entry: string): void {
	events = [...events, entry];
}

function selectThread(threadId: string): void {
	record(`select:${threadId}`);
}

function reviewRequest(request: ServerRequest): void {
	if (request === childApproval) {
		record("review-identical:child");
	} else if (request === questionRequest) {
		record("review-identical:question");
	} else {
		record(`review-other:${request.threadId}:${String(request.id)}`);
	}
}

function loadMore(): void {
	record("load-more");
	if (failNextPage) {
		failNextPage = false;
		return;
	}
	fixtureThreads = [...fixtureThreads, pagedThread];
	outcomes = new Map([...outcomes, [pagedId, "completed"]]);
	hasMore = false;
}

function addWaitingChild(): void {
	if (childAdded) return;
	childAdded = true;
	waitingIds = new Set([...waitingIds, childId]);
	bubbledIds = new Set([parentId]);
	requests = [...requests, childApproval];
	decisionHeads = [questionRequest, childApproval];
}

async function remount(): Promise<void> {
	mounted = false;
	await tick();
	mounted = true;
}
</script>

<main class="fixture">
	<div class="stage">
		{#if mounted}
			<ThreadList
				threads={fixtureThreads}
				activeId={workingId}
				{loading}
				{hasMore}
				connected={true}
				disabled={false}
				starting={false}
				waitingThreadIds={waitingIds}
				bubbledWaitingIds={bubbledIds}
				threadTurnOutcomes={outcomes}
				{requests}
				{knownChildren}
				{decisionHeads}
				onNew={() => record("new")}
				onCloseDrawer={() => record("close")}
				onSelect={selectThread}
				onLoadMore={loadMore}
				onReviewRequest={reviewRequest}
			/>
		{/if}
	</div>
	<aside class="controls" aria-label="ThreadList fixture controls">
		<button
			type="button"
			data-fixture-control="remount"
			onclick={() => void remount()}
		>
			Remount list
		</button>
		<button
			type="button"
			data-fixture-control="corrupt"
			onclick={() => localStorage.setItem("dalgona.threadFilter", "bogus")}
		>
			Corrupt saved filter
		</button>
		<button
			type="button"
			data-fixture-control="add-child"
			aria-pressed={childAdded ? "true" : "false"}
			onclick={addWaitingChild}
		>
			Add waiting child
		</button>
		<button
			type="button"
			data-fixture-control="pending"
			aria-pressed={loading ? "true" : "false"}
			onclick={() => (loading = !loading)}
		>
			Fixture pending page
		</button>
		<button
			type="button"
			data-fixture-control="fail-page"
			aria-pressed={failNextPage ? "true" : "false"}
			onclick={() => (failNextPage = !failNextPage)}
		>
			Fail next page
		</button>
		<output class="events" data-fixture-events>{events.join(" ")}</output>
	</aside>
</main>

<style>
	.fixture {
		display: flex;
		flex-direction: column;
		height: 100dvh;
		min-height: 0;
		background: var(--canvas);
		color: var(--text);
	}

	.stage {
		display: grid;
		grid-template-rows: minmax(0, 1fr);
		flex: 1 1 auto;
		min-height: 0;
	}

	.controls {
		display: flex;
		flex: none;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border-block-start: var(--border-width) solid var(--line);
		background: var(--surface);
	}

	.controls button {
		font-size: var(--size-caption);
	}

	.events {
		flex-basis: 100%;
		max-height: calc(var(--space-8) * 2);
		overflow: auto;
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}
</style>
