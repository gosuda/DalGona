<script lang="ts">
import DecisionHost from "#lib/components/DecisionHost.svelte";
import type { Session } from "#lib/session.svelte.ts";
import type { ServerRequest } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly deliverLateFile: () => void;
	readonly deliverLatePatch: () => void;
}

let { session, deliverLateFile, deliverLatePatch }: Props = $props();
let open = $state(false);
let held = $state(true);
let selectedId = $state<string>("req-b-first");
let lastRequest = $state.raw<ServerRequest | null>(null);
let backs = $state(0);
let dispatched = $state<readonly string[]>([]);
let announcements = $state<readonly string[]>([]);
const firstRequestId = "req-b-first";
const lateFileId = "req-c-late-file";

const request = $derived(
	session.requests.find((entry) => entry.id === selectedId) ?? lastRequest,
);
const pending = $derived(
	session.requests.map((entry) => String(entry.id)).join(","),
);

function openB(): void {
	const found = session.requests.find((entry) => entry.id === firstRequestId);
	if (found !== undefined) lastRequest = found;
	selectedId = firstRequestId;
	open = true;
}

function onBack(): void {
	backs += 1;
	open = false;
}

function onDispatched(dispatchedRequest: ServerRequest): void {
	dispatched = [...dispatched, String(dispatchedRequest.id)];
}

function onAnnounce(text: string): void {
	announcements = [...announcements, text];
}

function onFixtureKey(event: KeyboardEvent): void {
	if (
		event.repeat ||
		event.isComposing ||
		event.metaKey ||
		event.ctrlKey ||
		event.altKey
	) {
		return;
	}
	const target = event.target;
	if (
		target instanceof Element &&
		target.closest("input, textarea, select, [contenteditable]") !== null
	) {
		return;
	}
	if (event.key === "h") {
		held = !held;
		return;
	}
	if (event.key === "f" && !open) {
		deliverLateFile();
		const found = session.requests.find((entry) => entry.id === lateFileId);
		if (found === undefined) return;
		lastRequest = found;
		selectedId = lateFileId;
		open = true;
		return;
	}
	if (event.key === "p" && open && selectedId === lateFileId) {
		deliverLatePatch();
	}
}
</script>

<svelte:window onkeydown={onFixtureKey} />

<main
	class="fixture"
	data-held={held}
	data-pending={pending}
	data-backs={backs}
	data-dispatched={dispatched.join(",")}
	data-announcements={announcements.join("|")}
	data-active-thread={session.activeThreadId ?? ""}
>
	<div class="toolbar">
		<button id="open-b" type="button" class="opener" onclick={openB}>
			Open B decision
		</button>
		<label for="prompt">Message</label>
		<textarea id="prompt" rows="2">Fixture draft</textarea>
	</div>
	<div class="host-slot">
		{#if open && request !== null}
			<DecisionHost {session} {request} {onBack} {onDispatched} {onAnnounce} holdFocus={held} />
		{/if}
	</div>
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

	.toolbar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-4);
	}

	.opener {
		min-height: var(--control-height);
		padding: 0 var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
	}

	#prompt {
		flex: 1 1 10rem;
		min-width: 0;
		padding: var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-field);
		background: var(--surface);
		color: var(--text);
	}

	.host-slot {
		flex: 1 1 auto;
		min-height: 0;
		min-width: 0;
	}
</style>
