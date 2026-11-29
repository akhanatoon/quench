package parser

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var oxlintHeaderRe = regexp.MustCompile(`^\s*[×✖]\s*(?:([\w@/.-]+\([^)]*\)):\s*)?(.+)$`)
var oxlintLocationRe = regexp.MustCompile(`\[([^\]]+):(\d+):(\d+)\]`)

func parseOxlint(output, projectDir string) []Failure {
	var report struct {
		Diagnostics []struct {
			Message  string `json:"message"`
			Code     string `json:"code"`
			Severity string `json:"severity"`
			Labels   []struct {
				Span struct {
					Offset int `json:"offset"`
					Line   int `json:"line"`
					Column int `json:"column"`
				} `json:"span"`
			} `json:"labels"`
			Filename string `json:"filename"`
		} `json:"diagnostics"`
	}
	if json.Unmarshal([]byte(jsonSpan(output)), &report) == nil {
		var failures []Failure
		for _, d := range report.Diagnostics {
			if d.Severity != "error" {
				continue
			}
			f := Failure{File: d.Filename, Symbol: d.Code, Message: d.Message, RawExcerpt: d.Message}
			if len(d.Labels) > 0 {
				f.Line = d.Labels[0].Span.Line
				f.Column = d.Labels[0].Span.Column
			}
			failures = append(failures, f)
		}
		return failures
	}
	var failures []Failure
	var current *Failure
	for _, line := range strings.Split(output, "\n") {
		if m := oxlintHeaderRe.FindStringSubmatch(line); m != nil {
			failures = append(failures, Failure{Symbol: strings.TrimSpace(m[1]), Message: strings.TrimSpace(m[2]), RawExcerpt: strings.TrimSpace(line)})
			current = &failures[len(failures)-1]
			continue
		}
		if current != nil {
			if m := oxlintLocationRe.FindStringSubmatch(line); m != nil {
				current.File = m[1]
				current.Line, _ = strconv.Atoi(m[2])
				current.Column, _ = strconv.Atoi(m[3])
				current = nil
			}
		}
	}
	return failures
}
