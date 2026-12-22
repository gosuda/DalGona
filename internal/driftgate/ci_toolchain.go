package driftgate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	checkCIToolchain = "ci-toolchain"
	ciWorkflowDirRel = ".github/workflows"
	ciWorkflowRel    = ciWorkflowDirRel + "/ci.yml"
	webToolchainRel  = "docs/dalgona/decisions/web-toolchain.md"
)

type lineValue struct {
	line  int
	value string
}

type workflowPin struct {
	file string
	lineValue
}

func CheckCIToolchain(root string) []Finding {
	ciNodes, findings := loadWorkflowNodeVersions(root)
	if len(findings) > 0 {
		return findings
	}
	docText, err := readRepoFile(root, webToolchainRel)
	if err != nil {
		return []Finding{missingFileFinding(checkCIToolchain, webToolchainRel, err)}
	}
	docNodes := parseDocNodeVersions(docText)
	var out []Finding
	if !slices.ContainsFunc(ciNodes, func(pin workflowPin) bool { return pin.file == ciWorkflowRel }) {
		out = append(out, Finding{Check: checkCIToolchain, File: ciWorkflowRel, Symbol: "node-version", Want: "at least one pin", Got: "none"})
	}
	if len(docNodes) == 0 {
		out = append(out, Finding{Check: checkCIToolchain, File: webToolchainRel, Symbol: "Node.js", Want: "one table row", Got: "none"})
	}
	if len(docNodes) > 1 {
		out = append(out, Finding{Check: checkCIToolchain, File: webToolchainRel, Line: docNodes[1].line, Symbol: "Node.js", Want: "one table row", Got: fmt.Sprintf("%d rows", len(docNodes))})
	}
	if len(docNodes) != 1 {
		sortFindings(out)
		return out
	}
	want := docNodes[0].value
	for _, found := range ciNodes {
		if found.value != want {
			out = append(out, Finding{
				Check:  checkCIToolchain,
				File:   found.file,
				Line:   found.line,
				Symbol: "node-version",
				Want:   want,
				Got:    found.value,
			})
		}
	}
	sortFindings(out)
	return out
}

func loadWorkflowNodeVersions(root string) ([]workflowPin, []Finding) {
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(ciWorkflowRel))); err != nil {
		return nil, []Finding{missingFileFinding(checkCIToolchain, ciWorkflowRel, err)}
	}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(ciWorkflowDirRel)))
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCIToolchain, ciWorkflowDirRel, err)}
	}
	var out []workflowPin
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || (!strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml")) {
			continue
		}
		rel := ciWorkflowDirRel + "/" + name
		text, err := readRepoFile(root, rel)
		if err != nil {
			return nil, []Finding{missingFileFinding(checkCIToolchain, rel, err)}
		}
		for _, pin := range parseCINodeVersions(text) {
			out = append(out, workflowPin{file: rel, lineValue: pin})
		}
	}
	return out, nil
}

func parseCINodeVersions(text string) []lineValue {
	var out []lineValue
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "node-version:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "node-version:"))
		if idx := strings.IndexByte(rest, '#'); idx >= 0 {
			rest = strings.TrimSpace(rest[:idx])
		}
		rest = strings.Trim(rest, `"'`)
		if rest != "" {
			out = append(out, lineValue{line: i + 1, value: rest})
		}
	}
	return out
}

func parseDocNodeVersions(text string) []lineValue {
	var out []lineValue
	for i, raw := range strings.Split(text, "\n") {
		cells := tableCells(raw)
		if len(cells) < 2 || isSeparatorRow(cells) {
			continue
		}
		if strings.HasPrefix(cells[0], "Node.js") {
			out = append(out, lineValue{line: i + 1, value: stripBackticks(cells[1])})
		}
	}
	return out
}
