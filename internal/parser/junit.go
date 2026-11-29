package parser

import (
	"encoding/xml"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	junitMaxDepth = 6
	junitMaxAge   = 5 * time.Minute
	junitMaxBytes = 5 << 20
	junitMaxFiles = 200
)

type junitProblem struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

type junitCase struct {
	Name      string         `xml:"name,attr"`
	Classname string         `xml:"classname,attr"`
	File      string         `xml:"file,attr"`
	Line      string         `xml:"line,attr"`
	Failures  []junitProblem `xml:"failure"`
	Errors    []junitProblem `xml:"error"`
}

// junitSuite also decodes a <testsuites> root: its children are <testsuite> elements.
type junitSuite struct {
	Cases  []junitCase  `xml:"testcase"`
	Suites []junitSuite `xml:"testsuite"`
}

var (
	junitJavaFrameRe = regexp.MustCompile(`\(([\w$.-]+\.(?:java|kt|scala|groovy)):(\d+)\)`)
	junitDotnetRe    = regexp.MustCompile(`in (.+?):line (\d+)`)
)

// parseJUnit parses generic JUnit/xUnit XML. The XML is taken from the command
// output when present; otherwise recently modified report files under
// projectDir are scanned (target/surefire-reports/TEST-*.xml,
// build/test-results/**/*.xml, **/junit*.xml; depth <= 6, skipping
// node_modules and .git, files modified within the last 5 minutes, no symlinks, <= 5 MiB each).
func parseJUnit(output, projectDir string) []Failure {
	if doc := extractXML(output); doc != "" {
		return junitFailures(doc)
	}
	var failures []Failure
	for _, p := range findJUnitReports(projectDir) {
		if b, ok := readCapped(p); ok {
			failures = append(failures, junitFailures(normalizeNewlines(string(b)))...)
		}
	}
	return failures
}

func extractXML(output string) string {
	start := strings.Index(output, "<?xml")
	if start < 0 {
		start = strings.Index(output, "<testsuite")
	}
	if start < 0 {
		return ""
	}
	end := len(output)
	for _, closer := range []string{"</testsuites>", "</testsuite>"} {
		if i := strings.LastIndex(output, closer); i >= 0 && i+len(closer) <= end {
			end = i + len(closer)
			break
		}
	}
	return output[start:end]
}

func junitFailures(doc string) []Failure {
	var root junitSuite
	if err := xml.Unmarshal([]byte(doc), &root); err != nil {
		return nil
	}
	var failures []Failure
	var walk func(s junitSuite)
	walk = func(s junitSuite) {
		for _, c := range s.Cases {
			probs := append(append([]junitProblem{}, c.Failures...), c.Errors...)
			if len(probs) == 0 {
				continue
			}
			failures = append(failures, junitFailure(c, probs[0]))
		}
		for _, sub := range s.Suites {
			walk(sub)
		}
	}
	walk(root)
	return failures
}

func junitFailure(c junitCase, p junitProblem) Failure {
	sym := c.Name
	if c.Classname != "" {
		sym = c.Classname + "." + c.Name
	}
	text := strings.TrimSpace(p.Text)
	msg := strings.TrimSpace(p.Message)
	if msg == "" {
		msg = strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	}
	if msg == "" {
		msg = p.Type
	}
	if msg == "" {
		msg = "test failed"
	}
	f := Failure{File: c.File, Symbol: sym, Message: msg, RawExcerpt: sym + ": " + msg}
	f.Line, _ = strconv.Atoi(c.Line)
	if f.File == "" {
		if frames := junitJavaFrameRe.FindAllStringSubmatch(text, -1); len(frames) > 0 {
			// Prefer the frame inside the test class itself over library/production frames.
			pick := frames[0]
			simple := c.Classname[strings.LastIndex(c.Classname, ".")+1:]
			for _, fr := range frames {
				if strings.TrimSuffix(fr[1], filepath.Ext(fr[1])) == simple {
					pick = fr
					break
				}
			}
			f.File = pick[1]
			f.Line, _ = strconv.Atoi(pick[2])
		} else if m := junitDotnetRe.FindStringSubmatch(text); m != nil {
			f.File = m[1]
			f.Line, _ = strconv.Atoi(m[2])
		}
	}
	return f
}

func findJUnitReports(projectDir string) []string {
	if projectDir == "" {
		return nil
	}
	cutoff := time.Now().Add(-junitMaxAge)
	var found []string
	_ = filepath.WalkDir(projectDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, rerr := filepath.Rel(projectDir, p)
		if rerr != nil {
			return nil
		}
		depth := 0
		if rel != "." {
			depth = strings.Count(filepath.ToSlash(rel), "/") + 1
		}
		if d.IsDir() {
			if name := d.Name(); name == "node_modules" || name == ".git" || depth > junitMaxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || depth > junitMaxDepth || len(found) >= junitMaxFiles || !isJUnitReport(filepath.ToSlash(rel)) {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil && info.ModTime().After(cutoff) {
			found = append(found, p)
		}
		return nil
	})
	return found
}

func isJUnitReport(rel string) bool {
	base := rel[strings.LastIndex(rel, "/")+1:]
	if !strings.HasSuffix(base, ".xml") {
		return false
	}
	switch {
	case strings.Contains("/"+rel, "/target/surefire-reports/") && strings.HasPrefix(base, "TEST-"):
		return true
	case strings.Contains("/"+rel, "/build/test-results/"):
		return true
	case strings.HasPrefix(strings.ToLower(base), "junit"):
		return true
	}
	return false
}

// readCapped reads a report file, skipping it when it exceeds junitMaxBytes.
func readCapped(p string) ([]byte, bool) {
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, junitMaxBytes+1))
	if err != nil || len(b) > junitMaxBytes {
		return nil, false
	}
	return b, true
}
