package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const defaultBlameContextMaxBytes = 65536

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }

func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func (env CLIEnv) blame(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return env.blameRootUsage()
	}
	switch args[0] {
	case "show":
		return env.blameShow(ctx, args[1:])
	case "status":
		return env.blameStatus(ctx, args[1:])
	case "alias":
		return env.blameAlias(ctx, args[1:])
	case "query":
		return env.blameQuery(ctx, args[1:])
	default:
		return env.blameQuery(ctx, args)
	}
}

func (env CLIEnv) blameRootUsage() error {
	fmt.Fprintf(
		env.Stderr,
		"usage: %s blame <path> [-L start,end | --bytes start:end] [--commit rev | --version id] [--json]\n"+
			"       %s blame show [<app-id>] [--edit id] [--thread id --call id] [--prompt] [--plan] [--diff] [--json]\n"+
			"       %s blame status [--thread id] [--json]\n"+
			"       %s blame alias --kind kind --target sha --file path[@versionId] [--json]\n",
		env.Product, env.Product, env.Product, env.Product,
	)
	return errUsage
}

func (env CLIEnv) resolveBlameWorkspace(explicit, threadID string) (string, error) {
	explicit = strings.TrimSpace(explicit)
	if env.Remote != "" {
		return explicit, nil
	}
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", fmt.Errorf("-C %s: %w", explicit, err)
		}
		return abs, nil
	}
	if strings.TrimSpace(threadID) != "" {
		return "", nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("getwd: %w", err)
	}
	return cwd, nil
}

type blameQueryFlags struct {
	lines       string
	byteRange   string
	commit      string
	versionID   string
	expectedSHA string
	threadID    string
	dir         string
	asJSON      bool
}

func (env CLIEnv) blameQuery(ctx context.Context, args []string) error {
	if env.Dial == nil {
		return errors.New("blame: no daemon connection configured")
	}
	params, asJSON, err := env.parseBlameQuery(args)
	if err != nil {
		return err
	}
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	var result rpc.BlameQueryResult
	if err = session.client.Call(ctx, rpc.MethodBlameQuery, params, &result); err != nil {
		return err
	}
	if asJSON {
		return writeBlameJSON(env, result)
	}
	return renderBlameQuery(env, result)
}

func (env CLIEnv) parseBlameQuery(args []string) (rpc.BlameQueryParams, bool, error) {
	var f blameQueryFlags
	cmdName := string(env.Product) + " blame"
	valueFlags := []string{"L", "bytes", "commit", "version", "expected-sha", "thread", "C"}
	flagArgs, pos, ok := splitSubcommandArgs(args, valueFlags)
	if !ok {
		return rpc.BlameQueryParams{}, false, env.flagProblem(cmdName, "missing flag argument")
	}
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.StringVar(&f.lines, "L", "", "1-based inclusive line range `start,end`")
	fs.StringVar(&f.byteRange, "bytes", "", "0-based half-open byte range `start:end`")
	fs.StringVar(&f.commit, "commit", "", "git commit `rev`")
	fs.StringVar(&f.versionID, "version", "", "provenance `versionId`")
	fs.StringVar(&f.expectedSHA, "expected-sha", "", "expected content `sha256`")
	fs.StringVar(&f.threadID, "thread", "", "scope to `threadId`")
	fs.StringVar(&f.dir, "C", "", "workspace root `dir`")
	fs.BoolVar(&f.asJSON, "json", false, "output JSON")
	if err := env.parseFlags(fs, flagArgs); err != nil {
		return rpc.BlameQueryParams{}, false, err
	}
	return env.buildBlameQueryParams(cmdName, f, pos)
}

func checkBlameQueryFlags(f blameQueryFlags, pos []string) string {
	if len(pos) > 1 || (len(pos) == 0 && f.versionID == "") {
		return "expected <path> or --version"
	}
	if f.commit != "" && f.versionID != "" {
		return "--commit and --version exclude each other"
	}
	if f.lines != "" && f.byteRange != "" {
		return "-L and --bytes exclude each other"
	}
	return ""
}

func (env CLIEnv) buildBlameQueryParams(cmdName string, f blameQueryFlags, pos []string) (rpc.BlameQueryParams, bool, error) {
	if problem := checkBlameQueryFlags(f, pos); problem != "" {
		return rpc.BlameQueryParams{}, false, env.flagProblem(cmdName, problem)
	}
	root, err := env.resolveBlameWorkspace(f.dir, f.threadID)
	if err != nil {
		return rpc.BlameQueryParams{}, false, err
	}
	params := rpc.BlameQueryParams{
		WorkspaceRoot: root,
		ThreadID:      f.threadID,
		VersionID:     f.versionID,
		Commit:        f.commit,
		ExpectedSHA:   f.expectedSHA,
	}
	if len(pos) == 1 {
		params.Path = pos[0]
	}
	if err = applyBlameRanges(&params, f.lines, f.byteRange); err != nil {
		return rpc.BlameQueryParams{}, false, env.flagProblem(cmdName, err.Error())
	}
	return params, f.asJSON, nil
}

func applyBlameRanges(params *rpc.BlameQueryParams, lines, byteRange string) error {
	if lines != "" {
		start, end, err := parseLineRangeFlag(lines)
		if err != nil {
			return err
		}
		params.StartLine, params.EndLine = &start, &end
	}
	if byteRange != "" {
		start, end, err := parseByteRangeFlag(byteRange)
		if err != nil {
			return err
		}
		params.StartByte, params.EndByte = &start, &end
	}
	return nil
}

func parseLineRangeFlag(spec string) (int, int, error) {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(spec), "L"), "l")
	sep := ","
	if !strings.Contains(trimmed, ",") && strings.Contains(trimmed, "-") {
		sep = "-"
	}
	left, right, hasSep := strings.Cut(trimmed, sep)
	start, err := strconv.Atoi(left)
	if err != nil || start < 1 {
		return 0, 0, fmt.Errorf("invalid -L range %q", spec)
	}
	if !hasSep {
		return start, start, nil
	}
	end, err := strconv.Atoi(right)
	if err != nil || end < start {
		return 0, 0, fmt.Errorf("invalid -L range %q", spec)
	}
	return start, end, nil
}

func parseByteRangeFlag(spec string) (int, int, error) {
	left, right, ok := strings.Cut(strings.TrimSpace(spec), ":")
	if !ok {
		return 0, 0, fmt.Errorf("invalid --bytes range %q; want start:end", spec)
	}
	start, err1 := strconv.Atoi(left)
	end, err2 := strconv.Atoi(right)
	if err1 != nil || err2 != nil || start < 0 || end < start {
		return 0, 0, fmt.Errorf("invalid --bytes range %q", spec)
	}
	return start, end, nil
}

type blameShowFlags struct {
	appID    string
	editID   string
	threadID string
	callID   string
	startSeq uint64
	prompt   bool
	plan     bool
	diff     bool
	maxBytes int
	asJSON   bool
}

type blameShowCombined struct {
	Change  rpc.ChangeReadResult        `json:"change"`
	Context *rpc.BlameContextReadResult `json:"context,omitzero"`
}

func (env CLIEnv) blameShow(ctx context.Context, args []string) error {
	if env.Dial == nil {
		return errors.New("blame show: no daemon connection configured")
	}
	f, err := env.parseBlameShow(args)
	if err != nil {
		return err
	}
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	var change rpc.ChangeReadResult
	changeParams := rpc.ChangeReadParams{
		ApplicationID: f.appID, EditID: f.editID, ThreadID: f.threadID, CallID: f.callID, StartSeq: f.startSeq,
	}
	if err = session.client.Call(ctx, rpc.MethodChangeRead, changeParams, &change); err != nil {
		return err
	}
	contextRes, err := fetchOptionalBlameContext(ctx, session, change.ApplicationID, f)
	if err != nil {
		return err
	}
	if f.asJSON {
		if contextRes == nil {
			return writeBlameJSON(env, change)
		}
		return writeBlameJSON(env, blameShowCombined{Change: change, Context: contextRes})
	}
	return renderBlameShow(env, change, contextRes)
}

func fetchOptionalBlameContext(ctx context.Context, session *cliSession, appID string, f blameShowFlags) (*rpc.BlameContextReadResult, error) {
	if !f.prompt && !f.plan && !f.diff {
		return nil, nil
	}
	ctxParams := rpc.BlameContextReadParams{
		ApplicationID: cmp.Or(appID, f.appID),
		EditID:        f.editID,
		IncludePrompt: f.prompt,
		IncludePlan:   f.plan,
		IncludeDiff:   f.diff,
		MaxBytes:      f.maxBytes,
	}
	var res rpc.BlameContextReadResult
	if err := session.client.Call(ctx, rpc.MethodBlameContextRead, ctxParams, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (env CLIEnv) parseBlameShow(args []string) (blameShowFlags, error) {
	f := blameShowFlags{maxBytes: defaultBlameContextMaxBytes}
	cmdName := string(env.Product) + " blame show"
	valueFlags := []string{"app", "edit", "thread", "call", "start-seq", "max-bytes"}
	flagArgs, pos, ok := splitSubcommandArgs(args, valueFlags)
	if !ok {
		return f, env.flagProblem(cmdName, "missing flag argument")
	}
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.StringVar(&f.appID, "app", "", "application `id`")
	fs.StringVar(&f.editID, "edit", "", "edit `id`")
	fs.StringVar(&f.threadID, "thread", "", "thread `id`")
	fs.StringVar(&f.callID, "call", "", "tool call `id`")
	fs.Uint64Var(&f.startSeq, "start-seq", 0, "journal start `seq`")
	fs.BoolVar(&f.prompt, "prompt", false, "include turn prompt")
	fs.BoolVar(&f.plan, "plan", false, "include todo plan snapshot")
	fs.BoolVar(&f.diff, "diff", false, "include bounded unified diff")
	fs.IntVar(&f.maxBytes, "max-bytes", defaultBlameContextMaxBytes, "context byte `budget`")
	fs.BoolVar(&f.asJSON, "json", false, "output JSON")
	if err := env.parseFlags(fs, flagArgs); err != nil {
		return f, err
	}
	return env.validateBlameShow(cmdName, f, pos)
}

func validBlameShowSelector(f blameShowFlags) bool {
	hasThreadPair := f.threadID != "" && f.callID != ""
	partialThreadPair := (f.threadID != "") != (f.callID != "")
	if partialThreadPair {
		return false
	}
	return boolInt(f.appID != "")+boolInt(f.editID != "")+boolInt(hasThreadPair) == 1
}

func (env CLIEnv) validateBlameShow(cmdName string, f blameShowFlags, pos []string) (blameShowFlags, error) {
	if len(pos) > 1 || (len(pos) == 1 && f.appID != "") {
		return f, env.flagProblem(cmdName, "specify at most one application id")
	}
	if len(pos) == 1 {
		f.appID = pos[0]
	}
	if !validBlameShowSelector(f) {
		return f, env.flagProblem(cmdName, "specify <app-id>, --edit, or both --thread and --call")
	}
	if f.maxBytes <= 0 {
		return f, env.flagProblem(cmdName, "--max-bytes must be positive")
	}
	return f, nil
}

func (env CLIEnv) blameStatus(ctx context.Context, args []string) error {
	if env.Dial == nil {
		return errors.New("blame status: no daemon connection configured")
	}
	cmdName := string(env.Product) + " blame status"
	flagArgs, pos, ok := splitSubcommandArgs(args, []string{"thread", "C"})
	if !ok {
		return env.flagProblem(cmdName, "missing flag argument")
	}
	var threadID, dir string
	var asJSON bool
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.StringVar(&threadID, "thread", "", "scope to `threadId`")
	fs.StringVar(&dir, "C", "", "workspace root `dir`")
	fs.BoolVar(&asJSON, "json", false, "output JSON")
	if err := env.parseFlags(fs, flagArgs); err != nil {
		return err
	}
	if len(pos) > 0 {
		return env.flagProblem(cmdName, fmt.Sprintf("unexpected argument %q", pos[0]))
	}
	root, err := env.resolveBlameWorkspace(dir, threadID)
	if err != nil {
		return err
	}
	return env.callBlameStatus(ctx, rpc.BlameStatusParams{WorkspaceRoot: root, ThreadID: threadID}, asJSON)
}

func (env CLIEnv) callBlameStatus(ctx context.Context, params rpc.BlameStatusParams, asJSON bool) error {
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	var result rpc.BlameStatusResult
	if err = session.client.Call(ctx, rpc.MethodBlameStatus, params, &result); err != nil {
		return err
	}
	if asJSON {
		return writeBlameJSON(env, result)
	}
	return renderBlameStatus(env, result)
}

type blameAliasFlags struct {
	kind     string
	target   string
	aliasID  string
	threadID string
	dir      string
	sources  stringListFlag
	parents  stringListFlag
	files    stringListFlag
	asJSON   bool
}

func (env CLIEnv) blameAlias(ctx context.Context, args []string) error {
	if env.Dial == nil {
		return errors.New("blame alias: no daemon connection configured")
	}
	params, asJSON, err := env.parseBlameAlias(args)
	if err != nil {
		return err
	}
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	var result rpc.BlameAliasRecordResult
	if err = session.client.Call(ctx, rpc.MethodBlameAliasRecord, params, &result); err != nil {
		return err
	}
	if asJSON {
		return writeBlameJSON(env, result)
	}
	return renderBlameAlias(env, result)
}

func (env CLIEnv) parseBlameAlias(args []string) (rpc.BlameAliasRecordParams, bool, error) {
	var f blameAliasFlags
	cmdName := string(env.Product) + " blame alias"
	valueFlags := []string{"kind", "target", "alias-id", "thread", "C", "source", "parent", "file"}
	flagArgs, pos, ok := splitSubcommandArgs(args, valueFlags)
	if !ok {
		return rpc.BlameAliasRecordParams{}, false, env.flagProblem(cmdName, "missing flag argument")
	}
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.StringVar(&f.kind, "kind", "", "alias `kind` (commit, amend, rebase, cherry_pick, squash, merge)")
	fs.StringVar(&f.target, "target", "", "target commit `sha`")
	fs.StringVar(&f.aliasID, "alias-id", "", "optional deterministic `aliasId`")
	fs.StringVar(&f.threadID, "thread", "", "scope to `threadId`")
	fs.StringVar(&f.dir, "C", "", "workspace root `dir`")
	fs.Var(&f.sources, "source", "source commit `sha` (repeatable)")
	fs.Var(&f.parents, "parent", "parent commit `sha` (repeatable)")
	fs.Var(&f.files, "file", "file `path[@sourceVersionId]` (repeatable)")
	fs.BoolVar(&f.asJSON, "json", false, "output JSON")
	if err := env.parseFlags(fs, flagArgs); err != nil {
		return rpc.BlameAliasRecordParams{}, false, err
	}
	return env.buildBlameAliasParams(cmdName, f, pos)
}

func parseAliasFileSpecs(specs []string) ([]rpc.BlameAliasFileInput, string) {
	files := make([]rpc.BlameAliasFileInput, 0, len(specs))
	for _, spec := range specs {
		path, verID, _ := strings.Cut(spec, "@")
		if strings.TrimSpace(path) == "" {
			return nil, fmt.Sprintf("invalid --file %q", spec)
		}
		files = append(files, rpc.BlameAliasFileInput{Path: path, SourceVersionID: verID})
	}
	return files, ""
}

func (env CLIEnv) buildBlameAliasParams(cmdName string, f blameAliasFlags, pos []string) (rpc.BlameAliasRecordParams, bool, error) {
	if len(pos) > 0 || f.kind == "" || f.target == "" || len(f.files) == 0 {
		return rpc.BlameAliasRecordParams{}, false, env.flagProblem(cmdName, "--kind, --target, and at least one --file are required")
	}
	root, err := env.resolveBlameWorkspace(f.dir, f.threadID)
	if err != nil {
		return rpc.BlameAliasRecordParams{}, false, err
	}
	files, problem := parseAliasFileSpecs(f.files)
	if problem != "" {
		return rpc.BlameAliasRecordParams{}, false, env.flagProblem(cmdName, problem)
	}
	return rpc.BlameAliasRecordParams{
		WorkspaceRoot: root,
		ThreadID:      f.threadID,
		AliasID:       f.aliasID,
		Kind:          f.kind,
		TargetCommit:  f.target,
		SourceCommits: f.sources,
		ParentCommits: f.parents,
		Files:         files,
	}, f.asJSON, nil
}

func splitSubcommandArgs(args, valueFlags []string) ([]string, []string, bool) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return flags, append(pos, args[i+1:]...), true
		}
		if isPositionalArg(arg) {
			pos = append(pos, arg)
			continue
		}
		next, ok := consumeSubcommandFlag(args, &i, valueFlags)
		if !ok {
			return nil, nil, false
		}
		flags = append(flags, next...)
	}
	return flags, pos, true
}

func isPositionalArg(arg string) bool {
	return !strings.HasPrefix(arg, "-") || arg == "-"
}

func consumeSubcommandFlag(args []string, index *int, valueFlags []string) ([]string, bool) {
	arg := args[*index]
	if !flagConsumesNext(arg, valueFlags) {
		return []string{arg}, true
	}
	if *index+1 >= len(args) {
		return nil, false
	}
	*index++
	return []string{arg, args[*index]}, true
}

func flagConsumesNext(arg string, valueFlags []string) bool {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
	if strings.Contains(trimmed, "=") {
		return false
	}
	for _, name := range valueFlags {
		if trimmed == name {
			return true
		}
	}
	return false
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func writeBlameJSON(env CLIEnv, v any) error {
	var buf bytes.Buffer
	if err := json.MarshalWrite(&buf, v, jsontext.WithIndent("  ")); err != nil {
		return err
	}
	buf.WriteByte('\n')
	_, err := env.Stdout.Write(buf.Bytes())
	return err
}

func cleanTermText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func shortID(id string) string {
	clean := cleanTermText(id)
	if len(clean) > 12 {
		return clean[:12]
	}
	return clean
}

func renderBlameQuery(env CLIEnv, r rpc.BlameQueryResult) error {
	var out strings.Builder
	target := cmp.Or(cleanTermText(r.Path), cleanTermText(r.VersionID))
	fmt.Fprintf(&out, "%s (%s, %d lines, %d bytes, policy: %s)\n",
		target, cleanTermText(r.TargetKind), r.TotalLines, r.TotalBytes, cleanTermText(r.CapturePolicy))
	if len(r.Spans) == 0 {
		out.WriteString("  (empty)\n")
	}
	for _, sp := range r.Spans {
		out.WriteString(formatBlameSpanLine(sp))
		out.WriteByte('\n')
	}
	_, err := env.Stdout.Write([]byte(out.String()))
	return err
}

func formatBlameSpanLine(sp rpc.BlameSpan) string {
	loc := fmt.Sprintf("B%d:%d", sp.StartByte, sp.EndByte)
	if sp.StartLine > 0 && sp.EndLine > 0 {
		loc = fmt.Sprintf("L%d-%d", sp.StartLine, sp.EndLine)
	}
	head := fmt.Sprintf("  %-11s %-12s %-20s", loc, "["+cleanTermText(sp.State)+"]", cleanTermText(sp.Evidence))
	if len(sp.Attributions) == 0 {
		if sp.Reason != "" {
			return head + " " + cleanTermText(sp.Reason)
		}
		return strings.TrimRight(head, " ")
	}
	parts := make([]string, 0, len(sp.Attributions))
	for _, attr := range sp.Attributions {
		parts = append(parts, fmt.Sprintf("%s (%s · thread %s · seq %d)",
			cleanTermText(attr.ApplicationID), cleanTermText(attr.Tool), shortID(attr.Origin.ThreadID), attr.Origin.StartSeq))
	}
	return head + " " + strings.Join(parts, "; ")
}

func renderBlameShow(env CLIEnv, c rpc.ChangeReadResult, ctxRes *rpc.BlameContextReadResult) error {
	var out strings.Builder
	fmt.Fprintf(&out, "Application: %s\nEdit:        %s\nTool:        %s",
		cleanTermText(c.ApplicationID), cleanTermText(c.EditID), cleanTermText(c.Tool))
	if c.Style != "" {
		fmt.Fprintf(&out, " (%s)", cleanTermText(c.Style))
	}
	fmt.Fprintf(&out, "\nOutcome:     %s (commit=%s, installed=%t)\nOrigin:      thread=%s turn=%s call=%s seq=%d\n",
		cleanTermText(c.Outcome), cleanTermText(c.CommitState), c.Installed,
		cleanTermText(c.Origin.ThreadID), cleanTermText(c.Origin.TurnID), cleanTermText(c.Origin.CallID), c.Origin.StartSeq)
	writeChangeLineageFields(&out, c)
	writeChangePathDetails(&out, c.Paths)
	if ctxRes != nil {
		writeBlameContextSections(&out, *ctxRes)
	}
	_, err := env.Stdout.Write([]byte(out.String()))
	return err
}

func writeChangeLineageFields(out *strings.Builder, c rpc.ChangeReadResult) {
	if c.Interference != "" {
		fmt.Fprintf(out, "Conflict:    %s\n", cleanTermText(c.Interference))
	}
	if c.SupersededBy != "" {
		fmt.Fprintf(out, "Superseded:  %s\n", cleanTermText(c.SupersededBy))
	}
	if c.RestoresApplicationID != "" {
		fmt.Fprintf(out, "Restores:    %s\n", cleanTermText(c.RestoresApplicationID))
	}
}

func writeChangePathDetails(out *strings.Builder, paths []rpc.ChangePathDetail) {
	fmt.Fprintf(out, "Paths (%d):\n", len(paths))
	for _, p := range paths {
		fmt.Fprintf(out, "  %s (%s, state=%s, installed=%t, bytes=%d, policy=%s)\n",
			cleanTermText(p.Path), cleanTermText(p.Op), cleanTermText(p.PathState), p.Installed, p.TotalBytes, cleanTermText(p.CapturePolicy))
	}
}

func writeBlameContextSections(out *strings.Builder, ctxRes rpc.BlameContextReadResult) {
	if ctxRes.PromptRef.Text != "" || ctxRes.PromptRef.Truncated {
		tag := ""
		if ctxRes.PromptRef.Truncated {
			tag = " [truncated]"
		}
		fmt.Fprintf(out, "\nPrompt (%d bytes)%s:\n%s\n", ctxRes.PromptRef.Bytes, tag, cleanTermText(ctxRes.PromptRef.Text))
	}
	if len(ctxRes.PlanRef.Items) > 0 {
		fmt.Fprintf(out, "\nPlan (%d items):\n", ctxRes.PlanRef.ItemCount)
		for _, item := range ctxRes.PlanRef.Items {
			fmt.Fprintf(out, "  [%s] %s\n", cleanTermText(item.Status), cleanTermText(item.Text))
		}
	}
	for _, d := range ctxRes.Diffs {
		writeBlameDiffSection(out, d)
	}
}

func writeBlameDiffSection(out *strings.Builder, d rpc.BlameDiffEntry) {
	switch {
	case d.Withheld:
		fmt.Fprintf(out, "\nDiff %s (%s): [withheld by %s policy]\n", cleanTermText(d.Path), cleanTermText(d.Op), cleanTermText(d.CapturePolicy))
	case d.Unavailable:
		fmt.Fprintf(out, "\nDiff %s (%s): [unavailable]\n", cleanTermText(d.Path), cleanTermText(d.Op))
	default:
		tag := ""
		if d.Truncated {
			tag = " [truncated]"
		}
		fmt.Fprintf(out, "\nDiff %s (%s)%s:\n%s\n", cleanTermText(d.Path), cleanTermText(d.Op), tag, cleanTermText(d.Diff))
	}
}

func renderBlameStatus(env CLIEnv, r rpc.BlameStatusResult) error {
	var out strings.Builder
	fmt.Fprintf(&out, "Threads:      %d (damaged: %d)\nEdits:        %d\nApplications: %d (installed: %d, legacy: %d)\nVersions:     %d (files: %d, excluded: %d)\nAliases:      %d (watermark: %s, seq=%d)\n",
		r.ThreadCount, r.DamagedThreadCount, r.EditCount,
		r.ApplicationCount, r.InstalledApplicationCount, r.LegacyApplicationCount,
		r.VersionCount, r.FileCount, r.ExcludedPathCount,
		r.AliasCount, cleanTermText(r.AliasWatermark.Status), r.AliasWatermark.VerifiedSeq)
	for _, tw := range r.Threads {
		if tw.DamagedSeq > 0 || tw.Status != "ok" {
			fmt.Fprintf(&out, "  thread %s: %s (verified=%d, damaged=%d)\n",
				cleanTermText(tw.ThreadID), cleanTermText(tw.Status), tw.VerifiedSeq, tw.DamagedSeq)
		}
	}
	_, err := env.Stdout.Write([]byte(out.String()))
	return err
}

func renderBlameAlias(env CLIEnv, r rpc.BlameAliasRecordResult) error {
	var out strings.Builder
	fmt.Fprintf(&out, "Alias: %s (%s -> %s, replayed=%t)\n",
		cleanTermText(r.AliasID), cleanTermText(r.Kind), cleanTermText(r.TargetCommit), r.Replayed)
	for _, f := range r.Files {
		fmt.Fprintf(&out, "  %s (%s, surviving=%d, policy=%s)\n",
			cleanTermText(f.Path), cleanTermText(f.Op), f.SurvivingCount, cleanTermText(f.CapturePolicy))
	}
	_, err := env.Stdout.Write([]byte(out.String()))
	return err
}
