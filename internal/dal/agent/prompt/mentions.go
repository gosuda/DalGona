package prompt

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	maxMentionTreeDepth   = 4
	maxMentionTreeEntries = 200
	mentionReadLimit      = tool.ProjectionLimit + utf8.UTFMax - 1
)

var (
	mentionSlicePattern = regexp.MustCompile(`^(.+):[Ll]?(\d+)(?:-[Ll]?(\d+))?$`)
	skippedTreeDirs     = map[string]bool{
		".git":         true,
		"node_modules": true,
		"vendor":       true,
		".cache":       true,
		"dist":         true,
		"target":       true,
		"__pycache__":  true,
	}
)

type Mention struct {
	Path  string
	Text  string
	Model string
}

type modelCatalog func(token string) (string, bool)

func Mentions(prompt, cwd string, models modelCatalog) []Mention {
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		root = ""
	}
	mentions := make([]Mention, 0)
	seenModels := make(map[string]bool)
	for offset, r := range prompt {
		if r != '@' || !mentionStart(prompt, offset) {
			continue
		}
		mention, ok := resolveMention(root, mentionToken(prompt, offset), models)
		if !ok || seenModels[mention.Model] {
			continue
		}
		if mention.Model != "" {
			seenModels[mention.Model] = true
		}
		mentions = append(mentions, mention)
	}
	return mentions
}

func resolveMention(root, token string, models modelCatalog) (Mention, bool) {
	if token == "" {
		return Mention{}, false
	}
	if root != "" {
		if mention, ok := loadMention(root, token); ok {
			return mention, true
		}
	}
	if models == nil || !strings.Contains(token, "/") && !config.ValidPresetRole(token) {
		return Mention{}, false
	}
	id, ok := models(token)
	return Mention{Model: id}, ok && id != ""
}

func mentionStart(prompt string, offset int) bool {
	if offset == 0 {
		return true
	}
	previous, _ := utf8.DecodeLastRuneInString(prompt[:offset])
	return unicode.IsSpace(previous)
}

func mentionToken(prompt string, offset int) string {
	rest := prompt[offset+1:]
	end := strings.IndexFunc(rest, unicode.IsSpace)
	if end < 0 {
		return rest
	}
	return rest[:end]
}

type mentionSlice struct {
	base      string
	startLine int
	endLine   int
}

func loadMention(root, token string) (Mention, bool) {
	if slice, ok := parseMentionSlice(token); ok {
		return loadFileMention(root, token, slice.base, slice.startLine, slice.endLine)
	}
	if mention, ok := loadFileMention(root, token, token, 0, 0); ok {
		return mention, true
	}
	return loadDirectoryMention(root, token)
}

func parseMentionSlice(token string) (mentionSlice, bool) {
	matches := mentionSlicePattern.FindStringSubmatch(token)
	if len(matches) != 4 {
		return mentionSlice{}, false
	}
	startLine, err := strconv.Atoi(matches[2])
	if err != nil || startLine < 1 {
		return mentionSlice{}, false
	}
	endLine := startLine
	if matches[3] != "" {
		parsedEnd, endErr := strconv.Atoi(matches[3])
		if endErr != nil || parsedEnd < startLine {
			return mentionSlice{}, false
		}
		endLine = parsedEnd
	}
	return mentionSlice{base: matches[1], startLine: startLine, endLine: endLine}, true
}

func loadFileMention(root, display, path string, startLine, endLine int) (Mention, bool) {
	resolved, ok := RegularWorkspaceFile(root, path)
	if !ok {
		return Mention{}, false
	}
	file, err := os.Open(resolved)
	if err != nil {
		return Mention{}, false
	}
	defer file.Close()
	head, err := io.ReadAll(io.LimitReader(file, mentionReadLimit))
	if err != nil {
		return Mention{}, false
	}
	total := int64(len(head))
	if total == mentionReadLimit {
		info, err := file.Stat()
		if err != nil {
			return Mention{}, false
		}
		total = info.Size()
	}
	if !textHead(head, total > int64(len(head))) {
		return Mention{Path: display, Text: "[binary file skipped]"}, true
	}
	if startLine > 0 {
		return loadMentionSlice(io.MultiReader(bytes.NewReader(head), file), display, resolved, startLine, endLine)
	}
	text, _ := tool.ProjectSized(head, total, tool.KeepHead, resolved)
	return Mention{Path: display, Text: text}, true
}

func loadMentionSlice(r io.Reader, display, resolved string, startLine, endLine int) (Mention, bool) {
	sliced, err := sliceFileLines(r, startLine, endLine)
	if err != nil {
		return Mention{}, false
	}
	if !textHead(sliced.text, sliced.total > int64(len(sliced.text))) {
		return Mention{Path: display, Text: "[binary file skipped]"}, true
	}
	text, _ := tool.ProjectSized(sliced.text, sliced.total, tool.KeepHead, resolved)
	return Mention{Path: display, Text: text}, true
}

func textHead(head []byte, truncated bool) bool {
	if bytes.IndexByte(head, 0) >= 0 {
		return false
	}
	for i := len(head) - 1; truncated && i >= 0 && i >= len(head)-utf8.UTFMax; i-- {
		if !utf8.RuneStart(head[i]) {
			continue
		}
		if !utf8.FullRune(head[i:]) {
			head = head[:i]
		}
		break
	}
	return utf8.Valid(head)
}

type lineSlice struct {
	text  []byte
	total int64
}

func (s *lineSlice) write(p []byte) {
	s.total += int64(len(p))
	room := max(mentionReadLimit-len(s.text), 0)
	s.text = append(s.text, p[:min(len(p), room)]...)
}

func sliceFileLines(r io.Reader, startLine, endLine int) (lineSlice, error) {
	reader := bufio.NewReader(r)
	var out lineSlice
	var number []byte
	lines := 0
	for lines < endLine {
		if _, err := reader.Peek(1); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return lineSlice{}, err
		}
		lines++
		if lines < startLine {
			if err := skipLine(reader); err != nil {
				return lineSlice{}, err
			}
			continue
		}
		if lines > startLine {
			out.write([]byte{'\n'})
		}
		number = append(strconv.AppendInt(number[:0], int64(lines), 10), ':')
		out.write(number)
		if err := copyLine(reader, &out); err != nil {
			return lineSlice{}, err
		}
	}
	if lines < startLine {
		missing := fmt.Appendf(nil, "[No lines at or after %d; file has %d lines.]", startLine, lines)
		return lineSlice{text: missing, total: int64(len(missing))}, nil
	}
	return out, nil
}

func skipLine(reader *bufio.Reader) error {
	for {
		_, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
}

type lineCopier struct {
	out      *lineSlice
	carriage bool
}

func copyLine(reader *bufio.Reader, out *lineSlice) error {
	copier := lineCopier{out: out}
	for {
		chunk, err := reader.ReadSlice('\n')
		full := errors.Is(err, bufio.ErrBufferFull)
		if err != nil && !full && !errors.Is(err, io.EOF) {
			return err
		}
		if copier.copyChunk(chunk, err == nil, full) {
			return nil
		}
	}
}

func (c *lineCopier) copyChunk(chunk []byte, terminated, full bool) bool {
	if terminated {
		chunk = chunk[:len(chunk)-1]
	}
	if c.carriage && (!terminated || len(chunk) > 0) {
		c.out.write([]byte{'\r'})
	}
	c.carriage = false
	if (terminated || full) && len(chunk) > 0 && chunk[len(chunk)-1] == '\r' {
		chunk = chunk[:len(chunk)-1]
		c.carriage = full
	}
	c.out.write(chunk)
	return !full
}

type treeWalker struct {
	root  string
	lines []string
}

func loadDirectoryMention(root, token string) (Mention, bool) {
	resolved, info, ok := statWorkspaceEntry(root, token)
	if !ok || !info.IsDir() {
		return Mention{}, false
	}
	walker := &treeWalker{root: root}
	if walker.walk(resolved, "", 0) {
		walker.lines = append(walker.lines, fmt.Sprintf("[tree truncated at %d entries]", maxMentionTreeEntries))
	}
	return Mention{Path: token, Text: strings.Join(walker.lines, "\n")}, true
}

func (w *treeWalker) walk(dir, prefix string, depth int) bool {
	if depth >= maxMentionTreeDepth {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if w.visit(dir, prefix, depth, entry) {
			return true
		}
	}
	return false
}

func (w *treeWalker) visit(dir, prefix string, depth int, entry os.DirEntry) bool {
	if skippedTreeDirs[entry.Name()] {
		return false
	}
	if len(w.lines) >= maxMentionTreeEntries {
		return true
	}
	resolved, ok := containedWorkspaceEntry(w.root, filepath.Join(dir, entry.Name()))
	if !ok {
		return false
	}
	relName := joinTreeName(prefix, entry.Name())
	if isDirEntry(resolved, entry) {
		w.lines = append(w.lines, relName+"/")
		return w.walk(resolved, relName, depth+1)
	}
	w.lines = append(w.lines, relName)
	return false
}

func joinTreeName(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "/" + name
}

func isDirEntry(resolved string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	info, err := os.Stat(resolved)
	return err == nil && info.IsDir()
}

func containedWorkspaceEntry(root, candidate string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || outsidePath(rel) {
		return "", false
	}
	return resolved, true
}

func statWorkspaceEntry(root, path string) (string, os.FileInfo, bool) {
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	resolved, ok := containedWorkspaceEntry(root, candidate)
	if !ok {
		return "", nil, false
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, false
	}
	return resolved, info, true
}

func RegularWorkspaceFile(root, path string) (string, bool) {
	resolved, info, ok := statWorkspaceEntry(root, path)
	return resolved, ok && info.Mode().IsRegular()
}
