import {
	type PanelKind,
	panelsRefusedWhileRunning,
	slashCommands,
} from "./commands";
import type { Span } from "./completion";
import { type Ranked, rankItems } from "./rank-items";
import type { ThreadIdentityView } from "./sidebar";
import type { ThreadSummary } from "./types";

export interface TextSegment {
	readonly text: string;
	readonly matched: boolean;
}

export type PaletteAction =
	| { readonly kind: "panel"; readonly panel: PanelKind }
	| { readonly kind: "exit" }
	| { readonly kind: "toggleSidebar" }
	| { readonly kind: "searchTranscript" }
	| { readonly kind: "toggleFilesDrawer" };

export type PaletteCommandGroup = "thread" | "model" | "review" | "settings";

export interface PaletteCommandSpec {
	readonly id: string;
	readonly title: string;
	readonly summary: string;
	readonly shortcut: string | null;
	readonly keywords: string;
	readonly action: PaletteAction;
	readonly group: PaletteCommandGroup;
	readonly requiresConnected?: boolean;
	readonly requiresThread?: boolean;
	readonly requiresIdle?: boolean;
}

export interface PaletteContext {
	readonly connected: boolean;
	readonly activeThreadId: string | null;
	readonly running: boolean;
	readonly threads: readonly ThreadSummary[];
	readonly identities: readonly ThreadIdentityView[];
}

export type PaletteEntry =
	| {
			readonly kind: "command";
			readonly id: string;
			readonly title: string;
			readonly summary: string;
			readonly shortcut: string | null;
			readonly precondition: string | null;
			readonly spans: readonly Span[];
			readonly action: PaletteAction;
	  }
	| {
			readonly kind: "thread";
			readonly id: string;
			readonly identity: ThreadIdentityView;
			readonly title: string;
			readonly open: boolean;
			readonly spans: readonly Span[];
	  };

export interface PaletteGroup {
	readonly id: "commands" | "recent" | PaletteCommandGroup | "threads";
	readonly label: string;
	readonly entries: readonly PaletteEntry[];
}

const threadRequiredPanels: ReadonlySet<PanelKind> = new Set([
	"clear",
	"compact",
	"fork",
	"tree",
	"rewind",
	"advisor",
	"mail",
	"review",
	"flow",
	"blame",
	"agents",
	"btw",
	"undo-files",
	"handoff",
	"copy",
]);

const connectionRequiredPanels: ReadonlySet<PanelKind> = new Set([
	"model",
	"settings",
	"login",
	"resume",
	"new",
	"clear",
	"compact",
	"fork",
	"tree",
	"rewind",
	"advisor",
	"mail",
	"review",
	"preset",
	"usage",
	"flow",
	"blame",
	"agents",
	"btw",
	"undo-files",
	"bug",
	"handoff",
	"copy",
	"mcp",
	"keywords",
]);

const panelTitles: Readonly<Partial<Record<PanelKind, string>>> = {
	model: "Switch model",
	settings: "Open settings",
	login: "Manage provider login",
	resume: "Open an earlier thread",
	new: "Start a new thread",
	clear: "Clear model context",
	compact: "Compact thread",
	fork: "Fork thread at a turn",
	tree: "Switch thread branch",
	rewind: "Rewind to a turn",
	advisor: "Advisor controls",
	mail: "Mail status",
	review: "Review changes",
	keys: "Show keyboard shortcuts",
	usage: "Usage and quotas",
	flow: "Inspect symbol callers",
	blame: "Inspect edit receipts",
	agents: "Subagent topology",
	btw: "Ask a side question",
	"undo-files": "Undo file edits",
	bug: "Report a bug",
	handoff: "Hand off thread",
	copy: "Copy or export thread",
	mcp: "MCP servers",
	keywords: "Prompt keywords",
	sandbox: "Sandbox",
};

const panelGroups: Readonly<Record<PanelKind, PaletteCommandGroup>> = {
	model: "model",
	preset: "model",
	advisor: "model",
	settings: "settings",
	login: "settings",
	usage: "settings",
	bug: "settings",
	mcp: "settings",
	keywords: "settings",
	keys: "settings",
	sandbox: "settings",
	resume: "thread",
	new: "thread",
	clear: "thread",
	compact: "thread",
	fork: "thread",
	tree: "thread",
	rewind: "thread",
	mail: "thread",
	agents: "thread",
	btw: "thread",
	handoff: "thread",
	copy: "thread",
	review: "review",
	flow: "review",
	blame: "review",
	"undo-files": "review",
};

export const paletteCommands: readonly PaletteCommandSpec[] = [
	...slashCommands.flatMap((command): PaletteCommandSpec[] => {
		if (command.panel === null) return [];
		const shortcut = command.panel === "keys" ? "?" : `/${command.name}`;
		return [
			{
				id: `cmd:${command.name}`,
				title:
					command.name === "run"
						? "Run recipe"
						: (panelTitles[command.panel] ?? command.summary),
				summary: command.summary,
				shortcut,
				keywords: `/${command.name} ${command.name} ${command.summary}`,
				action: { kind: "panel", panel: command.panel },
				group: panelGroups[command.panel],
				requiresConnected: connectionRequiredPanels.has(command.panel),
				requiresThread:
					command.name === "run"
						? false
						: threadRequiredPanels.has(command.panel),
				requiresIdle:
					command.name === "run"
						? true
						: panelsRefusedWhileRunning[command.panel] === true,
			},
		];
	}),
	{
		id: "cmd:exit",
		title: "Exit the web client",
		summary: "Disconnect this client and stop automatic reconnects",
		shortcut: "/exit",
		keywords: "/exit exit",
		action: { kind: "exit" },
		group: "settings",
	},
	{
		id: "cmd:toggle-sidebar",
		title: "Toggle sidebar",
		summary: "Collapse or expand thread navigation",
		shortcut: "Ctrl+B",
		keywords: "sidebar navigation drawer threads collapse hide show",
		action: { kind: "toggleSidebar" },
		group: "thread",
	},
	{
		id: "cmd:search-transcript",
		title: "Search transcript",
		summary: "Find text inside the open thread",
		shortcut: "Ctrl+F",
		keywords: "find search transcript grep",
		action: { kind: "searchTranscript" },
		group: "review",
		requiresThread: true,
	},
	{
		id: "cmd:changed-files",
		title: "Toggle changed files",
		summary: "Inspect diffs from the open thread",
		shortcut: "Ctrl+Shift+D",
		keywords: "diff files changes drawer review",
		action: { kind: "toggleFilesDrawer" },
		group: "review",
		requiresThread: true,
	},
];

function scalarOffsets(text: string): readonly number[] {
	const offsets: number[] = [];
	let offset = 0;
	for (const scalar of text) {
		offsets.push(offset);
		offset += scalar.length;
	}
	offsets.push(offset);
	return offsets;
}

export function highlightSegments(
	text: string,
	spans: readonly Span[],
): readonly TextSegment[] {
	const segments: TextSegment[] = [];
	const offsets = scalarOffsets(text);
	let cursor = 0;
	const advance = (end: number, matched: boolean): void => {
		if (end <= cursor) return;
		segments.push({ text: text.slice(cursor, end), matched });
		cursor = end;
	};
	for (const span of spans) {
		advance(offsets[span.start] ?? text.length, false);
		advance(offsets[span.end] ?? text.length, true);
	}
	advance(text.length, false);
	return segments;
}

export function commandPrecondition(
	command: PaletteCommandSpec,
	ctx: Pick<PaletteContext, "connected" | "activeThreadId" | "running">,
): string | null {
	if (command.requiresConnected && !ctx.connected) {
		return "Needs connection";
	}
	if (command.requiresThread && ctx.activeThreadId === null) {
		return "Needs active thread";
	}
	if (command.requiresIdle && ctx.running) {
		return "Needs idle thread";
	}
	return null;
}

function titleSpans<T>(ranked: Ranked<T>): readonly Span[] {
	return ranked.match.field === 0 ? ranked.match.spans : [];
}

function commandEntry(
	command: PaletteCommandSpec,
	ctx: PaletteContext,
	spans: readonly Span[],
): PaletteEntry {
	return {
		kind: "command",
		id: command.id,
		title: command.title,
		summary: command.summary,
		shortcut: command.shortcut,
		precondition: commandPrecondition(command, ctx),
		spans,
		action: command.action,
	};
}

function commandEntries(
	trimmed: string,
	ctx: PaletteContext,
): readonly PaletteEntry[] {
	const slashQuery = trimmed.startsWith("/");
	const eligible = paletteCommands.filter(
		(command) =>
			!slashQuery || (command.action.kind === "exit" && trimmed === "/exit"),
	);
	const hits = rankItems(trimmed, eligible, (command) => [
		command.title,
		command.keywords,
	]).map((ranked) => ({
		ranked,
		precondition: commandPrecondition(ranked.item, ctx),
	}));
	if (trimmed !== "") {
		hits.sort(
			(a, b) =>
				b.ranked.match.score - a.ranked.match.score ||
				Number(a.precondition !== null) - Number(b.precondition !== null) ||
				a.ranked.match.field - b.ranked.match.field ||
				a.ranked.match.index - b.ranked.match.index,
		);
	}
	return hits.map(({ ranked }) =>
		commandEntry(ranked.item, ctx, titleSpans(ranked)),
	);
}

function threadEntries(
	trimmed: string,
	ctx: PaletteContext,
): readonly PaletteEntry[] {
	const previews = new Map(
		ctx.threads.map((thread) => [thread.id, thread.preview]),
	);
	const hits = rankItems(trimmed, ctx.identities, (identity) => [
		identity.title,
		identity.project,
		previews.get(identity.id) ?? "",
		identity.id,
	]).map((ranked) => {
		const { id, state, reason, bubbled } = ranked.item;
		const open = id === ctx.activeThreadId;
		const waiting = bubbled || state === "awaitingApproval" || reason !== null;
		return { ranked, open, priority: open ? 2 : waiting ? 1 : 0 };
	});
	hits.sort(
		(a, b) =>
			(trimmed === "" ? 0 : b.ranked.match.score - a.ranked.match.score) ||
			b.priority - a.priority ||
			a.ranked.match.field - b.ranked.match.field ||
			a.ranked.match.index - b.ranked.match.index,
	);
	return hits.map(({ ranked, open }) => {
		const identity = ranked.item;
		const { title, suffix } = identity;
		return {
			kind: "thread",
			id: `thread:${identity.id}`,
			identity,
			title: suffix === "" ? title : `${title} #${suffix}`,
			open,
			spans: titleSpans(ranked),
		};
	});
}

export const recentCommandLimit = 5;

export function recordRecentCommand(
	recentCommandIds: readonly string[],
	commandId: string,
): readonly string[] {
	return [
		commandId,
		...recentCommandIds.filter((id) => id !== commandId),
	].slice(0, recentCommandLimit);
}

const emptyCommandGroups: readonly {
	readonly id: PaletteCommandGroup;
	readonly label: string;
}[] = [
	{ id: "thread", label: "Thread" },
	{ id: "model", label: "Model" },
	{ id: "review", label: "Review" },
	{ id: "settings", label: "Settings" },
];

export function buildPaletteGroups(
	query: string,
	ctx: PaletteContext,
	recentCommandIds: readonly string[] = [],
): readonly PaletteGroup[] {
	const trimmed = query.trim();
	const threads = threadEntries(trimmed, ctx);
	const groups: PaletteGroup[] = [];
	if (trimmed !== "") {
		const commands = commandEntries(trimmed, ctx);
		if (commands.length > 0) {
			groups.push({ id: "commands", label: "Commands", entries: commands });
		}
		if (threads.length > 0) {
			groups.push({ id: "threads", label: "Threads", entries: threads });
		}
		return groups;
	}
	const commandsById = new Map<string, PaletteCommandSpec>(
		paletteCommands.map((command) => [command.id, command]),
	);
	const recentIds = [...new Set(recentCommandIds)]
		.filter((id) => commandsById.has(id))
		.slice(0, recentCommandLimit);
	const recentIdSet = new Set(recentIds);
	if (recentIds.length > 0) {
		groups.push({
			id: "recent",
			label: "Recent",
			entries: recentIds.flatMap((id) => {
				const command = commandsById.get(id);
				return command ? [commandEntry(command, ctx, [])] : [];
			}),
		});
	}
	for (const group of emptyCommandGroups) {
		const entries = paletteCommands
			.filter(
				(command) => command.group === group.id && !recentIdSet.has(command.id),
			)
			.map((command) => commandEntry(command, ctx, []));
		if (entries.length > 0) {
			groups.push({ id: group.id, label: group.label, entries });
		}
	}
	if (threads.length > 0) {
		groups.push({ id: "threads", label: "Threads", entries: threads });
	}
	return groups;
}
