package messages

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	SettingsSaved           = "Settings saved"
	SettingsSaveUnconfirmed = "Settings save not confirmed. Open Settings to check the saved values."
	ModelSaveUnconfirmed    = "Model change not confirmed. Check the selected model before saving again."
	PanelBlameQuoteRefused  = "Cannot quote this receipt as an @ mention because its path or metadata cannot be represented as a single mention token."
)

var (
	blameMentionSliceTail    = regexp.MustCompile(`^.+:[Ll]?\d+(?:-[Ll]?\d+)?$`)
	blameMentionRangePattern = regexp.MustCompile(`^L(\d+)(?:-L(\d+))?$`)
)

func SettingsSaveFailed(cause string) string {
	return saveFailure(cause, "Could not save settings: {cause}. Open Settings and save again.")
}

func ModelSaveFailed(cause string) string {
	return saveFailure(cause, "Could not save: {cause}. Select Use model again.")
}

func saveFailure(cause, message string) string {
	cause = strings.TrimSpace(cause)
	if cause == "" {
		cause = "no cause was reported"
	}
	last, _ := utf8.DecodeLastRuneInString(strings.TrimRight(cause, "\"'”’»"))
	if strings.ContainsRune(".!?…。！？", last) {
		message = strings.Replace(message, "{cause}.", "{cause}", 1)
	}
	return strings.Replace(message, "{cause}", cause, 1)
}

func FieldLimit(limit int, unit string) string {
	message := "This text is over the {limit} {unit} limit. Shorten it to continue."
	message = strings.Replace(message, "{limit}", strconv.Itoa(limit), 1)
	return strings.Replace(message, "{unit}", unit, 1)
}

func LoginRequired(provider string) string {
	if strings.TrimSpace(provider) == "" {
		return "Log in"
	}
	return strings.Replace("Log in with /login {provider}", "{provider}", provider, 1)
}

func PanelNotes(n int) string { return counted(n, "1 note", "{count} notes") }

func PanelAdvisorReadFailed(cause string) string {
	return strings.Replace("The advisor status could not be read: {cause}", "{cause}", cause, 1)
}

func PanelAdvisorUnavailable(endpoint string) string {
	return strings.Replace("The advisor is unavailable on {endpoint}. Enable [advisor] in config.toml and restart the daemon.", "{endpoint}", endpoint, 1)
}

func PanelTopologyFailed(cause string) string {
	return strings.Replace("Could not load agent topology: {cause}", "{cause}", cause, 1)
}

func PanelRecipe(recipe, head string) string {
	return strings.NewReplacer("{recipe}", recipe, "{head}", head).Replace("Recipe: {recipe} · {head}")
}

func PanelTopologyFallback(cause string) string {
	return strings.Replace("Topology diagram fallback active: {cause}", "{cause}", cause, 1)
}

func PanelZoom(zoom string) string {
	return strings.Replace("Zoom {zoom} · Drag to pan", "{zoom}", zoom, 1)
}

func PanelWave(wave, nodes int) string {
	return strings.NewReplacer("{wave}", strconv.Itoa(wave), "{nodes}", strconv.Itoa(nodes)).Replace("Wave {wave} ({nodes})")
}

func PanelAgentNeeds(dependencies string) string {
	return strings.Replace("needs {dependencies}", "{dependencies}", dependencies, 1)
}

func PanelAgentWrites(paths string) string {
	return strings.Replace("writes {paths}", "{paths}", paths, 1)
}

func PanelExpiry(time string) string { return strings.Replace("Expires at {time}.", "{time}", time, 1) }

func PanelOperationRunning(busy string) string {
	return strings.Replace("{busy}. Closing stops watching; the daemon finishes the operation.", "{busy}", busy, 1)
}

func PanelRewindTarget(turn string) string {
	return strings.Replace("Rewind to before: {turn}", "{turn}", turn, 1)
}

func PanelFollows(turn string) string { return strings.Replace("Follows {turn}", "{turn}", turn, 1) }

func PanelCurrentLeaf(relation string) string {
	return strings.Replace("{relation} · Current leaf", "{relation}", relation, 1)
}

func PanelAnsweredBy(model string) string {
	return strings.Replace("Answered by {model}", "{model}", model, 1)
}

func PanelBundleReady(masked int) string {
	return counted(masked, "Bundle ready · 1 secret masked", "Bundle ready · {count} secrets masked")
}

func PanelBugIssueTitle(title string) string {
	return strings.Replace("Issue title: {title}", "{title}", title, 1)
}

func PanelBugSubmitted(url string) string {
	return strings.Replace("Diagnostic bundle submitted with consent. {url}", "{url}", url, 1)
}

func PanelBugRefused(cause string) string {
	return strings.Replace("Report not sent: {cause}", "{cause}", cause, 1)
}

func PanelBugUnknown(detail string) string {
	return strings.Replace("The result is unknown: the report may or may not have been sent. {detail}", "{detail}", detail, 1)
}

func PanelBugUnknownCheck(detail string) string {
	return strings.Replace("The result is unknown: the report may or may not have been sent. {detail}. Open /bug to check again.", "{detail}", detail, 1)
}

func PanelEndpointPhase(endpoint, phase string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{phase}", phase).Replace("Endpoint: {endpoint} · {phase}")
}

func PanelEndpoint(endpoint string) string {
	return strings.Replace("Endpoint: {endpoint}", "{endpoint}", endpoint, 1)
}

func PanelThreadContext(thread, endpoint string) string {
	return strings.NewReplacer("{thread}", thread, "{endpoint}", endpoint).Replace("Thread: {thread} on {endpoint}")
}

func PanelCopied(label string, bytes int) string {
	return strings.NewReplacer("{label}", label, "{bytes}", counted(bytes, "1 byte", "{count} bytes")).Replace("Copied {label} ({bytes}).")
}

func PanelSelectedDecider(description string) string {
	return strings.Replace("Selected · {description}", "{description}", description, 1)
}

func PanelDeciderSignIn(label, provider string) string {
	return strings.NewReplacer("{label}", label, "{provider}", provider).Replace("{label} · Log in with /login {provider}")
}

func PanelDeciderFailed(cause string) string {
	return strings.Replace("Could not load decider: {cause}", "{cause}", cause, 1)
}

func PanelAutomaticDecider(label string) string {
	return strings.Replace("Automatic · {label}", "{label}", label, 1)
}

func PanelCheckingDecider(label string) string {
	return strings.Replace("{label} · Checking", "{label}", label, 1)
}

func PanelDecider(status string) string {
	return strings.Replace("Decider · {status}", "{status}", status, 1)
}

func PanelChangedSymbols(symbols string) string {
	return strings.Replace("Changed symbols: {symbols}", "{symbols}", symbols, 1)
}

func PanelFileChangesFailed(cause string) string {
	return strings.Replace("Could not load file changes: {cause}", "{cause}", cause, 1)
}

func PanelMoreSymbols(count int) string {
	return strings.Replace(" +{count} more", "{count}", strconv.Itoa(count), 1)
}

func PanelInspectCallersFailed(cause string) string {
	return strings.Replace("Could not inspect callers: {cause}", "{cause}", cause, 1)
}

func PanelCallerScope(path string) string {
	return strings.Replace("Scoped to {path}", "{path}", path, 1)
}

func PanelCaller(path string, line int, symbol, status string) string {
	return strings.NewReplacer("{path}", path, "{line}", strconv.Itoa(line), "{symbol}", symbol, "{status}", status).Replace("{path}:{line} · {symbol} · {status}")
}

func PanelInspectCaller(path string, line int, symbol string) string {
	return strings.NewReplacer("{path}", path, "{line}", strconv.Itoa(line), "{symbol}", symbol).Replace("@{path}:{line} inspect untouched caller of {symbol}")
}

func PanelUntouchedCallers(count int) string {
	return strings.Replace("Untouched callers ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelUpdatedCallers(count int) string {
	return strings.Replace("Updated callers ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelTurnStopped(command string) string {
	return strings.Replace("The turn has stopped. Choose {command} again to continue.", "{command}", command, 1)
}

func PanelTurnWorking(turn, location string) string {
	return strings.NewReplacer("{turn}", turn, "{location}", location).Replace("Turn {turn} is working in {location}.")
}

func PanelCommandBlocked(command string) string {
	return strings.Replace("{command} is unavailable while a turn is working; wait for it to finish or interrupt it first.", "{command}", command, 1)
}

func PanelTurnLocation(thread, endpoint string) string {
	return strings.NewReplacer("{thread}", thread, "{endpoint}", endpoint).Replace("{thread} on {endpoint}")
}

func PanelHandoffThread(thread string) string {
	return strings.Replace("New thread: {thread}", "{thread}", thread, 1)
}

func PanelHandoffCreated(thread string) string {
	return strings.Replace("Created handoff thread {thread}", "{thread}", thread, 1)
}

func PanelKeywordsFailed(cause string) string {
	return strings.Replace("Could not load keywords: {cause}", "{cause}", cause, 1)
}

func PanelActiveKeywords(count int) string {
	return strings.Replace("Active keywords ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelMatchedKeywords(count int) string {
	return strings.Replace("Matched keywords ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelKeywordMatchCount(count int) string {
	return counted(count, "1 keyword matched", "{count} keywords matched")
}

func PanelKeywordEffort(effort string) string {
	return strings.Replace("effort {effort}", "{effort}", effort, 1)
}

func PanelLoggedOut(provider string) string {
	return strings.Replace("Logged out of {provider}. Models from it are no longer available; your drafts are kept.", "{provider}", provider, 1)
}

func PanelLoginCopyFailed(cause string) string {
	return strings.Replace("Unable to copy: {cause}", "{cause}", cause, 1)
}

func PanelLoggedIn(provider string, decider bool) string {
	if decider {
		return strings.Replace("Logged in to {provider}. Open Presets, select Decider and choose {provider}.", "{provider}", provider, 2)
	}
	return strings.Replace("Logged in to {provider}.", "{provider}", provider, 1)
}

func PanelLoginLinkFailed(cause string) string {
	return strings.Replace("Unable to open the link: {cause}. Copy it into a browser instead.", "{cause}", cause, 1)
}

func PanelProvidersFailed(cause string) string {
	return strings.Replace("Unable to list providers: {cause}", "{cause}", cause, 1)
}

func PanelNoSignInMethod(provider string) string {
	return strings.Replace("No login method for {provider} works from this computer on this endpoint.", "{provider}", provider, 1)
}

func PanelSignInUnavailable(reason string) string {
	return strings.Replace("Login is unavailable: {reason}", "{reason}", reason, 1)
}

func PanelSignInCode(code string) string {
	return strings.Replace("Enter this code: {code}", "{code}", code, 1)
}

func PanelSignInFailed(cause string) string {
	return strings.Replace("Login failed: {cause}", "{cause}", cause, 1)
}

func PanelAddingSlot(provider string) string {
	return strings.Replace("Adding another credential slot for {provider}.", "{provider}", provider, 1)
}

func PanelSlots(count int) string {
	return strings.Replace("Slots ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelSignedInAs(account string) string {
	return strings.Replace("Logged in as {account}.", "{account}", account, 1)
}

func PanelSlotCount(count int) string {
	return counted(count, "1 slot", "{count} slots")
}

func PanelMailReadFailed(cause string) string {
	return strings.Replace("The mail status could not be read: {cause}", "{cause}", cause, 1)
}

func PanelMailUnavailable(endpoint string) string {
	return strings.Replace("Mail is unavailable on {endpoint}. Open the thread in dalgona to use mail.", "{endpoint}", endpoint, 1)
}

func PanelMailStatus(pending, turns int) string {
	return strings.NewReplacer("{pending}", counted(pending, "1 message pending", "{count} messages pending"), "{turns}", counted(turns, "1 automatic turn", "{count} automatic turns")).Replace("{pending} · {turns}")
}

func PanelModelsFailed(cause string) string {
	return strings.Replace("Unable to list models: {cause}", "{cause}", cause, 1)
}

func PanelModelSet(model string) string {
	return strings.Replace("Model set to {model}", "{model}", model, 1)
}

func PanelChooseEffort(model string) string {
	return strings.Replace("Choose an effort for {model}.", "{model}", model, 1)
}

func PanelFolderChooserFailed(cause string) string {
	return strings.Replace("Unable to open the folder chooser: {cause}", "{cause}", cause, 1)
}

func PanelFolderChoiceFailed(cause string) string {
	return strings.Replace("Unable to choose a folder: {cause}", "{cause}", cause, 1)
}

func PanelRemoteDirectory(endpoint string) string {
	return strings.Replace("Enter a path on {endpoint} in its own path syntax. Leave it empty for the daemon's default directory.", "{endpoint}", endpoint, 1)
}

func PanelWorkingDirectory(path string) string {
	return strings.Replace("Working directory: {path}", "{path}", path, 1)
}

func PanelApproval(policy string) string {
	return strings.Replace("Approval: {policy}", "{policy}", policy, 1)
}

func PanelThreadModel(model, effort string) string {
	if model == "" {
		return "Model: the daemon's default"
	}
	if effort == "" {
		return strings.Replace("Model: {model}", "{model}", model, 1)
	}
	return strings.NewReplacer("{model}", model, "{effort}", effort).Replace("Model: {model} · effort {effort}")
}

func PanelRunner(endpoint string) string {
	return strings.Replace("Runner: chosen by {endpoint} when the thread starts", "{endpoint}", endpoint, 1)
}

func PanelSandbox(mode string) string { return strings.Replace("Sandbox: {mode}", "{mode}", mode, 1) }

func PanelThreadStartFailurePrefix(endpoint string) string {
	return strings.Replace("Unable to start the thread on {endpoint}: ", "{endpoint}", endpoint, 1)
}

func PanelUnnamedThread(endpoint string) string {
	return strings.Replace("The daemon started a thread without naming it; find it in the thread list of {endpoint}.", "{endpoint}", endpoint, 1)
}

func PanelThreadStarted(path string) string {
	return strings.Replace("Thread started in {path}", "{path}", path, 1)
}

func PanelInheritedPreset(preset string) string {
	return strings.Replace("Active preset: {preset} · Inherited from global default", "{preset}", preset, 1)
}

func PanelActivePreset(preset string) string {
	return strings.Replace("Active preset: {preset}", "{preset}", preset, 1)
}

func PanelLoadPresetsFailed(cause string) string {
	return strings.Replace("Could not load presets: {cause}", "{cause}", cause, 1)
}

func PanelSwitchPresetFailed(cause string) string {
	return strings.Replace("Could not switch preset: {cause}", "{cause}", cause, 1)
}

func PanelUpdateRoleFailed(cause string) string {
	return strings.Replace("Could not update role: {cause}", "{cause}", cause, 1)
}

func PanelEditRole(role string) string { return strings.Replace("Edit {role}", "{role}", role, 1) }

func PanelRoleReset(role string) string {
	return strings.Replace("Reset {role} role override.", "{role}", role, 1)
}

func PanelResetRole(role string) string { return strings.Replace("Reset {role}", "{role}", role, 1) }

func PanelPresetSet(preset string) string {
	return strings.Replace("Preset set to {preset}", "{preset}", preset, 1)
}

func PanelRoleUpdated(role string) string {
	return strings.Replace("Updated {role} role.", "{role}", role, 1)
}

func PanelPresetAdvisor(model string) string {
	return strings.Replace("advisor {model}", "{model}", model, 1)
}

func PanelPresetDefault(model string) string {
	return strings.Replace("default {model}", "{model}", model, 1)
}

func PanelPresetSlow(model string) string {
	return strings.Replace("slow {model}", "{model}", model, 1)
}

func PanelPresetSmol(model string) string {
	return strings.Replace("smol {model}", "{model}", model, 1)
}

func PanelPresetRoles(count int) string {
	return counted(count, "1 role", "{count} roles")
}

func PanelSearchDisconnected(endpoint, phase string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{phase}", phase).Replace("{endpoint} is {phase}. Search will include its threads once connected.")
}

func PanelOpenThreadFailed(endpoint, cause string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{cause}", cause).Replace("Unable to open the thread on {endpoint}: {cause}")
}

func PanelThreadUnreachable(endpoint, phase string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{phase}", phase).Replace("{endpoint} is {phase}. Connect it in Endpoints, then open the thread again.")
}

func PanelSearchFailed(endpoint, cause string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{cause}", cause).Replace("{endpoint} · Search failed: {cause}.")
}

func PanelListThreadsFailed(cause string) string {
	return strings.Replace("Unable to list threads: {cause}", "{cause}", cause, 1)
}

func PanelOpeningThread(endpoint, action string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{action}", action).Replace("{endpoint} · {action}…")
}

func PanelLoadTurnsFailed(cause string) string {
	return strings.Replace("Unable to load the turns: {cause}", "{cause}", cause, 1)
}

func PanelUndoPreviewFailed(cause string) string {
	return strings.Replace("Undo preview failed: {cause}", "{cause}", cause, 1)
}

func PanelRestorePreview(turn string, files int) string {
	return strings.Replace(counted(files, "Turn {turn} · 1 file ready to restore", "Turn {turn} · {count} files ready to restore"), "{turn}", turn, 1)
}

func PanelTurnRestored(turn string, files int) string {
	return strings.NewReplacer("{turn}", turn, "{result}", PanelFilesRestored(files)).Replace("Turn {turn} · {result}")
}

func PanelRestoreFailed(cause string) string {
	return strings.Replace("Could not restore files: {cause}", "{cause}", cause, 1)
}

func PanelUndoFileLine(path, sha, mode string, fallback bool) string {
	template := "{path} · {sha}"
	switch {
	case mode != "" && fallback:
		template = "{path} · {sha} · mode {mode} · original permissions not recorded"
	case mode != "":
		template = "{path} · {sha} · mode {mode}"
	case fallback:
		template = "{path} · {sha} · original permissions not recorded"
	}
	return strings.NewReplacer("{path}", path, "{sha}", sha, "{mode}", mode).Replace(template)
}

func PanelFilesRestored(files int) string {
	return counted(files, "Restored 1 file", "Restored {count} files")
}

func PanelUsageFailed(cause string) string {
	return strings.Replace("Could not read usage: {cause}", "{cause}", cause, 1)
}

func PanelUsage(threadCost, totalCost string, reserve int) string {
	return strings.NewReplacer("{threadCost}", threadCost, "{totalCost}", totalCost, "{reserve}", strconv.Itoa(reserve)).Replace("Thread {threadCost} · Total {totalCost} · Context reserve {reserve}%")
}

func PanelProviderQuotas(count int) string {
	return strings.Replace("Provider quotas ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelQuotaRemaining(amount string) string {
	return strings.Replace("{amount} remaining", "{amount}", amount, 1)
}

func PanelQuotaResets(time string) string { return strings.Replace("resets {time}", "{time}", time, 1) }

func PanelQuotaResetsIn(span string) string {
	return strings.Replace("resets in {span}", "{span}", span, 1)
}

func PanelBlameFailed(cause string) string {
	return strings.Replace("Could not load agent blame: {cause}", "{cause}", cause, 1)
}

func PanelBlameContextFailed(cause string) string {
	return strings.Replace("Could not load receipt context: {cause}", "{cause}", cause, 1)
}

func PanelBlameInvalidRange(tail string) string {
	return strings.Replace("Invalid line range {range}; use path:L1-L2.", "{range}", strconv.Quote(tail), 1)
}

func PanelBlameStatusSummary(edits, installed, totalApps, files int) string {
	return strings.NewReplacer(
		"{edits}", strconv.Itoa(edits),
		"{installed}", strconv.Itoa(installed),
		"{apps}", strconv.Itoa(totalApps),
		"{files}", strconv.Itoa(files),
	).Replace("Edits {edits} · Installed {installed}/{apps} · Files {files}")
}

func PanelBlameStatusWatermarks(threads, damaged, aliases, excluded int) string {
	return strings.NewReplacer(
		"{threads}", strconv.Itoa(threads),
		"{damaged}", strconv.Itoa(damaged),
		"{aliases}", strconv.Itoa(aliases),
		"{excluded}", strconv.Itoa(excluded),
	).Replace("Threads {threads} · Damaged {damaged} · Aliases {aliases} · Excluded {excluded}")
}

func PanelBlameThreadWatermark(threadID, status string, verifiedSeq, headSeq uint64) string {
	return strings.NewReplacer(
		"{thread}", threadID,
		"{status}", status,
		"{verified}", strconv.FormatUint(verifiedSeq, 10),
		"{head}", strconv.FormatUint(headSeq, 10),
	).Replace("{thread} · {status} · verified {verified}/{head}")
}

func PanelBlameFileHeader(path string, totalLines, totalBytes int, policy string) string {
	return strings.NewReplacer(
		"{path}", path,
		"{lines}", counted(totalLines, "1 line", "{count} lines"),
		"{bytes}", counted(totalBytes, "1 byte", "{count} bytes"),
		"{policy}", policy,
	).Replace("{path} · {lines} · {bytes} · {policy}")
}

func PanelBlameSpansHeading(count int) string {
	return strings.Replace("Attribution spans ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelBlameSpanRange(startLine, endLine, startByte, endByte int) string {
	if startLine > 0 && endLine > 0 {
		if startLine == endLine {
			return "L" + strconv.Itoa(startLine)
		}
		return "L" + strconv.Itoa(startLine) + "–L" + strconv.Itoa(endLine)
	}
	return "B" + strconv.Itoa(startByte) + ".." + strconv.Itoa(endByte)
}

func PanelBlameMentionRange(startLine, endLine int) string {
	if startLine <= 0 || endLine < startLine {
		return ""
	}
	if startLine == endLine {
		return "L" + strconv.Itoa(startLine)
	}
	return "L" + strconv.Itoa(startLine) + "-L" + strconv.Itoa(endLine)
}

func PanelBlameSpanLine(loc, state, evidence, headline string) string {
	return strings.NewReplacer(
		"{loc}", loc,
		"{state}", state,
		"{evidence}", evidence,
		"{headline}", headline,
	).Replace("{loc} · {state} ({evidence}) · {headline}")
}

func PanelBlameAttributionHeadline(tool, applicationID string, extra int) string {
	if extra <= 0 {
		return strings.NewReplacer("{tool}", tool, "{app}", applicationID).Replace("{tool} · {app}")
	}
	return strings.NewReplacer(
		"{tool}", tool,
		"{app}", applicationID,
		"{count}", strconv.Itoa(extra),
	).Replace("{tool} · {app} +{count} more")
}

func PanelBlameReason(reason string) string {
	return strings.Replace("Reason: {reason}", "{reason}", reason, 1)
}

func PanelBlameCandidateHeading(index, total int) string {
	return strings.NewReplacer(
		"{index}", strconv.Itoa(index),
		"{total}", strconv.Itoa(total),
	).Replace("Receipt candidate {index}/{total}")
}

func PanelBlameReceiptSummary(tool, outcome, commitState string, installed bool) string {
	state := "not installed"
	if installed {
		state = "installed"
	}
	return strings.NewReplacer(
		"{tool}", tool,
		"{outcome}", outcome,
		"{commit}", commitState,
		"{installed}", state,
	).Replace("{tool} · {outcome} · {commit} · {installed}")
}

func PanelBlameReceiptIDs(applicationID, editID string) string {
	return strings.NewReplacer("{app}", applicationID, "{edit}", editID).Replace("Application {app} · Edit {edit}")
}

func PanelBlameReceiptOrigin(threadID, turnID, callID string) string {
	if turnID == "" {
		turnID = "—"
	}
	if callID == "" {
		callID = "—"
	}
	return strings.NewReplacer(
		"{thread}", threadID,
		"{turn}", turnID,
		"{call}", callID,
	).Replace("Origin thread {thread} · turn {turn} · call {call}")
}

func PanelBlameReceiptFlags(legacy bool, interference, supersededBy, restoresApp string) string {
	var parts []string
	if legacy {
		parts = append(parts, "legacy")
	}
	if interference != "" {
		parts = append(parts, strings.Replace("interference {value}", "{value}", interference, 1))
	}
	if supersededBy != "" {
		parts = append(parts, strings.Replace("superseded by {value}", "{value}", supersededBy, 1))
	}
	if restoresApp != "" {
		parts = append(parts, strings.Replace("restores {value}", "{value}", restoresApp, 1))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Replace("Receipt flags: {flags}", "{flags}", strings.Join(parts, " · "), 1)
}

func PanelBlamePathsHeading(count int) string {
	return strings.Replace("Touched paths ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelBlamePathRow(path, op, pathState string, splices int) string {
	return strings.NewReplacer(
		"{path}", path,
		"{op}", op,
		"{state}", pathState,
		"{splices}", counted(splices, "1 splice", "{count} splices"),
	).Replace("{path} · {op} · {state} · {splices}")
}

func PanelBlamePromptHeading(truncated bool) string {
	if truncated {
		return "Prompt snapshot (truncated)"
	}
	return "Prompt snapshot"
}

func PanelBlamePlanHeading(count int, truncated bool) string {
	if truncated {
		return strings.Replace("Plan snapshot ({count}, truncated)", "{count}", strconv.Itoa(count), 1)
	}
	return strings.Replace("Plan snapshot ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelBlamePlanItem(status, text string) string {
	return strings.NewReplacer("{status}", status, "{text}", text).Replace("[{status}] {text}")
}

func PanelBlameDiffsHeading(count int) string {
	return strings.Replace("Diff context ({count})", "{count}", strconv.Itoa(count), 1)
}

func PanelBlameDiffRowHeader(path, op, policy string, truncated bool) string {
	replacer := strings.NewReplacer("{path}", path, "{op}", op, "{policy}", policy)
	if truncated {
		return replacer.Replace("{path} · {op} · {policy} (truncated)")
	}
	return replacer.Replace("{path} · {op} · {policy}")
}

func PanelInspectBlame(path, spanLoc, tool, applicationID string) (string, bool) {
	if !validBlameMentionPath(path, spanLoc) {
		return "", false
	}
	cleanTool, ok := cleanBlameMentionMeta(tool)
	if !ok {
		return "", false
	}
	cleanApp, ok := cleanBlameMentionMeta(applicationID)
	if !ok {
		return "", false
	}
	target := path
	if spanLoc != "" {
		target = strings.NewReplacer("{path}", path, "{loc}", spanLoc).Replace("{path}:{loc}")
	}
	out := strings.NewReplacer(
		"{target}", target,
		"{app}", cleanApp,
		"{tool}", cleanTool,
	).Replace("@{target} inspect edit receipt {app} ({tool})")
	if countBlameMentionStarts(out) != 1 {
		return "", false
	}
	return out, true
}

func validBlameMentionPath(path, spanLoc string) bool {
	if path == "" || !utf8.ValidString(path) {
		return false
	}
	for _, r := range path {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	if spanLoc == "" {
		return !blameMentionSliceTail.MatchString(path)
	}
	return validBlameMentionRange(spanLoc)
}

func validBlameMentionRange(spanLoc string) bool {
	m := blameMentionRangePattern.FindStringSubmatch(spanLoc)
	if len(m) != 3 {
		return false
	}
	start, err := strconv.Atoi(m[1])
	if err != nil || start < 1 {
		return false
	}
	if m[2] == "" {
		return true
	}
	end, err := strconv.Atoi(m[2])
	return err == nil && end >= start
}

func cleanBlameMentionMeta(raw string) (string, bool) {
	if !utf8.ValidString(raw) {
		return "", false
	}
	cleaned := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw))
	if cleaned == "" {
		return "unknown", true
	}
	return cleaned, true
}

func countBlameMentionStarts(text string) int {
	count := 0
	prevSpace := true
	for _, r := range text {
		if r == '@' && prevSpace {
			count++
		}
		prevSpace = unicode.IsSpace(r)
	}
	return count
}
