<script lang="ts">
import type { Attachments } from "#lib/attachments.ts";
import type { PanelKind } from "#lib/commands.ts";
import Composer from "#lib/components/Composer.svelte";
import type { ModelOption, SandboxMode, StatusInfo } from "#lib/types.ts";

const models: readonly ModelOption[] = [
	{
		id: "local/qwen-test",
		label: "local/qwen-test",
		description: "Fixture model",
		hidden: false,
		efforts: ["low", "medium", "high"],
		defaultEffort: "medium",
		presets: [],
		inputModalities: ["text"],
	},
];

let running = $state(false);
let fixtureDisabled = $state(false);
let followups = $state<readonly string[]>([]);
let history = $state<readonly string[]>(["previous fixture prompt"]);
let status = $state<StatusInfo>({
	model: "local/qwen-test",
	approval: "ask",
	sandbox: "workspace-write",
	effort: "medium",
});
let events = $state<readonly string[]>([]);

function logEvent(entry: string): void {
	events = [...events.slice(-19), entry];
}

function recordSend(text: string, attachments: Attachments): void {
	logEvent(
		`send:${text}:${attachments.images.length}:${attachments.texts.length}`,
	);
	if (text !== "") history = [...history, text];
}

function recordSteer(text: string, attachments: Attachments): void {
	logEvent(
		`steer:${text}:${attachments.images.length}:${attachments.texts.length}`,
	);
}

function queueFollowup(text: string): boolean {
	logEvent(`queue:${text}`);
	followups = [...followups, text];
	return true;
}

function removeFollowupAt(index: number): string | undefined {
	const text = followups[index];
	if (text === undefined) return undefined;
	followups = followups.filter((_, position) => position !== index);
	return text;
}

function editFollowup(index: number): string | undefined {
	const text = removeFollowupAt(index);
	if (text !== undefined) logEvent(`edit:${text}`);
	return text;
}

function removeFollowup(index: number): void {
	const text = removeFollowupAt(index);
	if (text !== undefined) logEvent(`remove:${text}`);
}

function steerFollowup(index: number): void {
	const text = removeFollowupAt(index);
	if (text !== undefined) logEvent(`steer-now:${text}`);
}
</script>

<main class="fixture">
	<div class="controls">
		<button
			type="button"
			data-fixture-running
			aria-pressed={running}
			onclick={() => {
				running = !running;
				logEvent(`fixture-running:${running}`);
			}}
		>
			Running {running ? "on" : "off"}
		</button>
		<button
			type="button"
			data-fixture-disabled
			aria-pressed={fixtureDisabled}
			onclick={() => {
				fixtureDisabled = !fixtureDisabled;
				logEvent(`fixture-disabled:${fixtureDisabled}`);
			}}
		>
			Disabled {fixtureDisabled ? "on" : "off"}
		</button>
		<textarea
			class="paste-source"
			data-paste-source
			aria-label="Paste source text"
			rows={10}
			readonly
		>{"one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten"}</textarea>
		<ol class="event-log" data-event-log aria-label="Fixture events">
			{#each events as entry, index (index)}
				<li>{entry}</li>
			{/each}
		</ol>
	</div>
	<div class="spacer">
		<p>Fixture transcript spacer</p>
	</div>
	<div class="dock" data-dock>
		<Composer
			disabled={fixtureDisabled}
			{running}
			{followups}
			{history}
			onEditFollowup={editFollowup}
			onRemoveFollowup={removeFollowup}
			onSteerFollowup={steerFollowup}
			fileSearchRoot="/work"
			onSend={recordSend}
			onSteer={recordSteer}
			onFollowup={queueFollowup}
			onInterrupt={() => logEvent("interrupt")}
			threadOpen
			connected={!fixtureDisabled}
			onOpenPanel={(kind: PanelKind) => logEvent(`panel:${kind}`)}
			onCycleMode={() => logEvent("cycle-mode")}
			draftKey="composer-fixture-thread"
			cwd="fixture-workspace"
			{status}
			{models}
			selectedModel="local/qwen-test"
			onPickEffort={(effort) => {
				status = { ...status, effort };
				logEvent(`pick-effort:${effort}`);
			}}
			onPickApproval={(value) => {
				status = { ...status, approval: value };
				logEvent(`pick-approval:${value}`);
			}}
			onPickSandbox={(value: SandboxMode) => {
				status = { ...status, sandbox: value };
				logEvent(`pick-sandbox:${value}`);
			}}
		/>
	</div>
</main>

<style>
	.fixture {
		display: flex;
		flex-direction: column;
		height: 100dvh; min-height: 0; overflow: hidden;
		background: var(--canvas);
		color: var(--text);
	}

	.controls {
		display: flex;
		flex: 0 1 auto;
		min-height: 0;
		overflow-y: auto;
		flex-wrap: wrap;
		align-items: flex-start;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border-block-end: var(--border-width) solid var(--line);
		background: var(--surface);
	}

	.controls button {
		font-size: var(--size-caption);
	}

	.paste-source {
		flex-basis: 100%;
		min-width: 0;
	}

	.event-log {
		flex-basis: 100%;
		max-height: calc(var(--space-8) * 2);
		margin: 0;
		padding-inline-start: var(--space-6);
		overflow: auto;
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.spacer {
		flex: 1 1 auto;
		min-height: 0;
		overflow-y: auto;
		padding: var(--space-4);
	}

	.spacer p {
		margin: 0;
		color: var(--dim);
	}

	.dock {
		display: flex;
		flex-direction: column;
		flex: none;
		min-width: 0;
		background: var(--surface);
	}
</style>
