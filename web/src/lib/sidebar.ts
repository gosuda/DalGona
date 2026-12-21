import {
	requestWaitingReason,
	type StateKey,
	stateKey,
	threadTitle,
	waitingFlagReasons,
} from "./labels";
import type { KnownChildThreads } from "./reducer";
import type { ServerRequest, ThreadSummary, ThreadTurnOutcomes } from "./types";

export interface WaitingAttention {
	readonly waiting: ReadonlySet<string>;
	readonly bubbled: ReadonlySet<string>;
}

export interface ThreadIdentityView {
	readonly id: string;
	readonly title: string;
	readonly project: string;
	readonly suffix: string;
	readonly state: StateKey | null;
	readonly reason: string | null;
	readonly remaining: number;
	readonly bubbled: boolean;
	readonly updatedAt: number | null;
	readonly model: string | null;
}

export interface ProjectGroup {
	readonly key: string;
	readonly label: string;
	readonly cwd: string;
	readonly threads: readonly ThreadSummary[];
	readonly waitingCount: number;
}

export interface SidebarFilterOptions {
	readonly query: string;
	readonly waitingOnly: boolean;
	readonly waitingThreadIds: ReadonlySet<string>;
}

export function isThreadWaiting(
	thread: Pick<ThreadSummary, "id" | "status" | "activeFlags">,
	waitingThreadIds: ReadonlySet<string>,
): boolean {
	return (
		waitingThreadIds.has(thread.id) ||
		stateKey(thread.status, thread.activeFlags) === "awaitingApproval"
	);
}

export function threadStateKey(
	thread: Pick<ThreadSummary, "id" | "status" | "activeFlags">,
	threadTurnOutcomes: ThreadTurnOutcomes,
): StateKey | null {
	const key = stateKey(thread.status, thread.activeFlags);
	if (key !== "idle") return key;
	return threadTurnOutcomes.get(thread.id) ?? key;
}

interface SuffixTrieNode {
	readonly children: Map<string, SuffixTrieNode>;
	count: number;
}

function directWaitingIds(
	summaries: readonly ThreadSummary[],
	requestThreadIds: Iterable<string>,
): ReadonlySet<string> {
	const direct = new Set<string>();
	for (const threadId of requestThreadIds) {
		direct.add(threadId);
	}
	for (const thread of summaries) {
		if (
			stateKey(thread.status, thread.activeFlags ?? []) === "awaitingApproval"
		) {
			direct.add(thread.id);
		}
	}
	return direct;
}

function propagateWaiting(
	direct: ReadonlySet<string>,
	knownChildren: KnownChildThreads,
): WaitingAttention & { readonly descendant: ReadonlySet<string> } {
	const parentsByChild = new Map<string, Set<string>>();
	for (const [parentId, children] of Object.entries(knownChildren)) {
		for (const childId of children) {
			const parents = parentsByChild.get(childId);
			if (parents === undefined) {
				parentsByChild.set(childId, new Set([parentId]));
			} else {
				parents.add(parentId);
			}
		}
	}

	const sources = new Map<string, Set<string>>();
	for (const id of direct) {
		sources.set(id, new Set([id]));
	}

	const queue = [...direct];
	for (let index = 0; index < queue.length; index += 1) {
		const current = queue[index] ?? "";
		const currentSources = sources.get(current);
		if (currentSources === undefined) continue;
		const parents = parentsByChild.get(current);
		if (parents === undefined) continue;
		for (const parent of parents) {
			let parentSources = sources.get(parent);
			if (parentSources === undefined) {
				parentSources = new Set<string>();
				sources.set(parent, parentSources);
			}
			let changed = false;
			for (const source of currentSources) {
				if (parentSources.size >= 2) break;
				if (!parentSources.has(source)) {
					parentSources.add(source);
					changed = true;
				}
			}
			if (changed) {
				queue.push(parent);
			}
		}
	}

	const descendant = new Set<string>();
	for (const [node, nodeSources] of sources) {
		for (const source of nodeSources) {
			if (source !== node) {
				descendant.add(node);
				break;
			}
		}
	}

	const bubbled = new Set<string>();
	for (const node of descendant) {
		if (!direct.has(node)) {
			bubbled.add(node);
		}
	}

	const waiting = new Set<string>(sources.keys());

	return { waiting, bubbled, descendant };
}

export function effectiveWaitingThreadIds(
	threads: readonly ThreadSummary[],
	requests: readonly Pick<ServerRequest, "threadId">[],
	knownChildren: KnownChildThreads,
): WaitingAttention {
	const direct = directWaitingIds(
		threads,
		requests.map((request) => request.threadId),
	);
	const { waiting, bubbled } = propagateWaiting(direct, knownChildren);
	return { waiting, bubbled };
}

function identityStateKey(
	thread: ThreadSummary | undefined,
	outcomes: ThreadTurnOutcomes,
	directWaiting: boolean,
): StateKey | null {
	if (directWaiting) return "awaitingApproval";
	if (thread === undefined || thread.status === "unknown") return null;
	return threadStateKey(thread, outcomes);
}

function primaryWaitingReason(
	requestReasons: readonly string[],
	flagReasons: readonly string[],
): { readonly reason: string | null; readonly remaining: number } {
	const causes = [...requestReasons];
	for (const reason of flagReasons) {
		if (!causes.includes(reason)) causes.push(reason);
	}
	return {
		reason: causes[0] ?? null,
		remaining: causes.length === 0 ? 0 : causes.length - 1,
	};
}

function distinctSuffixes(
	rows: readonly { readonly id: string; readonly title: string }[],
): ReadonlyMap<string, string> {
	const byTitle = new Map<string, string[]>();
	for (const row of rows) {
		const group = byTitle.get(row.title);
		if (group === undefined) {
			byTitle.set(row.title, [row.id]);
		} else {
			group.push(row.id);
		}
	}

	const suffixes = new Map<string, string>();
	for (const group of byTitle.values()) {
		const only = group[0];
		if (group.length === 1) {
			if (only !== undefined) suffixes.set(only, "");
			continue;
		}
		const root: SuffixTrieNode = { children: new Map(), count: 0 };
		for (const id of group) {
			const points = Array.from(id);
			let node = root;
			for (let index = points.length - 1; index >= 0; index -= 1) {
				const point = points[index] ?? "";
				let child = node.children.get(point);
				if (child === undefined) {
					child = { children: new Map(), count: 0 };
					node.children.set(point, child);
				}
				child.count += 1;
				node = child;
			}
		}
		for (const id of group) {
			const points = Array.from(id);
			let node = root;
			let suffixLength = points.length;
			for (let index = points.length - 1; index >= 0; index -= 1) {
				const point = points[index] ?? "";
				const child = node.children.get(point);
				if (child === undefined) break;
				node = child;
				if (child.count === 1) {
					suffixLength = points.length - index;
					break;
				}
			}
			suffixes.set(id, points.slice(points.length - suffixLength).join(""));
		}
	}
	return suffixes;
}

function groupedRequests(
	requests: readonly ServerRequest[],
): ReadonlyMap<string, readonly ServerRequest[]> {
	const requestsByThread = new Map<string, ServerRequest[]>();
	const seenRequests = new Set<string>();
	for (const request of requests) {
		const seenKey = JSON.stringify([
			request.threadId,
			typeof request.id,
			String(request.id),
		]);
		if (seenRequests.has(seenKey)) continue;
		seenRequests.add(seenKey);
		const list = requestsByThread.get(request.threadId);
		if (list === undefined) {
			requestsByThread.set(request.threadId, [request]);
		} else {
			list.push(request);
		}
	}
	return requestsByThread;
}

export function projectThreads(input: {
	readonly threads: readonly ThreadSummary[];
	readonly requests: readonly ServerRequest[];
	readonly knownChildren: KnownChildThreads;
	readonly outcomes: ThreadTurnOutcomes;
}): {
	readonly rows: readonly ThreadIdentityView[];
	readonly counts: {
		readonly all: number;
		readonly waiting: number;
		readonly working: number;
		readonly done: number;
	};
} {
	const summaries = new Map<string, ThreadSummary>();
	for (const thread of input.threads) {
		if (!summaries.has(thread.id)) summaries.set(thread.id, thread);
	}

	const requestsByThread = groupedRequests(input.requests);

	const direct = directWaitingIds(
		[...summaries.values()],
		requestsByThread.keys(),
	);
	const attention = propagateWaiting(direct, input.knownChildren);

	const ids = [...summaries.keys()];
	for (const id of requestsByThread.keys()) {
		if (!summaries.has(id)) ids.push(id);
	}

	const seeds = ids.map((id) => {
		const summary = summaries.get(id);
		return {
			id,
			summary,
			title: summary === undefined ? "Untitled thread" : threadTitle(summary),
			projectKey: summary === undefined ? "" : projectKey(summary.cwd),
		};
	});
	const suffixes = distinctSuffixes(seeds);
	const labels = projectLabels(seeds.map((seed) => seed.projectKey));

	let waiting = 0;
	let working = 0;
	let done = 0;
	const rows: ThreadIdentityView[] = [];
	for (const seed of seeds) {
		const { id, summary } = seed;
		const isDirectWaiting = direct.has(id);
		const state = identityStateKey(summary, input.outcomes, isDirectWaiting);
		const requestReasons =
			state === "awaitingApproval" || state === null
				? (requestsByThread.get(id) ?? []).map((request) =>
						requestWaitingReason(request),
					)
				: [];
		const flagReasons =
			(state === "awaitingApproval" || state === null) && summary !== undefined
				? waitingFlagReasons(summary.activeFlags ?? [])
				: [];
		const { reason, remaining } = primaryWaitingReason(
			requestReasons,
			flagReasons,
		);
		if (state === "awaitingApproval") waiting += 1;
		else if (state === "inProgress") working += 1;
		else if (state === "completed") done += 1;
		rows.push({
			id,
			title: seed.title,
			project: labels.get(seed.projectKey) ?? "Workspace",
			suffix: suffixes.get(id) ?? "",
			state,
			reason,
			remaining,
			bubbled: attention.descendant.has(id),
			updatedAt: summary?.updatedAt ?? null,
			model: summary?.model ?? null,
		});
	}

	return {
		rows,
		counts: { all: rows.length, waiting, working, done },
	};
}

export function projectKey(cwd: string): string {
	const trimmed = cwd.trim();
	if (trimmed === "") return "";
	const normalized = trimmed.replace(/[\\/]+$/, "");
	return normalized === "" ? (trimmed[0] ?? "/") : normalized;
}

function pathParts(key: string): readonly string[] {
	return key.split(/[\\/]+/).filter((part) => part !== "");
}

export function projectLabels(
	keys: readonly string[],
): ReadonlyMap<string, string> {
	const unique = [...new Set(keys)];
	const baseByKey = new Map<string, string>();
	const baseCounts = new Map<string, number>();

	for (const key of unique) {
		const parts = pathParts(key);
		const base = key === "" ? "Workspace" : (parts.at(-1) ?? key);
		baseByKey.set(key, base);
		baseCounts.set(base, (baseCounts.get(base) ?? 0) + 1);
	}

	const labels = new Map<string, string>();
	const disambiguated = new Map<string, string>();
	const disambiguatedCounts = new Map<string, number>();

	for (const key of unique) {
		const base = baseByKey.get(key) ?? "Workspace";
		if ((baseCounts.get(base) ?? 0) <= 1) {
			labels.set(key, base);
			continue;
		}
		const parts = pathParts(key);
		const candidate =
			key === "" ? base : parts.length >= 2 ? parts.slice(-2).join("/") : key;
		disambiguated.set(key, candidate);
		disambiguatedCounts.set(
			candidate,
			(disambiguatedCounts.get(candidate) ?? 0) + 1,
		);
	}

	for (const [key, candidate] of disambiguated) {
		labels.set(
			key,
			(disambiguatedCounts.get(candidate) ?? 0) <= 1 ? candidate : key,
		);
	}

	return labels;
}

function matchesQuery(thread: ThreadSummary, needle: string): boolean {
	if (needle === "") return true;
	return (
		threadTitle(thread).toLowerCase().includes(needle) ||
		thread.preview.toLowerCase().includes(needle) ||
		thread.id.toLowerCase().includes(needle) ||
		thread.cwd.toLowerCase().includes(needle)
	);
}

export function groupThreadsByProject(
	threads: readonly ThreadSummary[],
	options: SidebarFilterOptions,
): readonly ProjectGroup[] {
	const needle = options.query.trim().toLowerCase();
	const visible = threads.filter((thread) => {
		const waiting = isThreadWaiting(thread, options.waitingThreadIds);
		if (waiting) return true;
		if (options.waitingOnly) return false;
		return matchesQuery(thread, needle);
	});

	const grouped = new Map<string, ThreadSummary[]>();
	for (const thread of visible) {
		const key = projectKey(thread.cwd);
		const list = grouped.get(key);
		if (list === undefined) {
			grouped.set(key, [thread]);
		} else {
			list.push(thread);
		}
	}

	const labels = projectLabels([...grouped.keys()]);
	const groups: ProjectGroup[] = [];
	for (const [key, entries] of grouped) {
		let waitingCount = 0;
		for (const entry of entries) {
			if (isThreadWaiting(entry, options.waitingThreadIds)) {
				waitingCount += 1;
			}
		}
		groups.push({
			key,
			label: labels.get(key) ?? "Workspace",
			cwd: key,
			threads: entries,
			waitingCount,
		});
	}
	return groups;
}
