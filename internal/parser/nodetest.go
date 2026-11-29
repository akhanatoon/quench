package parser

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	tapNotOkRe    = regexp.MustCompile(`^\s*not ok \d+ - (.+?)(?:\s+#.*)?$`)
	tapOkRe       = regexp.MustCompile(`^\s*ok \d+ - `)
	tapLocationRe = regexp.MustCompile(`^\s*location:\s*'?(?:file://)?(.+?):(\d+):(\d+)'?\s*$`)
	tapErrorRe    = regexp.MustCompile(`^(\s*)error:\s*(.*)$`)
	winDriveRe    = regexp.MustCompile(`^/[A-Za-z]:`)

	bunFailRe      = regexp.MustCompile(`^\(fail\)\s+(.+?)(?:\s+\[[\d.]+m?s\])?\s*$`)
	bunErrorRe     = regexp.MustCompile(`^error:\s*(.+)$`)
	bunAtRe        = regexp.MustCompile(`^\s*at\s+(?:.*?\()?((?:[A-Za-z]:)?[^\s():]+):(\d+):(\d+)\)?\s*$`)
	bunFileHeadRe  = regexp.MustCompile(`^(\S+\.(?:[cm]?[jt]sx?)):$`)
	bunExpectRecRe = regexp.MustCompile(`^(Expected|Received):\s*(.+)$`)
)

func cleanTapPath(p string) string {
	if winDriveRe.MatchString(p) {
		return p[1:]
	}
	return p
}

// parseNodeTest parses TAP output from `node --test` (tap or default spec-less TAP reporter).
func parseNodeTest(output string) []Failure {
	var failures []Failure
	var cur *Failure
	inError := false
	errIndent := 0
	var errLines []string

	finish := func() {
		if cur == nil {
			return
		}
		msg := ""
		n := 0
		for _, l := range errLines {
			l = strings.TrimSpace(l)
			if l == "" {
				continue
			}
			if msg != "" {
				msg += " "
			}
			msg += l
			if n++; n == 2 {
				break
			}
		}
		if msg == "" {
			msg = "test failed: " + cur.Symbol
		}
		cur.Message = msg
		failures = append(failures, *cur)
		cur = nil
		inError = false
		errLines = nil
	}

	for _, raw := range strings.Split(output, "\n") {
		if m := tapNotOkRe.FindStringSubmatch(raw); m != nil {
			finish()
			cur = &Failure{Symbol: m[1], RawExcerpt: strings.TrimSpace(raw)}
			errLines = nil
			inError = false
			continue
		}
		if tapOkRe.MatchString(raw) || strings.HasPrefix(strings.TrimSpace(raw), "# ") {
			finish()
			continue
		}
		if cur == nil {
			continue
		}
		if inError {
			trimmed := strings.TrimLeft(raw, " ")
			indent := len(raw) - len(trimmed)
			if strings.TrimSpace(raw) == "" || indent > errIndent {
				errLines = append(errLines, raw)
				continue
			}
			inError = false
		}
		if m := tapLocationRe.FindStringSubmatch(raw); m != nil {
			cur.File = cleanTapPath(m[1])
			cur.Line, _ = strconv.Atoi(m[2])
			cur.Column, _ = strconv.Atoi(m[3])
			continue
		}
		if strings.Contains(raw, "failureType: 'subtestsFailed'") {
			cur = nil
			continue
		}
		if m := tapErrorRe.FindStringSubmatch(raw); m != nil {
			val := strings.TrimSpace(m[2])
			if strings.HasPrefix(val, "|") {
				inError = true
				errIndent = len(m[1])
			} else {
				errLines = append(errLines, strings.Trim(val, `'"`))
			}
		}
	}
	finish()
	return failures
}

// parseBunTest parses `bun test` output: an `error:` block, its `at ...` frames
// and the following `(fail) suite > name [time]` line.
func parseBunTest(output string) []Failure {
	var failures []Failure
	var fileHead, errMsg string
	var expect []string
	var locFile string
	var locLine, locCol int

	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if m := bunFileHeadRe.FindStringSubmatch(line); m != nil {
			fileHead = m[1]
			continue
		}
		if m := bunErrorRe.FindStringSubmatch(line); m != nil {
			errMsg = m[1]
			expect = nil
			locFile, locLine, locCol = "", 0, 0
			continue
		}
		if m := bunExpectRecRe.FindStringSubmatch(line); m != nil && errMsg != "" {
			expect = append(expect, m[1]+": "+m[2])
			continue
		}
		if m := bunAtRe.FindStringSubmatch(raw); m != nil && locFile == "" && !strings.Contains(m[1], "node_modules") {
			locFile = m[1]
			locLine, _ = strconv.Atoi(m[2])
			locCol, _ = strconv.Atoi(m[3])
			continue
		}
		if m := bunFailRe.FindStringSubmatch(line); m != nil {
			f := Failure{Symbol: m[1], Message: errMsg, File: locFile, Line: locLine, Column: locCol, RawExcerpt: line}
			if len(expect) > 0 {
				f.Message += " " + strings.Join(expect, " ")
			}
			if f.File == "" {
				f.File = fileHead
			}
			if f.Message == "" {
				f.Message = "test failed"
			}
			failures = append(failures, f)
			errMsg, expect, locFile, locLine, locCol = "", nil, "", 0, 0
		}
	}
	return failures
}
