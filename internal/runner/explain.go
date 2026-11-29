package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/diff"
)

const maxExplainTargetTests = 20

// ScopeCheck describes how one check would be scoped, without running it.
type ScopeCheck struct {
	Name              string   `json:"name"`
	Scope             string   `json:"scope"`
	ScopeReason       string   `json:"scope_reason,omitempty"`
	Command           string   `json:"command,omitempty"`
	MatchedFilesCount int      `json:"matched_files_count"`
	TargetTests       []string `json:"target_tests,omitempty"`
}

// ScopeExplanation is the resolver-only (no execution) view of a run.
type ScopeExplanation struct {
	ProjectDir        string       `json:"project_dir"`
	ChangedFilesCount int          `json:"changed_files_count"`
	DeletedFilesCount int          `json:"deleted_files_count"`
	Checks            []ScopeCheck `json:"checks"`
}

// Explain resolves the selected checks against the working-tree diff exactly as Run
// does, but never executes anything.
func Explain(ctx context.Context, cfg *config.Config, opts Options) (*ScopeExplanation, error) {
	absDir, err := filepath.Abs(opts.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("resolve project dir: %w", err)
	}
	changeSet, err := diff.ChangedFilesDetail(ctx, absDir, opts.BaseRef)
	if err != nil {
		return nil, err
	}
	selected := filterChecks(cfg.Checks, opts.OnlyChecks)
	if len(opts.OnlyChecks) > 0 && len(selected) == 0 {
		return nil, fmt.Errorf("none of requested checks (%s) exist in configuration", strings.Join(opts.OnlyChecks, ", "))
	}
	out := &ScopeExplanation{
		ProjectDir:        filepath.ToSlash(absDir),
		ChangedFilesCount: len(changeSet.Changed),
		DeletedFilesCount: len(changeSet.Deleted),
		Checks:            make([]ScopeCheck, 0, len(selected)),
	}
	for _, ch := range selected {
		res := diff.ResolveWithDeleted(absDir, cfg.Stack, ch, changeSet.Changed, changeSet.Deleted)
		sc := ScopeCheck{Name: ch.Name, Command: res.Command, MatchedFilesCount: len(res.MatchedFiles)}
		switch {
		case res.Skip:
			sc.Scope, sc.ScopeReason = ScopeSkipped, res.SkipReason
		case res.FullSuite:
			sc.Scope, sc.ScopeReason = ScopeFull, res.FullSuiteReason
		default:
			sc.Scope = ScopeTargeted
		}
		sc.TargetTests = res.TargetTests
		if len(sc.TargetTests) > maxExplainTargetTests {
			sc.TargetTests = sc.TargetTests[:maxExplainTargetTests]
		}
		out.Checks = append(out.Checks, sc)
	}
	return out, nil
}
