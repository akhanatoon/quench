package parser

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const MaxUniqueFailures = 10

type Failure struct {
	File           string `json:"file,omitempty"`
	Line           int    `json:"line,omitempty"`
	Column         int    `json:"column,omitempty"`
	Symbol         string `json:"symbol,omitempty"`
	Message        string `json:"message"`
	SuggestedScope string `json:"suggested_scope,omitempty"`
	RawExcerpt     string `json:"raw_excerpt,omitempty"`
}

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// Parse dispatches raw command output to the right stack/tool parser and normalizes + caps failures.
func Parse(parserName string, command string, projectDir string, output string) ([]Failure, int) {
	failures, fallback, truncated := ParseWithFallback(parserName, command, projectDir, output)
	if len(fallback) > 0 {
		return fallback, 0
	}
	return failures, truncated
}

// ParseWithFallback returns recognized failures separately from a synthesized output summary.
func ParseWithFallback(parserName string, command string, projectDir string, output string) (failures, fallback []Failure, truncated int) {
	cleanOut := normalizeNewlines(StripANSI(output))
	kind := resolveParserKind(parserName, command)

	var raw []Failure
	switch kind {
	case "go-test":
		raw = parseGoTest(cleanOut, projectDir)
	case "go-vet", "golangci-lint":
		raw = parseGoVetOrLint(cleanOut)
	case "tsc":
		raw = parseTSC(cleanOut)
	case "eslint":
		raw = parseESLint(cleanOut)
	case "vitest", "jest":
		raw = parseVitestOrJest(cleanOut)
	case "ruff":
		raw = parseRuff(cleanOut)
	case "mypy":
		raw = parseMypy(cleanOut)
	case "pyright", "basedpyright":
		raw = parsePyright(cleanOut, projectDir)
	case "biome":
		raw = parseBiome(cleanOut, projectDir)
	case "oxlint":
		raw = parseOxlint(cleanOut, projectDir)
	case "nextest":
		raw = parseNextest(cleanOut)
	case "node-test":
		raw = parseNodeTest(cleanOut)
	case "bun-test":
		raw = parseBunTest(cleanOut)
	case "junit-xml", "junit":
		scanDir := ""
		if kindFromCommand(command) == "junit-xml" {
			scanDir = projectDir
		}
		raw = parseJUnit(cleanOut, scanDir)
	case "pytest":
		raw = parsePytest(cleanOut)
	case "rust-cargo", "cargo-check", "clippy":
		raw = parseRustCargo(cleanOut)
	case "rust-test", "cargo-test":
		raw = parseRustTest(cleanOut)
	}

	if len(raw) == 0 {
		raw, fallback = parseGeneric(cleanOut)
		if len(fallback) > 0 {
			fallback, _ = FinalizeFailures(fallback, projectDir)
		}
	}

	failures, truncated = FinalizeFailures(raw, projectDir)
	return failures, fallback, truncated
}

// ResolveKind returns the parser kind Parse would use for an explicit parser name and command.
func ResolveKind(explicit, command string) string { return resolveParserKind(explicit, command) }

func resolveParserKind(explicit string, command string) string {
	explicit = strings.ToLower(strings.TrimSpace(explicit))
	if explicit != "" && explicit != "auto" {
		return explicit
	}
	return kindFromCommand(command)
}

// normalizeNewlines converts CRLF and lone CR to LF so every parser sees one line-ending style.
func normalizeNewlines(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func StripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

// FinalizeFailures normalizes paths, populates suggested_scope, deduplicates, and enforces MaxUniqueFailures.
func FinalizeFailures(in []Failure, projectDir string) ([]Failure, int) {
	normProj := ""
	if projectDir != "" {
		if abs, err := filepath.Abs(projectDir); err == nil {
			normProj = strings.ToLower(filepath.ToSlash(abs))
		}
	}

	type dedupKey struct {
		file string
		line int
		sym  string
		msg  string
	}
	seen := make(map[dedupKey]bool, len(in))
	unique := make([]Failure, 0, len(in))

	for _, f := range in {
		f.File = normalizeFailurePath(f.File, normProj)
		f.Message = compactText(f.Message, 240)
		f.RawExcerpt = compactText(f.RawExcerpt, 280)
		if f.Message == "" {
			continue
		}
		if f.SuggestedScope == "" && f.File != "" {
			dir := path.Dir(f.File)
			if dir == "." || dir == "" {
				f.SuggestedScope = "."
			} else {
				f.SuggestedScope = dir
			}
		}

		k := dedupKey{
			file: f.File,
			line: f.Line,
			sym:  f.Symbol,
			msg:  f.Message,
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		unique = append(unique, f)
	}

	if len(unique) <= MaxUniqueFailures {
		return unique, 0
	}
	truncated := len(unique) - MaxUniqueFailures
	return unique[:MaxUniqueFailures], truncated
}

func normalizeFailurePath(p string, normProjLower string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(filepath.ToSlash(p), "\\", "/")
	p = strings.TrimPrefix(p, "/workspace/")
	if normProjLower != "" && strings.HasPrefix(strings.ToLower(p), normProjLower+"/") {
		p = p[len(normProjLower)+1:]
	}
	p = strings.TrimPrefix(p, "./")
	return p
}

func compactText(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r", ""))
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
