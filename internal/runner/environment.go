package runner

import (
	"strings"

	"github.com/akhanatoon/quench/internal/parser"
)

type environmentalRule int

const (
	environmentalNone environmentalRule = iota
	environmentalTool
	environmentalNodeModules
	environmentalCGO
)

func environmentalOutputRule(output, command string) environmentalRule {
	output = strings.ReplaceAll(parser.StripANSI(output), "\r", "\n")
	for count := 0; count < 5 && output != ""; {
		var line string
		line, output, _ = strings.Cut(output, "\n")
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" {
			continue
		}
		count++
		nodeBin := strings.Contains(line, "node_modules/.bin") || strings.Contains(line, "node_modules\\.bin")
		shell := strings.HasPrefix(line, "sh:") || strings.HasPrefix(line, "bash:") || strings.HasPrefix(line, "/bin/sh:") || strings.HasPrefix(line, "zsh:")
		missingModule := strings.Contains(line, "cannot find module")
		notFound := strings.Contains(line, "not found")
		switch {
		case missingModule && nodeBin:
			return environmentalNodeModules
		case (strings.Contains(line, "cgo: c compiler") && notFound), strings.Contains(line, "-race requires cgo"):
			return environmentalCGO
		case strings.Contains(line, "is not recognized as an internal or external command"),
			strings.Contains(line, "executable file not found in $path"),
			shell && notFound && !repoRelativeProgram(command),
			strings.Contains(line, "could not determine executable to run"),
			strings.Contains(line, "modulenotfounderror: no module named 'pytest'"),
			strings.Contains(line, "modulenotfounderror: no module named pytest"):
			return environmentalTool
		}
	}
	return environmentalNone
}

func matchEnvironmentalRule(code int, output, command string) environmentalRule {
	if (code == 127 || code == 9009) && !repoRelativeProgram(command) {
		return environmentalTool
	}
	return environmentalOutputRule(output, command)
}

func repoRelativeProgram(command string) bool {
	program := parser.FirstProgram(command)
	return strings.HasPrefix(program, ".") || strings.ContainsAny(program, `/\`)
}

// IsEnvironmental identifies the explicitly supported environment failure signatures.
func IsEnvironmental(code int, output, command string) bool {
	return matchEnvironmentalRule(code, output, command) != environmentalNone
}

// EnvironmentalHint supplies a hint for reports that lack saved match information.
func EnvironmentalHint(command string, failures []Failure) string {
	for _, f := range failures {
		if rule := environmentalOutputRule(f.RawExcerpt+"\n"+f.Message, command); rule != environmentalNone {
			return hintForEnvironmentalRule(rule, command)
		}
	}
	return ""
}

func hintForEnvironmentalRule(rule environmentalRule, command string) string {
	switch rule {
	case environmentalNone:
		return ""
	case environmentalNodeModules:
		return "run npm ci"
	case environmentalCGO:
		return "install a C compiler or drop -race"
	}
	if program := parser.FirstProgram(command); program != "" {
		return "tool missing: " + program
	}
	return "check required tools and dependencies"
}

func environmentalHintForOutput(code int, command, output string) string {
	return hintForEnvironmentalRule(matchEnvironmentalRule(code, output, command), command)
}
