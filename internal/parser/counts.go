package parser

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// TestCounts reports how many tests a test runner executed. Known is false when the
// output carries no evidence either way; callers must not treat that as zero tests.
type TestCounts struct {
	Run     int
	Skipped int
	Known   bool
}

var (
	vitestTestsLineRe = regexp.MustCompile(`^\s*Tests\s+(.+)$`)
	jestTestsLineRe   = regexp.MustCompile(`^\s*Tests:\s+(.+)$`)
	countWordRe       = regexp.MustCompile(`(\d+)\s+(passed|failed|skipped|todo|pending|xfailed|xpassed|errors?|deselected)\b`)
	pytestSummaryLine = regexp.MustCompile(`\bin\s+[\d.]+s\b`)
	cargoResultRe     = regexp.MustCompile(`^test result: \w+\.\s+(\d+) passed;\s+(\d+) failed;\s+(\d+) ignored;`)
	nextestSummaryRe  = regexp.MustCompile(`Summary \[[^\]]*\]\s+(\d+) tests? run: (\d+) passed(?:.*?(\d+) skipped)?`)
	tapCountRe        = regexp.MustCompile(`^# (tests|pass|fail|skipped|todo) (\d+)\s*$`)
)

// CountTests extracts executed and skipped test counts for test-runner parser kinds.
// Lint, typecheck and build kinds always return Known=false.
func CountTests(parserName, command, output string) TestCounts {
	out := normalizeNewlines(StripANSI(output))
	switch resolveParserKind(parserName, command) {
	case "go-test":
		return countGoTest(out)
	case "vitest":
		return countJSSummary(out, vitestTestsLineRe, "no test files found")
	case "jest":
		return countJSSummary(out, jestTestsLineRe, "no tests found")
	case "pytest":
		return countPytest(out)
	case "rust-test", "cargo-test":
		return countCargoTest(out)
	case "nextest":
		return countNextest(out)
	case "node-test":
		return countTap(out)
	}
	return TestCounts{}
}

// countGoTest counts top-level tests from `go test -json` events; plain output is unknown.
func countGoTest(output string) TestCounts {
	var c TestCounts
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev goTestEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.Action == "" {
			continue
		}
		c.Known = true
		if ev.Test == "" || strings.Contains(ev.Test, "/") {
			continue
		}
		switch ev.Action {
		case "pass", "fail":
			c.Run++
		case "skip":
			c.Skipped++
		}
	}
	return c
}

func countJSSummary(output string, lineRe *regexp.Regexp, noneMarker string) TestCounts {
	var c TestCounts
	for _, raw := range strings.Split(output, "\n") {
		if m := lineRe.FindStringSubmatch(raw); m != nil {
			c = TestCounts{Known: true}
			for _, w := range countWordRe.FindAllStringSubmatch(m[1], -1) {
				n, _ := strconv.Atoi(w[1])
				switch w[2] {
				case "passed", "failed":
					c.Run += n
				case "skipped", "todo", "pending":
					c.Skipped += n
				}
			}
			return c
		}
		if strings.Contains(strings.ToLower(raw), noneMarker) {
			c.Known = true
		}
	}
	return c
}

func countPytest(output string) TestCounts {
	var c TestCounts
	for _, raw := range strings.Split(output, "\n") {
		line := strings.ToLower(strings.TrimSpace(raw))
		if strings.Contains(line, "no tests ran") {
			return TestCounts{Known: true}
		}
		if !pytestSummaryLine.MatchString(line) {
			continue
		}
		words := countWordRe.FindAllStringSubmatch(line, -1)
		if len(words) == 0 {
			continue
		}
		c = TestCounts{Known: true}
		for _, w := range words {
			n, _ := strconv.Atoi(w[1])
			switch w[2] {
			case "passed", "failed", "xfailed", "xpassed", "error", "errors":
				c.Run += n
			case "skipped":
				c.Skipped += n
			}
		}
	}
	return c
}

func countCargoTest(output string) TestCounts {
	var c TestCounts
	for _, raw := range strings.Split(output, "\n") {
		if m := cargoResultRe.FindStringSubmatch(strings.TrimSpace(raw)); m != nil {
			c.Known = true
			passed, _ := strconv.Atoi(m[1])
			failed, _ := strconv.Atoi(m[2])
			ignored, _ := strconv.Atoi(m[3])
			c.Run += passed + failed
			c.Skipped += ignored
		}
	}
	return c
}

func countNextest(output string) TestCounts {
	for _, raw := range strings.Split(output, "\n") {
		if m := nextestSummaryRe.FindStringSubmatch(raw); m != nil {
			run, _ := strconv.Atoi(m[1])
			skipped, _ := strconv.Atoi(m[3])
			return TestCounts{Run: run, Skipped: skipped, Known: true}
		}
		if strings.Contains(raw, "error: no tests to run") {
			return TestCounts{Known: true}
		}
	}
	return TestCounts{}
}

func countTap(output string) TestCounts {
	var c TestCounts
	var total, skipped int
	for _, raw := range strings.Split(output, "\n") {
		if m := tapCountRe.FindStringSubmatch(raw); m != nil {
			n, _ := strconv.Atoi(m[2])
			switch m[1] {
			case "tests":
				total = n
				c.Known = true
			case "skipped", "todo":
				skipped += n
			}
		}
	}
	c.Skipped = skipped
	c.Run = max(total-skipped, 0)
	return c
}
