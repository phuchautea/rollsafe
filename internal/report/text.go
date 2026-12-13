package report

import (
	"fmt"
	"io"

	"github.com/phuchautea/rollsafe/internal/engine"
	"github.com/phuchautea/rollsafe/internal/scanner"
)

type palette struct {
	reset  string
	bold   string
	dim    string
	red    string
	yellow string
	green  string
	cyan   string
}

func newPalette(color bool) palette {
	if !color {
		return palette{}
	}
	return palette{
		reset:  "\033[0m",
		bold:   "\033[1m",
		dim:    "\033[2m",
		red:    "\033[31m",
		yellow: "\033[33m",
		green:  "\033[32m",
		cyan:   "\033[36m",
	}
}

func renderText(w io.Writer, res engine.Result, color bool) error {
	c := newPalette(color)

	if len(res.MigrationFiles) == 0 {
		_, err := fmt.Fprintf(w, "%sPASS%s  No modified SQL migrations found.\n", c.green+c.bold, c.reset)
		return err
	}

	if len(res.Findings) == 0 {
		_, err := fmt.Fprintf(
			w,
			"%sPASS%s  All %d DDL change(s) across %d migration(s) are rolling-deploy safe (scanned %d files in %dms).\n",
			c.green+c.bold, c.reset,
			res.ChangesChecked, len(res.MigrationFiles), res.ScannedFiles, res.DurationMs,
		)
		return err
	}

	for i, f := range res.Findings {
		if i > 0 {
			_, _ = fmt.Fprintln(w)
		}
		badgeColor := c.red + c.bold
		badge := "FAIL"
		if f.Severity == engine.SeverityWarning {
			badgeColor = c.yellow + c.bold
			badge = "WARN"
		}

		_, _ = fmt.Fprintf(w, "%s%s%s  %s[%s]%s %s%s%s\n",
			badgeColor, badge, c.reset,
			c.cyan+c.bold, f.RuleID, c.reset,
			c.bold, f.Title, c.reset,
		)
		_, _ = fmt.Fprintf(w, "      %s%s:%d%s\n", c.dim, f.MigrationFile, f.Line, c.reset)
		if f.SQLSnippet != "" {
			_, _ = fmt.Fprintf(w, "      %s%s%s\n", c.dim, f.SQLSnippet, c.reset)
		}
		_, _ = fmt.Fprintf(w, "\n  %s\n", f.Message)

		if len(f.BaseRefs) > 0 {
			label := f.BaseRef
			if label == "" {
				label = "base"
			}
			_, _ = fmt.Fprintf(w, "\n  %sReferences in production (%s):%s\n", c.bold, label, c.reset)
			writeRefList(w, f.BaseRefs, c)
		}

		if len(f.HeadRefs) > 0 {
			_, _ = fmt.Fprintf(w, "\n  %sReferences in current code (%s):%s\n", c.bold, res.HeadRef, c.reset)
			writeRefList(w, f.HeadRefs, c)
		}

		if len(f.Remediation) > 0 {
			_, _ = fmt.Fprintf(w, "\n  %sSafe Expand-Contract plan:%s\n", c.green+c.bold, c.reset)
			for idx, step := range f.Remediation {
				_, _ = fmt.Fprintf(w, "    %d. %s\n", idx+1, step)
			}
		}
	}

	_, _ = fmt.Fprintln(w)
	scope := res.HeadRef
	if res.BaseRef != "" {
		scope = fmt.Sprintf("%s & %s", res.BaseRef, res.HeadRef)
	}
	_, err := fmt.Fprintf(
		w,
		"%sSummary:%s %d error(s), %d warning(s) | checked %d DDL change(s), scanned %d file(s) across %s in %dms\n",
		c.bold, c.reset,
		res.Errors, res.Warnings, res.ChangesChecked, res.ScannedFiles, scope, res.DurationMs,
	)
	return err
}

func writeRefList(w io.Writer, refs []scanner.Reference, c palette) {
	const maxShown = 8
	for i, r := range refs {
		if i >= maxShown {
			_, _ = fmt.Fprintf(w, "    %s... and %d more%s\n", c.dim, len(refs)-maxShown, c.reset)
			break
		}
		_, _ = fmt.Fprintf(w, "    • %s%s:%d%s  %s\n", c.cyan, r.File, r.Line, c.reset, r.Snippet)
	}
}
