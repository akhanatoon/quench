package runner

import "testing"

func TestAuditEnvironmentalRealFailures(t *testing.T) {
	for _, tc := range []struct {
		code     int
		out, cmd string
	}{{1, "npm ERR! missing script: test", "npm test"}, {1, "npm ERROR Cannot find module ./missing", "npm test"}, {127, "sh: ./scripts/check.sh: not found", "./scripts/check.sh"}, {9009, "", "FOO=bar pnpm exec ./scripts/check.sh"}, {1, "sh: ./scripts/check.sh: not found", "npx ./scripts/check.sh"}} {
		if IsEnvironmental(tc.code, tc.out, tc.cmd) {
			t.Errorf("real failure classified environmental: %+v", tc)
		}
	}
}
