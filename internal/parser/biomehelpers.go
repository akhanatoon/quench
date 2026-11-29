package parser

import (
	"encoding/json"
	"strconv"
	"strings"
)

func biomeMessageText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Content)
		}
		return b.String()
	}
	return ""
}

func biomeTextFailures(output string) []Failure {
	var failures []Failure
	lines := strings.Split(output, "\n")
	for i := 0; i < len(lines); i++ {
		m := biomeHeaderRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		ln, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		msg := ""
		warning := false
		for j := i + 1; j < len(lines); j++ {
			if biomeHeaderRe.MatchString(lines[j]) {
				break
			}
			s := strings.TrimSpace(lines[j])
			if s == "" {
				continue
			}
			if strings.HasPrefix(s, "⚠") || strings.HasPrefix(s, "ℹ") {
				warning = true
			}
			msg = strings.TrimSpace(strings.TrimLeft(s, "×✖⚠ℹ! "))
			break
		}
		if warning {
			continue
		}
		failures = append(failures, Failure{File: m[1], Line: ln, Column: col, Symbol: m[4], Message: msg, RawExcerpt: strings.TrimSpace(lines[i])})
	}
	return failures
}
