import type {
	DocSpan,
	DocumentStateView,
	FigureReadParams,
	FigureReadResult,
	QuestionFact,
	TranscriptItem,
} from "#lib/types.ts";
import type { RowPresentation } from "#lib/verbosity.ts";

export interface RowProps {
	readonly item: TranscriptItem;
	readonly running: boolean;
	readonly awaiting: ReadonlySet<string>;
	readonly threadId?: string | null;
	readonly questionFact?: QuestionFact | undefined;
	readonly onAnnounce?: ((text: string) => void) | undefined;
	readonly presentation?: RowPresentation;
	readonly onOpen?: () => void;
	readonly onFork?: ((turnId: string) => void) | undefined;
	readonly onRewind?: ((turnId: string) => void) | undefined;
	readonly document?: DocumentStateView | null;
	readonly onReadFigure?:
		| ((params: FigureReadParams) => Promise<FigureReadResult>)
		| undefined;
	readonly onCopySpanSource?:
		| ((threadId: string, itemId: string, span: DocSpan) => Promise<string>)
		| undefined;
	readonly onInspectFlow?:
		| ((symbol?: string, path?: string) => void)
		| undefined;
	readonly onInspectBlame?: ((path: string) => void) | undefined;
}
