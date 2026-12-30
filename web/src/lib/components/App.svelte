<script lang="ts">
import { onDestroy, setContext, tick, untrack } from "svelte";
import { MediaQuery } from "svelte/reactivity";
import { contextFraction } from "#lib/band.ts";
import { NeuroComfortState } from "#lib/comfort.svelte.ts";
import ApprovalCard from "#lib/components/ApprovalCard.svelte";
import ChangedFilesDrawer from "#lib/components/ChangedFilesDrawer.svelte";
import CommandPalette from "#lib/components/CommandPalette.svelte";
import Composer from "#lib/components/Composer.svelte";
import DecisionHost from "#lib/components/DecisionHost.svelte";
import FocusComfortBar from "#lib/components/FocusComfortBar.svelte";
import NoticeStack from "#lib/components/NoticeStack.svelte";
import KeyListPanel from "#lib/components/panels/KeyListPanel.svelte";
import LoginPanel from "#lib/components/panels/LoginPanel.svelte";
import ModelPanel from "#lib/components/panels/ModelPanel.svelte";
import SandboxPanel from "#lib/components/panels/SandboxPanel.svelte";
import SettingsPanel from "#lib/components/panels/SettingsPanel.svelte";
import ThreadPanels from "#lib/components/panels/ThreadPanels.svelte";
import QuestionCard from "#lib/components/QuestionCard.svelte";
import QuestionTime from "#lib/components/QuestionTime.svelte";
import StatusBand from "#lib/components/StatusBand.svelte";
import SubagentDock from "#lib/components/SubagentDock.svelte";
import ThreadHeader from "#lib/components/ThreadHeader.svelte";
import ThreadList from "#lib/components/ThreadList.svelte";
import Transcript from "#lib/components/Transcript.svelte";
import { messageOrTranscript } from "#lib/focus.ts";
import { threadHue } from "#lib/hue.ts";
import { isImeKey } from "#lib/ime.ts";
import { type StateKey, stateKey, threadTitle } from "#lib/labels.ts";
import { stateWords } from "#lib/language.generated.ts";
import type { PaletteAction } from "#lib/palette.ts";
import { isQuestionRequest } from "#lib/question.ts";
import {
	computeVisualViewportMetrics,
	deriveCandyStatus,
	itemOccurrence,
} from "#lib/reducer.ts";
import { Session } from "#lib/session.svelte.ts";
import { effectiveWaitingThreadIds, projectThreads } from "#lib/sidebar.ts";
import { resolveParentThread } from "#lib/subagent-dock.ts";
import { transcriptEntryKey } from "#lib/transcript.ts";
import type {
	QuestionRequest,
	QuestionSelection,
	ServerRequest,
	TurnStatus,
} from "#lib/types.ts";

interface Props {
	session: Session;
}

let { session }: Props = $props();
const comfort = new NeuroComfortState();
setContext(Session, () => session);
const narrowViewport = new MediaQuery("(max-width: 52rem)");
const stackedHeader = new MediaQuery("(max-width: 28rem)");
const shortViewport = new MediaQuery(
	"(max-width: 52rem) and (max-height: 28rem)",
);
let sidebarOpen = $state(true);
let drawerOpen = $state(false);
let sidebar = $state<{ showWaiting: () => void }>();
let reviewRequest = $state.raw<ServerRequest | null>(null);
const basicAnswers = new WeakMap<
	QuestionRequest,
	readonly QuestionSelection[]
>();
onDestroy(() => {
	if (reviewRequest) session.pinReview(null);
});

function visibleCharacter(row: HTMLElement, top: number): Range | null {
	const range = document.createRange();
	if (typeof range.getBoundingClientRect !== "function") return null;
	const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
	for (let node = walker.nextNode(); node; node = walker.nextNode()) {
		if (!(node instanceof Text) || !node.length) continue;
		range.selectNodeContents(node);
		if (range.getBoundingClientRect().bottom <= top) continue;
		let left = 0;
		let right = node.length - 1;
		while (left < right) {
			const mid = Math.floor((left + right) / 2);
			range.setStart(node, mid);
			range.setEnd(node, mid + 1);
			if (range.getBoundingClientRect().bottom <= top) left = mid + 1;
			else right = mid;
		}
		range.setStart(node, left);
		range.setEnd(node, left + 1);
		return range;
	}
	return null;
}

function readingSurface() {
	const viewport = document.getElementById("transcript");
	return {
		owner: narrowViewport.current ? document.scrollingElement : viewport,
		top: narrowViewport.current
			? headerHeight
			: (viewport?.getBoundingClientRect().top ?? 0),
		rows: viewport?.querySelectorAll<HTMLElement>("[data-entry-key]"),
	};
}

function savePosition(): () => void {
	const { owner, top, rows } = readingSurface();
	const detached = document.querySelector(".jump-bar") !== null;
	const scrollTop = owner?.scrollTop ?? 0;
	let row: HTMLElement | undefined;
	if (detached && rows) {
		for (const entry of rows) {
			if (entry.getBoundingClientRect().bottom > top) {
				row = entry;
				break;
			}
		}
	}
	const range = row ? visibleCharacter(row, top) : null;
	const offset = (range ?? row)?.getBoundingClientRect().top ?? top;
	const key = row?.getAttribute("data-entry-key") ?? null;
	return () => {
		const target = readingSurface();
		if (!target.owner) return;
		if (!detached) {
			target.owner.scrollTop = target.owner.scrollHeight;
			return;
		}
		if (key === null) {
			target.owner.scrollTop = scrollTop;
			return;
		}
		const item =
			row?.isConnected && row.getAttribute("data-entry-key") === key
				? row
				: Array.from(target.rows ?? []).find(
						(entry) => entry.getAttribute("data-entry-key") === key,
					);
		if (!item) {
			announcement =
				"The reading location is no longer available. Jump to latest.";
			return;
		}
		const anchor =
			range && item.contains(range.startContainer) && !range.collapsed
				? range
				: item;
		target.owner.scrollTop +=
			anchor.getBoundingClientRect().top - target.top - (offset - top);
	};
}

function restoreFocus(opener: HTMLElement | null): void {
	if (
		opener?.isConnected &&
		opener !== document.body &&
		!opener.closest("[inert], [hidden], dialog:not([open])") &&
		!opener.matches(":disabled")
	) {
		opener.focus({ preventScroll: true });
		if (document.activeElement === opener) return;
	}
	messageOrTranscript()?.focus({ preventScroll: true });
}

interface ReaderReturn {
	thread: string | null;
	restore: () => Promise<void>;
}

let returnTo: ReaderReturn | null = null;
let focusHeldFor = $state.raw<ServerRequest | null>(null);

function saveReader(): ReaderReturn {
	const thread = session.activeThreadId;
	const opener = document.activeElement;
	const field = document.getElementById("prompt");
	const selection =
		field instanceof HTMLTextAreaElement
			? {
					field,
					start: field.selectionStart,
					end: field.selectionEnd,
					direction: field.selectionDirection,
				}
			: null;
	const rail = sidebarOpen;
	const drawer = drawerOpen;
	const restorePosition = savePosition();
	return {
		thread,
		async restore() {
			sidebarOpen = rail;
			drawerOpen = drawer && narrowViewport.current;
			restoreFocus(opener instanceof HTMLElement ? opener : null);
			await tick();
			restoreFocus(opener instanceof HTMLElement ? opener : null);
			if (thread !== session.activeThreadId || reviewRequest !== null) return;
			if (selection?.field.isConnected)
				selection.field.setSelectionRange(
					selection.start,
					selection.end,
					selection.direction,
				);
			restorePosition();
		},
	};
}

function openWaiting(): void {
	let request: ServerRequest | undefined;
	for (const head of session.decisionHeads) {
		if (session.captureOffer(head) === null) continue;
		if (request) {
			request = undefined;
			break;
		}
		request = head;
	}
	if (request) returnTo = saveReader();
	if (narrowViewport.current) drawerOpen = true;
	else sidebarOpen = true;
	void tick().then(() => {
		sidebar?.showWaiting();
		if (request && returnTo?.thread === session.activeThreadId)
			reviewDecision(request);
	});
}

function reviewDecision(request: ServerRequest): void {
	returnTo ??= saveReader();
	drawerOpen = false;
	session.pinReview(request);
	reviewRequest = request;
}

function showThreads(): void {
	backToReader();
	if (narrowViewport.current) drawerOpen = true;
	else sidebarOpen = true;
}

function backToReader(): void {
	const saved = returnTo;
	returnTo = null;
	session.pinReview(null);
	reviewRequest = null;
	if (saved === null) return;
	returning = true;
	void saved.restore().finally(() => {
		returning = false;
	});
}

function showReview(dialog: HTMLDialogElement): () => void {
	dialog.showModal();
	return () => dialog.close();
}
let reviewDialog = $state<HTMLDialogElement>();
$effect(() => {
	if (reviewDialog === undefined || reviewRequest === null || reviewDialog.open)
		return;
	return showReview(reviewDialog);
});
let paletteOpen = $state(false);
let filesDrawerOpen = $state(false);
let fileReturn = $state.raw<ReaderReturn | null>(null);
const filesSheetViewport = new MediaQuery("(max-width: 70rem)");
let filesSheetSuspended = $state(false);
const filesPresented = $derived(filesDrawerOpen && !filesSheetSuspended);

$effect(() => {
	if (!filesSheetViewport.current || !fileReturn) filesSheetSuspended = false;
});

function openFileSource(source: {
	threadId: string;
	turnId: string;
	itemId: string;
	path: string;
	hunk: number;
	occurrence?: symbol;
}): boolean {
	const sheet = document.querySelector<HTMLDialogElement>(
		"dialog.files-drawer[open]",
	);
	if (source.threadId !== session.activeThreadId) return false;
	const index = session.transcript.items.findIndex(
		(item) =>
			item.kind === "fileChange" &&
			item.turnId === source.turnId &&
			item.id === source.itemId &&
			itemOccurrence(item) === source.occurrence &&
			item.changes.some((change) => change.path === source.path),
	);
	const item = session.transcript.items[index];
	if (item?.kind !== "fileChange") return false;
	const fileIndex = item.changes.findLastIndex(
		(change) => change.path === source.path,
	);
	const key = transcriptEntryKey(item, index);
	const row = Array.from(
		document.querySelectorAll<HTMLElement>("#transcript [data-entry-key]"),
	).find((entry) => entry.getAttribute("data-entry-key") === key);
	if (!row) return false;
	filesSheetSuspended = sheet !== null;
	fileReturn = saveReader();
	sheet?.close();
	row
		.querySelector<HTMLButtonElement>(
			'[data-file-disclosure][aria-expanded="false"]',
		)
		?.click();
	void tick().then(async () => {
		if (!fileReturn || !row.isConnected) return;
		row.tabIndex = -1;
		row.focus({ preventScroll: true });
		const file = row.querySelectorAll("details")[fileIndex];
		file?.dispatchEvent(new Event("reveal-diff"));
		await tick();
		if (!fileReturn || !row.isConnected) return;
		const hunk = file?.querySelector(`[data-hunk="${source.hunk}"]`);
		(hunk ?? file ?? row).scrollIntoView?.({ block: "center" });
	});
	return true;
}

function backToFiles(): void {
	const saved = fileReturn;
	filesSheetSuspended = false;
	fileReturn = null;
	if (saved?.thread !== session.activeThreadId) return;
	const sheet = document.querySelector<HTMLDialogElement>(
		"dialog.files-drawer",
	);
	if (sheet && !sheet.open) sheet.showModal();
	void saved.restore();
}

function closeFileSurface(): void {
	if (filesSheetSuspended) return;
	fileReturn = null;
	closeFilesDrawer(true);
}
let filesTrigger = $state<HTMLButtonElement>();
let moreTrigger = $state<HTMLButtonElement>();
let transcriptView = $state<{ openSearch: () => void }>();
let headerHeight = $state(0);
let dockHeight = $state(0);
let vvh = $state("100dvh");
let vvOffset = $state("0px");
let announcement = $state("");
const changedFiles = $derived(session.changedFiles);

$effect(() => {
	const root = document.documentElement;
	root.style.setProperty("--thread-header-height", `${headerHeight}px`);
	return () => {
		root.style.removeProperty("--thread-header-height");
	};
});

$effect(() => {
	const syncViewport = (): void => {
		const metrics = computeVisualViewportMetrics(
			window.innerHeight,
			window.visualViewport,
		);
		if (metrics.height !== vvh) vvh = metrics.height;
		if (metrics.bottomOffset !== vvOffset) vvOffset = metrics.bottomOffset;
	};
	syncViewport();
	const vv = window.visualViewport;
	vv?.addEventListener("resize", syncViewport);
	vv?.addEventListener("scroll", syncViewport);
	window.addEventListener("resize", syncViewport);
	return () => {
		vv?.removeEventListener("resize", syncViewport);
		vv?.removeEventListener("scroll", syncViewport);
		window.removeEventListener("resize", syncViewport);
	};
});

function resetFiles(): void {
	fileReturn = null;
	filesSheetSuspended = false;
	filesDrawerOpen = false;
}

let readerThread = untrack(() => session.activeThreadId);
$effect(() => {
	if (session.activeThreadId === readerThread) return;
	readerThread = session.activeThreadId;
	resetFiles();
	if (reviewRequest !== null) backToReader();
	else session.pinReview(null);
});
const waitingAttention = $derived(
	effectiveWaitingThreadIds(
		session.threads,
		session.requests,
		session.knownChildren,
	),
);
const waitingThreadIds = $derived(waitingAttention.waiting);
const bubbledWaitingIds = $derived(waitingAttention.bubbled);
const activeThread = $derived(
	session.threads.find((thread) => thread.id === session.activeThreadId),
);
const projection = $derived(
	projectThreads({
		threads: session.threads,
		requests: session.requests,
		knownChildren: session.knownChildren,
		outcomes: session.threadTurnOutcomes,
	}),
);
const identity = $derived(
	projection.rows.find((row) => row.id === session.activeThreadId) ?? {
		id: session.activeThreadId ?? "",
		title: session.activeTitle,
		project: "",
		suffix: "",
		state: null,
		reason: null,
		remaining: 0,
		bubbled: false,
		updatedAt: null,
		model: null,
	},
);
const parentThread = $derived(
	resolveParentThread(
		session.activeThreadId,
		session.knownChildren,
		session.threads,
	),
);
const openHue = $derived(
	session.activeThreadId === null
		? undefined
		: threadHue(session.activeThreadId),
);
const openThreadFlags = $derived(activeThread?.activeFlags ?? []);
const folder = $derived(
	(activeThread?.cwd ?? "").split(/[\\/]/).findLast((part) => part !== "") ??
		"",
);
const usage = $derived(
	session.activeThreadId === null
		? null
		: (session.usage[session.activeThreadId] ?? null),
);
const contextPct = $derived.by(() => {
	if (usage === null) return null;
	const fraction = contextFraction(usage);
	return fraction === null ? null : Math.round(fraction * 100);
});
const candy = $derived(
	session.connection === "disconnected"
		? { state: "intact" as const, label: stateWords.disconnected }
		: deriveCandyStatus(session.transcript, contextPct),
);

const band = $derived({
	threadTitle: session.activeTitle,
	status: session.status,
	effortPick: session.effortPick,
	models: session.models,
	selectedModel: session.selectedModel,
	modelDisabled: session.connection !== "connected",
	usage,
	statusHide: session.statusHide,
	folder,
	queued: session.queuedFollowups.length,
	candy,
	onOpenModel: () => session.openPanel("model"),
});
const turnStates: Record<TurnStatus, StateKey> = {
	inProgress: "inProgress",
	completed: "completed",
	interrupted: "interrupted",
	failed: "failed",
};
const headerState: StateKey = $derived(
	session.connection === "disconnected"
		? "disconnected"
		: identity.state === "awaitingApproval"
			? "awaitingApproval"
			: session.transcript.turnStatus === null
				? "idle"
				: session.transcript.turnStatus === "inProgress"
					? (stateKey("active", openThreadFlags) ?? "inProgress")
					: turnStates[session.transcript.turnStatus],
);
const titleText = $derived(
	`dalgona · ${session.activeTitle} · ${stateWords[headerState]}`,
);
let compositionTarget = $state<EventTarget | null>(null);
const composing = $derived(compositionTarget !== null);
$effect(() => {
	const target = compositionTarget;
	if (!(target instanceof Node)) return;
	if (!target.isConnected) {
		compositionTarget = null;
		return;
	}
	const observer = new MutationObserver(() => {
		if (!target.isConnected && compositionTarget === target)
			compositionTarget = null;
	});
	observer.observe(document, { childList: true, subtree: true });
	return () => observer.disconnect();
});
let readerDeferred = $state.raw<ServerRequest | null>(null);
function readerOwnsFocus(): boolean {
	return (
		document.querySelector(".jump-bar") !== null ||
		document.activeElement?.closest(".files-drawer") != null
	);
}
$effect(() => {
	if (!readerDeferred) return;
	function release(): void {
		if (!readerOwnsFocus()) readerDeferred = null;
	}
	const observer = new MutationObserver(release);
	observer.observe(document.body, { childList: true, subtree: true });
	document.addEventListener("focusin", release);
	return () => {
		observer.disconnect();
		document.removeEventListener("focusin", release);
	};
});
const modalOpen = $derived(
	session.panel !== null ||
		paletteOpen ||
		drawerOpen ||
		reviewRequest !== null ||
		(filesPresented && filesSheetViewport.current),
);
let previousRequest: ServerRequest | null = null;
let returning = $state(false);
let decisionOpener: HTMLElement | null = null;
$effect.pre(() => {
	const request = session.currentRequest;
	if (request === previousRequest) return;
	const previous = previousRequest;
	previousRequest = request;
	readerDeferred = request && readerOwnsFocus() ? request : null;
	untrack(() => {
		if (request !== null) {
			const active = document.activeElement;
			if (
				previous === null ||
				(active instanceof HTMLElement &&
					active !== document.body &&
					!active.closest(".request-card, .question-card"))
			) {
				decisionOpener = active instanceof HTMLElement ? active : null;
			}
			focusHeldFor =
				returning ||
				modalOpen ||
				readerDeferred !== null ||
				document.querySelector("dialog[open]") !== null
					? request
					: null;
		} else if (previous !== focusHeldFor && !reviewRequest) {
			const opener = decisionOpener;
			void tick().then(() => {
				if (
					document.activeElement === document.body &&
					session.currentRequest === null &&
					!reviewRequest
				)
					restoreFocus(opener);
			});
		}
	});
});

let noticeOpener: HTMLElement | null = null;
function rememberNoticeOpener(event: FocusEvent): void {
	if (
		event.target instanceof HTMLElement &&
		event.target.closest(".notice") &&
		event.relatedTarget instanceof HTMLElement &&
		!event.relatedTarget.closest(".notice")
	)
		noticeOpener = event.relatedTarget;
}

async function dismissNotice(id: number): Promise<void> {
	const opener = noticeOpener;
	noticeOpener = null;
	session.dismiss(id);
	await tick();
	if (
		reviewRequest ||
		document.activeElement?.closest(
			".request-card, .decision-host, .question-card",
		)
	)
		return;
	if (
		session.currentRequest &&
		session.currentRequest !== focusHeldFor &&
		!opener?.closest(".request-card, .question-card")
	) {
		const heading = document.querySelector<HTMLElement>(
			".request-card h2, .question-card h2",
		);
		if (heading) {
			heading.focus({ preventScroll: true });
			return;
		}
	}
	restoreFocus(opener);
}
$effect.pre(() => {
	if (focusHeldFor && !modalOpen && !readerDeferred && !returning)
		focusHeldFor = null;
});
const dockDeferred = $derived(
	readerDeferred !== null ||
		(session.currentRequest === focusHeldFor && session.panel !== null),
);
const holdFocus = $derived(
	composing || session.currentRequest === focusHeldFor || modalOpen,
);
const openRequests = $derived(session.openRequests);
const shownPosition = $derived(
	session.currentRequest === null
		? 0
		: openRequests.indexOf(session.currentRequest) + 1,
);
const subagentTitle = $derived.by(() => {
	const request = session.currentRequest;
	if (request === null || request.threadId === session.activeThreadId) {
		return null;
	}
	const thread = session.threads.find((entry) => entry.id === request.threadId);
	return thread === undefined ? request.threadId : threadTitle(thread);
});

function isTyping(target: EventTarget | null): boolean {
	return (
		target instanceof HTMLElement &&
		target.matches("input, textarea, select, [contenteditable]")
	);
}

$effect(() => {
	if (!narrowViewport.current && drawerOpen) closeDrawer();
});

function toggleSidebar(): void {
	if (
		projection.counts.waiting > 0 &&
		(narrowViewport.current ? !drawerOpen : !sidebarOpen)
	) {
		openWaiting();
		return;
	}
	if (!narrowViewport.current) {
		sidebarOpen = !sidebarOpen;
		return;
	}
	if (drawerOpen) closeDrawer();
	else drawerOpen = true;
}

function closeDrawer(): void {
	drawerOpen = false;
}

function leaveDrawer(): void {
	if (!drawerOpen) return;
	drawerOpen = false;
	void tick().then(() => messageOrTranscript()?.focus({ preventScroll: true }));
}

function toggleFilesDrawer(): void {
	if (filesSheetSuspended) {
		backToFiles();
		return;
	}
	fileReturn = null;
	if (session.activeThreadId === null) {
		filesDrawerOpen = false;
		return;
	}
	filesDrawerOpen = !filesDrawerOpen;
}

function closeFilesDrawer(restoreFocus = false): void {
	filesDrawerOpen = false;
	if (!restoreFocus) return;
	void tick().then(() => {
		const target = narrowViewport.current ? moreTrigger : filesTrigger;
		if (target?.isConnected && !target.disabled) {
			target.focus({ preventScroll: true });
			if (document.activeElement === target) return;
		}
		const fallback = messageOrTranscript();
		fallback?.focus({ preventScroll: fallback.id === "transcript" });
	});
}

function selectSidebarThread(threadId: string): void {
	leaveDrawer();
	void session.selectThread(threadId);
}

function startSidebarThread(): void {
	leaveDrawer();
	void session.createThread();
}

let closed = $state(false);
let reconnectButton = $state<HTMLButtonElement>();
let exitPrefix = "";

function exit(): void {
	if (closed) return;
	closed = true;
	paletteOpen = false;
	drawerOpen = false;
	resetFiles();
	session.closePanel();
	session.exit();
	window.close();
	void tick().then(() => reconnectButton?.focus());
}

function reconnect(): void {
	closed = false;
	void session.connect();
	void tick().then(() =>
		document.querySelector<HTMLElement>("#prompt, #local-command")?.focus(),
	);
}

function exitCommand(event: KeyboardEvent): void {
	if (
		reviewRequest &&
		event.key === "Escape" &&
		!isImeKey(event) &&
		!composing &&
		(event.repeat || event.target === reviewDialog)
	) {
		if (!event.repeat && !event.defaultPrevented) backToReader();
		event.preventDefault();
		event.stopImmediatePropagation();
		return;
	}
	const target = event.target;
	const prefix = exitPrefix;
	exitPrefix = "";
	if (
		closed ||
		isImeKey(event) ||
		event.metaKey ||
		((event.ctrlKey || event.altKey) && !event.getModifierState("AltGraph"))
	)
		return;
	const field =
		target instanceof HTMLTextAreaElement ||
		(target instanceof HTMLInputElement &&
			(target.selectionStart !== null ||
				target.type === "email" ||
				target.type === "number"));
	if (field || (target instanceof HTMLElement && target.isContentEditable))
		return;
	if (event.key === "Enter" && !event.shiftKey && prefix === "/exit") {
		event.preventDefault();
		event.stopImmediatePropagation();
		exit();
		return;
	}
	const next = prefix + event.key;
	if ("/exit".startsWith(next)) {
		exitPrefix = next;
		event.preventDefault();
		event.stopImmediatePropagation();
	}
}

function runPaletteAction(action: PaletteAction): boolean {
	switch (action.kind) {
		case "panel":
			session.openPanel(action.panel);
			return session.panel === action.panel;
		case "exit":
			exit();
			return true;
		case "toggleSidebar":
			toggleSidebar();
			return true;
		case "searchTranscript":
			transcriptView?.openSearch();
			return true;
		case "toggleFilesDrawer":
			toggleFilesDrawer();
			return true;
	}
}

function onWindowKeydown(event: KeyboardEvent): void {
	if (reviewRequest !== null) return;
	if (closed || event.defaultPrevented || isImeKey(event)) return;
	if (
		fileReturn &&
		!event.repeat &&
		event.key === "Escape" &&
		!(
			event.target instanceof Element &&
			event.target.closest(".request-card, .question-card")
		) &&
		session.panel === null &&
		!paletteOpen &&
		!drawerOpen
	) {
		event.preventDefault();
		backToFiles();
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key === ","
	) {
		event.preventDefault();
		if (session.panel === "settings") {
			session.closePanel();
			return;
		}
		paletteOpen = false;
		session.openPanel("settings");
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key.toLowerCase() === "k"
	) {
		event.preventDefault();
		if (paletteOpen) {
			paletteOpen = false;
			return;
		}
		if (session.panel !== null) session.closePanel();
		paletteOpen = true;
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		event.shiftKey &&
		event.key.toLowerCase() === "d" &&
		session.activeThreadId !== null
	) {
		event.preventDefault();
		toggleFilesDrawer();
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key.toLowerCase() === "b"
	) {
		event.preventDefault();
		toggleSidebar();
		return;
	}
	if (
		event.key === "Escape" &&
		drawerOpen &&
		session.panel === null &&
		!paletteOpen
	) {
		event.preventDefault();
		closeDrawer();
		return;
	}
	if (event.key !== "?") return;
	if (event.ctrlKey || event.metaKey || event.altKey) return;
	if (session.panel !== null || paletteOpen || isTyping(document.activeElement))
		return;
	session.openPanel("keys");
}
</script>

<svelte:head>
	<title>{titleText}</title>
</svelte:head>
<svelte:window onfocusin={rememberNoticeOpener} onkeydowncapture={exitCommand} onkeydown={onWindowKeydown} oncompositionstart={(event) => (compositionTarget = event.target)} oncompositionend={() => (compositionTarget = null)} />
{#if closed}
	<main>
		<h1>Client closed</h1>
		<p>You can close this tab or reconnect to resume.</p>
		<button bind:this={reconnectButton} type="button" onclick={reconnect}>Reconnect</button>
	</main>
{:else}

<a inert={drawerOpen} class="skip-link" href="#transcript">Skip to transcript</a>

<div
	class="shell"
	data-hue={openHue}
	class:sidebar-collapsed={!sidebarOpen}
	class:drawer-open={drawerOpen}
	style:--dock-height="{dockHeight}px"
	style:--vvh={vvh}
	style:--vv-offset={vvOffset}
>
	{#if drawerOpen}
		<div
			class="drawer-scrim"
			aria-hidden="true"
			onpointerdown={closeDrawer}
		></div>
	{/if}
	<ThreadList
		bind:this={sidebar}
		{projection}
		requests={session.requests}
		knownChildren={session.knownChildren}
		decisionHeads={session.decisionHeads}
		onReviewRequest={reviewDecision}
		threads={session.threads}
		activeId={session.activeThreadId}
		loading={session.loadingThreads}
		hasMore={session.nextThreadCursor !== null}
		connected={session.connection === "connected"}
		disabled={session.connection !== "connected"}
		starting={session.startingThread}
		waitingThreadIds={waitingThreadIds}
		bubbledWaitingIds={bubbledWaitingIds}
		threadTurnOutcomes={session.threadTurnOutcomes}
		onNew={startSidebarThread}
		onSelect={selectSidebarThread}
		onLoadMore={() => void session.loadMoreThreads()}
		onCloseDrawer={closeDrawer}
		{drawerOpen}
	/>

	{#if reviewRequest !== null}
		<dialog bind:this={reviewDialog} class="review" aria-label="Review request" onclose={backToReader} oncancel={(event) => { event.preventDefault(); if (!composing) backToReader(); }}>
			<DecisionHost
				{session}
				request={reviewRequest}
				holdFocus={composing}
				{basicAnswers}
				onBack={backToReader}
				onDispatched={backToReader}
				onAnnounce={(text) => (announcement = text)}
			/>
			<button type="button" class="quiet" onclick={showThreads}>Show threads</button>
		</dialog>
	{/if}

	{#snippet parentNavigation()}
		{#if parentThread !== null}
			<nav class="parent-bar" aria-label="Parent thread">
				<button
					type="button"
					class="quiet parent-back"
					onclick={() => void session.selectThread(parentThread.id)}
				>
					<span aria-hidden="true">←</span>
					<span class="parent-back-label">Back to {parentThread.title}</span>
				</button>
			</nav>
		{/if}
	{/snippet}

	{#snippet agents()}
		{#if session.activeThreadId !== null}
			<SubagentDock
				childIds={session.transcript.childThreadIds}
				threads={session.threads}
				waitingThreadIds={waitingThreadIds}
				topology={session.topology}
				onOpenTopology={() => session.openPanel("agents")}
				onOpenThread={(threadId) => void session.selectThread(threadId)}
			/>
		{/if}
	{/snippet}

	{#snippet focusComfort()}
		<FocusComfortBar
			{comfort}
			onPromoteThought={(text) => session.insertIntoComposer(text)}
		/>
	{/snippet}

	<main id="main-content" class="workspace" inert={drawerOpen}>
		<header class="thread-head frosted-chrome" bind:offsetHeight={headerHeight}>
			{#snippet heading()}
				<div class="thread-title">
					<ThreadHeader
						{...band}
						showBand={!shortViewport.current}
						{identity}
						waitingCount={projection.counts.waiting}
						onOpenWaiting={openWaiting}
						state={headerState}
						startedAtMs={session.transcript.turnStartedAtMs}
						retryRemainingMs={session.retryRemainingMs}
						tick={session.transcriptRevision}
						point={session.running && session.currentRequest === null && session.panel === null && !paletteOpen}
					/>
				</div>
			{/snippet}
			{#if stackedHeader.current}{@render heading()}{/if}
			<button
				type="button"
				class="quiet sidebar-toggle"
				aria-controls="sidebar-nav"
				aria-expanded={narrowViewport.current
					? drawerOpen
						? "true"
						: "false"
					: sidebarOpen
						? "true"
						: "false"}
				onclick={toggleSidebar}
			>
				{narrowViewport.current ? "Threads" : sidebarOpen ? "Hide sidebar" : "Show sidebar"}{#if narrowViewport.current || !sidebarOpen}<span class="sidebar-waiting">{` · Waiting ${projection.counts.waiting}`}</span>{/if}
			</button>
			{#if !stackedHeader.current}{@render heading()}{/if}
			{#snippet actions()}
				<button
					type="button"
					class="quiet palette-trigger"
					aria-haspopup="dialog"
					title="Command palette (Ctrl+K)"
					onclick={() => {
						if (session.panel !== null) session.closePanel();
						paletteOpen = true;
					}}
				>Commands</button>
				<button
					type="button"
					class="quiet settings-trigger"
					aria-haspopup="dialog"
					title="Settings (Ctrl+,)"
					onclick={() => {
						paletteOpen = false;
						session.openPanel("settings");
					}}
				>Settings</button>
				{#if session.activeThreadId !== null && (changedFiles.length > 0 || filesDrawerOpen)}
					<button
						bind:this={filesTrigger}
						type="button"
						class="quiet files-trigger"
						aria-expanded={filesPresented ? "true" : "false"}
						title="Changed files (Ctrl+Shift+D)"
						onclick={toggleFilesDrawer}
					>Files · {changedFiles.length}</button>
				{/if}
			{/snippet}
			{#if !narrowViewport.current}{@render actions()}{/if}
			<button class="quiet more-trigger" type="button" bind:this={moreTrigger} popovertarget="thread-actions">More</button>
			<div id="thread-actions" popover="auto">
				{#if narrowViewport.current}
					{#if session.notices.length > 0 || session.waitingElsewhere.count > 0}
						{@render noticeStack(true)}
					{/if}
					{@render actions()}
					{@render focusComfort()}
					{@render parentNavigation()}
					{@render agents()}
					{#if shortViewport.current}
						<StatusBand {...band} />
					{/if}
				{:else}
					{#if session.activeThreadId !== null}
						<button
							type="button"
							class="quiet"
							popovertarget="thread-actions"
							popovertargetaction="hide"
							onclick={() => {
								moreTrigger?.focus({ preventScroll: true });
								transcriptView?.openSearch();
							}}
						>Search transcript</button>
					{/if}
					<button
						type="button"
						class="quiet"
						aria-haspopup="dialog"
						popovertarget="thread-actions"
						popovertargetaction="hide"
						onclick={() => session.openPanel("keys")}
					>Keyboard shortcuts</button>
				{/if}
			</div>
		</header>

		{#if fileReturn}<button type="button" class="quiet" onclick={backToFiles}>Back to changed files</button>{/if}
		{#if !narrowViewport.current}{@render parentNavigation()}{/if}
		{#if !narrowViewport.current}{@render focusComfort()}{/if}

		<div class="workspace-body" class:files-open={filesPresented}>
			<Transcript
				bind:this={transcriptView}
				onQuote={(text) => session.insertIntoComposer(text)}
				threadId={session.activeThreadId}
				items={session.transcript.items}
				turnStatus={session.transcript.turnStatus}
				error={session.transcript.error}
				plan={session.transcript.plan}
				turnReview={session.transcript.turnReview}
				connected={session.connection === "connected"}
				childThreadIds={session.transcript.childThreadIds}
				threads={session.threads}
				userAgent={session.userAgent}
				starting={session.startingThread}
				onOpenThread={(threadId) => void session.selectThread(threadId)}
				onStart={() => void session.createThread()}
				loading={session.loadingTranscript}
				awaitingApproval={session.awaitingApproval}
				replyPending={session.replyPending}
				questionFacts={session.questionFacts}
				verbosity={session.verbosity}
				readOutput={(itemId, offset) => session.readItemOutput(itemId, offset)}
				onFork={(turnId) => session.openPanel("fork", turnId)}
				onRewind={(turnId) => session.openPanel("rewind", turnId)}
				retryRemainingMs={session.retryRemainingMs}
				reviewNote={session.reviewNote}
				onAnnounce={(text) => (announcement = text)}
				panelOpen={session.panel !== null || paletteOpen}
				onInspectFlow={(symbol, path) => session.openFlow(symbol, path)}
				onInspectBlame={(path) => session.openBlame(path)}
				documentFor={(threadId, itemId) => session.documentFor(threadId, itemId)}
				onReadFigure={(params) => session.readFigure(params)}
				onCopySpanSource={(threadId, itemId, span) =>
					session.copyDocumentSource(threadId, itemId, span)}
			/>
			<ChangedFilesDrawer
				open={filesDrawerOpen}
				threadId={session.activeThreadId}
				files={changedFiles}
				onClose={closeFileSurface}
				trigger={() => filesTrigger}
				onOpenSource={openFileSource}
				onInspectFlow={(symbol, path) => session.openFlow(symbol, path)}
				onInspectBlame={(path) => session.openBlame(path)}
			/>
		</div>

		{#snippet noticeStack(inMore: boolean)}
			<NoticeStack
				notices={session.notices}
				waiting={session.waitingElsewhere}
				onDismiss={(id) => void dismissNotice(id)}
				onOpenWaiting={(threadId) => void session.selectThread(threadId)}
				{announcement}
				{inMore}
			/>
		{/snippet}

		<div class="dock" class:deciding={session.currentRequest !== null} bind:clientHeight={dockHeight}>
			{@render noticeStack(false)}

			{#each openRequests as pending (pending.id)}
				{#if pending !== session.currentRequest && isQuestionRequest(pending) && pending.expiresAt !== undefined}
					<div class="queued-question">Question waiting · <QuestionTime request={pending} /></div>
				{/if}
			{/each}
			{#if reviewRequest === null && !dockDeferred && session.currentRequest !== null && isQuestionRequest(session.currentRequest)}
				{#key session.currentRequest.id}
					<QuestionCard
						request={session.currentRequest}
						{basicAnswers}
						draft={session.questionDrafts.get(session.currentRequest.id)}
						{holdFocus}
						position={shownPosition}
						total={openRequests.length}
						subagent={subagentTitle}
						submission={session.questionSubmissions.get(session.currentRequest.id) ?? null}
						onSubmit={(request, selections) => session.answerQuestion(request, selections)}
						onDismiss={(request) => session.cancelQuestion(request)}
						onAnnounce={(text) => (announcement = text)}
					/>
				{/key}
			{:else if reviewRequest !== session.currentRequest && !dockDeferred && session.currentRequest !== null && !isQuestionRequest(session.currentRequest)}
				<ApprovalCard
					parentRestoresFocus
					{holdFocus}
					request={session.currentRequest}
					changes={session.approvalChanges}
					position={shownPosition}
					total={openRequests.length}
					subagent={subagentTitle}
					sourceTitle={subagentTitle ?? (activeThread?.id === session.currentRequest.threadId ? threadTitle(activeThread) : session.currentRequest.threadId)}
					onDecision={(request, decision) => session.respondApproval(request, decision)}
				/>
			{/if}

			{#if !narrowViewport.current}{@render agents()}{/if}

			<Composer
				effortPick={session.effortPick}
				threadOpen={session.activeThreadId !== null}
				deciding={session.currentRequest !== null}
				panelOpen={session.panel !== null || paletteOpen}
				disabled={session.connection !== "connected" || session.activeThreadId === null || session.loadingTranscript}
				running={session.running}
				followups={session.queuedFollowups}
				history={session.history}
				onEditFollowup={(index) => session.editFollowup(index)}
				onRemoveFollowup={(index) => session.removeFollowup(index)}
				onSteerFollowup={(index) => void session.steerFollowup(index)}
				onSendNextHeld={() => session.sendNextHeld()}
				onMatch={(text) => session.matchKeywords(text)}
				fileSearchRoot={session.fileSearchRoot}
				onFileSearch={(query) => session.searchFiles(query)}
				onSymbolSearch={(query) => session.searchSymbols(query).catch(() => [])}
				onSend={(text, attachments) => void session.sendMessage(text, attachments)}
				onSteer={(text, attachments) => void session.steerMessage(text, attachments)}
				onFollowup={(text) => session.queueFollowup(text)}
				onInterrupt={() => void session.interruptTurn()}
				retrying={session.retryRemainingMs !== null}
				acceptsImages={session.modelAcceptsImages}
				recoveredDraft={session.recoveredDraft(session.activeThreadId)}
				onConsumeRecoveredDraft={(threadId, id) => session.consumeRecoveredDraft(threadId, id)}
				onOpenPanel={(kind) => session.openPanel(kind)}
				onBusyCommand={(name) => session.refuseCommandWhileRunning(name)}
				onExit={exit}
				onRunRecipe={(target, prompt) => session.runRecipe(target, prompt)}
				cwd={activeThread?.cwd ?? ""}
				onShell={(command) => session.runShell(command)}
				onLocalShell={(command) => session.runLocalShell(command)}
				onCycleMode={() => void session.cycleComposerMode()}
				draftKey={session.activeThreadId}
				insertion={session.composerInsertion}
				onMentionRoles={() => session.listPresets()}
				status={session.status}
				models={session.models}
				selectedModel={session.selectedModel}
				connected={session.connection === "connected"}
				onPickEffort={(effort) =>
					void session.saveModel(session.selectedModel || session.status.model, effort)
				}
				onPickApproval={(value) =>
					void session.saveSettings([{ keyPath: "approval", value }])
				}
				onPickSandbox={(value) => session.setThreadSandboxMode(value)}
				requestedSandboxMode={session.requestedSandboxMode}
				sandboxCapabilities={session.sandboxCapabilities}
			/>
		</div>
	</main>

	<CommandPalette
		open={paletteOpen}
		connected={session.connection === "connected"}
		activeThreadId={session.activeThreadId}
		running={session.running}
		threads={session.threads}
		identities={projection.rows}
		onClose={() => (paletteOpen = false)}
		onAction={runPaletteAction}
		onSelectThread={selectSidebarThread}
	/>
	<KeyListPanel open={session.panel === "keys"} onClose={() => session.closePanel()} />
	<LoginPanel {session} open={session.panel === "login"} onClose={() => session.closePanel()} />
	<ModelPanel {session} open={session.panel === "model"} onClose={() => session.closePanel()} />
	<SandboxPanel {session} open={session.panel === "sandbox"} onClose={() => session.closePanel()} />
	<SettingsPanel
		{session}
		open={session.panel === "settings"}
		onClose={() => session.closePanel()}
	/>
	<ThreadPanels {session} />
</div>

{/if}
<style>
	.shell {
		display: grid;
		grid-template-columns: 16rem minmax(0, 1fr);
		height: var(--vvh, 100dvh);
		min-height: 0;
		overflow-x: clip;
	}

	.shell.sidebar-collapsed {
		grid-template-columns: minmax(0, 1fr);
	}

	.shell.sidebar-collapsed :global(.sidebar) {
		display: none;
	}

	.drawer-scrim {
		display: none;
	}

	.sidebar-toggle,
	.palette-trigger,
	.settings-trigger,
	.files-trigger,
	.more-trigger {
		flex: none;
	}

	.workspace {
		display: flex;
		min-width: 0;
		min-height: 0;
		flex-direction: column;
		outline: none;
	}

	.workspace-body {
		position: relative;
		display: grid;
		flex: 1 1 0;
		min-width: 0;
		min-height: 0;
		grid-template-columns: minmax(0, 1fr);
	}

	.workspace-body.files-open {
		grid-template-columns: minmax(0, 1fr) minmax(20rem, 32rem);
	}

	@media (max-width: 70rem) {
		.workspace-body.files-open {
			grid-template-columns: minmax(0, 1fr);
		}
	}

	.thread-head {
		position: sticky;
		inset-block-start: 0;
		z-index: 4;
		display: flex;
		flex: none;
		min-width: 0;
		max-width: 100%;
		align-items: center;
		flex-wrap: nowrap;
		gap: var(--space-1);
		border-block-end: var(--border-width) solid var(--line);
		padding: calc(var(--space-1) + env(safe-area-inset-top, 0px))
			calc(var(--space-3) + env(safe-area-inset-right, 0px))
			var(--space-1)
			calc(var(--space-3) + env(safe-area-inset-left, 0px));
	}

	.thread-title {
		display: flex;
		flex: 1 1 0;
		min-width: 0;
		margin-inline-start: max(0px, (100% - 70rem) / 2);
		flex-direction: row;
		align-items: center;
		gap: var(--space-2);
	}

	.review {
		inline-size: min(48rem, 100%);
		block-size: min(44rem, var(--vvh, 100dvh));
		max-inline-size: 100%;
		max-block-size: var(--vvh, 100dvh);
		padding: 0;
		background: var(--surface);
		color: inherit;
	}

	.parent-bar {
		display: flex;
		flex: none;
		align-items: center;
		min-width: 0;
		min-height: var(--control-height);
		border-block-end: var(--border-width) solid var(--line);
		background: var(--surface);
		padding: 0 calc(var(--space-5) + env(safe-area-inset-right, 0px)) 0
			calc(var(--space-5) + env(safe-area-inset-left, 0px));
	}

	.parent-back {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		min-width: var(--control-height);
		max-width: 100%;
		min-height: var(--control-height);
		padding: 0 var(--space-2);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.parent-back:dir(rtl) > [aria-hidden="true"] {
		scale: -1 1;
	}

	.parent-back-label {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	@media (pointer: coarse) {
		.parent-bar {
			min-height: var(--control-height-coarse);
		}

		.parent-back {
			min-width: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}
	}

	.dock {
		display: flex;
		max-height: var(--vvh, 100dvh);
		min-width: 0;
		flex-direction: column;
		padding-left: env(safe-area-inset-left, 0px);
		padding-right: env(safe-area-inset-right, 0px);
		padding-block-end: env(safe-area-inset-bottom, 0px);
	}

	.queued-question {
		margin: var(--space-1) var(--space-4) 0;
		font-size: var(--size-small);
		color: var(--dim);
	}

	.dock.deciding {
		flex: 0 1 auto;
		max-height: calc(var(--vvh, 100dvh) - var(--thread-header-height, 6rem));
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.dock :global(.request-card) {
		flex: 0 1 auto;
		width: min(calc(100% - 2 * var(--space-6)), calc(56rem - 2 * var(--space-6)));
		margin-inline: auto;
	}

	:global(form.model fieldset) {
		min-inline-size: 0;
		overflow-wrap: anywhere;
	}

	@media (max-width: 40rem) {
		.dock :global(.request-card) {
			width: calc(100% - 2 * var(--space-4));
		}
	}

	@media (max-width: 52rem) {
		:global(html) {
			scroll-padding-block-start: var(--thread-header-height, 0px);
		}

		.shell :global(#transcript :focus-visible) {
			scroll-margin-block-end: calc(var(--dock-height) + var(--vv-offset, 0px));
		}

		.shell {
			grid-template-columns: minmax(0, 1fr);
			grid-template-rows: minmax(0, 1fr);
			height: auto;
			min-height: var(--vvh, 100dvh);
			padding-block-end: calc(var(--dock-height) + var(--vv-offset, 0px));
			overflow-x: clip;
		}

		.workspace-body {
			flex: 1 1 auto;
		}

		.shell.sidebar-collapsed :global(.sidebar) {
			display: flex;
		}

		.shell :global(.sidebar) {
			position: fixed;
			inset-block: 0;
			inset-inline-start: 0;
			z-index: 20;
			width: min(20rem, calc(100% - var(--space-8)));
			max-width: 100%;
			height: var(--vvh, 100dvh);
			transform: translateX(-100%);
			visibility: hidden;
			pointer-events: none;
		}

		:global(html[dir="rtl"]) .shell:not(.drawer-open) :global(.sidebar) {
			transform: translateX(100%);
		}

		.shell.drawer-open :global(.sidebar) {
			transform: translateX(0);
			visibility: visible;
			pointer-events: auto;
		}

		.drawer-scrim {
			display: block;
			position: fixed;
			inset: 0;
			z-index: 19;
			background: color-mix(
				in srgb,
				var(--canvas) calc(var(--scrim-opacity) * 100%),
				transparent
			);
		}

		@media (prefers-reduced-motion: no-preference) {
			.shell :global(.sidebar) {
				transition-property: transform, visibility;
				transition-duration: var(--motion-quick);
				transition-timing-function: var(--ease-out-curve);
			}

			.shell.drawer-open :global(.sidebar) {
				transition-property: transform;
				transition-duration: var(--motion-enter);
			}
		}

		@media (prefers-reduced-motion: reduce) {
			.shell :global(.sidebar) {
				transform: none;
				opacity: 0;
				transition-property: opacity, visibility;
				transition-duration: var(--motion-fade);
				transition-timing-function: var(--ease);
			}

			.shell.drawer-open :global(.sidebar) {
				opacity: 1;
				transition-property: opacity;
			}
		}

		@media (prefers-reduced-transparency: reduce),
			(prefers-contrast: more),
			(forced-colors: active) {
			.drawer-scrim {
				background: var(--canvas);
			}
		}

		.dock {
			position: fixed;
			inset-inline: 0;
			inset-block-end: var(--vv-offset, 0px);
			z-index: 4;
			max-height: calc(var(--vvh, 100dvh) - 6rem);
			overflow-y: auto;
			background-color: color-mix(
				in srgb,
				var(--surface) calc(var(--chrome-opacity) * 100%),
				transparent
			);
			-webkit-backdrop-filter: blur(var(--chrome-blur));
			backdrop-filter: blur(var(--chrome-blur));
			border-block-start: var(--border-width) solid var(--line);
		}

		@media (max-height: 28rem) {
			.dock.deciding {
				max-height: var(--vvh, 100dvh);
			}
		}
	}

	@media (prefers-reduced-transparency: reduce),
		(prefers-contrast: more),
		(forced-colors: active) {
		.thread-head,
		.dock {
			background-color: var(--surface);
			-webkit-backdrop-filter: none;
			backdrop-filter: none;
		}
	}

	#thread-actions {
		margin: 0;
		inset: auto;
		inset-block-start: var(--thread-header-height, var(--control-height-coarse));
		inset-inline-end: var(--space-2);
		max-width: calc(100% - var(--space-4));
		max-height: calc(var(--vvh, 100dvh) - var(--thread-header-height, 0px) - env(safe-area-inset-bottom, 0px));
		overflow-y: auto;
		padding: var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: inherit;
	}

	#thread-actions:popover-open {
		display: grid;
		gap: var(--space-1);
	}

	@media (max-width: 52rem) {
		.thread-head {
			gap: 0 var(--space-1);
			padding: env(safe-area-inset-top, 0px)
				calc(var(--space-2) + env(safe-area-inset-right, 0px))
				0 calc(var(--space-2) + env(safe-area-inset-left, 0px));
		}
	}

	@media (max-width: 40rem) {
		.thread-head {
			flex-wrap: wrap;
		}
	}

	@media (max-width: 28rem) {
		.thread-head {
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			border-block-end: 0;
			box-shadow: inset 0 calc(-1 * var(--border-width)) var(--line);
		}

		.thread-title {
			grid-row: 1 / span 2;
		}

		.sidebar-toggle {
			flex-direction: column;
			gap: 0;
		}
	}
</style>
