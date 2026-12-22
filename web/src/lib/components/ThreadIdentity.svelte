<script lang="ts">
import type { Snippet } from "svelte";
import EscapedText from "#lib/components/EscapedText.svelte";
import type { StateKey } from "#lib/labels.ts";
import { countLabel } from "#lib/labels.ts";
import { stateWords } from "#lib/language.generated.ts";
import type { ThreadIdentityView } from "#lib/sidebar.ts";

interface Props {
	identity: ThreadIdentityView;
	heading?: Snippet;
	now?: number | null;
}

let { identity, heading, now = null }: Props = $props();

const stateMarks: Readonly<Record<StateKey, string>> = {
	awaitingApproval: "?",
	completed: "+",
	declined: "-",
	disconnected: "!",
	failed: "x",
	idle: ":",
	inProgress: "▪",
	interrupted: "/",
	stopping: "/",
	timedOut: "~",
};

const relativeAge = new Intl.RelativeTimeFormat("en", {
	numeric: "always",
	style: "long",
});
const absoluteTime = new Intl.DateTimeFormat(undefined, {
	dateStyle: "medium",
	timeStyle: "short",
});

let title = $derived(
	identity.title === "" ? "Untitled thread" : identity.title,
);
let waiting = $derived(
	identity.state === "awaitingApproval" ||
		(identity.state === null && identity.reason !== null),
);
let currentState = $derived(identity.state);
let reasonText = $derived(waiting ? identity.reason : null);
let model = $derived(
	identity.model === null || identity.model === "" ? null : identity.model,
);
let age = $derived.by(() => {
	if (identity.updatedAt === null) return null;
	const at = new Date(identity.updatedAt * 1000);
	if (!Number.isFinite(at.getTime())) return null;
	const seconds = Math.max(
		0,
		Math.floor(((now ?? Date.now()) - at.getTime()) / 1000),
	);
	let value: number;
	let unit: Intl.RelativeTimeFormatUnit;
	if (seconds < 60) {
		value = seconds;
		unit = "seconds";
	} else if (seconds < 3600) {
		value = Math.floor(seconds / 60);
		unit = "minutes";
	} else if (seconds < 86400) {
		value = Math.floor(seconds / 3600);
		unit = "hours";
	} else if (seconds < 7 * 86400) {
		value = Math.floor(seconds / 86400);
		unit = "days";
	} else if (seconds < 30 * 86400) {
		value = Math.floor(seconds / (7 * 86400));
		unit = "weeks";
	} else if (seconds < 365 * 86400) {
		value = Math.floor(seconds / (30 * 86400));
		unit = "months";
	} else {
		value = Math.floor(seconds / (365 * 86400));
		unit = "years";
	}
	return {
		iso: at.toISOString(),
		label: relativeAge.format(-value, unit),
		absolute: absoluteTime.format(at),
	};
});
</script>

<span class="identity">
	{#if heading}
		{@render heading()}
	{:else}
		<span class="title-line">
			<strong class="title"><bdi><EscapedText text={title} /></bdi></strong>
			{#if identity.suffix !== ""}
				<span class="collision">
					{#if identity.project !== ""}
						<bdi><EscapedText text={identity.project} /></bdi>
						<span class="sep" aria-hidden="true">·</span>
					{/if}
					<span class="suffix">#<bdi><EscapedText text={identity.suffix} /></bdi></span>
				</span>
			{/if}
		</span>
	{/if}
	<span class="meta">
		{#if waiting}
			<span class="state waiting"><span class="mark" aria-hidden="true">?</span> {stateWords.awaitingApproval}</span>
		{:else if currentState !== null}
			<span
				class="state"
				class:failed={currentState === "failed"}
				class:offline={currentState === "disconnected"}
			><span class="mark" aria-hidden="true">{stateMarks[currentState]}</span> {stateWords[currentState]}</span>
		{:else}
			<span class="state unavailable">State unavailable</span>
		{/if}
		{#if waiting && currentState === null}
			<span class="unavailable">State unavailable</span>
		{/if}
		{#if reasonText !== null}
			<span class="reason"><bdi>{reasonText}</bdi></span>
		{/if}
		{#if identity.bubbled}
			<span class="ancestry">Subagent waiting</span>
		{/if}
		{#if waiting && identity.remaining > 0}
			<span class="remaining">{countLabel(identity.remaining, "more reason", "more reasons")}</span>
		{/if}
		{#if age !== null}
			<time datetime={age.iso} title={age.absolute}>{age.label}</time>
		{:else}
			<span class="unavailable">Age unavailable</span>
		{/if}
		<span class="model">{#if model !== null}<bdi><EscapedText text={model} /></bdi>{:else}Model unavailable{/if}</span>
	</span>
</span>

<style>
	.identity {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-1);
		min-width: 0;
		white-space: normal;
		overflow-wrap: anywhere;
		color: var(--text);
		font-family: var(--face-text);
		font-size: var(--size-small);
		font-weight: var(--weight-text);
		line-height: var(--leading-label);
	}

	.title-line {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 0 var(--space-1);
		min-width: 0;
	}

	.title {
		min-width: 0;
		font-size: var(--size-body);
		font-weight: var(--weight-control);
		overflow-wrap: anywhere;
		white-space: normal;
	}

	bdi {
		min-width: 0;
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.collision {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		column-gap: var(--space-1);
		min-width: 0;
		white-space: normal;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
	}

	.suffix {
		font-family: var(--face-mono);
		font-variant-numeric: tabular-nums;
		min-width: 0;
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.meta {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 0 var(--space-2);
		min-width: 0;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
		line-height: var(--leading-label);
	}

	.state {
		color: var(--dim);
		font-weight: var(--weight-control);
		min-width: 0;
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.state.waiting {
		font-weight: var(--weight-strong);
	}

	.model {
		flex-basis: 100%;
	}

	.state.failed {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.state.offline {
		color: var(--warning-text);
	}

	.reason,
	.ancestry {
		color: var(--dim);
		font-weight: var(--weight-control);
		min-width: 0;
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.unavailable,
	.model {
		color: var(--dim);
		min-width: 0;
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.remaining,
	time {
		font-variant-numeric: tabular-nums;
		min-width: 0;
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.sep {
		color: var(--dim);
	}
</style>
