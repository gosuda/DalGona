package patch

import (
	"context"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

type conflictObservation struct {
	file        *stagedFile
	absPath     string
	displayPath string
	expectedSHA string
	observedSHA string
}

func emitNoopReceipt(ctx context.Context, env tool.Env, style Style) {
	if env.RecordReceipt == nil {
		return
	}
	_, _ = env.RecordReceipt(ctx, tool.EditReceipt{
		Style:   string(style),
		Outcome: tool.ReceiptNoop,
		Commit:  tool.CommitNone,
	})
}

func emitConflictReceipt(ctx context.Context, env tool.Env, batch stagedBatch, obs conflictObservation) {
	if env.RecordReceipt == nil {
		return
	}
	kind, winner := pathLocks.classifyConflict(obs.absPath, obs.expectedSHA, obs.observedSHA)
	paths := make([]tool.PathReceipt, 0, len(batch.files))
	for _, f := range batch.files {
		pr := basePathReceipt(f, tool.PathBefore, tool.ReceiptNone)
		if f == obs.file {
			pr.ObservedSHA = obs.observedSHA
			pr.Outcome = tool.ReceiptConflict
		}
		paths = append(paths, pr)
	}
	_, _ = env.RecordReceipt(ctx, tool.EditReceipt{
		Style:        string(batch.style),
		Outcome:      tool.ReceiptConflict,
		Commit:       tool.CommitNone,
		Interference: kind,
		SupersededBy: winner,
		Paths:        paths,
	})
}

func emitPreWriteFailureReceipt(ctx context.Context, env tool.Env, batch stagedBatch) {
	if env.RecordReceipt == nil {
		return
	}
	paths := make([]tool.PathReceipt, 0, len(batch.files))
	for _, f := range batch.files {
		paths = append(paths, basePathReceipt(f, tool.PathBefore, tool.ReceiptNone))
	}
	_, _ = env.RecordReceipt(ctx, tool.EditReceipt{
		Style:   string(batch.style),
		Outcome: tool.ReceiptNone,
		Commit:  tool.CommitNone,
		Paths:   paths,
	})
}

func emitSettledReceipt(ctx context.Context, env tool.Env, batch stagedBatch, outcome tool.Outcome, ok bool) {
	batchOutcome := mapSettledOutcome(outcome.Commit, ok)
	stateMap := make(map[string]string, len(outcome.Paths))
	for _, ps := range outcome.Paths {
		stateMap[ps.Path] = ps.State
	}
	paths := make([]tool.PathReceipt, 0, len(batch.files))
	for _, f := range batch.files {
		pState := resolveSettledFileState(f, stateMap, outcome.Commit, ok)
		pOut := mapSettledPathOutcome(pState, batchOutcome)
		pr := basePathReceipt(f, pState, pOut)
		if pState == tool.PathAfter {
			pr.Splices = resolvedFileByteSplices(f, env.ExcludeCapture)
		}
		paths = append(paths, pr)
	}
	var appID string
	if env.RecordReceipt != nil {
		appID, _ = env.RecordReceipt(ctx, tool.EditReceipt{
			Style:   string(batch.style),
			Outcome: batchOutcome,
			Commit:  outcome.Commit,
			Paths:   paths,
		})
	}
	if appID != "" {
		recordCommittedTransitions(batch.files, paths, appID)
	}
}

func recordCommittedTransitions(files []*stagedFile, receipts []tool.PathReceipt, appID string) {
	for i, f := range files {
		if i >= len(receipts) || receipts[i].PathState != tool.PathAfter {
			continue
		}
		if f.renameTo != "" {
			pathLocks.recordTransition(f.absolute, f.beforeSHA, "", appID)
			pathLocks.recordTransition(f.renameAbs, "", f.afterSHA, appID)
			continue
		}
		afterSHA := f.afterSHA
		if f.deleted {
			afterSHA = ""
		}
		pathLocks.recordTransition(f.absolute, f.beforeSHA, afterSHA, appID)
	}
}

func basePathReceipt(f *stagedFile, pState string, pOut tool.ReceiptOutcome) tool.PathReceipt {
	targetPath := f.path
	fromPath := ""
	op := classifyStagedOp(f)
	if f.renameTo != "" {
		targetPath = f.renameTo
		fromPath = f.path
	}
	postSHA := f.afterSHA
	afterBytes := len(f.after)
	if f.deleted {
		postSHA = ""
		afterBytes = 0
	}
	return tool.PathReceipt{
		Path:        targetPath,
		FromPath:    fromPath,
		Op:          op,
		PreSHA:      f.beforeSHA,
		PostSHA:     postSHA,
		BeforeBytes: len(f.before),
		AfterBytes:  afterBytes,
		PathState:   pState,
		Outcome:     pOut,
	}
}

func classifyStagedOp(f *stagedFile) tool.EditOp {
	switch {
	case !f.exists:
		return tool.EditOpCreate
	case f.deleted:
		return tool.EditOpDelete
	case f.renameTo != "":
		return tool.EditOpRename
	default:
		return tool.EditOpUpdate
	}
}

func isReceiptExcluded(f *stagedFile, exclude func(string) bool) bool {
	if exclude == nil {
		return false
	}
	return exclude(f.path) || (f.renameTo != "" && exclude(f.renameTo))
}

func resolvedFileByteSplices(f *stagedFile, exclude func(string) bool) []tool.ByteSplice {
	if isReceiptExcluded(f, exclude) {
		return nil
	}
	if f.deleted {
		return nonEmptySingleSplice(len(f.before), 0)
	}
	if !f.exists {
		return nonEmptySingleSplice(0, len(f.after))
	}
	if len(f.byteSplices) > 0 && tool.VerifyByteSplices(f.before, f.after, f.byteSplices) {
		return f.byteSplices
	}
	return tool.DiffByteSplices(f.before, f.after)
}

func nonEmptySingleSplice(deleted, inserted int) []tool.ByteSplice {
	if deleted == 0 && inserted == 0 {
		return nil
	}
	return []tool.ByteSplice{{Offset: 0, Deleted: deleted, Inserted: inserted}}
}

func mapSettledOutcome(commit tool.CommitState, ok bool) tool.ReceiptOutcome {
	if ok {
		return tool.ReceiptComplete
	}
	switch commit {
	case tool.CommitComplete:
		return tool.ReceiptCompleteWithError
	case tool.CommitPartial:
		return tool.ReceiptPartial
	case tool.CommitRestored:
		return tool.ReceiptRestored
	case tool.CommitNone:
		return tool.ReceiptNone
	case tool.CommitUnknown:
		return tool.ReceiptIndeterminate
	default:
		return tool.ReceiptIndeterminate
	}
}

func resolveSettledFileState(f *stagedFile, stateMap map[string]string, commit tool.CommitState, ok bool) string {
	if ok || commit == tool.CommitComplete {
		return tool.PathAfter
	}
	if commit == tool.CommitNone || commit == tool.CommitRestored {
		return tool.PathBefore
	}
	if f.renameTo != "" {
		return resolveRenameSettledState(stateMap[f.path], stateMap[f.renameTo])
	}
	if st, exists := stateMap[f.path]; exists {
		return st
	}
	return tool.PathUnknown
}

func resolveRenameSettledState(srcState, dstState string) string {
	if srcState == tool.PathAfter && dstState == tool.PathAfter {
		return tool.PathAfter
	}
	if srcState == tool.PathBefore && dstState == tool.PathBefore {
		return tool.PathBefore
	}
	return tool.PathUnknown
}

func mapSettledPathOutcome(pState string, batchOutcome tool.ReceiptOutcome) tool.ReceiptOutcome {
	switch pState {
	case tool.PathAfter:
		if batchOutcome == tool.ReceiptComplete {
			return tool.ReceiptComplete
		}
		return tool.ReceiptCompleteWithError
	case tool.PathBefore:
		if batchOutcome == tool.ReceiptRestored || batchOutcome == tool.ReceiptPartial {
			return tool.ReceiptRestored
		}
		return tool.ReceiptNone
	default:
		return tool.ReceiptIndeterminate
	}
}
