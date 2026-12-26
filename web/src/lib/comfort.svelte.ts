import { prefersReducedMotion } from "svelte/motion";

export type ReadingScale = "compact" | "standard" | "large";

export interface MicroStep {
	readonly id: string;
	readonly title: string;
	readonly done: boolean;
}

export interface ParkedThought {
	readonly id: string;
	readonly text: string;
	readonly capturedAt: string;
}

export interface BodyDoubleSession {
	readonly goal: string;
	readonly startedLabel: string;
	readonly durationMinutes: number;
}

const STORAGE_KEY = "dalgona.neuroComfort.v1";

interface PersistedComfort {
	readonly highContrast?: boolean;
	readonly spacious?: boolean;
	readonly quietFocus?: boolean;
	readonly forceReducedMotion?: boolean;
	readonly readingScale?: ReadingScale;
	readonly steps?: readonly MicroStep[];
	readonly parked?: readonly ParkedThought[];
	readonly bodyDouble?: BodyDoubleSession | null;
}

function readPersisted(): PersistedComfort {
	if (typeof localStorage === "undefined") return {};
	try {
		const raw = localStorage.getItem(STORAGE_KEY);
		if (!raw) return {};
		const parsed: unknown = JSON.parse(raw);
		if (typeof parsed !== "object" || parsed === null) return {};
		return parsed as PersistedComfort;
	} catch {
		return {};
	}
}

export class NeuroComfortState {
	highContrast: boolean = $state(false);
	spacious: boolean = $state(false);
	quietFocus: boolean = $state(false);
	forceReducedMotion: boolean = $state(false);
	readingScale: ReadingScale = $state<ReadingScale>("standard");
	dockOpen: boolean = $state(false);
	steps: MicroStep[] = $state<MicroStep[]>([]);
	parked: ParkedThought[] = $state<ParkedThought[]>([]);
	bodyDouble: BodyDoubleSession | null = $state<BodyDoubleSession | null>(null);

	readonly reducedMotion: boolean = $derived(
		this.forceReducedMotion || prefersReducedMotion.current,
	);

	readonly activeStep: MicroStep | null = $derived.by(
		(): MicroStep | null => this.steps.find((item) => !item.done) ?? null,
	);

	readonly completedSteps: number = $derived.by(
		(): number => this.steps.filter((item) => item.done).length,
	);

	constructor() {
		const saved = readPersisted();
		this.highContrast = saved.highContrast === true;
		this.spacious = saved.spacious === true;
		this.quietFocus = saved.quietFocus === true;
		this.forceReducedMotion = saved.forceReducedMotion === true;
		if (
			saved.readingScale === "compact" ||
			saved.readingScale === "standard" ||
			saved.readingScale === "large"
		) {
			this.readingScale = saved.readingScale;
		}
		if (Array.isArray(saved.steps)) {
			this.steps = saved.steps.filter(isValidStep).slice(0, 32);
		}
		if (Array.isArray(saved.parked)) {
			this.parked = saved.parked.filter(isValidThought).slice(0, 48);
		}
		if (isValidBodyDouble(saved.bodyDouble)) {
			this.bodyDouble = saved.bodyDouble;
		}
		this.syncRootAttributes();
	}

	private persist(): void {
		this.syncRootAttributes();
		if (typeof localStorage === "undefined") return;
		try {
			const payload: PersistedComfort = {
				highContrast: this.highContrast,
				spacious: this.spacious,
				quietFocus: this.quietFocus,
				forceReducedMotion: this.forceReducedMotion,
				readingScale: this.readingScale,
				steps: this.steps,
				parked: this.parked,
				bodyDouble: this.bodyDouble,
			};
			localStorage.setItem(STORAGE_KEY, JSON.stringify(payload));
		} catch {
			return;
		}
	}

	syncRootAttributes(): void {
		if (typeof document === "undefined") return;
		const root = document.documentElement;
		toggleAttr(root, "data-high-contrast", this.highContrast);
		toggleAttr(root, "data-spacious", this.spacious);
		toggleAttr(root, "data-quiet-focus", this.quietFocus);
		toggleAttr(root, "data-reduced-motion", this.reducedMotion);
		root.setAttribute("data-reading-scale", this.readingScale);
	}

	setHighContrast(enabled: boolean): void {
		this.highContrast = enabled;
		this.persist();
	}

	setSpacious(enabled: boolean): void {
		this.spacious = enabled;
		this.persist();
	}

	setQuietFocus(enabled: boolean): void {
		this.quietFocus = enabled;
		this.persist();
	}

	setForceReducedMotion(enabled: boolean): void {
		this.forceReducedMotion = enabled;
		this.persist();
	}

	setReadingScale(scale: ReadingScale): void {
		this.readingScale = scale;
		this.persist();
	}

	toggleDock(): void {
		this.dockOpen = !this.dockOpen;
	}

	addStep(rawTitle: string): void {
		const title = rawTitle.trim();
		if (!title) return;
		this.steps = [
			...this.steps,
			{ id: nextLocalId("step"), title, done: false },
		];
		this.persist();
	}

	decomposeGoal(rawGoal: string): void {
		const lines = rawGoal
			.split(/\r?\n|[,;]+|\bthen\b/i)
			.map((part) => part.trim())
			.filter((part) => part.length > 0);
		if (lines.length === 0) return;
		const additions = lines.slice(0, 8).map((title) => ({
			id: nextLocalId("step"),
			title,
			done: false,
		}));
		this.steps = [...this.steps, ...additions];
		this.persist();
	}

	toggleStep(id: string): void {
		this.steps = this.steps.map((item) =>
			item.id === id ? { ...item, done: !item.done } : item,
		);
		this.persist();
	}

	clearCompletedSteps(): void {
		this.steps = this.steps.filter((item) => !item.done);
		this.persist();
	}

	parkThought(rawText: string): void {
		const text = rawText.trim();
		if (!text) return;
		const now = new Date();
		const hh = String(now.getHours()).padStart(2, "0");
		const mm = String(now.getMinutes()).padStart(2, "0");
		this.parked = [
			{ id: nextLocalId("park"), text, capturedAt: `${hh}:${mm}` },
			...this.parked,
		].slice(0, 48);
		this.persist();
	}

	removeParked(id: string): void {
		this.parked = this.parked.filter((item) => item.id !== id);
		this.persist();
	}

	startBodyDouble(rawGoal: string, durationMinutes: number = 25): void {
		const goal = rawGoal.trim() || "One calm step at a time";
		const now = new Date();
		const hh = String(now.getHours()).padStart(2, "0");
		const mm = String(now.getMinutes()).padStart(2, "0");
		this.bodyDouble = {
			goal,
			startedLabel: `${hh}:${mm}`,
			durationMinutes: Math.max(5, Math.min(90, durationMinutes)),
		};
		this.persist();
	}

	endBodyDouble(): void {
		this.bodyDouble = null;
		this.persist();
	}
}

function toggleAttr(el: HTMLElement, name: string, active: boolean): void {
	if (active) {
		el.setAttribute(name, "true");
	} else {
		el.removeAttribute(name);
	}
}

let seq = 0;

function nextLocalId(prefix: string): string {
	seq += 1;
	return `${prefix}-${Date.now().toString(36)}-${seq.toString(36)}`;
}

function isValidStep(value: unknown): value is MicroStep {
	if (typeof value !== "object" || value === null) return false;
	const candidate = value as Record<string, unknown>;
	return (
		typeof candidate["id"] === "string" &&
		typeof candidate["title"] === "string" &&
		typeof candidate["done"] === "boolean"
	);
}

function isValidThought(value: unknown): value is ParkedThought {
	if (typeof value !== "object" || value === null) return false;
	const candidate = value as Record<string, unknown>;
	return (
		typeof candidate["id"] === "string" &&
		typeof candidate["text"] === "string" &&
		typeof candidate["capturedAt"] === "string"
	);
}

function isValidBodyDouble(value: unknown): value is BodyDoubleSession {
	if (typeof value !== "object" || value === null) return false;
	const candidate = value as Record<string, unknown>;
	return (
		typeof candidate["goal"] === "string" &&
		typeof candidate["startedLabel"] === "string" &&
		typeof candidate["durationMinutes"] === "number"
	);
}
