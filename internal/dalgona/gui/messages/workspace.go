package messages

import (
	"strconv"
	"strings"
)

func ManageOpenWorkspace(endpoint string) string {
	return strings.Replace("Open this thread's workspace with read and write access. The daemon on {endpoint} asks you to allow it, then browses the thread's runner, local or remote.", "{endpoint}", endpoint, 1)
}

func ManageWaitingWorkspace(endpoint string) string {
	return strings.Replace("Waiting for your workspace decision on {endpoint}…", "{endpoint}", endpoint, 1)
}

func ManageRemove(name string) string {
	return strings.Replace("Remove {name}", "{name}", name, 1)
}

func ManageRename(name string) string {
	return strings.Replace("Rename {name}", "{name}", name, 1)
}

func ManageConfirmRemoval(scope, path string) string {
	return strings.NewReplacer(
		"{scope}", scope,
		"{path}", path,
	).Replace("Remove {scope} on {path}?")
}

func ManageCopied(path string) string {
	return strings.Replace("Copied {path}", "{path}", path, 1)
}

func ManageReadOnly(detail string) string {
	return strings.Replace("{detail} · read-only", "{detail}", detail, 1)
}

func ManageFolderFailed(cause string) string {
	return strings.Replace("The folder did not list: {cause}", "{cause}", cause, 1)
}

func ManageUnsaved(path string) string {
	return strings.Replace("{path} has unsaved changes.", "{path}", path, 1)
}

func ManageWorkspaceUpdated(endpoint string) string {
	return strings.Replace("Workspace updated on {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageBytes(size uint64) string {
	if size == 1 {
		return "1 byte"
	}
	return strings.Replace("{size} bytes", "{size}", strconv.FormatUint(size, 10), 1)
}

func ManageWorkspaceFailed(cause string) string {
	return strings.Replace("The workspace did not open: {cause}", "{cause}", cause, 1)
}

func ManageLoadingRunner(endpoint string) string {
	return strings.Replace("Loading runner status from {endpoint}…", "{endpoint}", endpoint, 1)
}

func ManageRunnerFailed(cause string) string {
	return strings.Replace("Runner status did not load: {cause}", "{cause}", cause, 1)
}

func ManageGarbageCollected(endpoint string, boxes int) string {
	return strings.Replace(counted(boxes, "Garbage collection on {endpoint} removed 1 box", "Garbage collection on {endpoint} removed {count} boxes"), "{endpoint}", endpoint, 1)
}

func ManagePreviewCollection(endpoint string) string {
	return strings.Replace("Preview lists boxes on {endpoint} that no live thread uses. Nothing is removed until you confirm that exact list.", "{endpoint}", endpoint, 1)
}

func ManageRunners(endpoint string) string {
	return strings.Replace("Runners on {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageRunner(name, service, availability, capabilities string) string {
	return strings.NewReplacer(
		"{name}", name,
		"{service}", service,
		"{availability}", availability,
		"{capabilities}", capabilities,
	).Replace("{name} · {service} · {availability} · {capabilities}")
}

func ManageWorkspaceRoot(path string) string {
	return strings.Replace("Workspace root: {path}", "{path}", path, 1)
}

func ManageRunnerChanges(endpoint string) string {
	return strings.Replace("Runner configuration changes on {endpoint} apply to threads created afterwards; this open thread keeps its current binding.", "{endpoint}", endpoint, 1)
}

func ManageMappedRoot(path, workspace, box string) string {
	return strings.NewReplacer(
		"{path}", path,
		"{workspace}", workspace,
		"{box}", box,
	).Replace("Workspace root: {path} on this endpoint, mapped to {workspace} in box {box}")
}

func ManageSharedThreads(threads string) string {
	return strings.Replace("shared with {threads}", "{threads}", threads, 1)
}

func ManageBinding(state, runner, sharing, revision string) string {
	return strings.NewReplacer(
		"{state}", state,
		"{runner}", runner,
		"{sharing}", sharing,
		"{revision}", revision,
	).Replace("Binding {state} on runner {runner}, {sharing}; binding revision {revision}.")
}

func ManageNoCandidates(endpoint string) string {
	return strings.Replace("No box is eligible for removal on {endpoint}.", "{endpoint}", endpoint, 1)
}

func ManageCandidate(box, service, threads, reason string) string {
	return strings.NewReplacer(
		"{box}", box,
		"{service}", service,
		"{threads}", threads,
		"{reason}", reason,
	).Replace("{box} on runner service {service} · threads {threads} · {reason}")
}

func ManageConfirmCollection(boxes int, endpoint string) string {
	return strings.Replace(counted(boxes, "Confirming removes 1 box on {endpoint} and every file inside it:", "Confirming removes these {count} boxes on {endpoint} and every file inside them:"), "{endpoint}", endpoint, 1)
}

func ManageRemoveBoxes(boxes int, endpoint string) string {
	return strings.Replace(counted(boxes, "Remove 1 box on {endpoint}", "Remove {count} boxes on {endpoint}"), "{endpoint}", endpoint, 1)
}

func ManageRemovalFailed(box, reason string) string {
	return strings.NewReplacer(
		"{box}", box,
		"{reason}", reason,
	).Replace("Box {box} was not removed ({reason}).")
}

func ManageBoxesRemoved(count int, boxes string) string {
	return strings.Replace(counted(count, "The daemon removed 1 box: {boxes}.", "The daemon removed {count} boxes: {boxes}."), "{boxes}", boxes, 1)
}

func ManageBoxCheckFailed(cause string) string {
	return strings.Replace("Could not check whether archiving destroys a remote box: {cause}", "{cause}", cause, 1)
}

func ManageSharedBox(box string, threads int) string {
	return strings.NewReplacer(
		"{box}", box,
		"{threads}", counted(threads, "1 other thread", "{count} other threads"),
	).Replace("Box {box} stays for {threads}.")
}

func ManageLastThread(box, runner string) string {
	return strings.NewReplacer(
		"{box}", box,
		"{runner}", runner,
	).Replace("This is the last thread bound to box {box} on runner {runner}. Archiving destroys that box and every file in it that was not pulled. Pull first to keep its changes.")
}

func ManagePullConfirmation(destination, endpoint string) string {
	return strings.NewReplacer(
		"{destination}", destination,
		"{endpoint}", endpoint,
	).Replace("Pull applies the box's changes to {destination} on the {endpoint} host. Applying that diff changes the destination workspace. Conflicts stay as three-way conflict markers; nothing is rolled back.")
}

func ManagePullDone(phase, completed string) string {
	return strings.NewReplacer(
		"{phase}", phase,
		"{completed}", completed,
	).Replace("Pull: {phase}, {completed} done")
}

func ManagePullProgress(phase, completed, total string) string {
	return strings.NewReplacer(
		"{phase}", phase,
		"{completed}", completed,
		"{total}", total,
	).Replace("Pull: {phase}, {completed} of {total}")
}

func ManageChangedPaths(paths string) string {
	return strings.Replace("Changed:\n{paths}", "{paths}", paths, 1)
}

func ManageConflicts(paths string) string {
	return strings.Replace("Conflicts left in the workspace; resolve them by hand:\n{paths}", "{paths}", paths, 1)
}

func ManagePullResult(code, changed, conflicts int) string {
	return strings.NewReplacer(
		"{code}", strconv.Itoa(code),
		"{changed}", counted(changed, "1 changed path", "{count} changed paths"),
		"{conflicts}", counted(conflicts, "1 conflicted path", "{count} conflicted paths"),
	).Replace("Pull finished with exit code {code}: {changed}, {conflicts}.")
}
