import { describe, expect, test, vi } from "vitest";
import {
	copyDocumentSource,
	DocumentStore,
	FigureCache,
	type MessageKey,
} from "./document.svelte";
import type { DocFragment } from "./types";
import {
	parseDocumentFragment,
	parseDocumentPatch,
	parseDocumentSnapshot,
	parseDocumentSourceResult,
	parseNotification,
} from "./validation";

const THREAD = "thread-1";
const ITEM = "item-1";

function textRun(text: string, start: number): Record<string, unknown> {
	return {
		kind: "text",
		span: { start, end: start + text.length },
		text,
	};
}

function topBlock(
	kind: string,
	start: number,
	text: string,
	extra: Record<string, unknown> = {},
): Record<string, unknown> {
	return {
		id: `${ITEM}#${start}`,
		kind,
		span: { start, end: start + text.length },
		runs: [textRun(text, start)],
		...extra,
	};
}

function snapshotRecord(
	overrides: Record<string, unknown> = {},
): Record<string, unknown> {
	return {
		schemaVersion: 1,
		threadId: THREAD,
		itemId: ITEM,
		generation: ITEM,
		dialectRevision: 1,
		revision: "1",
		through: "10",
		final: false,
		sealed: [],
		tail: [topBlock("paragraph", 0, "hello")],
		...overrides,
	};
}

function patchRecord(
	overrides: Record<string, unknown> = {},
): Record<string, unknown> {
	return {
		schemaVersion: 1,
		threadId: THREAD,
		itemId: ITEM,
		generation: ITEM,
		dialectRevision: 1,
		base: "1",
		revision: "2",
		through: "20",
		final: false,
		sealed: [topBlock("paragraph", 0, "hello")],
		tail: [topBlock("paragraph", 10, "world")],
		...overrides,
	};
}

function fragmentsFor(
	record: Record<string, unknown>,
	method: DocFragment["method"],
	parts: number,
): DocFragment[] {
	const encoded = Buffer.from(JSON.stringify(record), "utf8");
	const transaction = `${ITEM}:${String(record["revision"])}`;
	const size = Math.ceil(encoded.length / parts);
	const fragments: DocFragment[] = [];
	for (let index = 0; index < parts; index += 1) {
		const slice = encoded.subarray(index * size, (index + 1) * size);
		fragments.push(
			parseDocumentFragment({
				schemaVersion: 1,
				threadId: THREAD,
				itemId: ITEM,
				generation: ITEM,
				dialectRevision: 1,
				transaction,
				method,
				index,
				count: parts,
				total: encoded.length,
				payload: slice.toString("base64"),
			}),
		);
	}
	return fragments;
}

describe("document decoders", () => {
	test("accepts a valid patch and snapshot", () => {
		const patch = parseDocumentPatch(patchRecord());
		expect(patch.base).toBe("1");
		expect(patch.revision).toBe("2");
		expect(patch.sealed[0]?.id).toBe(`${ITEM}#0`);
		const snapshot = parseDocumentSnapshot(snapshotRecord());
		expect(snapshot.tail).toHaveLength(1);
	});

	test("rejects malformed decimal strings without float parsing", () => {
		for (const bad of ["01", "", "1.5", "-1", " 1", "１２", "9".repeat(21)]) {
			expect(() => parseDocumentPatch(patchRecord({ base: bad }))).toThrow();
			expect(() =>
				parseDocumentSnapshot(snapshotRecord({ through: bad })),
			).toThrow();
		}
		expect(() => parseDocumentPatch(patchRecord({ base: 1 }))).toThrow();
	});

	test("rejects unknown schema, generation mismatch, and revision gaps", () => {
		expect(() =>
			parseDocumentPatch(patchRecord({ schemaVersion: 2 })),
		).toThrow();
		expect(() =>
			parseDocumentPatch(patchRecord({ generation: "other" })),
		).toThrow();
		expect(() => parseDocumentPatch(patchRecord({ revision: "3" }))).toThrow();
		expect(() =>
			parseDocumentPatch(patchRecord({ dialectRevision: 0 })),
		).toThrow();
	});

	test("rejects bad spans, ids, styles, and unknown keys", () => {
		expect(() =>
			parseDocumentPatch(
				patchRecord({
					sealed: [
						{
							id: `${ITEM}#0`,
							kind: "paragraph",
							span: { start: 5, end: 2 },
							runs: [textRun("x", 5)],
						},
					],
				}),
			),
		).toThrow();
		expect(() =>
			parseDocumentPatch(
				patchRecord({
					sealed: [topBlock("paragraph", 0, "hello", { id: "nope" })],
				}),
			),
		).toThrow();
		expect(() =>
			parseDocumentPatch(
				patchRecord({
					sealed: [
						{
							id: `${ITEM}#0`,
							kind: "paragraph",
							span: { start: 0, end: 5 },
							children: [
								{
									id: `${ITEM}#0`,
									kind: "literal",
									span: { start: 0, end: 5 },
									runs: [textRun("hello", 0)],
								},
							],
						},
					],
				}),
			),
		).toThrow();
		expect(() =>
			parseDocumentPatch(
				patchRecord({
					sealed: [
						topBlock("paragraph", 0, "hello", {
							runs: [{ ...textRun("hello", 0), style: 16 }],
						}),
					],
				}),
			),
		).toThrow();
		expect(() =>
			parseDocumentPatch(
				patchRecord({
					sealed: [topBlock("paragraph", 0, "hello", { bonus: true })],
				}),
			),
		).toThrow();
	});

	test("rejects unsafe links and images, accepts http and https", () => {
		for (const link of [
			"javascript:alert(1)",
			"/relative/path",
			"//example.com/x",
			"https://user:pass@example.com/",
			"data:text/html;base64,PGI+",
		]) {
			expect(() =>
				parseDocumentPatch(
					patchRecord({
						sealed: [
							topBlock("paragraph", 0, "hello", {
								runs: [{ ...textRun("hello", 0), link, linkStart: 0 }],
							}),
						],
					}),
				),
			).toThrow(link);
		}
		expect(() =>
			parseDocumentPatch(
				patchRecord({
					sealed: [
						topBlock("paragraph", 0, "hello", {
							runs: [
								{
									...textRun("hello", 0),
									link: "https://example.com/docs",
									linkStart: 0,
								},
							],
						}),
					],
				}),
			),
		).not.toThrow();
		expect(() =>
			parseDocumentPatch(
				patchRecord({
					sealed: [
						topBlock("paragraph", 0, "hello", {
							runs: [{ ...textRun("hello", 0), imageUrl: "ftp://x/y.png" }],
						}),
					],
				}),
			),
		).toThrow();
	});

	test("accepts unknown block and run kinds for source fallback", () => {
		const patch = parseDocumentPatch(
			patchRecord({
				sealed: [
					topBlock("future_block", 0, "hello", {
						runs: [
							{ kind: "future_run", span: { start: 0, end: 5 }, text: "hello" },
						],
					}),
				],
			}),
		);
		expect(patch.sealed[0]?.kind).toBe("future_block");
		expect(patch.sealed[0]?.runs?.[0]?.kind).toBe("future_run");
	});

	test("routes document notifications and drops invalid payloads", () => {
		const params = patchRecord();
		const notification = parseNotification({
			method: "dalgona/document/patch",
			params,
		});
		expect(notification?.type).toBe("documentPatch");
		expect(
			parseNotification({
				method: "dalgona/document/patch",
				params: patchRecord({ base: "01" }),
			}),
		).toBeNull();
		expect(
			parseNotification({
				method: "dalgona/document/fragment",
				params: fragmentsFor(
					snapshotRecord(),
					"dalgona/document/snapshot",
					1,
				)[0],
			})?.type,
		).toBe("documentFragment");
	});
});

describe("document replica", () => {
	function storeWithSnapshot(): {
		store: DocumentStore;
		resyncs: MessageKey[];
	} {
		const resyncs: MessageKey[] = [];
		const store = new DocumentStore({
			onResync: (key) => resyncs.push(key),
		});
		expect(
			store.applySnapshot(parseDocumentSnapshot(snapshotRecord())).applied,
		).toBe(true);
		return { store, resyncs };
	}

	test("installs a snapshot as base and applies the next patch", () => {
		const { store } = storeWithSnapshot();
		const result = store.applyPatch(parseDocumentPatch(patchRecord()));
		expect(result.applied).toBe(true);
		const view = store.get(THREAD, ITEM);
		expect(view?.revision).toBe("2");
		expect(view?.sealed.map((block) => block.id)).toEqual([`${ITEM}#0`]);
		expect(view?.tail.map((block) => block.id)).toEqual([`${ITEM}#10`]);
	});

	test("rejects a patch before any snapshot and requests resync", () => {
		const resyncs: MessageKey[] = [];
		const store = new DocumentStore({
			onResync: (key) => resyncs.push(key),
		});
		const result = store.applyPatch(parseDocumentPatch(patchRecord()));
		expect(result.applied).toBe(false);
		expect(resyncs).toEqual([{ threadId: THREAD, itemId: ITEM }]);
		expect(store.get(THREAD, ITEM)).toBeNull();
	});

	test("rejects gaps, duplicates, through regression, and stale dialect", () => {
		const { store, resyncs } = storeWithSnapshot();
		expect(
			store.applyPatch(
				parseDocumentPatch(patchRecord({ base: "2", revision: "3" })),
			).applied,
		).toBe(false);
		expect(
			store.applyPatch(
				parseDocumentPatch(patchRecord({ through: "5", tail: [] })),
			).applied,
		).toBe(false);
		expect(
			store.applyPatch(parseDocumentPatch(patchRecord({ dialectRevision: 2 })))
				.applied,
		).toBe(false);
		expect(store.applyPatch(parseDocumentPatch(patchRecord())).applied).toBe(
			true,
		);
		expect(store.applyPatch(parseDocumentPatch(patchRecord())).applied).toBe(
			false,
		);
		expect(resyncs.length).toBeGreaterThan(0);
	});

	test("allows sealing a block that was previously in the tail", () => {
		const { store } = storeWithSnapshot();
		const sealing = parseDocumentPatch(
			patchRecord({
				sealed: [topBlock("paragraph", 0, "hello")],
				tail: [],
				final: true,
			}),
		);
		expect(store.applyPatch(sealing).applied).toBe(true);
		const view = store.get(THREAD, ITEM);
		expect(view?.final).toBe(true);
		expect(view?.tail).toEqual([]);
	});

	test("rejects a duplicate seal and a final patch carrying tail", () => {
		const { store } = storeWithSnapshot();
		expect(store.applyPatch(parseDocumentPatch(patchRecord())).applied).toBe(
			true,
		);
		expect(
			store.applyPatch(
				parseDocumentPatch(
					patchRecord({
						base: "2",
						revision: "3",
						sealed: [topBlock("paragraph", 0, "hello")],
						tail: [],
					}),
				),
			).applied,
		).toBe(false);
		const fresh = storeWithSnapshot().store;
		expect(
			fresh.applyPatch(parseDocumentPatch(patchRecord({ final: true })))
				.applied,
		).toBe(false);
	});

	test("rejects a snapshot whose dialect changes after install", () => {
		const { store } = storeWithSnapshot();
		const result = store.applySnapshot(
			parseDocumentSnapshot(snapshotRecord({ dialectRevision: 2 })),
		);
		expect(result.applied).toBe(false);
		expect(store.get(THREAD, ITEM)?.dialectRevision).toBe(1);
	});
});

describe("document fragments", () => {
	test("reassembles a fragmented snapshot in index order", () => {
		const resyncs: MessageKey[] = [];
		const store = new DocumentStore({
			onResync: (key) => resyncs.push(key),
		});
		const fragments = fragmentsFor(
			snapshotRecord(),
			"dalgona/document/snapshot",
			3,
		);
		expect(store.feedFragment(fragments[0] as DocFragment).kind).toBe(
			"pending",
		);
		expect(store.feedFragment(fragments[1] as DocFragment).kind).toBe(
			"pending",
		);
		expect(store.feedFragment(fragments[2] as DocFragment).kind).toBe(
			"complete",
		);
		expect(store.get(THREAD, ITEM)?.tail[0]?.id).toBe(`${ITEM}#0`);
		expect(resyncs).toEqual([]);
	});

	test("discards on duplicate, gap, changed transaction, and bad total", () => {
		const resyncs: MessageKey[] = [];
		const store = new DocumentStore({
			onResync: (key) => resyncs.push(key),
		});
		const fragments = fragmentsFor(
			snapshotRecord(),
			"dalgona/document/snapshot",
			3,
		);
		store.feedFragment(fragments[0] as DocFragment);
		expect(store.feedFragment(fragments[0] as DocFragment).kind).toBe("resync");
		store.feedFragment(fragments[0] as DocFragment);
		expect(store.feedFragment(fragments[2] as DocFragment).kind).toBe("resync");
		store.feedFragment(fragments[0] as DocFragment);
		const changed = parseDocumentFragment({
			...(fragments[1] as DocFragment),
			transaction: `${ITEM}:9`,
		});
		expect(store.feedFragment(changed).kind).toBe("resync");
		store.feedFragment(fragments[0] as DocFragment);
		store.feedFragment(fragments[1] as DocFragment);
		expect(store.feedFragment(fragments[2] as DocFragment).kind).toBe(
			"complete",
		);
		expect(resyncs.length).toBe(3);
	});

	test("rejects a reassembled record whose total does not match", () => {
		const store = new DocumentStore({ onResync: () => {} });
		const fragments = fragmentsFor(
			snapshotRecord(),
			"dalgona/document/snapshot",
			2,
		);
		const first = fragments[0] as DocFragment;
		const wrongTotal = parseDocumentFragment({
			...first,
			total: first.total + 5,
		});
		const second = parseDocumentFragment({
			...(fragments[1] as DocFragment),
			total: first.total + 5,
		});
		store.feedFragment(wrongTotal);
		expect(store.feedFragment(second).kind).toBe("resync");
	});
});

describe("document source copy", () => {
	test("chunks spans over the source limit and concatenates exact bytes", async () => {
		const source = `${"a".repeat(300_000)}tail`;
		const calls: number[] = [];
		const copy = copyDocumentSource(
			(key, span, dialectRevision) => {
				calls.push(span.end - span.start);
				return Promise.resolve(
					parseDocumentSourceResult({
						threadId: key.threadId,
						itemId: key.itemId,
						generation: key.itemId,
						dialectRevision,
						span,
						source: Buffer.from(
							source.slice(span.start, span.end),
							"utf8",
						).toString("base64"),
					}),
				);
			},
			{ threadId: THREAD, itemId: ITEM },
			{ start: 0, end: source.length },
			1,
		);
		await expect(copy).resolves.toBe(source);
		expect(calls).toEqual([256 * 1024, source.length - 256 * 1024]);
	});

	test("rejects a source response that echoes a different span", async () => {
		const copy = copyDocumentSource(
			(key, span, dialectRevision) =>
				Promise.resolve(
					parseDocumentSourceResult({
						threadId: key.threadId,
						itemId: key.itemId,
						generation: key.itemId,
						dialectRevision,
						span: { start: span.start, end: span.start },
						source: "",
					}),
				),
			{ threadId: THREAD, itemId: ITEM },
			{ start: 0, end: 4 },
			1,
		);
		await expect(copy).rejects.toThrow("mismatch");
	});

	test("rejects a source response whose decoded length disagrees", () => {
		expect(() =>
			parseDocumentSourceResult({
				threadId: THREAD,
				itemId: ITEM,
				generation: ITEM,
				dialectRevision: 1,
				span: { start: 0, end: 4 },
				source: Buffer.from("ab", "utf8").toString("base64"),
			}),
		).toThrow();
	});
});

describe("figure cache", () => {
	test("deduplicates identical requests and retries failures", async () => {
		const cache = new FigureCache();
		const loader = vi.fn(async () => {
			throw new Error("render failed");
		});
		const params = {
			threadId: THREAD,
			itemId: ITEM,
			generation: ITEM,
			dialectRevision: 1,
			block: `${ITEM}#0`,
			kind: "math" as const,
			inputs: {
				dark: false,
				palette: "default",
				scale: 1,
				maxCols: 0,
				maxRows: 0,
				display: true,
			},
		};
		await expect(cache.get(params, loader)).rejects.toThrow();
		await expect(cache.get(params, loader)).rejects.toThrow();
		expect(loader).toHaveBeenCalledTimes(2);
		const ok = vi.fn(async () => ({
			kind: "math",
			png: "",
			width: 0,
			height: 0,
			baseline: 0,
			nodes: 0,
			edges: 0,
			accessibleText: "",
			source: "",
			reason: "",
			detail: "",
		}));
		await cache.get(params, ok);
		await cache.get(params, ok);
		expect(ok).toHaveBeenCalledTimes(1);
		await cache.get({ ...params, runStart: 0 }, ok);
		expect(ok).toHaveBeenCalledTimes(2);
	});
});
