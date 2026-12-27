<script lang="ts">
import type { NeuroComfortState, ReadingScale } from "#lib/comfort.svelte.ts";

interface Props {
	readonly comfort: NeuroComfortState;
	readonly onPromoteThought?: (text: string) => void;
}

let { comfort, onPromoteThought }: Props = $props();
let stepDraft = $state("");
let thoughtDraft = $state("");
let anchorGoal = $state("");
let anchorMinutes = $state(25);

const scales: readonly {
	readonly id: ReadingScale;
	readonly label: string;
}[] = [
	{ id: "compact", label: "Compact" },
	{ id: "standard", label: "Standard" },
	{ id: "large", label: "Large" },
];

function submitSteps(): void {
	if (!stepDraft.trim()) return;
	comfort.decomposeGoal(stepDraft);
	stepDraft = "";
}

function submitThought(): void {
	if (!thoughtDraft.trim()) return;
	comfort.parkThought(thoughtDraft);
	thoughtDraft = "";
}

function beginAnchor(): void {
	const fallback = comfort.activeStep?.title ?? "";
	comfort.startBodyDouble(anchorGoal.trim() || fallback, anchorMinutes);
	anchorGoal = "";
}
</script>

<section class="focus-dock" aria-label="Focus and sensory comfort">
	<div class="focus-strip">
		<button
			type="button"
			class="quiet"
			aria-expanded={comfort.dockOpen}
			onclick={() => comfort.toggleDock()}
		>
			{comfort.dockOpen ? "Hide focus & comfort" : "Focus & comfort"}
		</button>
		{#if comfort.activeStep}
			<span class="focus-pill">Next: {comfort.activeStep.title}</span>
		{:else if comfort.bodyDouble}
			<span class="focus-pill">Body-double: {comfort.bodyDouble.goal}</span>
		{/if}
		<div class="quick-pills" role="group" aria-label="Sensory quick toggles">
			<button
				type="button"
				class="quiet"
				aria-pressed={comfort.quietFocus}
				onclick={() => comfort.setQuietFocus(!comfort.quietFocus)}
			>
				Quiet focus
			</button>
			<button
				type="button"
				class="quiet"
				aria-pressed={comfort.highContrast}
				onclick={() => comfort.setHighContrast(!comfort.highContrast)}
			>
				High contrast
			</button>
			<button
				type="button"
				class="quiet"
				aria-pressed={comfort.spacious}
				onclick={() => comfort.setSpacious(!comfort.spacious)}
			>
				Spacious
			</button>
		</div>
	</div>

	{#if comfort.dockOpen}
		<div class="focus-grid">
			<div class="focus-card">
				<h3>Micro-steps</h3>
				{#if comfort.activeStep}
					<div class="current-step">
						<span class="eyebrow">Right now</span>
						<strong>{comfort.activeStep.title}</strong>
						<button
							type="button"
							class="point"
							onclick={() =>
								comfort.activeStep &&
								comfort.toggleStep(comfort.activeStep.id)}
						>
							Complete step
						</button>
					</div>
				{/if}
				<form
					class="inline-form"
					onsubmit={(event: SubmitEvent) => {
						event.preventDefault();
						submitSteps();
					}}
				>
					<input
						type="text"
						bind:value={stepDraft}
						placeholder="Add a micro-step or comma-separated sequence"
						aria-label="Micro-step input"
					/>
					<button type="submit" class="quiet">Add</button>
				</form>
				{#if comfort.steps.length > 0}
					<ul class="item-list">
						{#each comfort.steps as item (item.id)}
							<li>
								<label class="step-row">
									<input
										type="checkbox"
										checked={item.done}
										onchange={() => comfort.toggleStep(item.id)}
									/>
									<span class:done={item.done}>{item.title}</span>
								</label>
							</li>
						{/each}
					</ul>
					{#if comfort.completedSteps > 0}
						<button
							type="button"
							class="quiet"
							onclick={() => comfort.clearCompletedSteps()}
						>
							Clear completed ({comfort.completedSteps})
						</button>
					{/if}
				{/if}
			</div>

			<div class="focus-card">
				<h3>Calm body-doubling</h3>
				{#if comfort.bodyDouble}
					<p class="anchor-active">
						<strong>{comfort.bodyDouble.goal}</strong>
						<span>Started {comfort.bodyDouble.startedLabel} · {comfort.bodyDouble.durationMinutes} min block (no ticking clock)</span>
					</p>
					<button
						type="button"
						class="quiet"
						onclick={() => comfort.endBodyDouble()}
					>
						Complete block
					</button>
				{:else}
					<p class="muted">Steady non-ticking anchor so you can work beside the assistant without countdown pressure.</p>
					<div class="inline-form">
						<input
							type="text"
							bind:value={anchorGoal}
							placeholder={comfort.activeStep?.title ?? "Intent for this block"}
							aria-label="Body-doubling intent"
						/>
						<select bind:value={anchorMinutes} aria-label="Focus block minutes">
							<option value={15}>15m</option>
							<option value={25}>25m</option>
							<option value={45}>45m</option>
						</select>
						<button type="button" class="point" onclick={beginAnchor}>
							Start
						</button>
					</div>
				{/if}

				<div class="sensory-controls">
					<span class="eyebrow">Reading scale &amp; motion</span>
					<div class="scale-row">
						{#each scales as s (s.id)}
							<button
								type="button"
								class="quiet"
								aria-pressed={comfort.readingScale === s.id}
								onclick={() => comfort.setReadingScale(s.id)}
							>
								{s.label}
							</button>
						{/each}
						<button
							type="button"
							class="quiet"
							aria-pressed={comfort.forceReducedMotion}
							onclick={() =>
								comfort.setForceReducedMotion(!comfort.forceReducedMotion)}
						>
							Still motion
						</button>
					</div>
				</div>
			</div>

			<div class="focus-card">
				<h3>Thought parking lot</h3>
				<form
					class="inline-form"
					onsubmit={(event: SubmitEvent) => {
						event.preventDefault();
						submitThought();
					}}
				>
					<input
						type="text"
						bind:value={thoughtDraft}
						placeholder="Park a side thought so you stay in flow"
						aria-label="Park a thought"
					/>
					<button type="submit" class="quiet">Park</button>
				</form>
				{#if comfort.parked.length > 0}
					<ul class="item-list">
						{#each comfort.parked as note (note.id)}
							<li class="parked-row">
								<span>{note.text} <small>{note.capturedAt}</small></span>
								<span class="parked-actions">
									{#if onPromoteThought}
										<button
											type="button"
											class="quiet"
											onclick={() => {
												onPromoteThought(note.text);
												comfort.removeParked(note.id);
											}}
										>
											To composer
										</button>
									{/if}
									<button
										type="button"
										class="quiet"
										onclick={() => comfort.removeParked(note.id)}
									>
										Dismiss
									</button>
								</span>
							</li>
						{/each}
					</ul>
				{/if}
			</div>
		</div>
	{/if}
</section>

<style>
	.focus-dock {
		border-bottom: var(--border-width) solid var(--line);
		background: var(--surface);
		padding: var(--space-2) var(--space-4);
	}

	.focus-strip {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.focus-pill {
		padding: var(--space-1) var(--space-2);
		border-radius: var(--radius-tag);
		background: var(--tone);
		color: var(--dim);
		max-width: 28ch;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.quick-pills,
	.scale-row {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.focus-dock button[aria-pressed="true"] {
		border-color: var(--strong);
		background: var(--tone);
		color: var(--text);
	}

	.focus-grid {
		margin-top: var(--space-3);
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
		gap: var(--space-3);
	}

	.focus-card {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		background: var(--canvas);
		display: grid;
		gap: var(--space-2);
		align-content: start;
	}

	.focus-card h3 {
		margin: 0;
		font-size: var(--size-label);
	}

	.current-step,
	.anchor-active {
		margin: 0;
		padding: var(--space-2);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-tag);
		background: var(--surface);
		display: grid;
		gap: var(--space-1);
	}

	.eyebrow {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.muted {
		margin: 0;
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.inline-form {
		display: flex;
		gap: var(--space-2);
	}

	.inline-form input,
	.inline-form select {
		flex: 1;
		min-width: 0;
		min-height: var(--control-height);
		padding: var(--space-1) var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
	}

	.item-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-1);
		max-height: 160px;
		overflow-y: auto;
	}

	.step-row {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.done {
		text-decoration: line-through;
		color: var(--dim);
	}

	.parked-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
	}

	.parked-row small {
		color: var(--dim);
	}

	.parked-actions {
		display: inline-flex;
		gap: var(--space-2);
	}

	.sensory-controls {
		margin-top: var(--space-2);
		display: grid;
		gap: var(--space-1);
	}
</style>
