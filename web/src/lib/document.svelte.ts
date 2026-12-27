import type {
	DocBlock,
	DocFragment,
	DocPatch,
	DocSnapshot,
	DocSourceResult,
	DocSpan,
	DocumentStateView,
	FigureReadParams,
	FigureReadResult,
} from "./types";
import {
	DOCUMENT_SOURCE_CHUNK_LIMIT,
	decodeBase64Strict,
	parseDocumentPatch,
	parseDocumentSnapshot,
} from "./validation";

export {
	DOCUMENT_FRAGMENT_BYTES,
	DOCUMENT_MAX_BLOCK_DEPTH,
	DOCUMENT_MAX_BLOCK_NODES,
	DOCUMENT_MAX_DIAGNOSTICS,
	DOCUMENT_SCHEMA_VERSION,
	DOCUMENT_SOURCE_CHUNK_LIMIT,
	DOCUMENT_TRANSACTION_LIMIT,
	decodeBase64Strict,
	isSafeHttpUrl,
	parseDocumentDecimal,
	parseDocumentFragment,
	parseDocumentPatch,
	parseDocumentSnapshot,
	parseDocumentSnapshotResult,
	parseDocumentSourceResult,
	parseFigureReadResult,
} from "./validation";

export interface MessageKey {
	readonly threadId: string;
	readonly itemId: string;
}

export function messageKeyId(key: MessageKey): string {
	return JSON.stringify([key.threadId, key.itemId]);
}

export type DocumentApplyResult =
	| { readonly applied: true }
	| { readonly applied: false; readonly resync: true; readonly reason: string };

function rejected(reason: string): DocumentApplyResult {
	return { applied: false, resync: true, reason };
}

export function documentBlockText(block: DocBlock): string {
	let text = "";
	for (const run of block.runs ?? []) {
		text += run.text;
	}
	for (const child of block.children ?? []) {
		text += documentBlockText(child);
	}
	return text;
}

export function concatDocumentBytes(parts: readonly Uint8Array[]): Uint8Array {
	let total = 0;
	for (const part of parts) {
		total += part.length;
	}
	const output = new Uint8Array(total);
	let offset = 0;
	for (const part of parts) {
		output.set(part, offset);
		offset += part.length;
	}
	return output;
}

export class DocumentReplica {
	readonly key: MessageKey;
	readonly generation: string;
	private dialectRevision: number | null = null;
	private revisionValue: bigint | null = null;
	private throughValue = 0n;
	private finalValue = false;
	private sealedBlocks: readonly DocBlock[] = [];
	private tailBlocks: readonly DocBlock[] = [];
	private sealedIds: ReadonlySet<string> = new Set();

	constructor(key: MessageKey) {
		this.key = key;
		this.generation = key.itemId;
	}

	get installed(): boolean {
		return this.revisionValue !== null;
	}

	applySnapshot(snapshot: DocSnapshot): DocumentApplyResult {
		if (
			snapshot.threadId !== this.key.threadId ||
			snapshot.itemId !== this.key.itemId
		) {
			return rejected("snapshot key mismatch");
		}
		if (snapshot.generation !== this.generation) {
			return rejected("stale generation");
		}
		if (
			this.dialectRevision !== null &&
			snapshot.dialectRevision !== this.dialectRevision
		) {
			return rejected("stale dialect");
		}
		const snapshotRevision = BigInt(snapshot.revision);
		const snapshotThrough = BigInt(snapshot.through);
		if (
			this.revisionValue !== null &&
			(snapshotRevision < this.revisionValue ||
				snapshotThrough < this.throughValue ||
				(this.finalValue && !snapshot.final))
		) {
			return rejected("stale snapshot");
		}
		const ids = new Set<string>();
		for (const block of [...snapshot.sealed, ...snapshot.tail]) {
			const id = block.id;
			if (id === undefined || ids.has(id)) {
				return rejected("duplicate block id");
			}
			ids.add(id);
		}
		this.dialectRevision = snapshot.dialectRevision;
		this.revisionValue = snapshotRevision;
		this.throughValue = snapshotThrough;
		this.finalValue = snapshot.final;
		this.sealedBlocks = [...snapshot.sealed];
		this.tailBlocks = [...snapshot.tail];
		this.sealedIds = new Set(
			snapshot.sealed.flatMap((block) =>
				block.id === undefined ? [] : [block.id],
			),
		);
		return { applied: true };
	}

	applyPatch(patch: DocPatch): DocumentApplyResult {
		if (
			patch.threadId !== this.key.threadId ||
			patch.itemId !== this.key.itemId
		) {
			return rejected("patch key mismatch");
		}
		if (
			patch.generation !== this.generation ||
			patch.generation !== patch.itemId
		) {
			return rejected("stale generation");
		}
		if (this.revisionValue === null || this.dialectRevision === null) {
			return rejected("no base snapshot");
		}
		if (patch.dialectRevision !== this.dialectRevision) {
			return rejected("stale dialect");
		}
		if (this.finalValue) {
			return rejected("already final");
		}
		if (BigInt(patch.base) !== this.revisionValue) {
			return rejected("base mismatch");
		}
		if (BigInt(patch.revision) !== this.revisionValue + 1n) {
			return rejected("revision gap");
		}
		if (BigInt(patch.through) < this.throughValue) {
			return rejected("through regression");
		}
		if (patch.final && patch.tail.length > 0) {
			return rejected("final patch carries tail");
		}
		const incomingIds = new Set<string>();
		for (const block of patch.sealed) {
			const id = block.id;
			if (id === undefined || this.sealedIds.has(id) || incomingIds.has(id)) {
				return rejected("duplicate seal");
			}
			incomingIds.add(id);
		}
		this.sealedBlocks = [...this.sealedBlocks, ...patch.sealed];
		this.sealedIds = new Set([...this.sealedIds, ...incomingIds]);
		this.tailBlocks = [...patch.tail];
		this.revisionValue = BigInt(patch.revision);
		this.throughValue = BigInt(patch.through);
		this.finalValue = patch.final;
		return { applied: true };
	}

	view(): DocumentStateView | null {
		if (this.revisionValue === null || this.dialectRevision === null) {
			return null;
		}
		return {
			generation: this.generation,
			dialectRevision: this.dialectRevision,
			revision: this.revisionValue.toString(),
			through: this.throughValue.toString(),
			final: this.finalValue,
			sealed: [...this.sealedBlocks],
			tail: [...this.tailBlocks],
		};
	}
}

interface PendingFragment {
	readonly threadId: string;
	readonly itemId: string;
	readonly generation: string;
	readonly dialectRevision: number;
	readonly transaction: string;
	readonly method: DocFragment["method"];
	readonly count: number;
	readonly total: number;
	nextIndex: number;
	bytes: number;
	chunks: Uint8Array[];
}

export type FragmentFeedResult =
	| { readonly kind: "pending" }
	| {
			readonly kind: "complete";
			readonly method: "dalgona/document/patch";
			readonly patch: DocPatch;
	  }
	| {
			readonly kind: "complete";
			readonly method: "dalgona/document/snapshot";
			readonly snapshot: DocSnapshot;
	  }
	| { readonly kind: "resync"; readonly reason: string };

function fragmentResync(reason: string): FragmentFeedResult {
	return { kind: "resync", reason };
}

function fragmentPendingKeyId(fragment: DocFragment): string {
	return JSON.stringify([fragment.threadId, fragment.itemId, fragment.method]);
}

export class FragmentAssembler {
	private readonly pending = new Map<string, PendingFragment>();

	feed(fragment: DocFragment): FragmentFeedResult {
		const keyId = fragmentPendingKeyId(fragment);
		const existing = this.pending.get(keyId);
		if (existing === undefined) {
			if (fragment.index !== 0) {
				return fragmentResync("fragment gap");
			}
			const chunk = decodeBase64Strict(fragment.payload, "document fragment");
			if (chunk.length > fragment.total) {
				return fragmentResync("fragment overflow");
			}
			const pending: PendingFragment = {
				threadId: fragment.threadId,
				itemId: fragment.itemId,
				generation: fragment.generation,
				dialectRevision: fragment.dialectRevision,
				transaction: fragment.transaction,
				method: fragment.method,
				count: fragment.count,
				total: fragment.total,
				nextIndex: 1,
				bytes: chunk.length,
				chunks: [chunk],
			};
			if (fragment.count === 1) {
				return this.finish(keyId, pending);
			}
			this.pending.set(keyId, pending);
			return { kind: "pending" };
		}
		if (
			fragment.transaction !== existing.transaction ||
			fragment.method !== existing.method ||
			fragment.count !== existing.count ||
			fragment.total !== existing.total ||
			fragment.generation !== existing.generation ||
			fragment.dialectRevision !== existing.dialectRevision ||
			fragment.threadId !== existing.threadId ||
			fragment.itemId !== existing.itemId
		) {
			this.pending.delete(keyId);
			return fragmentResync("transaction changed");
		}
		if (fragment.index < existing.nextIndex) {
			this.pending.delete(keyId);
			return fragmentResync("duplicate fragment");
		}
		if (fragment.index > existing.nextIndex) {
			this.pending.delete(keyId);
			return fragmentResync("fragment gap");
		}
		const chunk = decodeBase64Strict(fragment.payload, "document fragment");
		existing.bytes += chunk.length;
		if (existing.bytes > existing.total) {
			this.pending.delete(keyId);
			return fragmentResync("fragment overflow");
		}
		existing.chunks.push(chunk);
		existing.nextIndex += 1;
		if (existing.nextIndex === existing.count) {
			return this.finish(keyId, existing);
		}
		return { kind: "pending" };
	}

	discard(key: MessageKey): void {
		for (const method of [
			"dalgona/document/patch",
			"dalgona/document/snapshot",
		] as const) {
			this.pending.delete(JSON.stringify([key.threadId, key.itemId, method]));
		}
	}

	clear(): void {
		this.pending.clear();
	}

	private finish(keyId: string, pending: PendingFragment): FragmentFeedResult {
		this.pending.delete(keyId);
		if (pending.bytes !== pending.total) {
			return fragmentResync("fragment total mismatch");
		}
		const bytes = concatDocumentBytes(pending.chunks);
		let text: string;
		try {
			text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
		} catch {
			return fragmentResync("fragment encoding");
		}
		let parsed: unknown;
		try {
			parsed = JSON.parse(text) as unknown;
		} catch {
			return fragmentResync("fragment encoding");
		}
		const expectedRevision = pending.transaction.slice(
			pending.generation.length + 1,
		);
		try {
			if (pending.method === "dalgona/document/patch") {
				const patch = parseDocumentPatch(parsed);
				if (BigInt(patch.revision) !== BigInt(expectedRevision)) {
					return fragmentResync("fragment revision mismatch");
				}
				if (
					patch.threadId !== pending.threadId ||
					patch.itemId !== pending.itemId ||
					patch.generation !== pending.generation ||
					patch.dialectRevision !== pending.dialectRevision
				) {
					return fragmentResync("fragment record mismatch");
				}
				return { kind: "complete", method: pending.method, patch };
			}
			const snapshot = parseDocumentSnapshot(parsed);
			if (BigInt(snapshot.revision) !== BigInt(expectedRevision)) {
				return fragmentResync("fragment revision mismatch");
			}
			if (
				snapshot.threadId !== pending.threadId ||
				snapshot.itemId !== pending.itemId ||
				snapshot.generation !== pending.generation ||
				snapshot.dialectRevision !== pending.dialectRevision
			) {
				return fragmentResync("fragment record mismatch");
			}
			return { kind: "complete", method: pending.method, snapshot };
		} catch {
			return fragmentResync("fragment record invalid");
		}
	}
}

export interface DocumentStoreCallbacks {
	readonly onResync: (key: MessageKey) => void;
}

export class DocumentStore {
	private readonly replicas = new Map<string, DocumentReplica>();
	private readonly assembler = new FragmentAssembler();
	private readonly callbacks: DocumentStoreCallbacks;
	private version = $state(0);

	constructor(callbacks: DocumentStoreCallbacks) {
		this.callbacks = callbacks;
	}

	get(threadId: string, itemId: string): DocumentStateView | null {
		void this.version;
		return (
			this.replicas.get(messageKeyId({ threadId, itemId }))?.view() ?? null
		);
	}

	applyPatch(patch: DocPatch): DocumentApplyResult {
		const key: MessageKey = {
			threadId: patch.threadId,
			itemId: patch.itemId,
		};
		const result = this.replicaFor(key).applyPatch(patch);
		if (result.applied) {
			this.version += 1;
		} else {
			this.callbacks.onResync(key);
		}
		return result;
	}

	applySnapshot(snapshot: DocSnapshot): DocumentApplyResult {
		const key: MessageKey = {
			threadId: snapshot.threadId,
			itemId: snapshot.itemId,
		};
		const result = this.replicaFor(key).applySnapshot(snapshot);
		if (result.applied) {
			this.version += 1;
		}
		return result;
	}

	feedFragment(fragment: DocFragment): FragmentFeedResult {
		const key: MessageKey = {
			threadId: fragment.threadId,
			itemId: fragment.itemId,
		};
		const result = this.assembler.feed(fragment);
		if (result.kind === "complete") {
			if (result.method === "dalgona/document/patch") {
				this.applyPatch(result.patch);
			} else {
				this.applySnapshot(result.snapshot);
			}
		} else if (result.kind === "resync") {
			this.assembler.discard(key);
			this.callbacks.onResync(key);
		}
		return result;
	}

	clear(): void {
		this.replicas.clear();
		this.assembler.clear();
		this.version += 1;
	}

	clearThread(threadId: string): void {
		let removed = false;
		for (const [keyId, replica] of this.replicas) {
			if (replica.key.threadId === threadId) {
				this.replicas.delete(keyId);
				removed = true;
			}
		}
		if (removed) {
			this.version += 1;
		}
	}

	private replicaFor(key: MessageKey): DocumentReplica {
		const keyId = messageKeyId(key);
		const existing = this.replicas.get(keyId);
		if (existing !== undefined) {
			return existing;
		}
		const replica = new DocumentReplica(key);
		this.replicas.set(keyId, replica);
		return replica;
	}
}

export type DocumentSourceCall = (
	key: MessageKey,
	span: DocSpan,
	dialectRevision: number,
) => Promise<DocSourceResult>;

export async function copyDocumentSource(
	call: DocumentSourceCall,
	key: MessageKey,
	span: DocSpan,
	dialectRevision: number,
): Promise<string> {
	if (span.end < span.start) {
		throw new Error("invalid document span");
	}
	const spans: DocSpan[] = [];
	if (span.end === span.start) {
		spans.push({ start: span.start, end: span.end });
	} else {
		for (
			let start = span.start;
			start < span.end;
			start += DOCUMENT_SOURCE_CHUNK_LIMIT
		) {
			spans.push({
				start,
				end: Math.min(start + DOCUMENT_SOURCE_CHUNK_LIMIT, span.end),
			});
		}
	}
	const parts: Uint8Array[] = [];
	for (const chunkSpan of spans) {
		const result = await call(key, chunkSpan, dialectRevision);
		if (
			result.threadId !== key.threadId ||
			result.itemId !== key.itemId ||
			result.generation !== key.itemId ||
			result.dialectRevision !== dialectRevision ||
			result.span.start !== chunkSpan.start ||
			result.span.end !== chunkSpan.end
		) {
			throw new Error("document source response mismatch");
		}
		parts.push(decodeBase64Strict(result.source, "document source"));
	}
	return new TextDecoder("utf-8").decode(concatDocumentBytes(parts));
}

export function figureCacheKey(params: FigureReadParams): string {
	return JSON.stringify([
		params.threadId,
		params.itemId,
		params.generation,
		params.dialectRevision,
		params.block,
		params.runStart ?? null,
		params.kind,
		params.inputs,
	]);
}

const FIGURE_CACHE_MAX_ENTRIES = 64;
const FIGURE_CACHE_MAX_BYTES = 4 * 1024 * 1024;

interface FigureCacheEntry {
	promise: Promise<FigureReadResult>;
	bytes: number;
	retained: boolean;
}

function figureResultBytes(result: FigureReadResult): number {
	return (
		(result.png.length +
			result.source.length +
			result.accessibleText.length +
			result.detail.length) *
		2
	);
}

export class FigureCache {
	private readonly entries = new Map<string, FigureCacheEntry>();

	get(
		params: FigureReadParams,
		load: () => Promise<FigureReadResult>,
	): Promise<FigureReadResult> {
		const key = figureCacheKey(params);
		const existing = this.entries.get(key);
		if (existing !== undefined) {
			this.entries.delete(key);
			this.entries.set(key, existing);
			return existing.promise;
		}
		let base: Promise<FigureReadResult>;
		try {
			base = load();
		} catch (error) {
			base = Promise.reject(error);
		}
		let entry!: FigureCacheEntry;
		const tracked = base.then(
			(result) => {
				if (this.entries.get(key) === entry) {
					if (result.png !== "" && result.reason === "") {
						entry.bytes = figureResultBytes(result);
						entry.retained = true;
						this.prune();
					} else {
						this.entries.delete(key);
					}
				}
				return result;
			},
			(error: unknown) => {
				if (this.entries.get(key) === entry) {
					this.entries.delete(key);
				}
				throw error;
			},
		);
		entry = { promise: tracked, bytes: 0, retained: false };
		this.entries.set(key, entry);
		return tracked;
	}

	clear(): void {
		this.entries.clear();
	}

	private prune(): void {
		let retained = 0;
		let bytes = 0;
		for (const entry of this.entries.values()) {
			if (entry.retained) {
				retained += 1;
				bytes += entry.bytes;
			}
		}
		while (
			retained > FIGURE_CACHE_MAX_ENTRIES ||
			bytes > FIGURE_CACHE_MAX_BYTES
		) {
			let evicted = false;
			for (const [key, entry] of this.entries) {
				if (!entry.retained) {
					continue;
				}
				this.entries.delete(key);
				retained -= 1;
				bytes -= entry.bytes;
				evicted = true;
				break;
			}
			if (!evicted) {
				break;
			}
		}
	}
}
