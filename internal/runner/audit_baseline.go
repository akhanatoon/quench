package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// VerifyAuditBaseline reruns each audit finding in a detached checkout of baseRef.
// Matching failures are excluded from FalseNegatives.
func VerifyAuditBaseline(ctx context.Context, repoDir, baseRef string, audit *AuditReport, run func(context.Context, string, []string) (*RunReport, error)) {
	if len(audit.FalseNegatives) == 0 {
		return
	}
	if baseRef = strings.TrimSpace(baseRef); baseRef == "" {
		baseRef = "HEAD"
	}

	rel, err := baselineSubdir(ctx, repoDir)
	if err != nil {
		audit.Baseline = unavailableBaseline(err)
		return
	}
	dir, err := os.MkdirTemp("", "quench-baseline-*")
	if err != nil {
		audit.Baseline = unavailableBaseline(err)
		return
	}
	defer func() {
		cleanupCtx := context.WithoutCancel(ctx)
		removeCtx, cancelRemove := context.WithTimeout(cleanupCtx, 30*time.Second)
		removeErr := baselineGit(removeCtx, repoDir, "worktree", "remove", "--force", "--", dir)
		cancelRemove()
		if removeErr != nil {
			for i := 0; i < 5; i++ {
				if os.RemoveAll(dir) == nil {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			pruneCtx, cancelPrune := context.WithTimeout(cleanupCtx, 30*time.Second)
			defer cancelPrune()
			_ = baselineGit(pruneCtx, repoDir, "worktree", "prune", "--expire", "now")
		}
	}()
	if err := baselineGit(ctx, repoDir, "worktree", "add", "--quiet", "--detach", "--", dir, baseRef); err != nil {
		audit.Baseline = unavailableBaseline(err)
		return
	}

	runDir := filepath.Join(dir, rel)
	falseNegatives := make([]AuditFinding, 0, len(audit.FalseNegatives))
	var preexisting []AuditFinding
	for _, finding := range audit.FalseNegatives {
		if ctx.Err() != nil {
			break
		}
		base, err := run(ctx, runDir, []string{finding.Check})
		if err == nil {
			var matched bool
			finding, matched = classifyBaselineFinding(finding, base)
			if matched {
				preexisting = append(preexisting, finding)
				continue
			}
		}
		falseNegatives = append(falseNegatives, finding)
	}
	if err := ctx.Err(); err != nil {
		audit.Baseline = unavailableBaseline(err)
		return
	}

	audit.FalseNegatives = falseNegatives
	audit.PreexistingFailures = append(audit.PreexistingFailures, preexisting...)
	audit.Baseline = "verified"
}

func classifyBaselineFinding(finding AuditFinding, base *RunReport) (AuditFinding, bool) {
	if base == nil {
		return finding, false
	}
	for _, check := range base.Checks {
		if check.Name != finding.Check || check.Status != StatusFailed || check.Environmental || check.executionFailed {
			continue
		}
		if unparsedFingerprints(finding) {
			finding.BaselineUnverified = true
			return finding, false
		}
		baseFP := failureSet(check)
		remaining := make([]string, 0, len(finding.Fingerprints))
		for _, fp := range finding.Fingerprints {
			if !baseFP[fp] {
				remaining = append(remaining, fp)
			}
		}
		if len(remaining) == 0 {
			return finding, true
		}
		finding.Fingerprints = remaining
		return finding, false
	}
	return finding, false
}

// unparsedFingerprints reports whether the finding has nothing but the generic
// check-level fingerprint (or none), which cannot identify a specific failure.
func unparsedFingerprints(finding AuditFinding) bool {
	if len(finding.Fingerprints) == 0 {
		return true
	}
	generic := Fingerprint(finding.Check, Failure{})
	for _, fp := range finding.Fingerprints {
		if fp != generic {
			return false
		}
	}
	return true
}

// baselineSubdir returns projectDir relative to its git repository root, so the
// baseline run can start in the matching directory of the detached checkout.
func baselineSubdir(ctx context.Context, projectDir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
	cmd.Dir = projectDir
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return "", errors.New(message)
		}
		return "", err
	}
	top, err := filepath.EvalSymlinks(filepath.FromSlash(strings.TrimSpace(stdout.String())))
	if err != nil {
		return "", err
	}
	proj, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(top, proj)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("project directory is outside the git repository")
	}
	return rel, nil
}

func unavailableBaseline(err error) string {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	return "unavailable: " + strings.TrimSpace(firstLine)
}

func baselineGit(ctx context.Context, repoDir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repoDir
	cmd.WaitDelay = 5 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return errors.New(message)
		}
		return err
	}
	return nil
}
