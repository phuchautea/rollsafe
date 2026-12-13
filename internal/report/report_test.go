package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/phuchautea/rollsafe/internal/engine"
	"github.com/phuchautea/rollsafe/internal/scanner"
)

func TestRender_AllFormats(t *testing.T) {
	res := engine.Result{
		BaseRef:        "origin/main",
		HeadRef:        "HEAD",
		MigrationFiles: []string{"migrations/0042_drop_phone.sql"},
		ScannedFiles:   10,
		ChangesChecked: 1,
		Errors:         1,
		Findings: []engine.Finding{
			{
				RuleID:        "RS001",
				Severity:      engine.SeverityError,
				Impact:        engine.ImpactRollingBreak,
				Title:         "DROP COLUMN users.phone",
				Message:       "Rolling deploy will break.",
				MigrationFile: "migrations/0042_drop_phone.sql",
				Line:          3,
				SQLSnippet:    "ALTER TABLE users DROP COLUMN phone;",
				Target:        "users.phone",
				BaseRef:       "origin/main",
				BaseRefs: []scanner.Reference{
					{File: "internal/user/repo.go", Line: 10, Snippet: `SELECT phone FROM users`, Kind: scanner.MatchSQL},
				},
				Remediation: []string{"Remove refs first.", "Drop column next."},
			},
		},
	}

	var buf bytes.Buffer
	if err := Render(&buf, res, FormatText, "0.1.0"); err != nil {
		t.Fatalf("text render failed: %v", err)
	}
	if !strings.Contains(buf.String(), "RS001") || !strings.Contains(buf.String(), "internal/user/repo.go:10") {
		t.Errorf("unexpected text output:\n%s", buf.String())
	}

	buf.Reset()
	if err := Render(&buf, res, FormatJSON, "0.1.0"); err != nil {
		t.Fatalf("json render failed: %v", err)
	}
	var parsed engine.Result
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil || parsed.Errors != 1 {
		t.Errorf("invalid json output: %v\n%s", err, buf.String())
	}

	buf.Reset()
	if err := Render(&buf, res, FormatSARIF, "0.1.0"); err != nil {
		t.Fatalf("sarif render failed: %v", err)
	}
	var sarif map[string]any
	if err := json.Unmarshal(buf.Bytes(), &sarif); err != nil || sarif["version"] != "2.1.0" {
		t.Errorf("invalid sarif output: %v\n%s", err, buf.String())
	}

	buf.Reset()
	if err := Render(&buf, res, FormatMarkdown, "0.1.0"); err != nil {
		t.Fatalf("markdown render failed: %v", err)
	}
	if !strings.Contains(buf.String(), "| Severity | Rule |") || !strings.Contains(buf.String(), "<details>") {
		t.Errorf("unexpected markdown output:\n%s", buf.String())
	}

	buf.Reset()
	if err := Render(&buf, res, FormatGitLab, "0.1.0"); err != nil {
		t.Fatalf("gitlab render failed: %v", err)
	}
	var gl []gitlabIssue
	if err := json.Unmarshal(buf.Bytes(), &gl); err != nil || len(gl) != 1 || gl[0].CheckName != "RS001" || gl[0].Severity != "blocker" {
		t.Errorf("unexpected gitlab output: %v\n%s", err, buf.String())
	}
}
