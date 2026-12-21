package messages

import (
	"strconv"
	"strings"
)

func FindNext(matches int) string {
	return counted(matches, "Find next (1 match)", "Find next ({count} matches)")
}

func RemoteSaveHint(name string) string {
	return strings.Replace("Save writes [remotes.{name}] to this computer's settings; the endpoint starts Idle.", "{name}", name, 1)
}

func RenameTo(name string) string {
	return strings.Replace("Rename {name} to", "{name}", name, 1)
}

func EnvironmentValue(key string) string {
	return strings.Replace("Value of {key}", "{key}", key, 1)
}

func ThreadRenamed(title string) string {
	return strings.Replace("Thread renamed to {title}", "{title}", title, 1)
}

func ManageSignedOut(provider string) string {
	return strings.Replace("{provider}: not logged in.", "{provider}", provider, 1)
}

func ManageSignedIn(provider, account string) string {
	return strings.NewReplacer(
		"{provider}", provider,
		"{account}", account,
	).Replace("{provider}: logged in as {account}.")
}

func ManageRetrySignIn(method string) string {
	return strings.Replace("Try again with {method}", "{method}", method, 1)
}

func ManageSignOut(provider string) string {
	return strings.Replace("Log out of {provider}", "{provider}", provider, 1)
}

func ManageSignInWith(method string) string {
	return strings.Replace("Log in with {method}", "{method}", method, 1)
}

func ManageSubmit(field string) string {
	return strings.Replace("Submit {field}", "{field}", field, 1)
}

func ManageStopSignInFailed(cause string) string {
	return strings.Replace("Could not stop login: {cause}", "{cause}", cause, 1)
}

func ManageBrowserFailed(cause string) string {
	return strings.Replace("The browser did not open: {cause}", "{cause}", cause, 1)
}

func ManageSignInUnavailable(reason string) string {
	return strings.Replace("Login is unavailable: {reason}", "{reason}", reason, 1)
}

func ManageSignInMethodsFailed(cause string) string {
	return strings.Replace("Login methods did not load: {cause}", "{cause}", cause, 1)
}

func ManageNoSignInTarget(provider string) string {
	return strings.Replace("The daemon offers no login target for {provider}.", "{provider}", provider, 1)
}

func ManageSignInFailed(cause string) string {
	return strings.Replace("Login failed: {cause}", "{cause}", cause, 1)
}

func ManageSignInCode(code string) string {
	return strings.Replace("Code: {code}", "{code}", code, 1)
}

func ManageSignInExpires(time string) string {
	return strings.Replace("Expires at {time}", "{time}", time, 1)
}

func ManageDiagnosticsBlocked(endpoint, phase string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{phase}", phase,
	).Replace("{endpoint} is {phase}. Remote diagnostics need that endpoint connected; local results never stand in for it.")
}

func ManageDiagnose(endpoint, phase string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{phase}", phase,
	).Replace("Diagnose {endpoint} · {phase}")
}

func ManageChecksFailed(endpoint, cause string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{cause}", cause,
	).Replace("Checks failed for {endpoint}: {cause}")
}

func ManageExportFailed(cause string) string {
	return strings.Replace("Export failed: {cause}", "{cause}", cause, 1)
}

func ManageChecks(mode, endpoint string, local bool) string {
	message := "{mode} checks for {endpoint}"
	if local {
		message = "{mode} checks for {endpoint} (run on this computer while the daemon is not connected)"
	}
	return strings.NewReplacer("{mode}", mode, "{endpoint}", endpoint).Replace(message)
}

func ManageDiagnosticsHeading(endpoint, mode string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{mode}", mode).Replace("dalgona diagnostics for {endpoint} ({mode})\n")
}

func ManageExitCode(code int) string {
	return strings.Replace("Exit code {code}", "{code}", strconv.Itoa(code), 1)
}

func ManageRunningChecks(mode, endpoint string) string {
	return strings.NewReplacer(
		"{mode}", mode,
		"{endpoint}", endpoint,
	).Replace("Running {mode} checks for {endpoint}…")
}

func ManageDiagnosticsFinished(endpoint string) string {
	return strings.Replace("Diagnostics finished for {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageEndpointCount(configured, limit int) string {
	return strings.NewReplacer(
		"{configured}", strconv.Itoa(configured),
		"{limit}", strconv.Itoa(limit),
	).Replace("{configured} of {limit} configured")
}

func ManageCloudFailed(action, endpoint string) string {
	return strings.NewReplacer(
		"{action}", action,
		"{endpoint}", endpoint,
	).Replace("{action} for {endpoint} failed")
}

func ManageCloudFinished(action, endpoint string) string {
	return strings.NewReplacer(
		"{action}", action,
		"{endpoint}", endpoint,
	).Replace("{action} for {endpoint} finished")
}

func ManageEndpointLimits(configured, limit, live int) string {
	return strings.NewReplacer(
		"{configured}", strconv.Itoa(configured),
		"{limit}", strconv.Itoa(limit),
		"{live}", strconv.Itoa(live),
	).Replace("{configured} of {limit} endpoints configured; at most {live} stay connected at once.")
}

func ManageEndpointLimit(limit int) string {
	return strings.Replace("The {limit}-endpoint limit is reached; remove a remote from settings before adding another.", "{limit}", strconv.Itoa(limit), 1)
}

func ManageCloudApplied(folder string) string {
	return strings.Replace("Cloud pull applied the box's changes to {folder}.", "{folder}", folder, 1)
}

func ManageCloudStarting(action string) string {
	return strings.Replace("{action} is starting", "{action}", action, 1)
}

func ManageCloudProgress(action, phase string, done, total uint64) string {
	return strings.NewReplacer(
		"{action}", action,
		"{phase}", phase,
		"{done}", strconv.FormatUint(done, 10),
		"{total}", strconv.FormatUint(total, 10),
	).Replace("{action}: {phase} ({done} of {total})")
}

func ManageCloudStop(action string) string {
	return strings.Replace("Stop {action}", "{action}", action, 1)
}

func ManageCloudPull(remote string) string {
	return strings.Replace("Cloud pull {remote}", "{remote}", remote, 1)
}

func ManageCloudUp(remote string) string {
	return strings.Replace("Cloud up {remote}", "{remote}", remote, 1)
}

func ManageRemoveRemoteBox(remote string) string {
	return strings.Replace("Remove box of {remote}", "{remote}", remote, 1)
}

func ManageRemoveBox(box string) string {
	return strings.Replace("Remove box {box}", "{box}", box, 1)
}

func ManageRemoteReadFailed(cause string) string {
	return strings.Replace("The remote configuration could not be read: {cause}", "{cause}", cause, 1)
}

func ManageCloudPullConfirmation(box, service string) string {
	return strings.NewReplacer(
		"{box}", box,
		"{service}", service,
	).Replace("Cloud pull reads the changes in box {box} on {service} and applies them to the folder you choose on this computer. Applying them changes that folder.")
}

func ManageRemoveBoxConfirmation(box, service, remote string) string {
	return strings.NewReplacer(
		"{box}", box,
		"{service}", service,
		"{remote}", remote,
	).Replace("Remove box {box} on {service} for {remote}? Removal destroys the remote daemon's journal and every thread stored in that box. Pull first to keep its files.")
}

func ManageFolder(folder string) string {
	return strings.Replace("Folder: {folder}", "{folder}", folder, 1)
}

func ManageEditRemote(remote string) string {
	return strings.Replace("Edit remote {remote}", "{remote}", remote, 1)
}

func ManageNotSaved(cause string) string {
	return strings.Replace("Not saved: {cause}", "{cause}", cause, 1)
}

func ManageRestartFailed(endpoint string) string {
	return strings.Replace("Restart of the daemon at {endpoint} failed", "{endpoint}", endpoint, 1)
}

func ManageRestarted(endpoint string) string {
	return strings.Replace("The daemon at {endpoint} restarted", "{endpoint}", endpoint, 1)
}

func ManageRestartError(cause string) string {
	return strings.Replace("Restart failed: {cause}", "{cause}", cause, 1)
}

func ManageInterruptRestart(remote string) string {
	return strings.Replace("Interrupt turns and restart {remote}", "{remote}", remote, 1)
}

func ManageReadingIdentity(endpoint string) string {
	return strings.Replace("Reading the identity of the daemon at {endpoint}…", "{endpoint}", endpoint, 1)
}

func ManageRestarting(endpoint string) string {
	return strings.Replace("Restarting the daemon at {endpoint}…", "{endpoint}", endpoint, 1)
}

func ManageReconnecting(endpoint, remote string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{remote}", remote,
	).Replace("The daemon at {endpoint} restarted. {remote} reconnects now.")
}

func ManageConnect(endpoint string) string {
	return strings.Replace("Connect {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageDisconnect(endpoint string) string {
	return strings.Replace("Disconnect {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageEdit(name string) string {
	return strings.Replace("Edit {name}", "{name}", name, 1)
}

func ManageRestart(remote string) string {
	return strings.Replace("Restart {remote}", "{remote}", remote, 1)
}

func ManageDisconnectFailed(cause string) string {
	return strings.Replace("Disconnect failed: {cause}", "{cause}", cause, 1)
}

func ManageRemoteSaved(remote string) string {
	return strings.Replace("Saved remote {remote}. It stays Idle until you connect it.", "{remote}", remote, 1)
}

func ManageCloudUpConfirmation(remote, service string) string {
	return strings.NewReplacer(
		"{remote}", remote,
		"{service}", service,
	).Replace("Cloud up creates or reuses the box for {remote} on {service} and seeds it from the folder you choose. The daemon then runs inside that box.")
}

func ManageSignInOn(remote string) string {
	return strings.Replace("Log in to {remote}", "{remote}", remote, 1)
}

func ManageBoxReady(box, service, remote string) string {
	return strings.NewReplacer(
		"{box}", box,
		"{service}", service,
		"{remote}", remote,
	).Replace("Box {box} on {service} is ready for {remote}.")
}

func ManageCloudError(action, cause string) string {
	return strings.NewReplacer(
		"{action}", action,
		"{cause}", cause,
	).Replace("{action} failed: {cause}")
}

func ManageCloudStopped(action string) string {
	return strings.Replace("{action} stopped on request. Steps that already finished stay done; check the box before retrying.", "{action}", action, 1)
}

func ManageStartBackend(endpoint string) string {
	return strings.Replace("No daemon answers at {endpoint}. Restart starts the selected backend there.", "{endpoint}", endpoint, 1)
}

func ManageRestartConsequences(endpoint, build string, pid int, remote string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{build}", build,
		"{pid}", strconv.Itoa(pid),
		"{remote}", remote,
	).Replace("Restart the daemon at {endpoint}? It runs build {build} as process {pid}. Running turns on {remote} stop and recover when the daemon starts again. Every window and client of this daemon reconnects.")
}

func ManageExport(name string) string {
	return strings.Replace("Export {name}", "{name}", name, 1)
}

func ManageUnknownOutcome(endpoint, cause string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{cause}", cause,
	).Replace("Outcome unknown on {endpoint}: {cause} Check the outcome before trying again.")
}

func ManageUnknownWithoutReceipts(endpoint, cause string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{cause}", cause,
	).Replace("Outcome unknown on {endpoint}: {cause} This daemon does not support receipt checks for this operation; reload to see the current state before trying again.")
}

func ManageWorking(endpoint string) string {
	return strings.Replace("Working on {endpoint}…", "{endpoint}", endpoint, 1)
}

func ManageConnectFor(endpoint, phase, operation string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{phase}", phase,
		"{operation}", operation,
	).Replace("{endpoint} is {phase}; connect it to {operation}.")
}

func ManageUpgradeFor(endpoint, operation, feature string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{operation}", operation,
		"{feature}", feature,
	).Replace("The daemon on {endpoint} does not offer {operation} ({feature}:1); upgrade that daemon to {operation}.")
}

func ManageFailureStage(cause, stage string) string {
	return strings.NewReplacer(
		"{cause}", cause,
		"{stage}", stage,
	).Replace("{cause} (stage {stage})")
}

func ManageFileFilter(extension string) string {
	return strings.Replace("{extension} files", "{extension}", extension, 1)
}

func ManageReportingOn(endpoint string) string {
	return strings.Replace("Reporting on {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageReportingUnavailable(method string) string {
	return strings.Replace("Reporting is unavailable on this daemon with method {method}; nothing can enable it here.", "{method}", method, 1)
}

func ManageFailuresOn(endpoint, phase string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{phase}", phase,
	).Replace("Failures on {endpoint} · {phase}")
}

func ManageReportWith(method string) string {
	return strings.Replace("Report with {method}", "{method}", method, 1)
}

func ManageRecordsFailed(cause string) string {
	return strings.Replace("Failure records did not load: {cause}", "{cause}", cause, 1)
}

func ManageNoRecords(endpoint string) string {
	return strings.Replace("No failure records on {endpoint}.", "{endpoint}", endpoint, 1)
}

func ManageReportingFailed(cause string) string {
	return strings.Replace("Reporting state did not load: {cause}", "{cause}", cause, 1)
}

func ManageDeliveryUncertain(reports int) string {
	return counted(reports, "1 report has an uncertain delivery; it is never sent again automatically.", "{count} reports have an uncertain delivery; they are never sent again automatically.")
}

func ManageRecord(record, endpoint string) string {
	return strings.NewReplacer(
		"{record}", record,
		"{endpoint}", endpoint,
	).Replace("Record {record} on {endpoint}")
}

func ManageConsentReceipt(method, time string) string {
	return strings.NewReplacer(
		"{method}", method,
		"{time}", time,
	).Replace("Reporting is on with method {method}. Consent receipt stored {time}.")
}

func ManageReportingEnabled(method string) string {
	return strings.Replace("Reporting is on with method {method}.", "{method}", method, 1)
}

func ManageExcerptUnavailable(name string) string {
	return strings.Replace("{name}: unavailable", "{name}", name, 1)
}

func ManageRecordFailed(cause string) string {
	return strings.Replace("The record did not load: {cause}", "{cause}", cause, 1)
}

func ManageReportingSummary(state, method, authorization string, queued int) string {
	return strings.NewReplacer(
		"{state}", state,
		"{method}", method,
		"{authorization}", authorization,
		"{queued}", strconv.Itoa(queued),
	).Replace("Reporting is {state} with method {method}. Authorization: {authorization}. Queued reports: {queued}.")
}

func ManageCurrentVersion(preview string) string {
	return strings.Replace("Current version on the endpoint:\n{preview}", "{preview}", preview, 1)
}

func ManageConflictLoadFailed(cause string) string {
	return strings.Replace("The file changed since you loaded it, and its current version did not load: {cause}", "{cause}", cause, 1)
}

func ManageViewerLimit(size, limit string) string {
	return strings.NewReplacer(
		"{size}", size,
		"{limit}", limit,
	).Replace("This file is {size}; the viewer loads at most {limit}. Export it to open it elsewhere.")
}

func ManageExported(file, endpoint string) string {
	return strings.NewReplacer(
		"{file}", file,
		"{endpoint}", endpoint,
	).Replace("Exported {file} from {endpoint}.")
}

func ManageSaved(path, endpoint string) string {
	return strings.NewReplacer(
		"{path}", path,
		"{endpoint}", endpoint,
	).Replace("Saved {path} on {endpoint}")
}

func ManageFileLoadFailed(cause string) string {
	return strings.Replace("The file did not load: {cause}", "{cause}", cause, 1)
}

func ManageFileRevision(size, modified, revision string) string {
	return strings.NewReplacer(
		"{size}", size,
		"{modified}", modified,
		"{revision}", revision,
	).Replace("{size} · {modified} · revision {revision}")
}

func ManageUploadStopped(cause string) string {
	return strings.Replace("the upload stopped before commit; nothing was written: {cause}", "{cause}", cause, 1)
}

func ManageBinaryData(size string) string {
	return strings.Replace("({size} of binary data)", "{size}", size, 1)
}

func ManagePreviewMore(preview, remaining string) string {
	return strings.NewReplacer(
		"{preview}", preview,
		"{remaining}", remaining,
	).Replace("{preview}\n… {remaining} more")
}

func ManageImage(file string) string {
	return strings.Replace("Image {file}", "{file}", file, 1)
}

func ManagePreviewFailed(cause string) string {
	return strings.Replace("No preview: {cause}", "{cause}", cause, 1)
}

func ManageImageSize(width, height int) string {
	return strings.NewReplacer(
		"{width}", strconv.Itoa(width),
		"{height}", strconv.Itoa(height),
	).Replace("Image {width} × {height} pixels")
}

func ManageRendererUnavailable(size string) string {
	return strings.Replace("{size}. No preview: the figure renderer is not running in this window.", "{size}", size, 1)
}

func ManageRendering(size string) string {
	return strings.Replace("{size}. Rendering the preview…", "{size}", size, 1)
}

func ManageRemoteDaemon(endpoint string) string {
	return strings.Replace("Remote daemon: the daemon on {endpoint} owns this thread. ", "{endpoint}", endpoint, 1)
}

func ManageLocalExecution(owner, endpoint string) string {
	return strings.NewReplacer(
		"{owner}", owner,
		"{endpoint}", endpoint,
	).Replace("{owner}Local execution: tools run on the host of {endpoint}.")
}

func ManageArchiveExecution(owner, box, runner string) string {
	return strings.NewReplacer(
		"{owner}", owner,
		"{box}", box,
		"{runner}", runner,
	).Replace("{owner}Remote archive execution: tools run in box {box} on runner {runner}.")
}

func ManageDestroyedExecution(owner, runner string) string {
	return strings.NewReplacer(
		"{owner}", owner,
		"{runner}", runner,
	).Replace("{owner}The box of runner {runner} was destroyed; this thread cannot run its tools remotely.")
}

func ManagePendingServerChange(thread string) string {
	if thread == "" {
		return "Return to the original MCP panel to check the pending change before making another."
	}
	return strings.Replace("Return to thread {thread} in the original window to check the pending MCP change. If that window closed, open the thread here.", "{thread}", thread, 1)
}

func ManageServersFailed(cause string) string {
	return strings.Replace("MCP configuration did not load: {cause}", "{cause}", cause, 1)
}

func ManageSignInTo(server string) string {
	return strings.Replace("Login options for {server}", "{server}", server, 1)
}

func ManageEditServer(server string) string {
	return strings.Replace("Edit user server {server}", "{server}", server, 1)
}

func ManageServerSignIn(server string) string {
	return strings.Replace("Log in to {server}", "{server}", server, 1)
}

func ManageToolsFailed(cause string) string {
	return strings.Replace("Failed: {cause}", "{cause}", cause, 1)
}

func ManageConnectedTools(tools int) string {
	return counted(tools, "Connected with 1 tool.", "Connected with {count} tools.")
}

func ManageServerExists(server string) string {
	return strings.Replace("A user server named {server} already exists; edit it instead.", "{server}", server, 1)
}

func ManageRestartServers(servers string) string {
	return strings.Replace("Restart these workspace servers to use the new configuration: {servers}.", "{servers}", servers, 1)
}

func ManageSavedServers(servers string) string {
	return strings.Replace("Saved: {servers}.", "{servers}", servers, 1)
}

func ManageServersNeedSignIn(servers string) string {
	return strings.Replace("These saved servers need login: {servers}.", "{servers}", servers, 1)
}

func ManageTools(tools string) string {
	return strings.Replace("Tools: {tools}", "{tools}", tools, 1)
}

func ManageRuntimeFailed(cause string) string {
	return strings.Replace("Runtime status did not load: {cause}", "{cause}", cause, 1)
}

func ManageReplaceValue(key string) string {
	return strings.Replace("Replace the value of {key}", "{key}", key, 1)
}

func ManageEnvironmentState(key, state string) string {
	return strings.NewReplacer(
		"{key}", key,
		"{state}", state,
	).Replace("{key} · {state}")
}

func ManageServerSource(source string) string {
	return strings.Replace("{source} configuration, read-only here", "{source}", source, 1)
}

func ManageBearerToken(variable string) string {
	return strings.Replace("bearer token from ${variable}", "{variable}", variable, 1)
}

func ManageHTTP(url, auth string) string {
	return strings.NewReplacer(
		"{url}", url,
		"{auth}", auth,
	).Replace("HTTP {url} · {auth}")
}

func ManageStdio(command, arguments string) string {
	return strings.NewReplacer(
		"{command}", command,
		"{arguments}", arguments,
	).Replace("stdio {command} {arguments}")
}

func ManageStillAttached(terminal, endpoint string) string {
	return strings.NewReplacer(
		"{terminal}", terminal,
		"{endpoint}", endpoint,
	).Replace("Terminal {terminal} on {endpoint} is still attached; detach it before switching threads.")
}

func ManageInputFailed(cause string) string {
	return strings.Replace("Input failed: {cause}", "{cause}", cause, 1)
}

func ManageEndpoint(endpoint string) string {
	return strings.Replace("Endpoint: {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageSandbox(sandbox string) string {
	return strings.Replace("Sandbox: {sandbox}", "{sandbox}", sandbox, 1)
}

func ManageTerminalsFailed(cause string) string {
	return strings.Replace("Running terminals did not list: {cause}", "{cause}", cause, 1)
}

func ManageTerminalStartFailed(cause string) string {
	return strings.Replace("The terminal did not start: {cause}", "{cause}", cause, 1)
}

func ManageAttach(terminal string) string {
	return strings.Replace("Attach to terminal {terminal}", "{terminal}", terminal, 1)
}

func ManageTerminalListing(terminal, status, access string) string {
	return strings.NewReplacer(
		"{terminal}", terminal,
		"{status}", status,
		"{access}", access,
	).Replace("Terminal {terminal} · {status} · {access}")
}

func ManageSelectBy(mode string) string {
	return strings.Replace("Select by {mode}", "{mode}", mode, 1)
}

func ManagePasteFailed(cause string) string {
	return strings.Replace("Paste failed: {cause}", "{cause}", cause, 1)
}

func ManageHistory(first, last int64) string {
	return strings.NewReplacer(
		"{first}", strconv.FormatInt(first, 10),
		"{last}", strconv.FormatInt(last, 10),
	).Replace("Search covers retained history: lines {first} to {last}.")
}

func ManageDetachFailed(cause string) string {
	return strings.Replace("Detach failed: {cause}", "{cause}", cause, 1)
}

func ManageShell(shell string) string {
	return strings.Replace("Shell: {shell}", "{shell}", shell, 1)
}

func ManageTerminalSession(terminal, runner, root string) string {
	return strings.NewReplacer(
		"{terminal}", terminal,
		"{runner}", runner,
		"{root}", root,
	).Replace("Terminal {terminal} · runner {runner} · {root}")
}

func ManageTerminalAttached(endpoint string) string {
	return strings.Replace("Terminal attached on {endpoint}", "{endpoint}", endpoint, 1)
}

func ManagePendingWrites(writes int) string {
	return counted(writes, "1 input write waiting for acknowledgment.", "{count} input writes waiting for acknowledgment.")
}

func ManageDroppedRows(rows int) string {
	return counted(rows, "1 row was dropped from the start of scrollback to fit the checkpoint.", "{count} oldest scrollback rows were dropped to fit the checkpoint.")
}

func ManageOutputGap(gaps int) string {
	return strings.Replace("Output gap: older output was no longer retained {gaps}; the screen continues from a fresh checkpoint.", "{gaps}", counted(gaps, "1 time", "{count} times"), 1)
}

func ManageTerminalStopped(endpoint string) string {
	return strings.Replace("Terminal stopped on {endpoint}", "{endpoint}", endpoint, 1)
}

func ManageTerminal(terminal string) string {
	return strings.Replace("Terminal {terminal}", "{terminal}", terminal, 1)
}

func ManageCollected(status string) string {
	return strings.Replace("Finished: {status}. All output is collected.", "{status}", status, 1)
}

func ManageReadingStopped(cause string) string {
	return strings.Replace("Reading stopped: {cause}", "{cause}", cause, 1)
}

func ManageDisconnected(endpoint string) string {
	return strings.ReplaceAll("Disconnected from {endpoint}; input stopped. The terminal reattaches when {endpoint} reconnects within its lease.", "{endpoint}", endpoint)
}

func ManageExited(code int) string {
	return strings.Replace("exited with code {code}", "{code}", strconv.Itoa(code), 1)
}

func ManageCollecting(status string) string {
	return strings.Replace("Finished: {status}. Collecting the last output…", "{status}", status, 1)
}

func ManageArchiveBlocked(endpoint, phase string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{phase}", phase,
	).Replace("{endpoint} is {phase}; connect it to archive this thread.")
}

func ManageRestored(threads int, endpoint string) string {
	return strings.NewReplacer(
		"{threads}", counted(threads, "1 thread", "{count} threads"),
		"{endpoint}", endpoint,
	).Replace("Restored {threads} on {endpoint}.")
}

func ManageUnarchive(title string) string {
	return strings.Replace("Unarchive {title}", "{title}", title, 1)
}

func ManageArchivedThread(thread, directory, updated string) string {
	return strings.NewReplacer(
		"{thread}", thread,
		"{directory}", directory,
		"{updated}", updated,
	).Replace("{thread} · {directory} · updated {updated}")
}

func ManageArchivedFailed(cause string) string {
	return strings.Replace("Archived threads did not load: {cause}", "{cause}", cause, 1)
}

func ManageNoArchived(endpoint string) string {
	return strings.Replace("No archived threads on {endpoint}.", "{endpoint}", endpoint, 1)
}

func ManageListArchivedBlocked(endpoint, phase string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{phase}", phase,
	).Replace("{endpoint} is {phase}; connect it to list its archived threads.")
}

func ManageCurrentTitle(title string) string {
	return strings.Replace("Current title: {title}", "{title}", title, 1)
}

func ManageRenameBlocked(endpoint, phase string) string {
	return strings.NewReplacer(
		"{endpoint}", endpoint,
		"{phase}", phase,
	).Replace("{endpoint} is {phase}; connect it to rename this thread.")
}

func ManageReportingDisabled(deleted bool) string {
	if !deleted {
		return "Reporting is off, but the daemon did not confirm that queued excerpts were removed. Issues already published on GitHub stay published."
	}
	return "Reporting is off. Consent, App credentials, and queued excerpts were removed. Issues already published on GitHub stay published."
}

func ManageReportingRestricted(kind, reason, until string) string {
	if until == "" {
		return strings.NewReplacer("{kind}", kind, "{reason}", reason).Replace("Reporting is restricted ({kind}): {reason}")
	}
	return strings.NewReplacer("{kind}", kind, "{reason}", reason, "{until}", until).Replace("Reporting is restricted ({kind}): {reason} Until {until}.")
}
