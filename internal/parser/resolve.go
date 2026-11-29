package parser

import (
	"strings"
)

// splitShellSegments splits a command on &&, ||, ; and | outside of quotes.
func splitShellSegments(cmd string) []string {
	var segs []string
	var cur strings.Builder
	var quote rune
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segs = append(segs, s)
		}
		cur.Reset()
	}
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			cur.WriteRune(r)
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
			cur.WriteRune(r)
		case ';', '|', '\n':
			flush()
			if r == '|' && i+1 < len(rs) && rs[i+1] == '|' {
				i++
			}
		case '&':
			if i+1 < len(rs) && rs[i+1] == '&' {
				flush()
				i++
			} else {
				cur.WriteRune(r)
			}
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return segs
}

// tokenizeSegment splits on whitespace, honouring single and double quotes.
func tokenizeSegment(seg string) []string {
	var toks []string
	var cur strings.Builder
	var quote rune
	has := false
	for _, r := range seg {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			has = true
		case r == ' ' || r == '\t':
			if has || cur.Len() > 0 {
				toks = append(toks, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if has || cur.Len() > 0 {
		toks = append(toks, cur.String())
	}
	return toks
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i, r := range tok[:eq] {
		if r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// FirstProgram returns the first program token after any leading environment assignments.
func FirstProgram(command string) string {
	for depth := 0; depth < 4; depth++ {
		segments := splitShellSegments(command)
		if len(segments) == 0 {
			return ""
		}
		toks, inner := stripWrappers(tokenizeSegment(segments[0]))
		if inner != "" {
			command = inner
			continue
		}
		if len(toks) > 0 {
			return toks[0]
		}
		return ""
	}
	return ""
}

func toolBasename(tok string) string {
	tok = strings.ReplaceAll(tok, "\\", "/")
	if i := strings.LastIndexByte(tok, '/'); i >= 0 {
		tok = tok[i+1:]
	}
	tok = strings.ToLower(tok)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		tok = strings.TrimSuffix(tok, ext)
	}
	if i := strings.IndexByte(tok, '@'); i > 0 {
		tok = tok[:i]
	}
	return tok
}

// valueFlags are runner flags whose following token is a value, not a command.
var valueFlags = map[string]bool{
	"--filter": true, "-F": true, "-C": true, "--dir": true, "--prefix": true,
	"-w": true, "--workspace": true, "-p": true, "--package": true,
}

func skipFlags(toks []string) []string {
	for len(toks) > 0 && strings.HasPrefix(toks[0], "-") {
		if valueFlags[toks[0]] && len(toks) > 1 {
			toks = toks[2:]
			continue
		}
		toks = toks[1:]
	}
	return toks
}

// runnableTools are tool names that `npm run`/`yarn run`/`pnpm run` may invoke
// directly (as opposed to a package.json script name, which stays generic).
var runnableTools = map[string]bool{
	"golangci-lint": true, "tsc": true, "vue-tsc": true, "eslint": true, "biome": true,
	"oxlint": true, "vitest": true, "jest": true, "ruff": true, "mypy": true,
	"pyright": true, "basedpyright": true, "pytest": true, "py.test": true,
	"mvn": true, "mvnw": true, "gradle": true, "gradlew": true,
}

var shellWrappers = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "dash": true, "cmd": true,
	"powershell": true, "pwsh": true,
}

// noFallbackHeads never run their arguments, so token fallback is skipped for them.
var noFallbackHeads = map[string]bool{
	"echo": true, "printf": true, "cat": true, "grep": true, "egrep": true, "rg": true,
	"ls": true, "which": true, "type": true, "man": true, "git": true, "sed": true,
	"awk": true, "head": true, "tail": true, "less": true, "touch": true, "mkdir": true,
	"rm": true, "cp": true, "mv": true, "cd": true, "export": true, "set": true,
}

// shellScript returns the inline script following -c / /c / -Command, if any.
func shellScript(toks []string) (string, bool) {
	for i := 1; i < len(toks)-1; i++ {
		switch strings.ToLower(toks[i]) {
		case "-c", "-lc", "-ic", "-ec", "/c", "-command":
			return strings.Join(toks[i+1:], " "), true
		}
	}
	return "", false
}

// stripWrappers removes env assignments and runner wrappers (npx, pnpm exec, uv run, ...).
// When it meets a shell -c wrapper it returns the inner script to resolve instead.
func stripWrappers(toks []string) (rest []string, inner string) {
	for len(toks) > 0 {
		if isEnvAssignment(toks[0]) {
			toks = toks[1:]
			continue
		}
		name := toolBasename(toks[0])
		if shellWrappers[name] {
			if script, ok := shellScript(toks); ok {
				return nil, script
			}
			return toks, ""
		}
		after := skipFlags(toks[1:])
		next := ""
		if len(after) > 0 {
			next = toolBasename(after[0])
		}
		switch {
		case name == "env":
			toks = skipFlags(toks[1:])
		case name == "time":
			toks = toks[1:]
		case name == "npx" || name == "bunx":
			toks = after
		case name == "pnpm" || name == "yarn" || name == "npm":
			switch {
			case next == "exec" || next == "dlx" || (name == "npm" && next == "x"):
				toks = skipFlags(after[1:])
			case next == "run" || next == "run-script":
				scriptArgs := skipFlags(after[1:])
				if len(scriptArgs) > 0 && runnableTools[toolBasename(scriptArgs[0])] {
					toks = scriptArgs
				} else {
					return toks, ""
				}
			case name == "npm":
				return toks, ""
			default:
				toks = after
			}
		case (name == "uv" || name == "poetry") && next == "run":
			toks = skipFlags(after[1:])
		case (name == "python" || name == "python3" || name == "py") && len(toks) > 2 && toks[1] == "-m":
			toks = toks[2:]
		case name == "go" && len(toks) > 1 && toks[1] == "run":
			toks = toks[2:]
		default:
			return toks, ""
		}
	}
	return toks, ""
}

func firstSubcommand(toks []string) string {
	for _, t := range toks {
		if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "+") {
			continue
		}
		return strings.ToLower(t)
	}
	return ""
}

func kindForSegment(seg string) string {
	return kindForSegmentDepth(seg, 0)
}

func kindForSegmentDepth(seg string, depth int) string {
	all := tokenizeSegment(seg)
	if k := kindForTokens(all, depth); k != "" {
		return k
	}
	// Safety net: whole-token match anywhere in the argv (docker run img pytest, ...).
	rest := all
	for len(rest) > 0 && isEnvAssignment(rest[0]) {
		rest = rest[1:]
	}
	if len(rest) == 0 || noFallbackHeads[toolBasename(rest[0])] {
		return ""
	}
	for i := 1; i < len(rest); i++ {
		if k := kindForTokens(rest[i:], depth); k != "" {
			return k
		}
	}
	return ""
}

func kindForTokens(all []string, depth int) string {
	toks, inner := stripWrappers(all)
	if inner != "" {
		if depth >= 3 {
			return ""
		}
		return kindFromCommandDepth(inner, depth+1)
	}
	if len(toks) == 0 {
		return ""
	}
	tool := toolBasename(toks[0])
	args := toks[1:]
	sub := firstSubcommand(args)
	switch tool {
	case "go":
		switch sub {
		case "test":
			return "go-test"
		case "vet":
			return "go-vet"
		}
	case "golangci-lint":
		return "golangci-lint"
	case "tsc", "vue-tsc":
		return "tsc"
	case "eslint":
		return "eslint"
	case "biome":
		if sub == "check" || sub == "lint" || sub == "ci" {
			return "biome"
		}
	case "oxlint":
		return "oxlint"
	case "vitest":
		return "vitest"
	case "jest":
		return "jest"
	case "node":
		for _, a := range args {
			if a == "--test" {
				return "node-test"
			}
		}
	case "bun":
		if sub == "test" {
			return "bun-test"
		}
	case "ruff":
		return "ruff"
	case "mypy":
		return "mypy"
	case "pyright", "basedpyright":
		return "pyright"
	case "pytest", "py.test":
		return "pytest"
	case "cargo":
		switch sub {
		case "nextest":
			return "nextest"
		case "test":
			return "rust-test"
		case "check", "clippy", "build":
			return "rust-cargo"
		}
	case "mvn", "mvnw", "gradle", "gradlew":
		return "junit-xml"
	case "dotnet":
		if sub == "test" {
			return "junit-xml"
		}
	}
	return ""
}

// kindFromCommand resolves the parser kind from the command's argv: the last
// shell segment that maps to a known tool wins; otherwise "generic".
func kindFromCommand(command string) string {
	if k := kindFromCommandDepth(command, 0); k != "" {
		return k
	}
	return "generic"
}

func kindFromCommandDepth(command string, depth int) string {
	kind := ""
	for _, seg := range splitShellSegments(command) {
		if k := kindForSegmentDepth(seg, depth); k != "" {
			kind = k
		}
	}
	return kind
}
