package engine

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/phuchautea/rollsafe/internal/ddl"
	"github.com/phuchautea/rollsafe/internal/gitref"
	"github.com/phuchautea/rollsafe/internal/scanner"
)

// Severity classifies a finding as blocking error or warning.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Impact identifies where the migration breaks compatibility.
type Impact string

const (
	ImpactRollingBreak   Impact = "ROLLING_BREAK"
	ImpactBrokenHead     Impact = "BROKEN_HEAD"
	ImpactBoth           Impact = "ROLLING_AND_HEAD_BREAK"
	ImpactPotentialBreak Impact = "POTENTIAL_BREAK"
	ImpactLockHazard     Impact = "LOCK_HAZARD"
)

// Finding is a single actionable migration safety violation.
type Finding struct {
	RuleID        string              `json:"rule_id"`
	Severity      Severity            `json:"severity"`
	Impact        Impact              `json:"impact"`
	Title         string              `json:"title"`
	Message       string              `json:"message"`
	MigrationFile string              `json:"migration_file"`
	Line          int                 `json:"line"`
	SQLSnippet    string              `json:"sql_snippet"`
	Target        string              `json:"target"`
	BaseRef       string              `json:"base_ref,omitempty"`
	BaseRefs      []scanner.Reference `json:"base_refs,omitempty"`
	HeadRefs      []scanner.Reference `json:"head_refs,omitempty"`
	Remediation   []string            `json:"remediation"`
}

// Result summarizes a full rollsafe check run.
type Result struct {
	BaseRef        string    `json:"base_ref,omitempty"`
	HeadRef        string    `json:"head_ref"`
	MigrationFiles []string  `json:"migration_files"`
	ScannedFiles   int       `json:"scanned_files"`
	ChangesChecked int       `json:"changes_checked"`
	Errors         int       `json:"errors"`
	Warnings       int       `json:"warnings"`
	DurationMs     int64     `json:"duration_ms"`
	Findings       []Finding `json:"findings"`
}

// Options controls rule evaluation.
type Options struct {
	BaseLabel     string
	HeadLabel     string
	DisabledRules map[string]bool
	Strict        bool
}

// Evaluate cross-checks extracted DDL changes against base (production) and head (PR) code snapshots.
func Evaluate(
	changes []ddl.Change,
	migrationFiles []string,
	baseFiles []gitref.SourceFile,
	headFiles []gitref.SourceFile,
	opts Options,
) Result {
	start := time.Now()
	if opts.HeadLabel == "" {
		opts.HeadLabel = "HEAD"
	}

	var targets []scanner.Target
	targetByChange := make(map[int]string, len(changes))

	for i, c := range changes {
		if c.NewTable {
			continue
		}
		id := fmt.Sprintf("chg_%d", i)
		switch c.Kind {
		case ddl.ChangeDropColumn, ddl.ChangeRenameColumn, ddl.ChangeSetNotNull, ddl.ChangeAlterColumnType:
			targets = append(targets, scanner.Target{
				ID:     id,
				Kind:   scanner.TargetColumn,
				Table:  c.Table,
				Column: c.Column,
			})
			targetByChange[i] = id
		case ddl.ChangeDropTable, ddl.ChangeRenameTable:
			targets = append(targets, scanner.Target{
				ID:    id,
				Kind:  scanner.TargetTable,
				Table: c.Table,
			})
			targetByChange[i] = id
		case ddl.ChangeAddNotNullColumn:
			targets = append(targets, scanner.Target{
				ID:     id,
				Kind:   scanner.TargetInsert,
				Table:  c.Table,
				Column: c.Column,
			})
			targetByChange[i] = id
		}
	}

	baseHits := scanner.Scan(baseFiles, targets)
	headHits := scanner.Scan(headFiles, targets)

	var findings []Finding
	for i, c := range changes {
		if c.NewTable {
			continue
		}
		tid := targetByChange[i]
		bRefs := baseHits[tid]
		hRefs := headHits[tid]

		if f, ok := evaluateChange(c, bRefs, hRefs, opts); ok {
			if c.IsIgnored(f.RuleID) || opts.DisabledRules[strings.ToUpper(f.RuleID)] {
				continue
			}
			if opts.Strict && f.Severity == SeverityWarning {
				f.Severity = SeverityError
			}
			findings = append(findings, f)
		}
	}

	sort.Slice(findings, func(i, j int) bool {
		if findings[i].MigrationFile != findings[j].MigrationFile {
			return findings[i].MigrationFile < findings[j].MigrationFile
		}
		if findings[i].Line != findings[j].Line {
			return findings[i].Line < findings[j].Line
		}
		return findings[i].RuleID < findings[j].RuleID
	})

	errs, warns := 0, 0
	for _, f := range findings {
		if f.Severity == SeverityError {
			errs++
		} else {
			warns++
		}
	}

	scannedCount := len(headFiles)
	if len(baseFiles) > scannedCount {
		scannedCount = len(baseFiles)
	}

	return Result{
		BaseRef:        opts.BaseLabel,
		HeadRef:        opts.HeadLabel,
		MigrationFiles: migrationFiles,
		ScannedFiles:   scannedCount,
		ChangesChecked: len(changes),
		Errors:         errs,
		Warnings:       warns,
		DurationMs:     time.Since(start).Milliseconds(),
		Findings:       findings,
	}
}

func evaluateChange(c ddl.Change, baseRefs, headRefs []scanner.Reference, opts Options) (Finding, bool) {
	baseLabel := opts.BaseLabel
	if baseLabel == "" {
		baseLabel = "base"
	}

	switch c.Kind {
	case ddl.ChangeDropColumn:
		if len(baseRefs) == 0 && len(headRefs) == 0 {
			return Finding{}, false
		}
		impact, msg := classifyCodeImpact("column "+c.Target(), baseLabel, opts.HeadLabel, baseRefs, headRefs)
		return Finding{
			RuleID:        "RS001",
			Severity:      SeverityError,
			Impact:        impact,
			Title:         fmt.Sprintf("DROP COLUMN %s", c.Target()),
			Message:       msg,
			MigrationFile: c.File,
			Line:          c.Line,
			SQLSnippet:    c.Raw,
			Target:        c.Target(),
			BaseRef:       opts.BaseLabel,
			BaseRefs:      baseRefs,
			HeadRefs:      headRefs,
			Remediation: []string{
				fmt.Sprintf("PR 1 (Contract code): Remove all code/ORM references to %s and deploy to production.", c.Target()),
				fmt.Sprintf("PR 2 (Contract schema): Run DROP COLUMN %s only after old app instances are retired.", c.Target()),
			},
		}, true

	case ddl.ChangeRenameColumn:
		if len(baseRefs) == 0 && len(headRefs) == 0 {
			return Finding{}, false
		}
		impact, msg := classifyCodeImpact(
			fmt.Sprintf("column %s (renamed to %s)", c.Target(), c.NewName),
			baseLabel, opts.HeadLabel, baseRefs, headRefs,
		)
		return Finding{
			RuleID:        "RS002",
			Severity:      SeverityError,
			Impact:        impact,
			Title:         fmt.Sprintf("RENAME COLUMN %s -> %s", c.Target(), c.NewName),
			Message:       msg,
			MigrationFile: c.File,
			Line:          c.Line,
			SQLSnippet:    c.Raw,
			Target:        c.Target(),
			BaseRef:       opts.BaseLabel,
			BaseRefs:      baseRefs,
			HeadRefs:      headRefs,
			Remediation: []string{
				fmt.Sprintf("Step 1 (Expand): Add new column %s.%s (nullable) and dual-write both columns.", c.Table, c.NewName),
				fmt.Sprintf("Step 2 (Migrate): Backfill %s.%s and switch reads to the new column.", c.Table, c.NewName),
				fmt.Sprintf("Step 3 (Contract): Drop %s in a follow-up deploy after old instances drain.", c.Target()),
			},
		}, true

	case ddl.ChangeDropTable, ddl.ChangeRenameTable:
		if len(baseRefs) == 0 && len(headRefs) == 0 {
			return Finding{}, false
		}
		action := fmt.Sprintf("DROP TABLE %s", c.Table)
		if c.Kind == ddl.ChangeRenameTable {
			action = fmt.Sprintf("RENAME TABLE %s -> %s", c.Table, c.NewName)
		}
		impact, msg := classifyCodeImpact("table "+c.Table, baseLabel, opts.HeadLabel, baseRefs, headRefs)
		return Finding{
			RuleID:        "RS003",
			Severity:      SeverityError,
			Impact:        impact,
			Title:         action,
			Message:       msg,
			MigrationFile: c.File,
			Line:          c.Line,
			SQLSnippet:    c.Raw,
			Target:        c.Table,
			BaseRef:       opts.BaseLabel,
			BaseRefs:      baseRefs,
			HeadRefs:      headRefs,
			Remediation: []string{
				fmt.Sprintf("PR 1: Remove all queries and ORM models referencing table %s and deploy.", c.Table),
				fmt.Sprintf("PR 2: Execute %s once no running instance accesses %s.", action, c.Table),
			},
		}, true

	case ddl.ChangeAddNotNullColumn:
		sev := SeverityWarning
		impact := ImpactPotentialBreak
		msg := fmt.Sprintf("Adding NOT NULL column %s without a DEFAULT breaks any existing INSERT that omits %s.", c.Target(), c.Column)
		if len(baseRefs) > 0 || len(headRefs) > 0 {
			sev = SeverityError
			impact, msg = classifyInsertImpact(c.Target(), baseLabel, opts.HeadLabel, baseRefs, headRefs)
		}
		return Finding{
			RuleID:        "RS004",
			Severity:      sev,
			Impact:        impact,
			Title:         fmt.Sprintf("ADD COLUMN %s NOT NULL without DEFAULT", c.Target()),
			Message:       msg,
			MigrationFile: c.File,
			Line:          c.Line,
			SQLSnippet:    c.Raw,
			Target:        c.Target(),
			BaseRef:       opts.BaseLabel,
			BaseRefs:      baseRefs,
			HeadRefs:      headRefs,
			Remediation: []string{
				fmt.Sprintf("Add a safe constant DEFAULT to %s, OR add it as NULLABLE first.", c.Target()),
				"Deploy app code that populates the column on every write, backfill existing rows, then enforce NOT NULL.",
			},
		}, true

	case ddl.ChangeSetNotNull, ddl.ChangeAlterColumnType:
		if len(baseRefs) == 0 && len(headRefs) == 0 {
			return Finding{}, false
		}
		title := fmt.Sprintf("SET NOT NULL on %s", c.Target())
		msg := fmt.Sprintf("Enforcing NOT NULL on %s can fail if running instances (%s) still write NULL values, and may acquire a full-table lock.", c.Target(), baseLabel)
		remediation := []string{
			fmt.Sprintf("Ensure all writers populate %s and backfill existing NULL rows first.", c.Target()),
			"On PostgreSQL, add CHECK (col IS NOT NULL) NOT VALID, VALIDATE CONSTRAINT, then SET NOT NULL.",
		}
		if c.Kind == ddl.ChangeAlterColumnType {
			title = fmt.Sprintf("ALTER COLUMN TYPE on %s", c.Target())
			msg = fmt.Sprintf("Changing type of %s (%s) can rewrite the table under an exclusive lock and break serialization in running code.", c.Target(), c.TypeExpr)
			remediation = []string{
				"Prefer Expand-Contract: add a new column with the target type, dual-write, backfill, swap reads, then drop the old column.",
			}
		}
		return Finding{
			RuleID:        "RS005",
			Severity:      SeverityWarning,
			Impact:        ImpactPotentialBreak,
			Title:         title,
			Message:       msg,
			MigrationFile: c.File,
			Line:          c.Line,
			SQLSnippet:    c.Raw,
			Target:        c.Target(),
			BaseRef:       opts.BaseLabel,
			BaseRefs:      baseRefs,
			HeadRefs:      headRefs,
			Remediation:   remediation,
		}, true

	case ddl.ChangeCreateIndex:
		if c.Dialect == ddl.DialectMySQL || c.Dialect == ddl.DialectSQLite {
			return Finding{}, false
		}
		if c.Dialect == ddl.DialectTSQL {
			if c.Online {
				return Finding{}, false
			}
			return Finding{
				RuleID:        "RS006",
				Severity:      SeverityWarning,
				Impact:        ImpactLockHazard,
				Title:         fmt.Sprintf("CREATE INDEX on %s without ONLINE = ON", c.Table),
				Message:       fmt.Sprintf("Building an index on %s without WITH (ONLINE = ON) blocks writes on SQL Server during index creation.", c.Table),
				MigrationFile: c.File,
				Line:          c.Line,
				SQLSnippet:    c.Raw,
				Target:        c.Table,
				Remediation: []string{
					"Append WITH (ONLINE = ON) on SQL Server Enterprise/Azure SQL, or schedule during a maintenance window.",
				},
			}, true
		}
		// PostgreSQL default
		if c.Concurrent {
			return Finding{}, false
		}
		return Finding{
			RuleID:        "RS006",
			Severity:      SeverityWarning,
			Impact:        ImpactLockHazard,
			Title:         fmt.Sprintf("CREATE INDEX on %s without CONCURRENTLY", c.Table),
			Message:       fmt.Sprintf("CREATE INDEX on existing table %s acquires a SHARE lock blocking all writes until the index build finishes.", c.Table),
			MigrationFile: c.File,
			Line:          c.Line,
			SQLSnippet:    c.Raw,
			Target:        c.Table,
			Remediation: []string{
				"Use CREATE INDEX CONCURRENTLY (outside a transaction block) so production writes are not blocked.",
			},
		}, true

	case ddl.ChangeCopyAlgorithm:
		return Finding{
			RuleID:        "RS006",
			Severity:      SeverityWarning,
			Impact:        ImpactLockHazard,
			Title:         fmt.Sprintf("ALTER TABLE %s uses ALGORITHM=COPY", c.Table),
			Message:       fmt.Sprintf("ALGORITHM=COPY on %s rebuilds the entire table, blocking concurrent DML and doubling disk usage.", c.Table),
			MigrationFile: c.File,
			Line:          c.Line,
			SQLSnippet:    c.Raw,
			Target:        c.Table,
			Remediation: []string{
				"Prefer ALGORITHM=INSTANT or ALGORITHM=INPLACE on MySQL 8.0+, or execute with gh-ost / pt-online-schema-change.",
			},
		}, true
	}

	return Finding{}, false
}

func classifyCodeImpact(subject, baseLabel, headLabel string, baseRefs, headRefs []scanner.Reference) (Impact, string) {
	switch {
	case len(baseRefs) > 0 && len(headRefs) > 0:
		return ImpactBoth, fmt.Sprintf("Both production code (%s) and new code (%s) still reference %s.", baseLabel, headLabel, subject)
	case len(baseRefs) > 0:
		return ImpactRollingBreak, fmt.Sprintf("Rolling deploy will break: production code (%s) still references %s even though %s removed it.", baseLabel, subject, headLabel)
	default:
		return ImpactBrokenHead, fmt.Sprintf("Current code (%s) still references %s.", headLabel, subject)
	}
}

func classifyInsertImpact(target, baseLabel, headLabel string, baseRefs, headRefs []scanner.Reference) (Impact, string) {
	switch {
	case len(baseRefs) > 0 && len(headRefs) > 0:
		return ImpactBoth, fmt.Sprintf("INSERT/create writes in both %s and %s omit NOT NULL column %s.", baseLabel, headLabel, target)
	case len(baseRefs) > 0:
		return ImpactRollingBreak, fmt.Sprintf("Rolling deploy will break: production writers (%s) perform INSERT without NOT NULL column %s.", baseLabel, target)
	default:
		return ImpactBrokenHead, fmt.Sprintf("Writers in %s omit NOT NULL column %s.", headLabel, target)
	}
}
