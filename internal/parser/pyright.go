package parser

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var pyrightTextRe = regexp.MustCompile(`^\s*(.+):(\d+):(\d+)\s+-\s+error:\s+(.+?)(?:\s+\((report\w+)\))?\s*$`)
var pyrightRuleSuffixRe = regexp.MustCompile(`\s*\((report\w+)\)\s*$`)

func parsePyright(output, projectDir string) []Failure {
	var report struct {
		Diagnostics []struct {
			File     string `json:"file"`
			Severity string `json:"severity"`
			Message  string `json:"message"`
			Rule     string `json:"rule"`
			Range    struct {
				Start struct {
					Line      int `json:"line"`
					Character int `json:"character"`
				} `json:"start"`
			} `json:"range"`
		} `json:"generalDiagnostics"`
	}
	if json.Unmarshal([]byte(jsonSpan(output)), &report) == nil {
		var failures []Failure
		for _, d := range report.Diagnostics {
			if d.Severity == "error" {
				failures = append(failures, Failure{File: d.File, Line: d.Range.Start.Line + 1, Column: d.Range.Start.Character + 1, Symbol: d.Rule, Message: strings.Join(strings.Fields(d.Message), " "), RawExcerpt: d.Message})
			}
		}
		return failures
	}
	var failures []Failure
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		m := pyrightTextRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ln, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		msg, rule := m[4], m[5]
		// Multi-line messages: indented continuation lines, the last one carrying "(reportXxx)".
		for j := i + 1; j < len(lines) && strings.HasPrefix(lines[j], "    "); j++ {
			cont := strings.TrimSpace(lines[j])
			if rm := pyrightRuleSuffixRe.FindStringSubmatch(cont); rm != nil {
				rule = rm[1]
				cont = strings.TrimSpace(strings.TrimSuffix(cont, rm[0]))
			}
			msg += " " + cont
		}
		failures = append(failures, Failure{File: m[1], Line: ln, Column: col, Symbol: rule, Message: msg, RawExcerpt: strings.TrimSpace(line)})
	}
	return failures
}

// jsonSpan trims stray text around a JSON object (banner lines, trailing summaries).
func jsonSpan(s string) string {
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}
