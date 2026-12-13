package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/phuchautea/rollsafe/internal/engine"
)

func renderMarkdown(w io.Writer, res engine.Result) error {
	if len(res.Findings) == 0 {
		_, err := fmt.Fprintf(
			w,
			"### rollsafe: PASS\n\nChecked **%d** DDL change(s) across **%d** migration(s) (scanned **%d** files).\n",
			res.ChangesChecked, len(res.MigrationFiles), res.ScannedFiles,
		)
		return err
	}

	_, _ = fmt.Fprintf(w, "### rollsafe: FAIL\n\n")
	_, _ = fmt.Fprintf(w, "**%d error(s)**, **%d warning(s)** across **%d** migration file(s).\n\n", res.Errors, res.Warnings, len(res.MigrationFiles))
	_, _ = fmt.Fprintln(w, "| Severity | Rule | Migration | Change | Impact |")
	_, _ = fmt.Fprintln(w, "|---|---|---|---|---|")

	for _, f := range res.Findings {
		sev := "error"
		if f.Severity == engine.SeverityWarning {
			sev = "warning"
		}
		_, _ = fmt.Fprintf(w, "| %s | `%s` | `%s:%d` | %s | `%s` |\n",
			sev, f.RuleID, f.MigrationFile, f.Line, escapePipe(f.Title), f.Impact)
	}

	for _, f := range res.Findings {
		_, _ = fmt.Fprintf(w, "\n<details>\n<summary><code>%s</code> %s (<code>%s:%d</code>)</summary>\n\n",
			f.RuleID, f.Title, f.MigrationFile, f.Line)
		_, _ = fmt.Fprintf(w, "%s\n\n", f.Message)
		if len(f.BaseRefs) > 0 {
			label := f.BaseRef
			if label == "" {
				label = "base"
			}
			_, _ = fmt.Fprintf(w, "**Production references (`%s`):**\n", label)
			for _, r := range f.BaseRefs {
				_, _ = fmt.Fprintf(w, "- `%s:%d`: `%s`\n", r.File, r.Line, r.Snippet)
			}
			_, _ = fmt.Fprintln(w)
		}
		if len(f.HeadRefs) > 0 {
			_, _ = fmt.Fprintf(w, "**Current code references (`%s`):**\n", res.HeadRef)
			for _, r := range f.HeadRefs {
				_, _ = fmt.Fprintf(w, "- `%s:%d`: `%s`\n", r.File, r.Line, r.Snippet)
			}
			_, _ = fmt.Fprintln(w)
		}
		if len(f.Remediation) > 0 {
			_, _ = fmt.Fprintln(w, "**Safe Expand-Contract plan:**")
			for i, step := range f.Remediation {
				_, _ = fmt.Fprintf(w, "%d. %s\n", i+1, step)
			}
		}
		_, _ = fmt.Fprintln(w, "\n</details>")
	}

	return nil
}

func escapePipe(s string) string {
	return strings.ReplaceAll(s, "|", "\\|")
}
