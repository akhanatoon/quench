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
	environmentalPlatformBinary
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

// platformBinaryMarkers name packages that ship per-platform native binaries;
// platformBinaryTriggers are the messages their loaders print when the binary
// for the running platform is missing (typically node_modules installed on
// another OS, e.g. a Windows host mounted into a Linux container).
var (
	platformBinaryMarkers = []string{
		"@rollup/rollup-", "@esbuild/", "esbuild for another platform", "@swc/core", "@next/swc",
		"lightningcss", "@img/sharp", `"sharp"`, "'sharp'", "@parcel/watcher", "@tailwindcss/oxide",
	}
	platformBinaryTriggers = []string{
		"cannot find module", "failed to load native binding", "native binding", "could not load",
		"another platform", "unsupported platform", "invalid elf header", "exec format error",
		"not a valid win32 application", "no native build", "failed to load swc binary",
	}
)

// platformBinaryWindow is how many lines a trigger and a marker may be apart.
// Loader errors name the package on the same line or in the next stack frames;
// requiring proximity keeps an unrelated "Cannot find module './x'" code error
// in a project that merely uses swc/esbuild from being hidden as [ENV].
const platformBinaryWindow = 3

// IsPlatformBinaryError reports node_modules native-binary mismatches anywhere
// in the output. It is independent of parsed failures: runners such as vitest
// wrap the loader error in a parsed test failure.
func IsPlatformBinaryError(output string) bool {
	lines := strings.Split(strings.ToLower(parser.StripANSI(output)), "\n")
	for i, line := range lines {
		if !containsAny(line, platformBinaryTriggers) {
			continue
		}
		lo, hi := i-platformBinaryWindow, i+platformBinaryWindow
		if lo < 0 {
			lo = 0
		}
		if hi >= len(lines) {
			hi = len(lines) - 1
		}
		for j := lo; j <= hi; j++ {
			if containsAny(lines[j], platformBinaryMarkers) {
				return true
			}
		}
	}
	return false
}

func containsAny(s string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// PlatformBinaryHint is shown for node_modules built for another platform.
const PlatformBinaryHint = "host node_modules built for another platform; use --local or let quench install deps in the sandbox (sandbox.node_modules: volume)"

func matchEnvironmentalRule(code int, output, command string) environmentalRule {
	if IsPlatformBinaryError(output) {
		return environmentalPlatformBinary
	}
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
		if IsPlatformBinaryError(f.RawExcerpt + "\n" + f.Message) {
			return PlatformBinaryHint
		}
	}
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
	case environmentalPlatformBinary:
		return PlatformBinaryHint
	}
	if program := parser.FirstProgram(command); program != "" {
		return "tool missing: " + program
	}
	return "check required tools and dependencies"
}

func environmentalHintForOutput(code int, command, output string) string {
	return hintForEnvironmentalRule(matchEnvironmentalRule(code, output, command), command)
}
