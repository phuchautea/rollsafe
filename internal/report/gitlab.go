package report

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/phuchautea/rollsafe/internal/engine"
)

type gitlabIssue struct {
	Description string         `json:"description"`
	CheckName   string         `json:"check_name"`
	Fingerprint string         `json:"fingerprint"`
	Severity    string         `json:"severity"`
	Location    gitlabLocation `json:"location"`
}

type gitlabLocation struct {
	Path  string      `json:"path"`
	Lines gitlabLines `json:"lines"`
}

type gitlabLines struct {
	Begin int `json:"begin"`
}

// renderGitLab writes the Code Climate JSON subset consumed by GitLab Merge Request
// Code Quality widgets (artifacts:reports:codequality).
func renderGitLab(w io.Writer, res engine.Result) error {
	issues := make([]gitlabIssue, 0, len(res.Findings))

	for _, f := range res.Findings {
		sev := "blocker"
		if f.Severity == engine.SeverityWarning {
			sev = "major"
		}
		line := f.Line
		if line < 1 {
			line = 1
		}

		desc := fmt.Sprintf("[%s] %s: %s", f.RuleID, f.Title, f.Message)
		if len(f.BaseRefs) > 0 {
			desc += fmt.Sprintf(" (production ref: %s:%d", f.BaseRefs[0].File, f.BaseRefs[0].Line)
			if len(f.BaseRefs) > 1 {
				desc += fmt.Sprintf(" +%d more", len(f.BaseRefs)-1)
			}
			desc += ")"
		}

		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s", f.RuleID, f.MigrationFile, line, f.Target)))

		issues = append(issues, gitlabIssue{
			Description: desc,
			CheckName:   f.RuleID,
			Fingerprint: hex.EncodeToString(sum[:16]),
			Severity:    sev,
			Location: gitlabLocation{
				Path:  f.MigrationFile,
				Lines: gitlabLines{Begin: line},
			},
		})
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(issues)
}
