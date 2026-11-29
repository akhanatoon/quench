package parser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var biomeHeaderRe = regexp.MustCompile(`^\s*(.+?)(?::(\d+):(\d+))?\s+([^\s]+)\s+━`)

func parseBiome(output, projectDir string) []Failure {
	var report struct {
		Diagnostics []struct {
			Category    string          `json:"category"`
			Severity    string          `json:"severity"`
			Description string          `json:"description"`
			Message     json.RawMessage `json:"message"`
			Location    struct {
				Path struct {
					File string `json:"file"`
				} `json:"path"`
				Span       []int  `json:"span"`
				SourceCode string `json:"sourceCode"`
			} `json:"location"`
		} `json:"diagnostics"`
	}
	if json.Unmarshal([]byte(jsonSpan(output)), &report) == nil {
		var failures []Failure
		for _, d := range report.Diagnostics {
			if d.Severity != "error" {
				continue
			}
			msg := d.Description
			if msg == "" {
				msg = biomeMessageText(d.Message)
			}
			line := 0
			col := 0
			if len(d.Location.Span) > 0 {
				source := d.Location.SourceCode
				if source == "" && d.Location.Path.File != "" {
					p := d.Location.Path.File
					if !filepath.IsAbs(p) {
						p = filepath.Join(projectDir, p)
					}
					if b, e := os.ReadFile(p); e == nil {
						source = string(b)
					}
				}
				offset := d.Location.Span[0]
				if source != "" && offset >= 0 && offset <= len(source) {
					prefix := source[:offset]
					line = strings.Count(prefix, "\n") + 1
					col = len(prefix) - strings.LastIndex(prefix, "\n")
				}
			}
			failures = append(failures, Failure{File: d.Location.Path.File, Line: line, Column: col, Symbol: d.Category, Message: msg, RawExcerpt: msg})
		}
		return failures
	}
	return biomeTextFailures(output)
}
