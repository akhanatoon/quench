package parser

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	nextestFailRe = regexp.MustCompile(`^\s*(?:FAIL|TIMEOUT|SIGABRT|SIGSEGV|LEAK-FAIL)\s+\[\s*[\d.]+s\]\s+(?:\(\s*\d+/\s*\d+\)\s+)?(.+?)\s*$`)
)

type nextestPanic struct {
	file    string
	line    int
	col     int
	message string
}

// parseNextest parses `cargo nextest run` human output: FAIL status lines plus
// the captured `thread '...' panicked at file:line:col:` blocks.
func parseNextest(output string) []Failure {
	lines := strings.Split(output, "\n")
	panics := map[string]nextestPanic{}
	for i, raw := range lines {
		m := rustPanicRe.FindStringSubmatch(strings.TrimSpace(raw))
		if m == nil {
			continue
		}
		if _, ok := panics[m[1]]; ok {
			continue
		}
		ln, _ := strconv.Atoi(m[3])
		col, _ := strconv.Atoi(m[4])
		msg := ""
		for j := i + 1; j < len(lines) && j <= i+3; j++ {
			next := strings.TrimSpace(lines[j])
			if next != "" && !strings.HasPrefix(next, "note:") {
				msg = next
				break
			}
		}
		panics[m[1]] = nextestPanic{file: m[2], line: ln, col: col, message: msg}
	}

	var failures []Failure
	seen := map[string]bool{}
	for _, raw := range lines {
		m := nextestFailRe.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		fields := strings.Fields(m[1])
		if len(fields) == 0 {
			continue
		}
		name := fields[len(fields)-1]
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		f := Failure{Symbol: name, Message: "test failed", RawExcerpt: strings.TrimSpace(raw)}
		if p, ok := panics[name]; ok {
			f.File, f.Line, f.Column = p.file, p.line, p.col
			if p.message != "" {
				f.Message = p.message
			}
		}
		failures = append(failures, f)
	}
	return failures
}
