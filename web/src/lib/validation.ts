import {
	type DeciderCandidate,
	type DeciderCheck,
	type DeciderCheckError,
	type DeciderList,
	isDeciderCheckKind,
} from "./decider";
import { isSandboxMode } from "./settings";
import type {
	AdvisorState,
	AdvisorStatus,
	AppNotification,
	ApprovalRequest,
	ASTDiffSummary,
	ASTSymbolDelta,
	AuthCancelStatus,
	AuthChallenge,
	AuthFlowKind,
	AuthGroup,
	AuthSlotSummary,
	AuthState,
	AuthStatus,
	AuthTarget,
	AuthTargetKind,
	BlameAliasFileEntry,
	BlameAliasKind,
	BlameAliasRecordResult,
	BlameAliasWatermark,
	BlameAttribution,
	BlameCapturePolicy,
	BlameCommitState,
	BlameContextReadResult,
	BlameDiffEntry,
	BlameInterference,
	BlameLineEnding,
	BlameOrigin,
	BlamePathOp,
	BlamePathState,
	BlamePlanItem,
	BlamePlanRef,
	BlamePromptRef,
	BlameQueryResult,
	BlameSpan,
	BlameSpanEvidence,
	BlameSpanState,
	BlameSplice,
	BlameStatusResult,
	BlameTargetKind,
	BlameThreadWatermark,
	BlameToolCallRef,
	BtwAskResult,
	BugBundleResult,
	CapabilitiesReadResult,
	ChangePathEntry,
	ChangeReadResult,
	CommandExecResult,
	DocBlock,
	DocDiagnostic,
	DocFragment,
	DocPatch,
	DocRun,
	DocSnapshot,
	DocSourceResult,
	DocSpan,
	DocumentSnapshotResult,
	EditReview,
	EffortPick,
	FigureReadResult,
	FileChange,
	FileMatch,
	FlowCaller,
	FlowQueryResult,
	HandoffResult,
	InitializeInfo,
	JsonValue,
	KeywordDefinition,
	KeywordMatch,
	LoginProvider,
	LSPLocation,
	LSPQueryResult,
	MailStatus,
	McpConfigEntry,
	McpConfigInventory,
	McpConfigWriteResult,
	McpServerRuntime,
	McpStatusListResult,
	McpToolInfo,
	ModelOption,
	ModelPreset,
	ModelSpendRow,
	OperationReadResult,
	PlanStep,
	PresetItem,
	PresetListResult,
	PresetRole,
	PresetRoleSpec,
	PresetScope,
	ProviderQuotaSnapshot,
	QuotaBalance,
	QuotaKind,
	QuotaWindow,
	RecipeRunResult,
	RecipeRunStatus,
	RequestId,
	ReviewJudge,
	RoleOverrideState,
	RoleSetResult,
	SandboxCapabilities,
	SandboxMode,
	StatusInfo,
	SymbolMatch,
	ThreadActivity,
	ThreadDetail,
	ThreadExportResult,
	ThreadListResult,
	ThreadStartResult,
	ThreadSummary,
	TokenBreakdown,
	TokenUsage,
	TopologyEdge,
	TopologyNode,
	TopologyReadResult,
	TranscriptItem,
	TreeTurn,
	TurnSnapshot,
	TurnStartResult,
	TurnStatus,
	TurnSteerResult,
	UndoFileEntry,
	UndoFilesResult,
	UsageReadResult,
} from "./types";

export class InvalidPayload extends Error {
	constructor(label: string) {
		super(`invalid ${label}`);
		this.name = "InvalidPayload";
	}
}

function fail(label: string): never {
	throw new InvalidPayload(label);
}

function isObject(
	value: unknown,
): value is { readonly [key: string]: unknown } {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function object(
	value: unknown,
	label: string,
): { readonly [key: string]: unknown } {
	if (!isObject(value)) {
		fail(label);
	}
	return value;
}

function requiredString(
	source: { readonly [key: string]: unknown },
	key: string,
	label: string,
): string {
	const value = source[key];
	if (typeof value !== "string") {
		fail(label);
	}
	return value;
}

function requiredNumber(
	source: { readonly [key: string]: unknown },
	key: string,
	label: string,
): number {
	const value = source[key];
	if (typeof value !== "number" || !Number.isFinite(value)) {
		fail(label);
	}
	return value;
}

function optionalCount(
	source: { readonly [key: string]: unknown },
	key: string,
	label: string,
): number | null {
	const value = source[key];
	if (value === undefined || value === null) {
		return null;
	}
	if (typeof value !== "number" || !Number.isInteger(value) || value < 0) {
		fail(label);
	}
	return value;
}

function hasMembers(
	source: { readonly [key: string]: unknown },
	keys: readonly string[],
): boolean {
	return keys.every((key) => source[key] !== undefined);
}

function textList(value: unknown): string {
	if (!Array.isArray(value)) {
		return "";
	}
	const parts: string[] = [];
	for (const entry of value) {
		if (typeof entry === "string") {
			parts.push(entry);
		}
	}
	return parts.join("");
}

export function parseJsonValue(value: unknown): JsonValue | undefined {
	if (
		value === null ||
		typeof value === "string" ||
		typeof value === "boolean"
	) {
		return value;
	}
	if (typeof value === "number") {
		return Number.isFinite(value) ? value : undefined;
	}
	if (Array.isArray(value)) {
		const items: JsonValue[] = [];
		for (const entry of value) {
			const parsed = parseJsonValue(entry);
			if (parsed === undefined) {
				return undefined;
			}
			items.push(parsed);
		}
		return items;
	}
	if (!isObject(value)) {
		return undefined;
	}
	const out: { [key: string]: JsonValue } = {};
	for (const key of Object.keys(value)) {
		const parsed = parseJsonValue(value[key]);
		if (parsed === undefined) {
			return undefined;
		}
		out[key] = parsed;
	}
	return out;
}

function threadFlags(value: unknown): string[] {
	if (!isObject(value) || !Array.isArray(value["activeFlags"])) return [];
	return value["activeFlags"].filter(
		(flag): flag is string => typeof flag === "string",
	);
}

function activity(value: unknown): ThreadActivity {
	if (!isObject(value)) {
		return "unknown";
	}
	const kind = value["type"];
	if (
		kind === "notLoaded" ||
		kind === "idle" ||
		kind === "systemError" ||
		kind === "active"
	) {
		return kind;
	}
	return "unknown";
}

function turnStatus(value: unknown, label: string): TurnStatus {
	if (
		value === "completed" ||
		value === "interrupted" ||
		value === "failed" ||
		value === "inProgress"
	) {
		return value;
	}
	fail(label);
}

function approvalLabel(value: unknown): string {
	if (value === "never") {
		return "yolo";
	}
	if (value === "untrusted") {
		return "ask";
	}
	return "auto";
}

function sandboxLabel(value: unknown): string {
	if (
		value === "danger-full-access" ||
		value === "dangerFullAccess" ||
		value === "off"
	) {
		return "off";
	}
	if (value === "workspace-write" || value === "workspaceWrite") {
		return "workspace-write";
	}
	if (value === "read-only" || value === "readOnly") {
		return "read-only";
	}
	if (isObject(value)) {
		if (value["mode"] !== undefined) {
			return sandboxLabel(value["mode"]);
		}
		return sandboxLabel(value["type"]);
	}
	if (typeof value === "string") {
		return value;
	}
	return "read-only";
}

function statusInfo(
	model: unknown,
	approval: unknown,
	sandbox: unknown,
	effort: unknown,
): StatusInfo {
	return {
		model: typeof model === "string" ? model : "",
		approval: approvalLabel(approval),
		sandbox: sandboxLabel(sandbox),
		effort: typeof effort === "string" && effort !== "" ? effort : null,
	};
}

function reasoningEfforts(value: unknown): string[] {
	if (!Array.isArray(value)) {
		return [];
	}
	return value.map((entry) =>
		requiredString(object(entry, "model"), "reasoningEffort", "model"),
	);
}

function tokenBreakdown(value: unknown, label: string): TokenBreakdown {
	const source = object(value, label);
	return {
		totalTokens: requiredNumber(source, "totalTokens", label),
		inputTokens: requiredNumber(source, "inputTokens", label),
		cachedInputTokens: requiredNumber(source, "cachedInputTokens", label),
		cacheWriteInputTokens: requiredNumber(
			source,
			"cacheWriteInputTokens",
			label,
		),
		outputTokens: requiredNumber(source, "outputTokens", label),
		reasoningOutputTokens: requiredNumber(
			source,
			"reasoningOutputTokens",
			label,
		),
	};
}

function tokenUsage(value: unknown, label: string): TokenUsage {
	const source = object(value, label);
	const contextWindow = source["modelContextWindow"];
	return {
		last: tokenBreakdown(source["last"], label),
		total: tokenBreakdown(source["total"], label),
		contextWindow: typeof contextWindow === "number" ? contextWindow : null,
		estimatedContextTokens: optionalCount(
			source,
			"estimatedContextTokens",
			label,
		),
	};
}

function userText(content: unknown): string {
	if (!Array.isArray(content)) {
		return "";
	}
	const parts: string[] = [];
	for (const entry of content) {
		if (
			isObject(entry) &&
			entry["type"] === "text" &&
			typeof entry["text"] === "string"
		) {
			parts.push(entry["text"]);
		}
	}
	return parts.join("");
}

function outputText(value: unknown): string {
	if (typeof value === "string") {
		return value;
	}
	if (!Array.isArray(value)) {
		return "";
	}
	const parts: string[] = [];
	for (const entry of value) {
		if (isObject(entry) && typeof entry["text"] === "string") {
			parts.push(entry["text"]);
		}
	}
	return parts.join("");
}

function changeKind(value: unknown): string | null {
	if (!isObject(value)) return null;
	const type = value["type"];
	return type === "add" || type === "delete" || type === "update" ? type : null;
}

function fileCount(value: unknown): number | undefined | null {
	if (value === undefined) {
		return undefined;
	}
	return typeof value === "number" && Number.isInteger(value) && value >= 0
		? value
		: null;
}

function fileChanges(value: unknown): FileChange[] | null {
	if (!Array.isArray(value)) {
		return null;
	}
	const changes: FileChange[] = [];
	for (const entry of value) {
		if (!isObject(entry)) {
			return null;
		}
		const kind = changeKind(entry["kind"]);
		const additions = fileCount(entry["additions"]);
		const deletions = fileCount(entry["deletions"]);
		const omitted = entry["diffOmitted"];
		if (
			typeof entry["path"] !== "string" ||
			typeof entry["diff"] !== "string" ||
			kind === null ||
			additions === null ||
			deletions === null ||
			(omitted !== undefined && typeof omitted !== "boolean")
		) {
			return null;
		}
		const astSummary = parseAstDiffSummary(entry["astSummary"]);
		changes.push({
			path: entry["path"],
			diff: entry["diff"],
			kind,
			diffOmitted: omitted === true,
			...(additions === undefined ? {} : { additions }),
			...(deletions === undefined ? {} : { deletions }),
			...(astSummary === undefined ? {} : { astSummary }),
		});
	}
	return changes;
}

function toolOutput(value: unknown): string {
	if (typeof value === "string") {
		return value;
	}
	const parsed = parseJsonValue(value);
	if (parsed === undefined) {
		return "";
	}
	return JSON.stringify(parsed);
}

function durationValue(item: {
	readonly [key: string]: unknown;
}): number | null {
	return typeof item["durationMs"] === "number" ? item["durationMs"] : null;
}

function spillMember(item: { readonly [key: string]: unknown }): {
	readonly spill?: {
		readonly path: string;
		readonly bytes: number;
		readonly sha256: string;
	};
} {
	const spill = item["outputSpill"];
	if (spill === undefined) return {};
	if (!isObject(spill)) fail("item");
	const path = spill["path"];
	const bytes = spill["bytes"];
	const sha256 = spill["sha256"];
	if (
		typeof path !== "string" ||
		typeof bytes !== "number" ||
		typeof sha256 !== "string"
	)
		fail("item");
	return { spill: { path, bytes, sha256 } };
}

function declineMember(item: Members) {
	if (item["status"] !== "declined") return {};
	const args = object(item["arguments"] ?? {}, "item");
	return {
		decline: {
			paths: optionalStringList(args, "paths", "item") ?? [],
			reason: optionalStringField(item, "aggregatedOutput", "item") ?? "",
		},
	};
}

function transcriptItem(
	value: unknown,
	completion: "complete" | "pending",
): TranscriptItem {
	const item = object(value, "item");
	const id = requiredString(item, "id", "item");
	const kind = item["type"];
	if (kind === "userMessage") {
		return {
			id,
			kind: "userMessage",
			text: userText(item["content"]),
			turnId: "",
			keywords: keywordMatches(item["keywords"]),
		};
	}
	if (kind === "agentMessage") {
		return {
			id,
			kind: "agentMessage",
			text: typeof item["text"] === "string" ? item["text"] : "",
			complete: completion === "complete",
		};
	}
	if (kind === "reasoning") {
		const content = textList(item["content"]);
		const text = content !== "" ? content : textList(item["summary"]);
		return { id, kind: "reasoning", text, complete: completion === "complete" };
	}
	if (kind === "commandExecution") {
		return {
			id,
			kind: "commandExecution",
			command: typeof item["command"] === "string" ? item["command"] : "",
			output:
				typeof item["aggregatedOutput"] === "string"
					? item["aggregatedOutput"]
					: "",
			status:
				typeof item["status"] === "string" ? item["status"] : "inProgress",
			exitCode: typeof item["exitCode"] === "number" ? item["exitCode"] : null,
			durationMs: durationValue(item),
			...spillMember(item),
		};
	}
	if (kind === "fileChange") {
		return {
			id,
			kind: "fileChange",
			changes: fileChanges(item["changes"]) ?? [],
			...declineMember(item),
			status:
				typeof item["status"] === "string" ? item["status"] : "inProgress",
			review: null,
		};
	}
	if (kind === "plan") {
		return {
			id,
			kind: "plan",
			text: typeof item["text"] === "string" ? item["text"] : "",
		};
	}
	if (kind === "contextCompaction") {
		return { id, kind: "contextCompaction" };
	}
	if (kind === "dynamicToolCall") {
		return dynamicToolItem(id, item);
	}
	if (kind === "mcpToolCall") {
		const name = typeof item["tool"] === "string" ? item["tool"] : "";
		const args = parseJsonValue(item["arguments"]) ?? null;
		const result = item["result"];
		const output = isObject(result)
			? toolOutput(result["content"])
			: toolOutput(item["error"]);
		return {
			id,
			kind: "toolCall",
			name,
			arguments: args,
			output,
			status:
				typeof item["status"] === "string" ? item["status"] : "inProgress",
			durationMs: durationValue(item),
			...spillMember(item),
		};
	}
	if (kind === "functionCallOutput") {
		return {
			id,
			kind: "toolCall",
			name: typeof item["name"] === "string" ? item["name"] : "",
			arguments: null,
			output: outputText(item["output"]),
			status: "completed",
			durationMs: null,
		};
	}
	return {
		id,
		kind: "unsupported",
		label: typeof kind === "string" ? kind : "unknown",
	};
}

function turnError(value: unknown): string | null {
	if (value === null || value === undefined) {
		return null;
	}
	if (!isObject(value) || typeof value["message"] !== "string") {
		return null;
	}
	return value["message"];
}

function turnSnapshot(value: unknown, label: string): TurnSnapshot {
	const turn = object(value, label);
	if (!hasMembers(turn, ["id", "items", "status"])) fail(label);
	const status = turnStatus(turn["status"], label);
	const completion = status === "inProgress" ? "pending" : "complete";
	const items: TranscriptItem[] = [];
	if (Array.isArray(turn["items"])) {
		for (const entry of turn["items"]) {
			items.push(transcriptItem(entry, completion));
		}
	}
	return {
		id: requiredString(turn, "id", label),
		status,
		items,
		error: turnError(turn["error"]),
		startedAtMs:
			typeof turn["startedAt"] === "number" ? turn["startedAt"] * 1000 : null,
	};
}

function threadSummary(value: {
	readonly [key: string]: unknown;
}): ThreadSummary {
	const name = typeof value["name"] === "string" ? value["name"] : null;
	const preview = typeof value["preview"] === "string" ? value["preview"] : "";
	return {
		id: requiredString(value, "id", "thread"),
		title: name ?? preview,
		preview,
		status: activity(value["status"]),
		activeFlags: threadFlags(value["status"]),
		updatedAt: requiredNumber(value, "updatedAt", "thread"),
		model: typeof value["model"] === "string" ? value["model"] : null,
		cwd: typeof value["cwd"] === "string" ? value["cwd"] : "",
	};
}

function threadDetail(value: unknown): ThreadDetail {
	const thread = object(value, "thread");
	const turns: TurnSnapshot[] = [];
	if (Array.isArray(thread["turns"])) {
		for (const entry of thread["turns"]) {
			turns.push(turnSnapshot(entry, "turn"));
		}
	}
	return { summary: threadSummary(thread), turns };
}

export function parseThreadListResponse(value: unknown): ThreadListResult {
	const body = object(value, "thread/list");
	if (!Array.isArray(body["data"])) {
		fail("thread/list");
	}
	const threads = body["data"].map((entry) =>
		threadSummary(object(entry, "thread")),
	);
	const cursor = body["nextCursor"];
	return { threads, nextCursor: typeof cursor === "string" ? cursor : null };
}

export interface ThreadSearchHit {
	readonly threadId: string;
	readonly name: string;
	readonly preview: string;
	readonly snippet: string;
	readonly matches: number;
	readonly cwd: string;
	readonly updatedAt: number;
}

export function parseThreadSearchResponse(
	value: unknown,
): readonly ThreadSearchHit[] {
	const label = "dalgona/thread/search";
	const body = object(value, label);
	if (!Array.isArray(body["data"])) fail(label);
	return body["data"].map((entry) => {
		const row = object(entry, label);
		const matches = requiredNumber(row, "matches", label);
		const seq = requiredNumber(row, "seq", label);
		if (
			!Number.isSafeInteger(matches) ||
			matches < 1 ||
			!Number.isSafeInteger(seq) ||
			seq < 0
		)
			fail(label);
		const cwd = requiredString(row, "cwd", label);
		requiredString(row, "kind", label);
		const updatedAt = requiredNumber(row, "updatedAt", label);
		return {
			threadId: requiredString(row, "threadId", label),
			name: requiredString(row, "name", label),
			preview: requiredString(row, "preview", label),
			snippet: requiredString(row, "snippet", label),
			matches,
			cwd,
			updatedAt,
		};
	});
}

export function parseThreadStartResponse(value: unknown): ThreadStartResult {
	const body = object(value, "thread/start");
	if (
		!hasMembers(body, [
			"approvalPolicy",
			"approvalsReviewer",
			"cwd",
			"model",
			"modelProvider",
			"sandbox",
			"thread",
		])
	) {
		fail("thread/start");
	}
	const sandboxFallback = parseSandboxFallback(body["sandboxFallback"]);
	const status = statusInfo(
		body["model"],
		body["approvalPolicy"],
		parseEffectiveSandboxMode(body) ?? body["sandbox"],
		body["reasoningEffort"],
	);
	const turnEffort = body["turnEffort"];
	return {
		cwd: requiredString(body, "cwd", "thread/start"),
		thread: threadDetail(body["thread"]),
		status: sandboxFallback === null ? status : { ...status, sandboxFallback },
		turnEffort:
			typeof turnEffort === "string" && turnEffort !== ""
				? effortPick(turnEffort, body["turnEffortAuto"])
				: body["turnEffortAuto"] === true
					? effortPick(null, true)
					: null,
		usage:
			body["tokenUsage"] === undefined
				? null
				: tokenUsage(body["tokenUsage"], "thread/start"),
	};
}

function parseSandboxFallback(
	value: unknown,
): { readonly cause: string; readonly choice: string | null } | null {
	if (value === undefined || value === null) return null;
	if (!isObject(value)) return null;
	const cause = typeof value["cause"] === "string" ? value["cause"] : "";
	const choice = typeof value["choice"] === "string" ? value["choice"] : null;
	if (cause === "" && choice === null) return null;
	return { cause, choice };
}

export function parseEffectiveSandboxMode(value: unknown): SandboxMode | null {
	if (!isObject(value)) return null;
	const effective = value["effectiveSandbox"];
	if (!isObject(effective)) return null;
	const mode = effective["mode"];
	return typeof mode === "string" && isSandboxMode(mode) ? mode : null;
}

export function parseThreadReadResponse(value: unknown): ThreadDetail {
	const body = object(value, "thread/read");
	return threadDetail(body["thread"]);
}

function modelPresets(value: unknown): ModelPreset[] {
	if (!Array.isArray(value)) return [];
	return value.flatMap((item: unknown) =>
		item === "default" || item === "smol" || item === "slow" ? [item] : [],
	);
}

export function parseModelListResponse(value: unknown): readonly ModelOption[] {
	const body = object(value, "model/list");
	if (!Array.isArray(body["data"])) {
		fail("model/list");
	}
	return body["data"].map((entry) => {
		const model = object(entry, "model");
		const defaultEffort = model["defaultReasoningEffort"];
		return {
			id: requiredString(model, "id", "model"),
			label:
				typeof model["displayName"] === "string"
					? model["displayName"]
					: requiredString(model, "model", "model"),
			description:
				typeof model["description"] === "string" ? model["description"] : "",
			hidden: model["hidden"] === true,
			efforts: reasoningEfforts(model["supportedReasoningEfforts"]),
			inputModalities: Array.isArray(model["inputModalities"])
				? model["inputModalities"].filter(
						(item): item is string => typeof item === "string",
					)
				: ["text"],
			defaultEffort:
				typeof defaultEffort === "string" && defaultEffort !== ""
					? defaultEffort
					: null,
			presets: modelPresets(model["presets"]),
		};
	});
}

export function parseConfigReadResponse(value: unknown): StatusInfo {
	const body = object(value, "config/read");
	if (!hasMembers(body, ["config", "origins"])) fail("config/read");
	const config = object(body["config"], "config");
	const sandboxValue = config["sandbox.mode"] ?? config["sandbox_mode"];
	return statusInfo(
		config["model"],
		config["approval_policy"],
		sandboxValue,
		config["model_reasoning_effort"],
	);
}

export function parseTurnStartResponse(value: unknown): TurnStartResult {
	const body = object(value, "turn/start");
	return { turn: turnSnapshot(body["turn"], "turn") };
}

export function parseTurnSteerResponse(value: unknown): TurnSteerResult {
	const body = object(value, "turn/steer");
	return { turnId: requiredString(body, "turnId", "turn/steer") };
}

export function parseOperationReadResponse(
	value: unknown,
): OperationReadResult {
	const label = "dalgona/operation/read";
	const body = object(value, label);
	const state = requiredString(body, "state", label);
	if (
		state !== "reserved" &&
		state !== "running" &&
		state !== "succeeded" &&
		state !== "failed" &&
		state !== "unknown"
	) {
		fail(label);
	}
	const error = body["error"];
	const errorText =
		isObject(error) && typeof error["message"] === "string"
			? error["message"]
			: null;
	return {
		state,
		method: requiredString(body, "method", label),
		result: body["result"],
		errorText,
		expiresAt: requiredString(body, "expiresAt", label),
	};
}

export function parseKeywordsResponse(
	value: unknown,
): readonly KeywordDefinition[] {
	if (!Array.isArray(value)) {
		fail("keywords");
	}
	return value.map((entry) => {
		const row = object(entry, "keyword");
		if (!hasMembers(row, ["word", "hue"])) fail("keyword");
		return { word: requiredString(row, "word", "keyword") };
	});
}

export function parseKeywordMatches(value: unknown): readonly KeywordMatch[] {
	const label = "dalgona/keywords/match";
	const matches = object(value, label)["matches"];
	if (!Array.isArray(matches)) fail(label);
	return matches.map((entry) => {
		const row = object(entry, label);
		if (!hasMembers(row, ["word", "byteRange", "hue", "summary"])) fail(label);
		const range = object(row["byteRange"], label);
		return {
			word: requiredString(row, "word", label),
			byteRange: {
				start: requiredNumber(range, "start", label),
				end: requiredNumber(range, "end", label),
			},
		};
	});
}

export function parseFuzzyFileSearchResponse(
	value: unknown,
): readonly FileMatch[] {
	const files = object(value, "file search")["files"];
	if (!Array.isArray(files)) {
		fail("file search");
	}
	return files.map((entry) => {
		const file = object(entry, "file match");
		return {
			fileName: requiredString(file, "file_name", "file match"),
			path: requiredString(file, "path", "file match"),
			root: requiredString(file, "root", "file match"),
		};
	});
}

function keywordMatches(value: unknown): readonly KeywordMatch[] {
	if (!Array.isArray(value)) return [];
	const matches: KeywordMatch[] = [];
	for (const entry of value) {
		if (!isObject(entry)) continue;
		const word = entry["word"];
		const range = entry["byteRange"];
		if (typeof word !== "string" || !isObject(range)) continue;
		const start = range["start"];
		const end = range["end"];
		if (typeof start !== "number" || typeof end !== "number") continue;
		matches.push({ word, byteRange: { start, end } });
	}
	return matches;
}

export interface SettingValue {
	readonly key: string;
	readonly value: JsonValue;
	readonly options?: readonly string[];
}

function optionalStringList(
	source: { readonly [key: string]: unknown },
	key: string,
	label: string,
): readonly string[] | undefined {
	const value = source[key];
	if (value === undefined || value === null) return undefined;
	if (!Array.isArray(value)) fail(label);
	return value.map((entry) => {
		if (typeof entry !== "string") fail(label);
		return entry;
	});
}

function optionalStringField(
	source: { readonly [key: string]: unknown },
	key: string,
	label: string,
): string | undefined {
	const value = source[key];
	if (value === undefined || value === null) return undefined;
	if (typeof value !== "string") fail(label);
	return value;
}

function optionalBooleanField(
	source: { readonly [key: string]: unknown },
	key: string,
	label: string,
): boolean | undefined {
	const value = source[key];
	if (value === undefined || value === null) return undefined;
	if (typeof value !== "boolean") fail(label);
	return value;
}

function parseSandboxCapabilities(value: unknown): SandboxCapabilities {
	const label = "dalgona/capabilities/read";
	const raw = object(value, label);
	const available = raw["available"];
	if (typeof available !== "boolean") fail(label);
	const unavailableCause = optionalStringField(raw, "unavailableCause", label);
	const modes = optionalStringList(raw, "modes", label);
	const networkDetail = optionalStringField(raw, "networkDetail", label);
	const socketIsolation = optionalStringField(raw, "socketIsolation", label);
	const outerSandbox = optionalBooleanField(raw, "outerSandbox", label);
	const outerSandboxReason = optionalStringField(
		raw,
		"outerSandboxReason",
		label,
	);
	const detail = optionalStringField(raw, "detail", label);
	return {
		backend: requiredString(raw, "backend", label),
		available,
		networkEnforcement: requiredString(raw, "networkEnforcement", label),
		...(unavailableCause === undefined ? {} : { unavailableCause }),
		...(modes === undefined ? {} : { modes }),
		...(networkDetail === undefined ? {} : { networkDetail }),
		...(socketIsolation === undefined ? {} : { socketIsolation }),
		...(outerSandbox === undefined ? {} : { outerSandbox }),
		...(outerSandboxReason === undefined ? {} : { outerSandboxReason }),
		...(detail === undefined ? {} : { detail }),
	};
}

export function parseCapabilitiesReadResponse(
	value: unknown,
): CapabilitiesReadResult {
	const label = "dalgona/capabilities/read";
	const body = object(value, label);
	const features = isObject(body["features"]) ? body["features"] : {};
	const mutationReceipts =
		typeof features["mutationReceipts"] === "number" &&
		features["mutationReceipts"] >= 1;
	const nonNativeOperationIds =
		typeof features["nonNativeOperationIds"] === "number" &&
		features["nonNativeOperationIds"] >= 1;
	const receiptMethods =
		optionalStringList(body, "receiptMethods", label) ?? [];
	const sandbox = body["sandbox"];
	if (sandbox === undefined || sandbox === null) {
		return {
			sandbox: null,
			mutationReceipts,
			nonNativeOperationIds,
			receiptMethods,
		};
	}
	return {
		sandbox: parseSandboxCapabilities(sandbox),
		mutationReceipts,
		nonNativeOperationIds,
		receiptMethods,
	};
}

function parseSettingValue(
	entry: unknown,
	version: string | undefined,
): SettingValue {
	const row = object(entry, "setting");
	if (!hasMembers(row, ["key", "value", "defaultValue"])) fail("setting");
	if (
		(version !== undefined || row["options"] !== undefined) &&
		!Array.isArray(row["options"])
	)
		fail("setting");
	const key = requiredString(row, "key", "setting");
	const parsed = parseJsonValue(row["value"]);
	if (
		parsed === undefined ||
		(key === "reduce_motion" && typeof parsed !== "boolean")
	)
		fail("setting");
	const options =
		key === "icons" ? optionalStringList(row, "options", "setting") : undefined;
	return options?.length
		? { key, value: parsed, options }
		: { key, value: parsed };
}

export function parseSettingsReadResponse(value: unknown): {
	readonly settings: readonly SettingValue[];
	readonly version: string;
} {
	const label = "dalgona/settings/read";
	const body = object(value, label);
	const version = body["version"];
	if (
		version !== undefined &&
		(typeof version !== "string" || !/^[0-9a-f]{64}$/.test(version))
	) {
		fail(label);
	}
	const entries = body["settings"];
	if (!Array.isArray(entries)) fail(label);
	const settings = entries.map((entry) => parseSettingValue(entry, version));
	return { settings, version: version ?? "" };
}

export function parseOutputReadResponse(value: unknown): {
	readonly text: string;
	readonly offset: number;
	readonly next: number;
	readonly total: number;
} {
	const label = "dalgona/item/output/read";
	const body = object(value, label);
	if (!hasMembers(body, ["text", "offset", "next", "total"])) fail(label);
	const offset = body["offset"];
	const next = body["next"];
	const total = body["total"];
	if (
		typeof offset !== "number" ||
		typeof next !== "number" ||
		typeof total !== "number"
	)
		fail(label);
	return { text: requiredString(body, "text", label), offset, next, total };
}

export function parseInitializeResponse(value: unknown): InitializeInfo {
	const body = object(value, "initialize");
	requiredString(body, "codexHome", "initialize");
	return {
		userAgent: requiredString(body, "userAgent", "initialize"),
		platformFamily: requiredString(body, "platformFamily", "initialize"),
		platformOs: requiredString(body, "platformOs", "initialize"),
	};
}

export function parseCommandExecResponse(value: unknown): CommandExecResult {
	const body = object(value, "command/exec");
	return {
		exitCode: requiredNumber(body, "exitCode", "command/exec"),
		stdout: requiredString(body, "stdout", "command/exec"),
		stderr: requiredString(body, "stderr", "command/exec"),
	};
}

function dynamicToolItem(
	id: string,
	item: { readonly [key: string]: unknown },
): TranscriptItem {
	const name = typeof item["tool"] === "string" ? item["tool"] : "";
	const args = parseJsonValue(item["arguments"]) ?? null;
	const output = outputText(item["contentItems"]);
	if (name === "advisor" && isObject(args)) {
		const advisor = args["advisor"];
		const severity = args["severity"];
		return {
			id,
			kind: "advisorNote",
			advisor: typeof advisor === "string" ? advisor : name,
			severity: typeof severity === "string" ? severity : "",
			note: output,
		};
	}
	return {
		id,
		kind: "toolCall",
		name,
		arguments: args,
		output,
		status: typeof item["status"] === "string" ? item["status"] : "inProgress",
		durationMs: durationValue(item),
		...spillMember(item),
	};
}

function planStep(value: unknown): PlanStep {
	const row = object(value, "plan step");
	const status = row["status"];
	if (
		status !== "pending" &&
		status !== "inProgress" &&
		status !== "completed"
	) {
		fail("plan step");
	}
	return { step: requiredString(row, "step", "plan step"), status };
}

function advisorStatus(value: unknown): AdvisorStatus {
	if (
		value === "idle" ||
		value === "reviewing" ||
		value === "halted" ||
		value === "disabled"
	) {
		return value;
	}
	fail("advisor status");
}

export function parseAdvisorStatusResponse(
	value: unknown,
): readonly AdvisorState[] {
	if (!Array.isArray(value)) {
		fail("dalgona/advisor/status");
	}
	return value.map((entry) => {
		const row = object(entry, "advisor status");
		if (!hasMembers(row, ["name", "model", "status", "notes", "usage"])) {
			fail("advisor status");
		}
		if (
			!hasMembers(object(row["usage"], "advisor status"), [
				"inputTokens",
				"outputTokens",
			])
		) {
			fail("advisor status");
		}
		return {
			name: requiredString(row, "name", "advisor status"),
			model: requiredString(row, "model", "advisor status"),
			status: advisorStatus(row["status"]),
			notes: requiredNumber(row, "notes", "advisor status"),
		};
	});
}

export function parseMailStatusResponse(value: unknown): MailStatus {
	const row = object(value, "mail status");
	const runOnMail = row["runOnMail"];
	if (typeof runOnMail !== "boolean") {
		fail("mail status");
	}
	return {
		runOnMail,
		pending: requiredNumber(row, "pending", "mail status"),
		autoTurns: requiredNumber(row, "autoTurns", "mail status"),
		heldReason: requiredString(row, "heldReason", "mail status"),
	};
}

export function parseVoidResponse(value: unknown): null {
	if (value === null || isObject(value)) {
		return null;
	}
	fail("void");
}

export function parseThreadTreeResponse(value: unknown): readonly TreeTurn[] {
	const body = object(value, "dalgona/thread/tree");
	if (!Array.isArray(body["turns"])) {
		fail("dalgona/thread/tree");
	}
	return body["turns"].map((entry) => {
		const turn = object(entry, "tree turn");
		if (!hasMembers(turn, ["turnId", "parentTurnId", "preview", "active"])) {
			fail("tree turn");
		}
		const parent = turn["parentTurnId"];
		return {
			turnId: requiredString(turn, "turnId", "tree turn"),
			parentTurnId: typeof parent === "string" ? parent : null,
			preview: requiredString(turn, "preview", "tree turn"),
			active: turn["active"] === true,
		};
	});
}

function delta(
	channel: "agent" | "reasoning" | "command",
	params: unknown,
): AppNotification | null {
	if (!isObject(params)) {
		return null;
	}
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string" ||
		typeof params["itemId"] !== "string" ||
		typeof params["delta"] !== "string"
	) {
		return null;
	}
	return {
		type: "delta",
		channel,
		threadId: params["threadId"],
		turnId: params["turnId"],
		itemId: params["itemId"],
		delta: params["delta"],
	};
}

function itemNotice(
	type: "itemStarted" | "itemCompleted",
	params: unknown,
): AppNotification | null {
	if (
		!isObject(params) ||
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string"
	) {
		return null;
	}
	return {
		type,
		threadId: params["threadId"],
		turnId: params["turnId"],
		item: transcriptItem(
			params["item"],
			type === "itemCompleted" ? "complete" : "pending",
		),
	};
}

function turnNotice(
	type: "turnStarted" | "turnCompleted",
	params: unknown,
): AppNotification | null {
	if (!isObject(params) || typeof params["threadId"] !== "string") {
		return null;
	}
	return {
		type,
		threadId: params["threadId"],
		turn: turnSnapshot(params["turn"], "turn"),
	};
}

type Members = { readonly [key: string]: unknown };

interface NotificationSpec {
	readonly required: readonly string[];
	readonly parse: (params: Members) => AppNotification | null;
}

function threadStatusNotice(params: Members): AppNotification | null {
	if (typeof params["threadId"] !== "string") {
		return null;
	}
	return {
		type: "threadStatus",
		threadId: params["threadId"],
		seq: typeof params["seq"] === "number" ? params["seq"] : 0,
		status: activity(params["status"]),
		activeFlags: threadFlags(params["status"]),
	};
}

function turnEffortNotice(params: Members): AppNotification | null {
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string"
	) {
		return null;
	}
	return {
		type: "turnEffort",
		threadId: params["threadId"],
		turnId: params["turnId"],
		pick: effortPick(params["effort"], params["auto"]),
	};
}

function effortPick(effort: unknown, auto: unknown): EffortPick {
	return {
		effort: typeof effort === "string" && effort !== "" ? effort : null,
		auto: auto === true,
	};
}

function retryWaitNotice(params: Members): AppNotification | null {
	const remainingMs = params["remainingMs"];
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string" ||
		typeof remainingMs !== "number" ||
		remainingMs < 0
	) {
		return null;
	}
	return {
		type: "retryWait",
		threadId: params["threadId"],
		turnId: params["turnId"],
		remainingMs,
	};
}

function tokenUsageNotice(params: Members): AppNotification | null {
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string"
	) {
		return null;
	}
	let usage: TokenUsage;
	try {
		usage = tokenUsage(params["tokenUsage"], "thread/tokenUsage/updated");
	} catch (error) {
		if (error instanceof InvalidPayload) {
			return null;
		}
		throw error;
	}
	return {
		type: "tokenUsage",
		threadId: params["threadId"],
		turnId: params["turnId"],
		usage,
	};
}

const editVerdicts = ["clean", "uncertain", "flagged", "error"] as const;

interface ReviewAttribution {
	readonly by?: string;
	readonly fallback?: string;
	readonly judges?: readonly ReviewJudge[];
}

function optionalString(value: unknown): string | null | undefined {
	if (value === undefined || typeof value === "string") {
		return value;
	}
	return null;
}

function parseJudge(value: unknown): ReviewJudge | null {
	if (!isObject(value)) {
		return null;
	}
	const part = value["part"];
	const by = value["by"];
	const fallback = optionalString(value["fallback"]);
	if (
		typeof part !== "number" ||
		!Number.isInteger(part) ||
		part < 0 ||
		typeof by !== "string" ||
		fallback === null
	) {
		return null;
	}
	return fallback === undefined ? { part, by } : { part, by, fallback };
}

function parseJudges(
	value: unknown,
): readonly ReviewJudge[] | null | undefined {
	if (value === undefined) {
		return undefined;
	}
	if (!Array.isArray(value)) {
		return null;
	}
	const judges: ReviewJudge[] = [];
	for (const entry of value) {
		const judge = parseJudge(entry);
		if (judge === null) {
			return null;
		}
		judges.push(judge);
	}
	return judges;
}

function parseAttribution(params: Members): ReviewAttribution | null {
	const by = optionalString(params["by"]);
	const fallback = optionalString(params["fallback"]);
	const judges = parseJudges(params["judges"]);
	if (by === null || fallback === null || judges === null) {
		return null;
	}
	return {
		...(by === undefined ? {} : { by }),
		...(fallback === undefined ? {} : { fallback }),
		...(judges === undefined ? {} : { judges }),
	};
}

function parseReview(params: Members): EditReview | null {
	const verdict =
		editVerdicts.find((value) => value === params["verdict"]) ?? null;
	const summary = params["summary"];
	const attribution = parseAttribution(params);
	if (verdict === null || typeof summary !== "string" || attribution === null) {
		return null;
	}
	return { verdict, summary, ...attribution };
}

function toolJudgedNotice(params: Members): AppNotification | null {
	const review = parseReview(params);
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string" ||
		typeof params["itemId"] !== "string" ||
		review === null
	) {
		return null;
	}
	return {
		type: "toolJudged",
		threadId: params["threadId"],
		turnId: params["turnId"],
		itemId: params["itemId"],
		review,
	};
}

function turnJudgedNotice(params: Members): AppNotification | null {
	const review = parseReview(params);
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string" ||
		review === null
	) {
		return null;
	}
	return {
		type: "turnJudged",
		threadId: params["threadId"],
		turnId: params["turnId"],
		review,
	};
}

function threadNameNotice(params: Members): AppNotification | null {
	if (typeof params["threadId"] !== "string") {
		return null;
	}
	return {
		type: "threadName",
		threadId: params["threadId"],
		name: typeof params["threadName"] === "string" ? params["threadName"] : "",
	};
}

function threadStartedNotice(params: Members): AppNotification {
	return { type: "threadStarted", thread: threadDetail(params["thread"]) };
}

function errorNotice(params: Members): AppNotification | null {
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string" ||
		typeof params["willRetry"] !== "boolean"
	) {
		return null;
	}
	return {
		type: "error",
		threadId: params["threadId"],
		turnId: params["turnId"],
		message: turnError(params["error"]) ?? "",
		willRetry: params["willRetry"],
	};
}

function planNotice(params: Members): AppNotification | null {
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["turnId"] !== "string" ||
		!Array.isArray(params["plan"])
	) {
		return null;
	}
	const explanation = params["explanation"];
	return {
		type: "plan",
		threadId: params["threadId"],
		turnId: params["turnId"],
		explanation: typeof explanation === "string" ? explanation : null,
		steps: params["plan"].map(planStep),
	};
}

function childSpawnedNotice(params: Members): AppNotification | null {
	if (
		typeof params["threadId"] !== "string" ||
		typeof params["childId"] !== "string"
	) {
		return null;
	}
	return {
		type: "childSpawned",
		threadId: params["threadId"],
		childId: params["childId"],
	};
}

function advisorNoteNotice(params: Members): AppNotification | null {
	if (typeof params["threadId"] !== "string") {
		return null;
	}
	return { type: "advisorNote", threadId: params["threadId"] };
}

function requestResolvedNotice(params: Members): AppNotification | null {
	const { threadId, requestId, resolution } = params;
	if (
		typeof threadId !== "string" ||
		(typeof requestId !== "string" && typeof requestId !== "number")
	) {
		return null;
	}
	return {
		type: "requestResolved",
		threadId,
		requestId,
		resolution: typeof resolution === "string" ? resolution : null,
	};
}

function warningNotice(params: Members): AppNotification | null {
	const { threadId, requestId, field, reason, message } = params;
	if (
		requestId === undefined &&
		typeof threadId === "string" &&
		typeof message === "string"
	) {
		return { type: "threadWarning", threadId, message };
	}
	if (
		typeof threadId !== "string" ||
		(typeof requestId !== "string" && typeof requestId !== "number") ||
		typeof field !== "string" ||
		typeof reason !== "string" ||
		typeof message !== "string"
	) {
		return null;
	}
	return {
		type: "requestWarning",
		threadId,
		requestId,
		field,
		reason,
		message,
	};
}

const authTargetKinds: readonly AuthTargetKind[] = [
	"provider",
	"mcp",
	"reporter",
];

const authFlowKinds: readonly AuthFlowKind[] = [
	"apiKey",
	"browserCallback",
	"manualCode",
	"deviceCode",
	"cursorDeepLink",
];

const authStates: readonly AuthState[] = [
	"awaitingInput",
	"waiting",
	"exchanging",
	"succeeded",
	"failed",
	"cancelled",
	"expired",
];

const terminalAuthStates: readonly AuthState[] = [
	"succeeded",
	"failed",
	"cancelled",
	"expired",
];

const authCancelStatuses: readonly AuthCancelStatus[] = [
	"cancelled",
	"completed",
	"notFound",
];

function parseAuthTarget(value: unknown, label: string): AuthTarget {
	const raw = object(value, label);
	const kind = authTargetKinds.find((entry) => entry === raw["kind"]) ?? null;
	if (kind === null) fail(label);
	const id = optionalString(raw["id"]);
	const name = optionalString(raw["name"]);
	const threadId = optionalString(raw["threadId"]);
	if (id === null || name === null || threadId === null) fail(label);
	return {
		kind,
		...(id === undefined ? {} : { id }),
		...(name === undefined ? {} : { name }),
		...(threadId === undefined ? {} : { threadId }),
	};
}

function parseAuthState(value: unknown, label: string): AuthState {
	const state = authStates.find((entry) => entry === value) ?? null;
	if (state === null) fail(label);
	return state;
}

function parseAuthFlowKind(value: unknown, label: string): AuthFlowKind {
	const flow = authFlowKinds.find((entry) => entry === value) ?? null;
	if (flow === null) fail(label);
	return flow;
}

const AUTH_URL_SCHEMES: readonly string[] = ["https:", "http:"];
const CURSOR_URL_SCHEMES: readonly string[] = ["https:", "http:", "cursor:"];

function parseAllowedUrl(
	value: unknown,
	schemes: readonly string[],
): string | null | undefined {
	if (value === undefined) return undefined;
	if (typeof value !== "string" || value.length === 0) return null;
	let parsed: URL;
	try {
		parsed = new URL(value);
	} catch {
		return null;
	}
	return schemes.includes(parsed.protocol) ? value : null;
}

function parseAuthChallenge(value: unknown, label: string): AuthChallenge {
	const raw = object(value, label);
	const kind = parseAuthFlowKind(raw["kind"], label);
	const expiresAt = requiredString(raw, "expiresAt", label);
	const authorizationUrl = parseAllowedUrl(
		raw["authorizationUrl"],
		kind === "cursorDeepLink" ? CURSOR_URL_SCHEMES : AUTH_URL_SCHEMES,
	);
	const verificationUrl = parseAllowedUrl(
		raw["verificationUrl"],
		AUTH_URL_SCHEMES,
	);
	const userCode = optionalString(raw["userCode"]);
	const prompt = optionalString(raw["prompt"]);
	if (
		authorizationUrl === null ||
		verificationUrl === null ||
		userCode === null ||
		prompt === null
	) {
		fail(label);
	}
	return {
		kind,
		authorizationUrl: authorizationUrl ?? null,
		verificationUrl: verificationUrl ?? null,
		userCode: userCode ?? null,
		prompt: prompt ?? null,
		expiresAt,
	};
}

function authCompletedNotice(params: Members): AppNotification | null {
	const success = params["success"];
	const transactionId = params["transactionId"];
	const provider = params["provider"];
	const state =
		terminalAuthStates.find((entry) => entry === params["state"]) ?? null;
	const error = optionalString(params["error"]);
	if (
		typeof success !== "boolean" ||
		typeof transactionId !== "string" ||
		transactionId.length === 0 ||
		typeof provider !== "string" ||
		provider.length === 0 ||
		state === null ||
		error === null
	) {
		return null;
	}
	let target: AuthTarget;
	try {
		target = parseAuthTarget(params["target"], "dalgona/auth/completed");
	} catch (caught) {
		if (caught instanceof InvalidPayload) return null;
		throw caught;
	}
	return {
		type: "loginCompleted",
		transactionId,
		target,
		provider,
		state,
		success,
		error: error ?? null,
	};
}

function parseAuthGroup(value: unknown, label: string): AuthGroup {
	if (value === "signedIn" || value === "providers" || value === "runners") {
		return value;
	}
	fail(label);
}

function parseAuthSlotSummary(value: unknown, label: string): AuthSlotSummary {
	const row = object(value, label);
	const index = requiredNumber(row, "index", label);
	if (!Number.isInteger(index) || index < 0) fail(label);
	const slotLabel = requiredString(row, "label", label);
	if (slotLabel.length === 0) fail(label);
	const id = optStrictString(row, "id", label);
	const kind = optStrictString(row, "kind", label);
	const source = optStrictString(row, "source", label);
	const status = optStrictString(row, "status", label);
	const active = optBool(row, "active", label);
	return {
		...(id === undefined ? {} : { id }),
		index,
		label: slotLabel,
		...(kind === undefined ? {} : { kind }),
		...(source === undefined ? {} : { source }),
		...(status === undefined ? {} : { status }),
		...(active === undefined ? {} : { active }),
	};
}

function keyHintMember(
	row: Members,
	label: string,
): { readonly keyHint?: string } {
	const keyHint = optStrictString(row, "keyHint", label);
	return keyHint === undefined ? {} : { keyHint };
}

export function parseLoginProvidersResponse(
	value: unknown,
): readonly LoginProvider[] {
	const label = "dalgona/auth/providers";
	const body = object(value, label);
	const rows = body["targets"];
	if (!Array.isArray(rows)) {
		fail(label);
	}
	const providers: LoginProvider[] = [];
	for (const entry of rows) {
		const row = object(entry, label);
		const target = parseAuthTarget(row["target"], label);
		const displayName = requiredString(row, "displayName", label);
		const signedIn = row["signedIn"];
		const rawFlows = row["flows"];
		const accountLabel = optionalString(row["accountLabel"]);
		const unavailableReason = optionalString(row["unavailableReason"]);
		if (
			typeof signedIn !== "boolean" ||
			!Array.isArray(rawFlows) ||
			accountLabel === null ||
			unavailableReason === null
		) {
			fail(label);
		}
		const flows: AuthFlowKind[] = rawFlows.map((flow) =>
			parseAuthFlowKind(flow, label),
		);
		const group =
			row["group"] === undefined
				? undefined
				: parseAuthGroup(row["group"], label);
		const order = optNumber(row, "order", label);
		if (order !== undefined && (!Number.isInteger(order) || order < 0)) {
			fail(label);
		}
		let aliases: readonly string[] | undefined;
		if (row["aliases"] !== undefined) {
			aliases = stringList(row["aliases"], label);
			if (aliases.some((alias) => alias.length === 0)) fail(label);
		}
		let slots: readonly AuthSlotSummary[] | undefined;
		if (row["slots"] !== undefined) {
			if (!Array.isArray(row["slots"])) fail(label);
			slots = row["slots"].map((slot) => parseAuthSlotSummary(slot, label));
		}
		const id =
			target.kind === "provider"
				? (target.id ?? "")
				: target.id || target.name || "";
		if (id === "") fail(label);
		providers.push({
			id,
			kind: target.kind,
			target,
			displayName,
			signedIn,
			accountLabel: accountLabel ?? null,
			flows,
			unavailableReason: unavailableReason ?? null,
			...(group === undefined ? {} : { group }),
			...(order === undefined ? {} : { order }),
			...(aliases === undefined ? {} : { aliases }),
			...(slots === undefined ? {} : { slots }),
			...keyHintMember(row, label),
		});
	}
	return providers;
}

export function parseAuthStatusResponse(value: unknown): AuthStatus {
	const label = "dalgona/auth/status";
	const body = object(value, label);
	const transactionId = requiredString(body, "transactionId", label);
	const target = parseAuthTarget(body["target"], label);
	const state = parseAuthState(body["state"], label);
	const expiresAt = requiredString(body, "expiresAt", label);
	const error = optionalString(body["error"]);
	if (error === null) fail(label);
	const rawChallenge = body["challenge"];
	const challenge =
		rawChallenge === undefined ? null : parseAuthChallenge(rawChallenge, label);
	return {
		transactionId,
		target,
		state,
		challenge,
		error: error ?? null,
		expiresAt,
	};
}

export function parseAuthCancelResponse(value: unknown): AuthCancelStatus {
	const label = "dalgona/auth/cancel";
	const body = object(value, label);
	const status = authCancelStatuses.find((entry) => entry === body["status"]);
	if (status === undefined) fail(label);
	return status;
}

export function parseAuthLogoutResponse(value: unknown): boolean {
	const label = "dalgona/auth/logout";
	const body = object(value, label);
	const signedIn = body["signedIn"];
	if (typeof signedIn !== "boolean") fail(label);
	return signedIn;
}

export const DOCUMENT_SCHEMA_VERSION = 1;
export const DOCUMENT_MAX_PATCH_BLOCK_NODES = 16384;
export const DOCUMENT_MAX_BLOCK_NODES = 524288;
export const DOCUMENT_MAX_BLOCK_DEPTH = 32;
export const DOCUMENT_MAX_DIAGNOSTICS = 256;
export const DOCUMENT_MAX_RUNS = 524288;
export const DOCUMENT_TRANSACTION_LIMIT: number = 32 << 20;
export const DOCUMENT_FRAGMENT_BYTES: number = 512 << 10;
export const DOCUMENT_SOURCE_CHUNK_LIMIT: number = 256 << 10;

const DOCUMENT_DECIMAL_PATTERN = /^(0|[1-9][0-9]*)$/;
const DOCUMENT_KIND_PATTERN = /^[a-z][a-z0-9_]*$/;
const DOCUMENT_BASE64_PATTERN =
	/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;
const DOCUMENT_BASE64_ALPHABET =
	"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
const DOCUMENT_BASE64_LOOKUP: ReadonlyMap<string, number> = new Map(
	[...DOCUMENT_BASE64_ALPHABET].map((char, index) => [char, index]),
);
const DOCUMENT_BLOCK_KEYS: ReadonlySet<string> = new Set([
	"id",
	"kind",
	"span",
	"children",
	"runs",
	"level",
	"startNumber",
	"tight",
	"task",
	"language",
	"fence",
	"align",
	"diagnostics",
]);
const DOCUMENT_RUN_KEYS: ReadonlySet<string> = new Set([
	"kind",
	"span",
	"text",
	"style",
	"link",
	"title",
	"imageUrl",
	"linkStart",
	"display",
	"body",
	"grade",
	"reason",
]);
const DOCUMENT_PATCH_KEYS: ReadonlySet<string> = new Set([
	"schemaVersion",
	"threadId",
	"itemId",
	"generation",
	"dialectRevision",
	"base",
	"revision",
	"through",
	"final",
	"sealed",
	"tail",
]);
const DOCUMENT_SNAPSHOT_KEYS: ReadonlySet<string> = new Set([
	"schemaVersion",
	"threadId",
	"itemId",
	"generation",
	"dialectRevision",
	"revision",
	"through",
	"final",
	"sealed",
	"tail",
]);
const DOCUMENT_FRAGMENT_KEYS: ReadonlySet<string> = new Set([
	"schemaVersion",
	"threadId",
	"itemId",
	"generation",
	"dialectRevision",
	"transaction",
	"method",
	"index",
	"count",
	"total",
	"payload",
]);
const DOCUMENT_SOURCE_KEYS: ReadonlySet<string> = new Set([
	"threadId",
	"itemId",
	"generation",
	"dialectRevision",
	"span",
	"source",
]);
const FIGURE_RESULT_KEYS: ReadonlySet<string> = new Set([
	"kind",
	"png",
	"width",
	"height",
	"baseline",
	"nodes",
	"edges",
	"accessibleText",
	"source",
	"reason",
	"detail",
]);

export function parseDocumentDecimal(value: unknown, label: string): string {
	if (
		typeof value !== "string" ||
		value.length === 0 ||
		value.length > 20 ||
		!DOCUMENT_DECIMAL_PATTERN.test(value)
	) {
		fail(label);
	}
	return value;
}

export function isSafeHttpUrl(value: string): boolean {
	if (typeof value !== "string" || value.length === 0 || value.length > 4096) {
		return false;
	}
	for (const char of value) {
		const code = char.codePointAt(0) ?? 0;
		if (code < 0x20 || code === 0x7f || char.trim() === "") return false;
	}
	let parsed: URL;
	try {
		parsed = new URL(value);
	} catch {
		return false;
	}
	return (
		(parsed.protocol === "http:" || parsed.protocol === "https:") &&
		parsed.hostname !== "" &&
		parsed.username === "" &&
		parsed.password === ""
	);
}

export function decodeBase64Strict(value: string, label: string): Uint8Array {
	if (
		typeof value !== "string" ||
		value.length % 4 !== 0 ||
		!DOCUMENT_BASE64_PATTERN.test(value)
	) {
		fail(label);
	}
	const padding = value.endsWith("==") ? 2 : value.endsWith("=") ? 1 : 0;
	const dataLength = value.length - padding;
	const output = new Uint8Array((value.length / 4) * 3 - padding);
	let accumulator = 0;
	let accumulatorBits = 0;
	let position = 0;
	for (let index = 0; index < dataLength; index += 1) {
		const digit = DOCUMENT_BASE64_LOOKUP.get(value.charAt(index));
		if (digit === undefined) {
			fail(label);
		}
		accumulator = (accumulator << 6) | digit;
		accumulatorBits += 6;
		if (accumulatorBits >= 8) {
			accumulatorBits -= 8;
			output[position] = (accumulator >> accumulatorBits) & 0xff;
			position += 1;
			accumulator &= (1 << accumulatorBits) - 1;
		}
	}
	if (position !== output.length) {
		fail(label);
	}
	return output;
}

function documentKeysSubset(
	source: { readonly [key: string]: unknown },
	allowed: ReadonlySet<string>,
	label: string,
): void {
	for (const key of Object.keys(source)) {
		if (!allowed.has(key)) {
			fail(label);
		}
	}
}

function documentId(value: unknown, label: string): string {
	if (typeof value !== "string" || value.length === 0 || value.length > 1024) {
		fail(label);
	}
	return value;
}

function documentKind(value: unknown, label: string): string {
	if (
		typeof value !== "string" ||
		value.length === 0 ||
		value.length > 64 ||
		!DOCUMENT_KIND_PATTERN.test(value)
	) {
		fail(label);
	}
	return value;
}

function documentSafeInt(
	value: unknown,
	label: string,
	minimum: number,
	maximum?: number,
): number {
	if (
		typeof value !== "number" ||
		!Number.isSafeInteger(value) ||
		value < minimum ||
		(maximum !== undefined && value > maximum)
	) {
		fail(label);
	}
	return value;
}

function documentOptionalString(
	source: { readonly [key: string]: unknown },
	key: string,
	label: string,
	maximum: number,
): string | undefined {
	const value = source[key];
	if (value === undefined) {
		return undefined;
	}
	if (typeof value !== "string" || value.length > maximum) {
		fail(label);
	}
	return value;
}

function parseDocumentSpan(value: unknown, label: string): DocSpan {
	const raw = object(value, label);
	documentKeysSubset(raw, new Set(["start", "end"]), label);
	const start = documentSafeInt(raw["start"], label, 0);
	const end = documentSafeInt(raw["end"], label, 0);
	if (end < start) {
		fail(label);
	}
	return { start, end };
}

interface DocumentBudget {
	blocks: number;
	runs: number;
	readonly maxBlocks: number;
}

function parseDocumentRun(
	value: unknown,
	label: string,
	through: bigint,
	blockSpan: DocSpan,
	budget: DocumentBudget,
): DocRun {
	budget.runs += 1;
	if (budget.runs > DOCUMENT_MAX_RUNS) {
		fail(label);
	}
	const raw = object(value, label);
	documentKeysSubset(raw, DOCUMENT_RUN_KEYS, label);
	const kind = documentKind(raw["kind"], label);
	const span = parseDocumentSpan(raw["span"], label);
	if (
		BigInt(span.end) > through ||
		span.start < blockSpan.start ||
		span.end > blockSpan.end
	) {
		fail(label);
	}
	const text = raw["text"];
	if (typeof text !== "string" || text.length > 1048576) {
		fail(label);
	}
	const style =
		raw["style"] === undefined
			? undefined
			: documentSafeInt(raw["style"], label, 0, 15);
	const linkValue = raw["link"];
	let link: string | undefined;
	let linkStart: number | undefined;
	if (linkValue !== undefined) {
		if (typeof linkValue !== "string" || !isSafeHttpUrl(linkValue)) {
			if (typeof linkValue === "string") {
				fail(`${label} link ${linkValue.slice(0, 256)}`);
			}
			fail(label);
		}
		link = linkValue;
		linkStart = documentSafeInt(raw["linkStart"], label, 0);
	} else if (raw["linkStart"] !== undefined) {
		fail(label);
	}
	const imageValue = raw["imageUrl"];
	let imageUrl: string | undefined;
	if (imageValue !== undefined) {
		if (typeof imageValue !== "string" || !isSafeHttpUrl(imageValue)) {
			if (typeof imageValue === "string") {
				fail(`${label} image ${imageValue.slice(0, 256)}`);
			}
			fail(label);
		}
		imageUrl = imageValue;
	}
	const title = documentOptionalString(raw, "title", label, 4096);
	const reason = documentOptionalString(raw, "reason", label, 4096);
	let display: boolean | undefined;
	if (raw["display"] !== undefined) {
		if (typeof raw["display"] !== "boolean") {
			fail(label);
		}
		display = raw["display"];
	}
	let body: readonly DocSpan[] | undefined;
	if (raw["body"] !== undefined) {
		if (!Array.isArray(raw["body"]) || raw["body"].length === 0) {
			fail(label);
		}
		body = raw["body"].map((entry) => {
			const entrySpan = parseDocumentSpan(entry, label);
			if (BigInt(entrySpan.end) > through) {
				fail(label);
			}
			return entrySpan;
		});
	}
	let grade: string | undefined;
	if (raw["grade"] !== undefined) {
		if (
			raw["grade"] !== "exact" &&
			raw["grade"] !== "high" &&
			raw["grade"] !== "medium" &&
			raw["grade"] !== "unsure"
		) {
			fail(label);
		}
		grade = raw["grade"] as string;
	}
	return {
		kind,
		span,
		text,
		...(style === undefined ? {} : { style }),
		...(link === undefined ? {} : { link }),
		...(title === undefined ? {} : { title }),
		...(imageUrl === undefined ? {} : { imageUrl }),
		...(linkStart === undefined ? {} : { linkStart }),
		...(display === undefined ? {} : { display }),
		...(body === undefined ? {} : { body }),
		...(grade === undefined ? {} : { grade }),
		...(reason === undefined ? {} : { reason }),
	};
}

function parseDocumentBlock(
	value: unknown,
	label: string,
	context: {
		readonly generation: string;
		readonly through: bigint;
		readonly budget: DocumentBudget;
		readonly topLevel: boolean;
		readonly depth: number;
		readonly parentSpan?: DocSpan;
	},
): DocBlock {
	if (context.depth > DOCUMENT_MAX_BLOCK_DEPTH) {
		fail(label);
	}
	context.budget.blocks += 1;
	if (context.budget.blocks > context.budget.maxBlocks) {
		fail(label);
	}
	const raw = object(value, label);
	documentKeysSubset(raw, DOCUMENT_BLOCK_KEYS, label);
	const kind = documentKind(raw["kind"], label);
	const span = parseDocumentSpan(raw["span"], label);
	if (BigInt(span.end) > context.through) {
		fail(label);
	}
	if (
		context.parentSpan !== undefined &&
		(span.start < context.parentSpan.start || span.end > context.parentSpan.end)
	) {
		fail(label);
	}
	let id: string | undefined;
	if (context.topLevel) {
		const rawId = raw["id"];
		if (
			typeof rawId !== "string" ||
			rawId.length === 0 ||
			rawId !== `${context.generation}#${span.start}`
		) {
			fail(label);
		}
		id = rawId;
	} else if (raw["id"] !== undefined) {
		fail(label);
	}
	let level: number | undefined;
	if (raw["level"] !== undefined) {
		level = documentSafeInt(raw["level"], label, 1, 6);
	}
	let startNumber: number | undefined;
	if (raw["startNumber"] !== undefined) {
		startNumber = documentSafeInt(raw["startNumber"], label, 0);
	}
	let tight: boolean | undefined;
	if (raw["tight"] !== undefined) {
		if (typeof raw["tight"] !== "boolean") {
			fail(label);
		}
		tight = raw["tight"];
	}
	let task: string | undefined;
	if (raw["task"] !== undefined) {
		if (raw["task"] !== "open" && raw["task"] !== "done") {
			fail(label);
		}
		task = raw["task"] as string;
	}
	const language = documentOptionalString(raw, "language", label, 128);
	let fence: string | undefined;
	if (raw["fence"] !== undefined) {
		if (raw["fence"] !== "open" && raw["fence"] !== "closed") {
			fail(label);
		}
		fence = raw["fence"] as string;
	}
	let align: DocBlock["align"];
	if (raw["align"] !== undefined) {
		if (
			raw["align"] !== "left" &&
			raw["align"] !== "center" &&
			raw["align"] !== "right"
		) {
			fail(label);
		}
		align = raw["align"] as DocBlock["align"];
	}
	let children: readonly DocBlock[] | undefined;
	if (raw["children"] !== undefined) {
		if (!Array.isArray(raw["children"]) || raw["children"].length === 0) {
			fail(label);
		}
		children = raw["children"].map((entry) =>
			parseDocumentBlock(entry, label, {
				generation: context.generation,
				through: context.through,
				budget: context.budget,
				topLevel: false,
				depth: context.depth + 1,
				parentSpan: span,
			}),
		);
	}
	let runs: readonly DocRun[] | undefined;
	if (raw["runs"] !== undefined) {
		if (!Array.isArray(raw["runs"]) || raw["runs"].length === 0) {
			fail(label);
		}
		runs = raw["runs"].map((entry) =>
			parseDocumentRun(entry, label, context.through, span, context.budget),
		);
	}
	let diagnostics: readonly DocDiagnostic[] | undefined;
	if (raw["diagnostics"] !== undefined) {
		if (
			!Array.isArray(raw["diagnostics"]) ||
			raw["diagnostics"].length === 0 ||
			raw["diagnostics"].length > DOCUMENT_MAX_DIAGNOSTICS
		) {
			fail(label);
		}
		diagnostics = raw["diagnostics"].map((entry) => {
			const rawDiagnostic = object(entry, label);
			documentKeysSubset(rawDiagnostic, new Set(["span", "reason"]), label);
			const diagnosticSpan = parseDocumentSpan(rawDiagnostic["span"], label);
			if (BigInt(diagnosticSpan.end) > context.through) {
				fail(label);
			}
			const reason = rawDiagnostic["reason"];
			if (typeof reason !== "string" || reason.length > 4096) {
				fail(label);
			}
			return { span: diagnosticSpan, reason };
		});
	}
	return {
		...(id === undefined ? {} : { id }),
		kind,
		span,
		...(children === undefined ? {} : { children }),
		...(runs === undefined ? {} : { runs }),
		...(level === undefined ? {} : { level }),
		...(startNumber === undefined ? {} : { startNumber }),
		...(tight === undefined ? {} : { tight }),
		...(task === undefined ? {} : { task }),
		...(language === undefined ? {} : { language }),
		...(fence === undefined ? {} : { fence }),
		...(align === undefined ? {} : { align }),
		...(diagnostics === undefined ? {} : { diagnostics }),
	};
}

interface DocumentRecordHeader {
	readonly threadId: string;
	readonly itemId: string;
	readonly generation: string;
	readonly dialectRevision: number;
	readonly through: string;
	readonly throughValue: bigint;
}

function parseDocumentRecordHeader(
	source: { readonly [key: string]: unknown },
	label: string,
): DocumentRecordHeader {
	if (
		documentSafeInt(source["schemaVersion"], label, 0) !==
		DOCUMENT_SCHEMA_VERSION
	) {
		fail(label);
	}
	const threadId = documentId(source["threadId"], label);
	const itemId = documentId(source["itemId"], label);
	const generation = documentId(source["generation"], label);
	if (generation !== itemId) {
		fail(label);
	}
	const dialectRevision = documentSafeInt(source["dialectRevision"], label, 1);
	const through = parseDocumentDecimal(source["through"], label);
	return {
		threadId,
		itemId,
		generation,
		dialectRevision,
		through,
		throughValue: BigInt(through),
	};
}

function parseDocumentBlockLists(
	source: { readonly [key: string]: unknown },
	header: DocumentRecordHeader,
	label: string,
	maxBlocks: number,
): {
	readonly sealed: readonly DocBlock[];
	readonly tail: readonly DocBlock[];
} {
	if (!Array.isArray(source["sealed"]) || !Array.isArray(source["tail"])) {
		fail(label);
	}
	const budget: DocumentBudget = { blocks: 0, runs: 0, maxBlocks };
	const parseList = (value: unknown[]): readonly DocBlock[] =>
		value.map((entry) =>
			parseDocumentBlock(entry, label, {
				generation: header.generation,
				through: header.throughValue,
				budget,
				topLevel: true,
				depth: 1,
			}),
		);
	return {
		sealed: parseList(source["sealed"]),
		tail: parseList(source["tail"]),
	};
}

function documentFinal(
	source: { readonly [key: string]: unknown },
	label: string,
): boolean {
	if (typeof source["final"] !== "boolean") {
		fail(label);
	}
	return source["final"];
}

export function parseDocumentPatch(value: unknown): DocPatch {
	const label = "document patch";
	const raw = object(value, label);
	documentKeysSubset(raw, DOCUMENT_PATCH_KEYS, label);
	const header = parseDocumentRecordHeader(raw, label);
	const base = parseDocumentDecimal(raw["base"], label);
	const revision = parseDocumentDecimal(raw["revision"], label);
	if (BigInt(revision) !== BigInt(base) + 1n) {
		fail(label);
	}
	const finalValue = documentFinal(raw, label);
	const lists = parseDocumentBlockLists(
		raw,
		header,
		label,
		DOCUMENT_MAX_PATCH_BLOCK_NODES,
	);
	return {
		schemaVersion: DOCUMENT_SCHEMA_VERSION,
		threadId: header.threadId,
		itemId: header.itemId,
		generation: header.generation,
		dialectRevision: header.dialectRevision,
		base,
		revision,
		through: header.through,
		final: finalValue,
		sealed: lists.sealed,
		tail: lists.tail,
	};
}

export function parseDocumentSnapshot(value: unknown): DocSnapshot {
	const label = "document snapshot";
	const raw = object(value, label);
	documentKeysSubset(raw, DOCUMENT_SNAPSHOT_KEYS, label);
	const header = parseDocumentRecordHeader(raw, label);
	const revision = parseDocumentDecimal(raw["revision"], label);
	const finalValue = documentFinal(raw, label);
	const lists = parseDocumentBlockLists(
		raw,
		header,
		label,
		DOCUMENT_MAX_BLOCK_NODES,
	);
	return {
		schemaVersion: DOCUMENT_SCHEMA_VERSION,
		threadId: header.threadId,
		itemId: header.itemId,
		generation: header.generation,
		dialectRevision: header.dialectRevision,
		revision,
		through: header.through,
		final: finalValue,
		sealed: lists.sealed,
		tail: lists.tail,
	};
}

export function parseDocumentFragment(value: unknown): DocFragment {
	const label = "document fragment";
	const raw = object(value, label);
	documentKeysSubset(raw, DOCUMENT_FRAGMENT_KEYS, label);
	if (
		documentSafeInt(raw["schemaVersion"], label, 0) !== DOCUMENT_SCHEMA_VERSION
	) {
		fail(label);
	}
	const threadId = documentId(raw["threadId"], label);
	const itemId = documentId(raw["itemId"], label);
	const generation = documentId(raw["generation"], label);
	if (generation !== itemId) {
		fail(label);
	}
	const dialectRevision = documentSafeInt(raw["dialectRevision"], label, 1);
	const transaction = raw["transaction"];
	if (typeof transaction !== "string" || transaction.length > 2048) {
		fail(label);
	}
	const prefix = `${generation}:`;
	if (!transaction.startsWith(prefix)) {
		fail(label);
	}
	parseDocumentDecimal(transaction.slice(prefix.length), label);
	if (
		raw["method"] !== "dalgona/document/patch" &&
		raw["method"] !== "dalgona/document/snapshot"
	) {
		fail(label);
	}
	const index = documentSafeInt(raw["index"], label, 0);
	const count = documentSafeInt(raw["count"], label, 1);
	if (index >= count) {
		fail(label);
	}
	const total = documentSafeInt(
		raw["total"],
		label,
		1,
		DOCUMENT_TRANSACTION_LIMIT,
	);
	const payload = raw["payload"];
	if (typeof payload !== "string") {
		fail(label);
	}
	const decoded = decodeBase64Strict(payload, label);
	if (decoded.length === 0 || decoded.length > DOCUMENT_FRAGMENT_BYTES) {
		fail(label);
	}
	if (decoded.length > total) {
		fail(label);
	}
	return {
		schemaVersion: DOCUMENT_SCHEMA_VERSION,
		threadId,
		itemId,
		generation,
		dialectRevision,
		transaction,
		method: raw["method"] as DocFragment["method"],
		index,
		count,
		total,
		payload,
	};
}

export function parseDocumentSnapshotResult(
	value: unknown,
): DocumentSnapshotResult {
	const raw = object(value, "document snapshot result");
	if (raw["sealed"] !== undefined) {
		return parseDocumentSnapshot(raw);
	}
	if (raw["payload"] !== undefined) {
		return parseDocumentFragment(raw);
	}
	return fail("document snapshot result");
}

export function parseDocumentSourceResult(value: unknown): DocSourceResult {
	const label = "document source";
	const raw = object(value, label);
	documentKeysSubset(raw, DOCUMENT_SOURCE_KEYS, label);
	const threadId = documentId(raw["threadId"], label);
	const itemId = documentId(raw["itemId"], label);
	const generation = documentId(raw["generation"], label);
	if (generation !== itemId) {
		fail(label);
	}
	const dialectRevision = documentSafeInt(raw["dialectRevision"], label, 1);
	const span = parseDocumentSpan(raw["span"], label);
	const source = raw["source"];
	if (typeof source !== "string") {
		fail(label);
	}
	const decoded = decodeBase64Strict(source, label);
	if (decoded.length !== span.end - span.start) {
		fail(label);
	}
	return { threadId, itemId, generation, dialectRevision, span, source };
}

export function parseFigureReadResult(value: unknown): FigureReadResult {
	const label = "figure result";
	const raw = object(value, label);
	documentKeysSubset(raw, FIGURE_RESULT_KEYS, label);
	const kind = raw["kind"];
	if (typeof kind !== "string" || kind.length === 0 || kind.length > 64) {
		fail(label);
	}
	const png = raw["png"];
	if (typeof png !== "string") {
		fail(label);
	}
	decodeBase64Strict(png, label);
	const source = raw["source"];
	if (typeof source !== "string") {
		fail(label);
	}
	decodeBase64Strict(source, label);
	const accessibleText = raw["accessibleText"];
	if (typeof accessibleText !== "string" || accessibleText.length > 65536) {
		fail(label);
	}
	const reason = raw["reason"];
	if (typeof reason !== "string" || reason.length > 256) {
		fail(label);
	}
	const detail = raw["detail"];
	if (typeof detail !== "string" || detail.length > 8192) {
		fail(label);
	}
	return {
		kind,
		png,
		width: documentSafeInt(raw["width"], label, 0),
		height: documentSafeInt(raw["height"], label, 0),
		baseline: documentSafeInt(raw["baseline"], label, 0),
		nodes: documentSafeInt(raw["nodes"], label, 0),
		edges: documentSafeInt(raw["edges"], label, 0),
		accessibleText,
		source,
		reason,
		detail,
	};
}

function documentPatchNotice(params: Members): AppNotification | null {
	try {
		return { type: "documentPatch", patch: parseDocumentPatch(params) };
	} catch (error) {
		if (error instanceof InvalidPayload) return null;
		throw error;
	}
}

function documentSnapshotNotice(params: Members): AppNotification | null {
	try {
		return {
			type: "documentSnapshot",
			snapshot: parseDocumentSnapshot(params),
		};
	} catch (error) {
		if (error instanceof InvalidPayload) return null;
		throw error;
	}
}

function documentFragmentNotice(params: Members): AppNotification | null {
	try {
		return {
			type: "documentFragment",
			fragment: parseDocumentFragment(params),
		};
	} catch (error) {
		if (error instanceof InvalidPayload) return null;
		throw error;
	}
}

function fileChangesNotice(params: Members): AppNotification | null {
	const threadId = params["threadId"];
	const turnId = params["turnId"];
	const itemId = params["itemId"];
	if (
		typeof threadId !== "string" ||
		typeof turnId !== "string" ||
		typeof itemId !== "string"
	) {
		return null;
	}
	const changes = fileChanges(params["changes"]);
	if (changes === null) return null;
	return {
		type: "fileChangesUpdated",
		threadId,
		turnId,
		itemId,
		changes,
	};
}

const notifications: Readonly<Record<string, NotificationSpec>> = {
	"dalgona/document/patch": {
		required: [
			"schemaVersion",
			"threadId",
			"itemId",
			"generation",
			"dialectRevision",
			"base",
			"revision",
			"through",
			"final",
			"sealed",
			"tail",
		],
		parse: documentPatchNotice,
	},
	"dalgona/document/snapshot": {
		required: [
			"schemaVersion",
			"threadId",
			"itemId",
			"generation",
			"dialectRevision",
			"revision",
			"through",
			"final",
			"sealed",
			"tail",
		],
		parse: documentSnapshotNotice,
	},
	"dalgona/document/fragment": {
		required: [
			"schemaVersion",
			"threadId",
			"itemId",
			"generation",
			"dialectRevision",
			"transaction",
			"method",
			"index",
			"count",
			"total",
			"payload",
		],
		parse: documentFragmentNotice,
	},
	"thread/started": { required: ["thread"], parse: threadStartedNotice },
	"thread/status/changed": {
		required: ["status", "threadId"],
		parse: threadStatusNotice,
	},
	"thread/name/updated": {
		required: ["threadId"],
		parse: threadNameNotice,
	},
	"turn/started": {
		required: ["threadId", "turn"],
		parse: (params) => turnNotice("turnStarted", params),
	},
	"turn/completed": {
		required: ["threadId", "turn"],
		parse: (params) => turnNotice("turnCompleted", params),
	},
	"item/started": {
		required: ["item", "startedAtMs", "threadId", "turnId"],
		parse: (params) => itemNotice("itemStarted", params),
	},
	"item/completed": {
		required: ["completedAtMs", "item", "threadId", "turnId"],
		parse: (params) => itemNotice("itemCompleted", params),
	},
	"item/agentMessage/delta": {
		required: ["delta", "itemId", "threadId", "turnId"],
		parse: (params) => delta("agent", params),
	},
	"item/reasoning/textDelta": {
		required: ["contentIndex", "delta", "itemId", "threadId", "turnId"],
		parse: (params) => delta("reasoning", params),
	},
	"item/commandExecution/outputDelta": {
		required: ["delta", "itemId", "threadId", "turnId"],
		parse: (params) => delta("command", params),
	},
	error: {
		required: ["error", "threadId", "turnId", "willRetry"],
		parse: errorNotice,
	},
	"turn/plan/updated": {
		required: ["plan", "threadId", "turnId"],
		parse: planNotice,
	},
	"thread/tokenUsage/updated": {
		required: ["threadId", "tokenUsage", "turnId"],
		parse: tokenUsageNotice,
	},
	"dalgona/thread/childSpawned": {
		required: ["childId", "cwd", "threadId"],
		parse: childSpawnedNotice,
	},
	"dalgona/advisor/note": {
		required: ["advisor", "delivery", "note", "severity", "threadId"],
		parse: advisorNoteNotice,
	},
	"dalgona/turn/effort": {
		required: ["threadId", "turnId", "effort"],
		parse: turnEffortNotice,
	},
	"dalgona/retry/wait": {
		required: ["remainingMs", "threadId", "turnId"],
		parse: retryWaitNotice,
	},
	"dalgona/tool/judged": {
		required: [
			"by",
			"itemId",
			"paths",
			"summary",
			"threadId",
			"turnId",
			"verdict",
		],
		parse: toolJudgedNotice,
	},
	"dalgona/turn/judged": {
		required: ["by", "paths", "summary", "threadId", "turnId", "verdict"],
		parse: turnJudgedNotice,
	},
	"item/fileChange/patchUpdated": {
		required: ["changes", "itemId", "threadId", "turnId"],
		parse: fileChangesNotice,
	},
	"serverRequest/resolved": {
		required: ["requestId", "threadId"],
		parse: requestResolvedNotice,
	},
	"dalgona/auth/completed": {
		required: ["provider", "state", "success", "target", "transactionId"],
		parse: authCompletedNotice,
	},
	"dalgona/topology/updated": {
		required: [
			"activeCount",
			"d2Source",
			"doneCount",
			"edges",
			"failedCount",
			"nodes",
			"threadId",
		],
		parse: topologyUpdatedNotice,
	},
	warning: {
		required: ["message"],
		parse: warningNotice,
	},
};

export function parseNotification(value: unknown): AppNotification | null {
	if (!isObject(value) || typeof value["method"] !== "string") {
		return null;
	}
	const method = value["method"];
	const params = value["params"];
	const spec = Object.hasOwn(notifications, method)
		? notifications[method]
		: undefined;
	if (spec === undefined || !isObject(params)) {
		return null;
	}
	return hasMembers(params, spec.required) ? spec.parse(params) : null;
}

export function parseApprovalRequest(
	method: string,
	id: RequestId,
	params: unknown,
): ApprovalRequest | null {
	if (method !== commandApprovalMethod && method !== fileApprovalMethod) {
		return null;
	}
	const body = object(params, "approval request");
	if (!hasMembers(body, approvalMembers)) fail("approval request");
	const threadId = requiredString(body, "threadId", "approval request");
	const turnId = requiredString(body, "turnId", "approval request");
	const itemId = requiredString(body, "itemId", "approval request");
	const reason = typeof body["reason"] === "string" ? body["reason"] : null;
	if (method === commandApprovalMethod) {
		const command = typeof body["command"] === "string" ? body["command"] : "";
		const cwd = optNonEmptyString(body, "cwd");
		return {
			id,
			method,
			threadId,
			turnId,
			itemId,
			title: "Run command?",
			detail: command,
			reason,
			escalated: body["escalated"] === true,
			...(cwd === undefined ? {} : { cwd }),
		};
	}
	return {
		id,
		method,
		threadId,
		turnId,
		itemId,
		title: "Apply file changes?",
		detail: "",
		reason,
	};
}

const commandApprovalMethod = "item/commandExecution/requestApproval";
const fileApprovalMethod = "item/fileChange/requestApproval";
const approvalMembers = ["itemId", "startedAtMs", "threadId", "turnId"];

function optNonEmptyString(source: Members, key: string): string | undefined {
	const value = source[key];
	return typeof value === "string" && value !== "" ? value : undefined;
}

function optStrictString(
	source: Members,
	key: string,
	label: string,
): string | undefined {
	const value = source[key];
	if (value === undefined) return undefined;
	if (typeof value !== "string") fail(label);
	return value === "" ? undefined : value;
}

function optNumber(
	source: Members,
	key: string,
	label: string,
): number | undefined {
	const value = source[key];
	if (value === undefined) return undefined;
	if (typeof value !== "number" || !Number.isFinite(value)) fail(label);
	return value;
}

function optBool(
	source: Members,
	key: string,
	label: string,
): boolean | undefined {
	const value = source[key];
	if (value === undefined) return undefined;
	if (typeof value !== "boolean") fail(label);
	return value;
}

function requiredBool(source: Members, key: string, label: string): boolean {
	const value = source[key];
	if (typeof value !== "boolean") fail(label);
	return value;
}

function stringList(value: unknown, label: string, optional = false): string[] {
	if (value === undefined || value === null) {
		if (optional) return [];
		fail(label);
	}
	if (!Array.isArray(value)) fail(label);
	return value.map((item) => {
		if (typeof item !== "string") fail(label);
		return item;
	});
}

function parseAstSymbolDelta(value: unknown): ASTSymbolDelta | null {
	if (!isObject(value)) return null;
	const kind = value["kind"];
	const name = value["name"];
	const change = value["change"];
	const line = value["line"];
	if (
		typeof kind !== "string" ||
		typeof name !== "string" ||
		typeof change !== "string" ||
		typeof line !== "number" ||
		!Number.isFinite(line)
	) {
		return null;
	}
	const signatureBefore = optNonEmptyString(value, "signatureBefore");
	const signatureAfter = optNonEmptyString(value, "signatureAfter");
	return {
		kind,
		name,
		change,
		line,
		...(signatureBefore === undefined ? {} : { signatureBefore }),
		...(signatureAfter === undefined ? {} : { signatureAfter }),
	};
}

export function parseAstDiffSummary(
	value: unknown,
): ASTDiffSummary | undefined {
	if (value === undefined || value === null) return undefined;
	if (!isObject(value)) return undefined;
	const path = value["path"];
	const language = value["language"];
	const changedLines = value["changedLines"];
	const collapseBody = value["collapseBody"];
	if (
		typeof path !== "string" ||
		typeof language !== "string" ||
		typeof changedLines !== "number" ||
		typeof collapseBody !== "boolean"
	) {
		return undefined;
	}
	const rawSymbols = Array.isArray(value["symbols"]) ? value["symbols"] : [];
	const symbols: ASTSymbolDelta[] = [];
	for (const entry of rawSymbols) {
		const parsed = parseAstSymbolDelta(entry);
		if (parsed !== null) symbols.push(parsed);
	}
	const safeStrings = (raw: unknown): string[] =>
		Array.isArray(raw)
			? raw.filter((entry): entry is string => typeof entry === "string")
			: [];
	return {
		path,
		language,
		changedLines,
		collapseBody,
		symbols,
		importsAdded: safeStrings(value["importsAdded"]),
		importsRemoved: safeStrings(value["importsRemoved"]),
		callsChanged: safeStrings(value["callsChanged"]),
	};
}

function parsePresetRole(value: unknown, label: string): PresetRoleSpec {
	const row = object(value, label);
	const effort = optNonEmptyString(row, "effort");
	const fallbacks =
		row["fallbacks"] === undefined
			? undefined
			: stringList(row["fallbacks"], label, true);
	return {
		model: requiredString(row, "model", label),
		...(effort === undefined ? {} : { effort }),
		...(fallbacks === undefined ? {} : { fallbacks }),
	};
}

const presetRoles: readonly PresetRole[] = [
	"default",
	"slow",
	"smol",
	"advisor",
];

function parsePresetRoleName(value: unknown, label: string): PresetRole {
	for (const role of presetRoles) {
		if (value === role) return role;
	}
	fail(label);
}

function parsePresetScope(value: unknown, label: string): PresetScope {
	if (value === "thread" || value === "global") return value;
	fail(label);
}

function parseRoleOverrideState(
	value: unknown,
	label: string,
): RoleOverrideState {
	const row = object(value, label);
	const role = parsePresetRoleName(row["role"], label);
	const model = optStrictString(row, "model", label);
	const effort = optStrictString(row, "effort", label);
	const scope =
		row["scope"] === undefined
			? undefined
			: parsePresetScope(row["scope"], label);
	return {
		role,
		inherited: requiredBool(row, "inherited", label),
		...(model === undefined ? {} : { model }),
		...(effort === undefined ? {} : { effort }),
		...(scope === undefined ? {} : { scope }),
	};
}

function parseRoleOverrideMap(
	value: unknown,
	label: string,
): Readonly<Record<string, RoleOverrideState>> | undefined {
	if (value === undefined) return undefined;
	const row = object(value, label);
	const out: Record<string, RoleOverrideState> = {};
	for (const key of Object.keys(row)) {
		const roleKey = parsePresetRoleName(key, label);
		out[roleKey] = parseRoleOverrideState(row[key], label);
	}
	return out;
}

function parsePresetItem(value: unknown, label: string): PresetItem {
	const row = object(value, label);
	const rawRoles = row["roles"];
	let roles: Record<string, PresetRoleSpec> | undefined;
	if (isObject(rawRoles)) {
		roles = {};
		for (const key of Object.keys(rawRoles)) {
			roles[key] = parsePresetRole(rawRoles[key], label);
		}
	}
	const advisor = optStrictString(row, "advisor", label);
	return {
		name: requiredString(row, "name", label),
		default: typeof row["default"] === "string" ? row["default"] : "",
		slow: typeof row["slow"] === "string" ? row["slow"] : "",
		smol: typeof row["smol"] === "string" ? row["smol"] : "",
		...(advisor === undefined ? {} : { advisor }),
		active: row["active"] === true,
		builtin: row["builtin"] === true,
		...(roles === undefined ? {} : { roles }),
	};
}

export function parsePresetListResponse(value: unknown): PresetListResult {
	const label = "dalgona/preset/list";
	const body = object(value, label);
	const presetsRaw = body["presets"];
	if (!Array.isArray(presetsRaw)) fail(label);
	const scope =
		body["scope"] === undefined
			? undefined
			: parsePresetScope(body["scope"], label);
	const globalActive = optStrictString(body, "globalActive", label);
	const threadPreset = optStrictString(body, "threadPreset", label);
	const presetInherited = optBool(body, "presetInherited", label);
	const advisor = optStrictString(body, "advisor", label);
	const roles = parseRoleOverrideMap(body["roles"], label);
	return {
		active: typeof body["active"] === "string" ? body["active"] : "",
		presets: presetsRaw.map((entry) => parsePresetItem(entry, label)),
		...(scope === undefined ? {} : { scope }),
		...(globalActive === undefined ? {} : { globalActive }),
		...(threadPreset === undefined ? {} : { threadPreset }),
		...(presetInherited === undefined ? {} : { presetInherited }),
		...(advisor === undefined ? {} : { advisor }),
		...(roles === undefined ? {} : { roles }),
	};
}

const allowedEfforts = new Set([
	"auto",
	"low",
	"medium",
	"high",
	"xhigh",
	"max",
]);

export function parseRoleSetResponse(value: unknown): RoleSetResult {
	const label = "dalgona/role/set";
	const body = object(value, label);
	const scope = parsePresetScope(body["scope"], label);
	const threadId = optStrictString(body, "threadId", label);
	const role = parsePresetRoleName(body["role"], label);
	const model = optStrictString(body, "model", label);
	const effort = optStrictString(body, "effort", label);
	if (effort !== undefined && !allowedEfforts.has(effort)) fail(label);
	const inherited = requiredBool(body, "inherited", label);
	const active = optStrictString(body, "active", label);
	const roles = parseRoleOverrideMap(body["roles"], label);
	return {
		scope,
		role,
		inherited,
		...(threadId === undefined ? {} : { threadId }),
		...(model === undefined ? {} : { model }),
		...(effort === undefined ? {} : { effort }),
		...(active === undefined ? {} : { active }),
		...(roles === undefined ? {} : { roles }),
	};
}

function parseSpendRow(value: unknown, label: string): ModelSpendRow {
	const row = object(value, label);
	return {
		provider: requiredString(row, "provider", label),
		model: requiredString(row, "model", label),
		inputTokens: requiredNumber(row, "inputTokens", label),
		outputTokens: requiredNumber(row, "outputTokens", label),
		cachedTokens: requiredNumber(row, "cachedTokens", label),
		costUsd: requiredString(row, "costUsd", label),
	};
}

function parseQuotaKind(value: unknown, label: string): QuotaKind {
	if (
		value === "windows" ||
		value === "balance" ||
		value === "localOnly" ||
		value === "unavailable"
	) {
		return value;
	}
	fail(label);
}

function parseQuotaWindow(value: unknown, label: string): QuotaWindow {
	const row = object(value, label);
	const windowLabel = requiredString(row, "label", label);
	if (windowLabel.length === 0) fail(label);
	const id = optStrictString(row, "id", label);
	const usedPct = optNumber(row, "usedPct", label);
	const hasUsedPct = optBool(row, "hasUsedPct", label);
	const used = optNumber(row, "used", label);
	const limit = optNumber(row, "limit", label);
	const remaining = optNumber(row, "remaining", label);
	const unit = optStrictString(row, "unit", label);
	const resetsAt = optStrictString(row, "resetsAt", label);
	const exhausted = optBool(row, "exhausted", label);
	return {
		label: windowLabel,
		...(id === undefined ? {} : { id }),
		...(usedPct === undefined ? {} : { usedPct }),
		...(hasUsedPct === undefined ? {} : { hasUsedPct }),
		...(used === undefined ? {} : { used }),
		...(limit === undefined ? {} : { limit }),
		...(remaining === undefined ? {} : { remaining }),
		...(unit === undefined ? {} : { unit }),
		...(resetsAt === undefined ? {} : { resetsAt }),
		...(exhausted === undefined ? {} : { exhausted }),
	};
}

function parseQuotaBalance(value: unknown, label: string): QuotaBalance {
	const row = object(value, label);
	const amount = requiredNumber(row, "amount", label);
	const used = optNumber(row, "used", label);
	const limit = optNumber(row, "limit", label);
	const hasLimit = optBool(row, "hasLimit", label);
	const currency = optStrictString(row, "currency", label);
	const unit = optStrictString(row, "unit", label);
	const formatted = optStrictString(row, "formatted", label);
	return {
		amount,
		...(used === undefined ? {} : { used }),
		...(limit === undefined ? {} : { limit }),
		...(hasLimit === undefined ? {} : { hasLimit }),
		...(currency === undefined ? {} : { currency }),
		...(unit === undefined ? {} : { unit }),
		...(formatted === undefined ? {} : { formatted }),
	};
}

function parseQuotaSnapshot(
	value: unknown,
	label: string,
): ProviderQuotaSnapshot {
	const row = object(value, label);
	const account = optStrictString(row, "account", label);
	const kind =
		row["kind"] === undefined ? undefined : parseQuotaKind(row["kind"], label);
	const plan = optStrictString(row, "plan", label);
	const remaining = optStrictString(row, "remaining", label);
	const resetsAt = optStrictString(row, "resetsAt", label);
	const cachedAt = optStrictString(row, "cachedAt", label);
	let windows: readonly QuotaWindow[] | undefined;
	if (row["windows"] !== undefined) {
		if (!Array.isArray(row["windows"])) fail(label);
		windows = row["windows"].map((win) => parseQuotaWindow(win, label));
	}
	const balance =
		row["balance"] === undefined
			? undefined
			: parseQuotaBalance(row["balance"], label);
	return {
		provider: requiredString(row, "provider", label),
		status: requiredString(row, "status", label),
		usedPct: requiredNumber(row, "usedPct", label),
		...(account === undefined ? {} : { account }),
		...(kind === undefined ? {} : { kind }),
		...(plan === undefined ? {} : { plan }),
		...(remaining === undefined ? {} : { remaining }),
		...(resetsAt === undefined ? {} : { resetsAt }),
		...(cachedAt === undefined ? {} : { cachedAt }),
		...(windows === undefined ? {} : { windows }),
		...(balance === undefined ? {} : { balance }),
	};
}

export function parseUsageReadResponse(value: unknown): UsageReadResult {
	const label = "dalgona/usage/read";
	const body = object(value, label);
	const rawModels = body["models"] ?? [];
	const rawQuotas = body["quotas"] ?? [];
	if (!Array.isArray(rawModels) || !Array.isArray(rawQuotas)) fail(label);
	const incomplete = optBool(body, "incomplete", label);
	return {
		reservePct: requiredNumber(body, "reservePct", label),
		totalCostUsd: requiredString(body, "totalCostUsd", label),
		threadCostUsd: requiredString(body, "threadCostUsd", label),
		models: rawModels.map((entry) => parseSpendRow(entry, label)),
		quotas: rawQuotas.map((entry) => parseQuotaSnapshot(entry, label)),
		...(incomplete === undefined ? {} : { incomplete }),
	};
}

function parseFlowCaller(value: unknown, label: string): FlowCaller {
	const row = object(value, label);
	return {
		path: requiredString(row, "path", label),
		line: requiredNumber(row, "line", label),
		symbol: requiredString(row, "symbol", label),
		updated: requiredBool(row, "updated", label),
		snippet: typeof row["snippet"] === "string" ? row["snippet"] : "",
	};
}

export function parseFlowQueryResponse(value: unknown): FlowQueryResult {
	const label = "dalgona/flow/query";
	const body = object(value, label);
	const rawUpdated = body["updated"] ?? [];
	const rawUntouched = body["untouched"] ?? [];
	if (!Array.isArray(rawUpdated) || !Array.isArray(rawUntouched)) fail(label);
	return {
		symbols: stringList(body["symbols"], label, true),
		updated: rawUpdated.map((entry) => parseFlowCaller(entry, label)),
		untouched: rawUntouched.map((entry) => parseFlowCaller(entry, label)),
	};
}

export function parseSymbolSearchResponse(
	value: unknown,
): readonly SymbolMatch[] {
	const label = "dalgona/symbol/search";
	const body = object(value, label);
	const raw = body["symbols"] ?? [];
	if (!Array.isArray(raw)) fail(label);
	return raw.map((entry) => {
		const row = object(entry, label);
		return {
			name: requiredString(row, "name", label),
			kind: requiredString(row, "kind", label),
			path: requiredString(row, "path", label),
			line: requiredNumber(row, "line", label),
			endLine: requiredNumber(row, "endLine", label),
		};
	});
}

export function parseBtwAskResponse(value: unknown): BtwAskResult {
	const label = "dalgona/btw/ask";
	const body = object(value, label);
	const model = optNonEmptyString(body, "model");
	return {
		answer: requiredString(body, "answer", label),
		...(model === undefined ? {} : { model }),
	};
}

const undoModePattern = /^(unknown|[0-7]{4}( -> [0-7]{4})?)$/;
const undoRestoredModePattern = /^[0-7]{4}$/;

function optUndoMode(
	source: Members,
	key: string,
	label: string,
	pattern: RegExp,
): string | undefined {
	const value = optExactString(source, key, label);
	if (value === undefined) return undefined;
	if (!pattern.test(value)) fail(label);
	return value;
}

export function parseUndoFilesResponse(value: unknown): UndoFilesResult {
	const label = "dalgona/thread/undoFiles";
	const body = object(value, label);
	const rawFiles = body["files"] ?? [];
	if (!Array.isArray(rawFiles)) fail(label);
	const files: UndoFileEntry[] = rawFiles.map((entry) => {
		const row = object(entry, label);
		const defaultMode = optBool(row, "defaultMode", label);
		const mode = optUndoMode(row, "mode", label, undoModePattern);
		const restoredMode = optUndoMode(
			row,
			"restoredMode",
			label,
			undoRestoredModePattern,
		);
		const modeFallback = optBool(row, "modeFallback", label);
		return {
			path: requiredString(row, "path", label),
			restoredSha: requiredString(row, "restoredSha", label),
			...(defaultMode === undefined ? {} : { defaultMode }),
			...(mode === undefined ? {} : { mode }),
			...(restoredMode === undefined ? {} : { restoredMode }),
			...(modeFallback === undefined ? {} : { modeFallback }),
		};
	});
	return {
		turnId: typeof body["turnId"] === "string" ? body["turnId"] : "",
		files,
	};
}

export function parseHandoffResponse(value: unknown): HandoffResult {
	const label = "dalgona/thread/handoff";
	const body = object(value, label);
	return {
		newThreadId: requiredString(body, "newThreadId", label),
		brief: requiredString(body, "brief", label),
	};
}

function parseTopologyNode(value: unknown, label: string): TopologyNode {
	const row = object(value, label);
	const role = optNonEmptyString(row, "role");
	const model = optNonEmptyString(row, "model");
	const summary = optNonEmptyString(row, "summary");
	const durationMs =
		typeof row["durationMs"] === "number" && Number.isFinite(row["durationMs"])
			? row["durationMs"]
			: undefined;
	const needs =
		row["needs"] === undefined
			? undefined
			: stringList(row["needs"], label, true);
	const writes =
		row["writes"] === undefined
			? undefined
			: stringList(row["writes"], label, true);
	return {
		id: requiredString(row, "id", label),
		label: requiredString(row, "label", label),
		state: requiredString(row, "state", label),
		...(role === undefined ? {} : { role }),
		...(model === undefined ? {} : { model }),
		...(needs === undefined ? {} : { needs }),
		...(writes === undefined ? {} : { writes }),
		...(summary === undefined ? {} : { summary }),
		...(durationMs === undefined ? {} : { durationMs }),
	};
}

function parseTopologyEdge(value: unknown, label: string): TopologyEdge {
	const row = object(value, label);
	return {
		from: requiredString(row, "from", label),
		to: requiredString(row, "to", label),
		kind: requiredString(row, "kind", label),
	};
}

function parseTopologyBody(body: Members, label: string): TopologyReadResult {
	const rawNodes = body["nodes"] ?? [];
	const rawEdges = body["edges"] ?? [];
	if (!Array.isArray(rawNodes) || !Array.isArray(rawEdges)) fail(label);
	const recipe = optStrictString(body, "recipe", label);
	return {
		...(recipe === undefined ? {} : { recipe }),
		activeCount: requiredNumber(body, "activeCount", label),
		doneCount: requiredNumber(body, "doneCount", label),
		failedCount: requiredNumber(body, "failedCount", label),
		d2Source: typeof body["d2Source"] === "string" ? body["d2Source"] : "",
		nodes: rawNodes.map((entry) => parseTopologyNode(entry, label)),
		edges: rawEdges.map((entry) => parseTopologyEdge(entry, label)),
	};
}

function topologyUpdatedNotice(params: Members): AppNotification | null {
	if (params["topology"] !== undefined) return null;
	const threadId = params["threadId"];
	if (typeof threadId !== "string" || threadId.length === 0) return null;
	try {
		return {
			type: "topologyUpdated",
			threadId,
			topology: parseTopologyBody(params, "dalgona/topology/updated"),
		};
	} catch (caught) {
		if (caught instanceof InvalidPayload) return null;
		throw caught;
	}
}

export function parseTopologyReadResponse(value: unknown): TopologyReadResult {
	const label = "dalgona/topology/read";
	return parseTopologyBody(object(value, label), label);
}

function parseRecipeRunStatus(value: unknown, label: string): RecipeRunStatus {
	if (
		value === "started" ||
		value === "running" ||
		value === "completed" ||
		value === "failed"
	) {
		return value;
	}
	fail(label);
}

export function parseRecipeRunResponse(value: unknown): RecipeRunResult {
	const label = "dalgona/recipe/run";
	const body = object(value, label);
	const runId = requiredString(body, "runId", label);
	const threadId = requiredString(body, "threadId", label);
	const target = requiredString(body, "target", label);
	if (runId.length === 0 || threadId.length === 0 || target.length === 0) {
		fail(label);
	}
	return {
		runId,
		threadId,
		target,
		status: parseRecipeRunStatus(body["status"], label),
	};
}

export function parseThreadExportResponse(value: unknown): ThreadExportResult {
	const label = "dalgona/thread/export";
	const body = object(value, label);
	return {
		content: requiredString(body, "content", label),
		filename: requiredString(body, "filename", label),
	};
}

export function parseBugBundleResponse(value: unknown): BugBundleResult {
	const label = "dalgona/bug/bundle";
	const body = object(value, label);
	const digest = body["digest"];
	if (
		digest !== undefined &&
		(typeof digest !== "string" || !/^[0-9a-f]{64}$/.test(digest))
	) {
		fail(label);
	}
	const rawIssueUrl = optNonEmptyString(body, "issueUrl");
	const issueUrl = parseAllowedUrl(rawIssueUrl, AUTH_URL_SCHEMES);
	if (issueUrl === null) fail(label);
	const title = optNonEmptyString(body, "title");
	const bodyText = optNonEmptyString(body, "body");
	return {
		bundlePath: requiredString(body, "bundlePath", label),
		...(digest === undefined ? {} : { digest }),
		...(title === undefined ? {} : { title }),
		...(bodyText === undefined ? {} : { body: bodyText }),
		redactedCount: requiredNumber(body, "redactedCount", label),
		...(issueUrl === undefined ? {} : { issueUrl }),
	};
}

export function parseLspQueryResponse(value: unknown): LSPQueryResult {
	const label = "dalgona/lsp/query";
	const body = object(value, label);
	const hover = optNonEmptyString(body, "hover");
	let locations: LSPLocation[] | undefined;
	if (Array.isArray(body["locations"])) {
		locations = body["locations"].map((entry) => {
			const row = object(entry, label);
			const text = optNonEmptyString(row, "text");
			return {
				path: requiredString(row, "path", label),
				line: requiredNumber(row, "line", label),
				col: requiredNumber(row, "col", label),
				...(text === undefined ? {} : { text }),
			};
		});
	}
	const diagnostics =
		body["diagnostics"] === undefined
			? undefined
			: stringList(body["diagnostics"], label, true);
	return {
		available: requiredBool(body, "available", label),
		...(hover === undefined ? {} : { hover }),
		...(locations === undefined ? {} : { locations }),
		...(diagnostics === undefined ? {} : { diagnostics }),
	};
}

export function parseMcpStatusListResponse(
	value: unknown,
): McpStatusListResult {
	const label = "mcpServerStatus/list";
	const body = object(value, label);
	const raw = body["data"] ?? [];
	if (!Array.isArray(raw)) fail(label);
	const data: McpServerRuntime[] = raw.map((entry) => {
		const row = object(entry, label);
		const toolsMap = isObject(row["tools"]) ? row["tools"] : {};
		const tools: McpToolInfo[] = [];
		for (const key of Object.keys(toolsMap)) {
			const tool = toolsMap[key];
			if (!isObject(tool)) continue;
			tools.push({
				name: typeof tool["name"] === "string" ? tool["name"] : key,
				description:
					typeof tool["description"] === "string" ? tool["description"] : "",
			});
		}
		const toolsError = optNonEmptyString(row, "toolsError");
		return {
			name: requiredString(row, "name", label),
			source: typeof row["source"] === "string" ? row["source"] : "",
			authStatus:
				typeof row["authStatus"] === "string" ? row["authStatus"] : "unknown",
			tools,
			runtimeStatus:
				typeof row["runtimeStatus"] === "string"
					? row["runtimeStatus"]
					: "unknown",
			...(toolsError === undefined ? {} : { toolsError }),
		};
	});
	return {
		data,
		nextCursor:
			typeof body["nextCursor"] === "string" ? body["nextCursor"] : null,
		configVersion:
			typeof body["configVersion"] === "string" ? body["configVersion"] : null,
	};
}

export function parseMcpConfigReadResponse(value: unknown): McpConfigInventory {
	const label = "dalgona/mcp/config/read";
	const body = object(value, label);
	const raw = body["servers"] ?? [];
	if (!Array.isArray(raw)) fail(label);
	const servers: McpConfigEntry[] = raw.map((entry) => {
		const row = object(entry, label);
		const cfg = isObject(row["config"]) ? row["config"] : {};
		const kind = typeof cfg["kind"] === "string" ? cfg["kind"] : "stdio";
		const command = typeof cfg["command"] === "string" ? cfg["command"] : "";
		const args = Array.isArray(cfg["args"])
			? cfg["args"].filter((a): a is string => typeof a === "string")
			: [];
		const url = typeof cfg["url"] === "string" ? cfg["url"] : "";
		const target =
			kind === "http" ? url : [command, ...args].filter(Boolean).join(" ");
		return {
			name: requiredString(row, "name", label),
			source: typeof row["source"] === "string" ? row["source"] : "",
			editable: row["editable"] === true,
			effective: row["effective"] === true,
			kind,
			target,
		};
	});
	return {
		version: requiredString(body, "version", label),
		servers,
		trustedWorkspace: body["trustedWorkspace"] === true,
	};
}

export function parseMcpConfigWriteResponse(
	value: unknown,
): McpConfigWriteResult {
	const label = "dalgona/mcp/config/write";
	const body = object(value, label);
	return {
		version: requiredString(body, "version", label),
		restartRequiredServers: stringList(
			body["restartRequiredServers"],
			label,
			true,
		),
	};
}

function parseDeciderCandidate(
	value: unknown,
	label: string,
): DeciderCandidate {
	const row = object(value, label);
	const spec = requiredString(row, "spec", label);
	const name = requiredString(row, "label", label);
	if (spec === "" || name === "") fail(label);
	return {
		spec,
		label: name,
		provider: requiredString(row, "provider", label),
		authenticated: requiredBool(row, "authenticated", label),
	};
}

function parseDeciderList(value: unknown, label: string): DeciderList {
	const body = object(value, label);
	const raw = body["candidates"];
	if (!Array.isArray(raw)) fail(label);
	const candidates = raw.map((entry) => parseDeciderCandidate(entry, label));
	const specs = new Set(candidates.map((candidate) => candidate.spec));
	if (specs.size !== candidates.length) fail(label);
	return {
		selected: requiredString(body, "selected", label),
		resolved: requiredString(body, "resolved", label),
		candidates,
	};
}

export function parseDeciderListResponse(value: unknown): DeciderList {
	return parseDeciderList(value, "dalgona/decider/list");
}

export function parseDeciderSetResponse(value: unknown): DeciderList {
	return parseDeciderList(value, "dalgona/decider/set");
}

function parseDeciderCheckError(
	value: unknown,
	label: string,
): DeciderCheckError {
	const row = object(value, label);
	const kind = row["kind"];
	if (!isDeciderCheckKind(kind)) fail(label);
	return { kind, message: requiredString(row, "message", label) };
}

export function parseDeciderCheckResponse(value: unknown): DeciderCheck {
	const label = "dalgona/decider/check";
	const body = object(value, label);
	const ok = requiredBool(body, "ok", label);
	const elapsedMs = requiredNumber(body, "elapsedMs", label);
	if (!Number.isInteger(elapsedMs) || elapsedMs < 0) fail(label);
	const raw = body["error"];
	const error = raw === null ? undefined : parseDeciderCheckError(raw, label);
	if (ok === (error !== undefined)) fail(label);
	return {
		ok,
		model: requiredString(body, "model", label),
		elapsedMs,
		...(error === undefined ? {} : { error }),
	};
}

function requiredBlameVersion(source: Members, label: string): 1 {
	if (source["schemaVersion"] !== 1) fail(label);
	return 1;
}

function requiredNonEmptyString(
	source: Members,
	key: string,
	label: string,
): string {
	const value = requiredString(source, key, label);
	if (value.length === 0) fail(label);
	return value;
}

function requiredNonNegInt(
	source: Members,
	key: string,
	label: string,
): number {
	const value = requiredNumber(source, key, label);
	if (!Number.isInteger(value) || value < 0) fail(label);
	return value;
}

function optExactString(
	source: Members,
	key: string,
	label: string,
): string | undefined {
	const value = source[key];
	if (value === undefined) return undefined;
	if (typeof value !== "string") fail(label);
	return value;
}

function optMinInt(
	source: Members,
	key: string,
	min: number,
	label: string,
): number | undefined {
	const value = source[key];
	if (value === undefined) return undefined;
	if (typeof value !== "number" || !Number.isInteger(value) || value < min) {
		fail(label);
	}
	return value;
}

function parseBlameTargetKind(value: unknown, label: string): BlameTargetKind {
	if (value === "version" || value === "commit" || value === "working_tree") {
		return value;
	}
	fail(label);
}

function parseBlameLineEnding(value: unknown, label: string): BlameLineEnding {
	if (
		value === "none" ||
		value === "lf" ||
		value === "crlf" ||
		value === "cr" ||
		value === "mixed"
	) {
		return value;
	}
	fail(label);
}

function parseBlameCapturePolicy(
	value: unknown,
	label: string,
): BlameCapturePolicy {
	if (
		value === "captured" ||
		value === "masked" ||
		value === "excluded" ||
		value === "unavailable"
	) {
		return value;
	}
	fail(label);
}

function parseBlameSpanState(value: unknown, label: string): BlameSpanState {
	if (
		value === "exact" ||
		value === "candidate" ||
		value === "ambiguous" ||
		value === "unknown" ||
		value === "withheld" ||
		value === "unavailable"
	) {
		return value;
	}
	fail(label);
}

function parseBlameSpanEvidence(
	value: unknown,
	label: string,
): BlameSpanEvidence {
	if (
		value === "splice_lineage" ||
		value === "alias_lineage" ||
		value === "legacy_diff" ||
		value === "correspondence" ||
		value === "unattributed" ||
		value === "policy_withheld" ||
		value === "blob_unavailable"
	) {
		return value;
	}
	fail(label);
}

function parseBlameCommitState(
	value: unknown,
	label: string,
): BlameCommitState {
	if (
		value === "none" ||
		value === "restored" ||
		value === "complete" ||
		value === "partial" ||
		value === "unknown"
	) {
		return value;
	}
	fail(label);
}

function parseBlameInterference(
	value: unknown,
	label: string,
): BlameInterference {
	if (value === "coordinated_conflict" || value === "external_interference") {
		return value;
	}
	fail(label);
}

function parseBlamePathOp(value: unknown, label: string): BlamePathOp {
	if (
		value === "create" ||
		value === "update" ||
		value === "delete" ||
		value === "rename"
	) {
		return value;
	}
	fail(label);
}

function parseBlamePathState(value: unknown, label: string): BlamePathState {
	if (value === "before" || value === "after" || value === "unknown") {
		return value;
	}
	fail(label);
}

function parseBlameAliasKind(value: unknown, label: string): BlameAliasKind {
	if (
		value === "commit" ||
		value === "squash" ||
		value === "rebase" ||
		value === "amend" ||
		value === "cherry_pick" ||
		value === "post_rewrite"
	) {
		return value;
	}
	fail(label);
}

function parseBlameOrigin(value: unknown, label: string): BlameOrigin {
	const row = object(value, label);
	const turnId = optExactString(row, "turnId", label);
	const startSeq = optMinInt(row, "startSeq", 1, label);
	const startHash = optExactString(row, "startHash", label);
	const callId = optExactString(row, "callId", label);
	const invocationId = optExactString(row, "invocationId", label);
	return {
		threadId: requiredNonEmptyString(row, "threadId", label),
		...(turnId === undefined ? {} : { turnId }),
		...(startSeq === undefined ? {} : { startSeq }),
		...(startHash === undefined ? {} : { startHash }),
		...(callId === undefined ? {} : { callId }),
		...(invocationId === undefined ? {} : { invocationId }),
	};
}

function parseBlameAttribution(
	value: unknown,
	label: string,
): BlameAttribution {
	const row = object(value, label);
	const style = optExactString(row, "style", label);
	return {
		editId: requiredNonEmptyString(row, "editId", label),
		applicationId: requiredNonEmptyString(row, "applicationId", label),
		tool: requiredNonEmptyString(row, "tool", label),
		...(style === undefined ? {} : { style }),
		outcome: requiredString(row, "outcome", label),
		origin: parseBlameOrigin(row["origin"], label),
	};
}

function parseBlameSpan(value: unknown, label: string): BlameSpan {
	const row = object(value, label);
	const startLine = optMinInt(row, "startLine", 1, label);
	const endLine = optMinInt(row, "endLine", 1, label);
	const reason = optExactString(row, "reason", label);
	const sourceVersionId = optExactString(row, "sourceVersionId", label);
	let attributions: readonly BlameAttribution[] | undefined;
	if (row["attributions"] !== undefined) {
		if (!Array.isArray(row["attributions"])) fail(label);
		attributions = row["attributions"].map((entry) =>
			parseBlameAttribution(entry, label),
		);
	}
	return {
		startByte: requiredNonNegInt(row, "startByte", label),
		endByte: requiredNonNegInt(row, "endByte", label),
		...(startLine === undefined ? {} : { startLine }),
		...(endLine === undefined ? {} : { endLine }),
		state: parseBlameSpanState(row["state"], label),
		evidence: parseBlameSpanEvidence(row["evidence"], label),
		...(reason === undefined ? {} : { reason }),
		...(sourceVersionId === undefined ? {} : { sourceVersionId }),
		...(attributions === undefined ? {} : { attributions }),
	};
}

export function parseBlameQueryResponse(value: unknown): BlameQueryResult {
	const label = "dalgona/blame/query";
	const body = object(value, label);
	const rawSpans = body["spans"];
	if (!Array.isArray(rawSpans)) fail(label);
	const repoId = optExactString(body, "repoId", label);
	const fileId = optExactString(body, "fileId", label);
	const versionId = optExactString(body, "versionId", label);
	const commit = optExactString(body, "commit", label);
	const contentSha = optExactString(body, "contentSha", label);
	return {
		schemaVersion: requiredBlameVersion(body, label),
		workspaceId: requiredNonEmptyString(body, "workspaceId", label),
		...(repoId === undefined ? {} : { repoId }),
		targetKind: parseBlameTargetKind(body["targetKind"], label),
		path: requiredString(body, "path", label),
		...(fileId === undefined ? {} : { fileId }),
		...(versionId === undefined ? {} : { versionId }),
		...(commit === undefined ? {} : { commit }),
		...(contentSha === undefined ? {} : { contentSha }),
		totalBytes: requiredNonNegInt(body, "totalBytes", label),
		totalLines: requiredNonNegInt(body, "totalLines", label),
		validUtf8: requiredBool(body, "validUtf8", label),
		lineEnding: parseBlameLineEnding(body["lineEnding"], label),
		hasFinalNewline: requiredBool(body, "hasFinalNewline", label),
		capturePolicy: parseBlameCapturePolicy(body["capturePolicy"], label),
		spans: rawSpans.map((entry) => parseBlameSpan(entry, label)),
	};
}

function parseBlameSplice(value: unknown, label: string): BlameSplice {
	const row = object(value, label);
	return {
		beforeOffset: requiredNonNegInt(row, "beforeOffset", label),
		beforeLen: requiredNonNegInt(row, "beforeLen", label),
		afterOffset: requiredNonNegInt(row, "afterOffset", label),
		afterLen: requiredNonNegInt(row, "afterLen", label),
	};
}

function parseChangePathEntry(value: unknown, label: string): ChangePathEntry {
	const row = object(value, label);
	const fromPath = optExactString(row, "fromPath", label);
	const fileId = optExactString(row, "fileId", label);
	const outcome = optExactString(row, "outcome", label);
	const parentVersionId = optExactString(row, "parentVersionId", label);
	const resultVersionId = optExactString(row, "resultVersionId", label);
	const preSha = optExactString(row, "preSha", label);
	const postSha = optExactString(row, "postSha", label);
	const observedSha = optExactString(row, "observedSha", label);
	let splices: readonly BlameSplice[] | undefined;
	if (row["splices"] !== undefined) {
		if (!Array.isArray(row["splices"])) fail(label);
		splices = row["splices"].map((entry) => parseBlameSplice(entry, label));
	}
	return {
		path: requiredNonEmptyString(row, "path", label),
		...(fromPath === undefined ? {} : { fromPath }),
		...(fileId === undefined ? {} : { fileId }),
		op: parseBlamePathOp(row["op"], label),
		pathState: parseBlamePathState(row["pathState"], label),
		installed: requiredBool(row, "installed", label),
		...(outcome === undefined ? {} : { outcome }),
		...(parentVersionId === undefined ? {} : { parentVersionId }),
		...(resultVersionId === undefined ? {} : { resultVersionId }),
		...(preSha === undefined ? {} : { preSha }),
		...(postSha === undefined ? {} : { postSha }),
		...(observedSha === undefined ? {} : { observedSha }),
		totalBytes: requiredNonNegInt(row, "totalBytes", label),
		capturePolicy: parseBlameCapturePolicy(row["capturePolicy"], label),
		...(splices === undefined ? {} : { splices }),
	};
}

export function parseChangeReadResponse(value: unknown): ChangeReadResult {
	const label = "dalgona/change/read";
	const body = object(value, label);
	const rawPaths = body["paths"];
	if (!Array.isArray(rawPaths)) fail(label);
	const repoId = optExactString(body, "repoId", label);
	const style = optExactString(body, "style", label);
	const legacy = optBool(body, "legacy", label);
	const interference =
		body["interference"] === undefined
			? undefined
			: parseBlameInterference(body["interference"], label);
	const supersededBy = optExactString(body, "supersededBy", label);
	const restoresApplicationId = optExactString(
		body,
		"restoresApplicationId",
		label,
	);
	const recordedAt = optExactString(body, "recordedAt", label);
	return {
		schemaVersion: requiredBlameVersion(body, label),
		editId: requiredNonEmptyString(body, "editId", label),
		applicationId: requiredNonEmptyString(body, "applicationId", label),
		workspaceId: requiredNonEmptyString(body, "workspaceId", label),
		...(repoId === undefined ? {} : { repoId }),
		origin: parseBlameOrigin(body["origin"], label),
		tool: requiredNonEmptyString(body, "tool", label),
		...(style === undefined ? {} : { style }),
		outcome: requiredString(body, "outcome", label),
		commitState: parseBlameCommitState(body["commitState"], label),
		installed: requiredBool(body, "installed", label),
		...(legacy === undefined ? {} : { legacy }),
		...(interference === undefined ? {} : { interference }),
		...(supersededBy === undefined ? {} : { supersededBy }),
		...(restoresApplicationId === undefined ? {} : { restoresApplicationId }),
		...(recordedAt === undefined ? {} : { recordedAt }),
		paths: rawPaths.map((entry) => parseChangePathEntry(entry, label)),
	};
}

function parseBlamePromptRef(value: unknown, label: string): BlamePromptRef {
	const row = object(value, label);
	const threadId = optExactString(row, "threadId", label);
	const turnId = optExactString(row, "turnId", label);
	const itemId = optExactString(row, "itemId", label);
	const seq = optMinInt(row, "seq", 1, label);
	const hash = optExactString(row, "hash", label);
	const kind = optExactString(row, "kind", label);
	const truncated = optBool(row, "truncated", label);
	const text = optExactString(row, "text", label);
	return {
		...(threadId === undefined ? {} : { threadId }),
		...(turnId === undefined ? {} : { turnId }),
		...(itemId === undefined ? {} : { itemId }),
		...(seq === undefined ? {} : { seq }),
		...(hash === undefined ? {} : { hash }),
		...(kind === undefined ? {} : { kind }),
		available: requiredBool(row, "available", label),
		bytes: requiredNonNegInt(row, "bytes", label),
		...(truncated === undefined ? {} : { truncated }),
		...(text === undefined ? {} : { text }),
	};
}

function parseBlamePlanItem(value: unknown, label: string): BlamePlanItem {
	const row = object(value, label);
	return {
		text: requiredString(row, "text", label),
		status: requiredString(row, "status", label),
	};
}

function parseBlamePlanRef(value: unknown, label: string): BlamePlanRef {
	const row = object(value, label);
	const threadId = optExactString(row, "threadId", label);
	const turnId = optExactString(row, "turnId", label);
	const callId = optExactString(row, "callId", label);
	const seq = optMinInt(row, "seq", 1, label);
	const hash = optExactString(row, "hash", label);
	const truncated = optBool(row, "truncated", label);
	let items: readonly BlamePlanItem[] | undefined;
	if (row["items"] !== undefined) {
		if (!Array.isArray(row["items"])) fail(label);
		items = row["items"].map((entry) => parseBlamePlanItem(entry, label));
	}
	return {
		...(threadId === undefined ? {} : { threadId }),
		...(turnId === undefined ? {} : { turnId }),
		...(callId === undefined ? {} : { callId }),
		...(seq === undefined ? {} : { seq }),
		...(hash === undefined ? {} : { hash }),
		available: requiredBool(row, "available", label),
		itemCount: requiredNonNegInt(row, "itemCount", label),
		...(truncated === undefined ? {} : { truncated }),
		...(items === undefined ? {} : { items }),
	};
}

function parseBlameToolCallRef(
	value: unknown,
	label: string,
): BlameToolCallRef {
	const row = object(value, label);
	const turnId = optExactString(row, "turnId", label);
	const callId = optExactString(row, "callId", label);
	const style = optExactString(row, "style", label);
	const startSeq = optMinInt(row, "startSeq", 1, label);
	const startHash = optExactString(row, "startHash", label);
	const completedSeq = optMinInt(row, "completedSeq", 1, label);
	const completedHash = optExactString(row, "completedHash", label);
	return {
		threadId: requiredNonEmptyString(row, "threadId", label),
		...(turnId === undefined ? {} : { turnId }),
		...(callId === undefined ? {} : { callId }),
		tool: requiredNonEmptyString(row, "tool", label),
		...(style === undefined ? {} : { style }),
		...(startSeq === undefined ? {} : { startSeq }),
		...(startHash === undefined ? {} : { startHash }),
		...(completedSeq === undefined ? {} : { completedSeq }),
		...(completedHash === undefined ? {} : { completedHash }),
		outcome: requiredString(row, "outcome", label),
	};
}

function parseBlameDiffEntry(value: unknown, label: string): BlameDiffEntry {
	const row = object(value, label);
	const withheld = optBool(row, "withheld", label);
	const unavailable = optBool(row, "unavailable", label);
	const truncated = optBool(row, "truncated", label);
	const diff = optExactString(row, "diff", label);
	return {
		path: requiredNonEmptyString(row, "path", label),
		op: requiredString(row, "op", label),
		capturePolicy: parseBlameCapturePolicy(row["capturePolicy"], label),
		...(withheld === undefined ? {} : { withheld }),
		...(unavailable === undefined ? {} : { unavailable }),
		...(truncated === undefined ? {} : { truncated }),
		...(diff === undefined ? {} : { diff }),
	};
}

export function parseBlameContextReadResponse(
	value: unknown,
): BlameContextReadResult {
	const label = "dalgona/blame/context/read";
	const body = object(value, label);
	const repoId = optExactString(body, "repoId", label);
	let diffs: readonly BlameDiffEntry[] | undefined;
	if (body["diffs"] !== undefined) {
		if (!Array.isArray(body["diffs"])) fail(label);
		diffs = body["diffs"].map((entry) => parseBlameDiffEntry(entry, label));
	}
	return {
		schemaVersion: requiredBlameVersion(body, label),
		editId: requiredNonEmptyString(body, "editId", label),
		applicationId: requiredNonEmptyString(body, "applicationId", label),
		workspaceId: requiredNonEmptyString(body, "workspaceId", label),
		...(repoId === undefined ? {} : { repoId }),
		origin: parseBlameOrigin(body["origin"], label),
		promptRef: parseBlamePromptRef(body["promptRef"], label),
		planRef: parseBlamePlanRef(body["planRef"], label),
		toolCallRef: parseBlameToolCallRef(body["toolCallRef"], label),
		...(diffs === undefined ? {} : { diffs }),
	};
}

function parseBlameThreadWatermark(
	value: unknown,
	label: string,
): BlameThreadWatermark {
	const row = object(value, label);
	const verifiedHash = optExactString(row, "verifiedHash", label);
	const damagedSeq = optMinInt(row, "damagedSeq", 1, label);
	return {
		threadId: requiredNonEmptyString(row, "threadId", label),
		status: requiredString(row, "status", label),
		headSeq: requiredNonNegInt(row, "headSeq", label),
		verifiedSeq: requiredNonNegInt(row, "verifiedSeq", label),
		...(verifiedHash === undefined ? {} : { verifiedHash }),
		...(damagedSeq === undefined ? {} : { damagedSeq }),
	};
}

function parseBlameAliasWatermark(
	value: unknown,
	label: string,
): BlameAliasWatermark {
	const row = object(value, label);
	const verifiedHash = optExactString(row, "verifiedHash", label);
	const damagedSeq = optMinInt(row, "damagedSeq", 1, label);
	return {
		status: requiredString(row, "status", label),
		verifiedSeq: requiredNonNegInt(row, "verifiedSeq", label),
		...(verifiedHash === undefined ? {} : { verifiedHash }),
		...(damagedSeq === undefined ? {} : { damagedSeq }),
		aliasCount: requiredNonNegInt(row, "aliasCount", label),
	};
}

export function parseBlameStatusResponse(value: unknown): BlameStatusResult {
	const label = "dalgona/blame/status";
	const body = object(value, label);
	const rawThreads = body["threads"];
	if (!Array.isArray(rawThreads)) fail(label);
	const workspaceId = optExactString(body, "workspaceId", label);
	const repoId = optExactString(body, "repoId", label);
	return {
		schemaVersion: requiredBlameVersion(body, label),
		...(workspaceId === undefined ? {} : { workspaceId }),
		...(repoId === undefined ? {} : { repoId }),
		threadCount: requiredNonNegInt(body, "threadCount", label),
		damagedThreadCount: requiredNonNegInt(body, "damagedThreadCount", label),
		editCount: requiredNonNegInt(body, "editCount", label),
		applicationCount: requiredNonNegInt(body, "applicationCount", label),
		installedApplicationCount: requiredNonNegInt(
			body,
			"installedApplicationCount",
			label,
		),
		legacyApplicationCount: requiredNonNegInt(
			body,
			"legacyApplicationCount",
			label,
		),
		versionCount: requiredNonNegInt(body, "versionCount", label),
		fileCount: requiredNonNegInt(body, "fileCount", label),
		aliasCount: requiredNonNegInt(body, "aliasCount", label),
		excludedPathCount: requiredNonNegInt(body, "excludedPathCount", label),
		threads: rawThreads.map((entry) => parseBlameThreadWatermark(entry, label)),
		aliasWatermark: parseBlameAliasWatermark(body["aliasWatermark"], label),
	};
}

function parseBlameAliasFileEntry(
	value: unknown,
	label: string,
): BlameAliasFileEntry {
	const row = object(value, label);
	const fromPath = optExactString(row, "fromPath", label);
	const fileId = optExactString(row, "fileId", label);
	const sourceVersionId = optExactString(row, "sourceVersionId", label);
	const resultVersionId = optExactString(row, "resultVersionId", label);
	const blobSha = optExactString(row, "blobSha", label);
	return {
		path: requiredNonEmptyString(row, "path", label),
		...(fromPath === undefined ? {} : { fromPath }),
		...(fileId === undefined ? {} : { fileId }),
		op: parseBlamePathOp(row["op"], label),
		...(sourceVersionId === undefined ? {} : { sourceVersionId }),
		...(resultVersionId === undefined ? {} : { resultVersionId }),
		...(blobSha === undefined ? {} : { blobSha }),
		capturePolicy: parseBlameCapturePolicy(row["capturePolicy"], label),
		survivingCount: requiredNonNegInt(row, "survivingCount", label),
	};
}

export function parseBlameAliasRecordResponse(
	value: unknown,
): BlameAliasRecordResult {
	const label = "dalgona/blame/alias/record";
	const body = object(value, label);
	const rawFiles = body["files"];
	if (!Array.isArray(rawFiles)) fail(label);
	const repoId = optExactString(body, "repoId", label);
	return {
		schemaVersion: requiredBlameVersion(body, label),
		aliasId: requiredNonEmptyString(body, "aliasId", label),
		workspaceId: requiredNonEmptyString(body, "workspaceId", label),
		...(repoId === undefined ? {} : { repoId }),
		kind: parseBlameAliasKind(body["kind"], label),
		targetCommit: requiredNonEmptyString(body, "targetCommit", label),
		replayed: requiredBool(body, "replayed", label),
		files: rawFiles.map((entry) => parseBlameAliasFileEntry(entry, label)),
	};
}
