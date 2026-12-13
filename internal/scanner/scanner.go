package scanner

import (
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/phuchautea/rollsafe/internal/gitref"
)

// TargetKind specifies what kind of reference to search for in application code.
type TargetKind string

const (
	TargetColumn TargetKind = "column"
	TargetTable  TargetKind = "table"
	TargetInsert TargetKind = "insert"
)

// Target describes a schema element affected by a DDL migration.
type Target struct {
	ID     string // unique key linking back to a DDL change
	Kind   TargetKind
	Table  string
	Column string
}

// MatchKind categorizes how the code references the schema object.
type MatchKind string

const (
	MatchSQL    MatchKind = "sql"
	MatchORM    MatchKind = "orm"
	MatchInsert MatchKind = "insert"
)

// Reference is a single code location referencing a Target.
type Reference struct {
	TargetID string    `json:"-"`
	File     string    `json:"file"`
	Line     int       `json:"line"`
	Snippet  string    `json:"snippet"`
	Kind     MatchKind `json:"kind"`
}

// Options configures file filtering during scanning.
type Options struct {
	MigrationDirs []string
	IgnorePaths   []string
	IncludeTests  bool
}

// FileFilter returns a path predicate selecting application source files.
func FileFilter(opts Options) func(relPath string) bool {
	migPaths := make([]string, 0, len(opts.MigrationDirs))
	for _, d := range opts.MigrationDirs {
		clean := strings.Trim(filepath.ToSlash(filepath.Clean(d)), "/")
		if clean != "" && clean != "." {
			migPaths = append(migPaths, clean)
		}
	}
	ignorePrefixes := make([]string, 0, len(opts.IgnorePaths))
	for _, p := range opts.IgnorePaths {
		clean := strings.Trim(filepath.ToSlash(filepath.Clean(p)), "/")
		if clean != "" && clean != "." {
			ignorePrefixes = append(ignorePrefixes, clean)
		}
	}

	return func(relPath string) bool {
		p := filepath.ToSlash(relPath)
		low := strings.ToLower(p)

		// Skip vendored and generated directories even when listed via git ls-tree.
		for _, seg := range strings.Split(low, "/") {
			switch seg {
			case ".git", "node_modules", "vendor", "dist", "build", "bin", "obj", "target", ".next", ".nuxt", ".venv", "__pycache__":
				return false
			}
		}

		// Exclude both migration directories and individual SQL files passed via --migrations so they never self-match.
		for _, mp := range migPaths {
			if p == mp || strings.HasPrefix(p, mp+"/") {
				return false
			}
		}

		for _, ig := range ignorePrefixes {
			if p == ig || strings.HasPrefix(p, ig+"/") {
				return false
			}
			if ok, _ := filepath.Match(ig, p); ok {
				return false
			}
			if ok, _ := filepath.Match(ig, filepath.Base(p)); ok {
				return false
			}
		}

		if !isSupportedSourceExt(low) {
			return false
		}

		if !opts.IncludeTests && isTestFile(low) {
			return false
		}
		return true
	}
}

func isSupportedSourceExt(lowPath string) bool {
	ext := filepath.Ext(lowPath)
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
		".prisma", ".cs", ".php", ".py", ".rb", ".java", ".kt", ".rs", ".sql":
		return true
	default:
		return false
	}
}

func isTestFile(lowPath string) bool {
	base := filepath.Base(lowPath)
	if strings.HasSuffix(base, "_test.go") ||
		strings.HasSuffix(base, ".test.ts") ||
		strings.HasSuffix(base, ".spec.ts") ||
		strings.HasSuffix(base, ".test.tsx") ||
		strings.HasSuffix(base, ".spec.tsx") ||
		strings.HasSuffix(base, ".test.js") ||
		strings.HasSuffix(base, ".spec.js") ||
		strings.HasSuffix(base, "tests.cs") ||
		strings.HasSuffix(base, "test.cs") ||
		strings.HasSuffix(base, "test.php") ||
		strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py") ||
		strings.HasSuffix(base, "_test.py") ||
		strings.HasSuffix(base, "_spec.rb") ||
		strings.HasSuffix(base, "test.java") {
		return true
	}
	for _, seg := range strings.Split(lowPath, "/") {
		if seg == "__tests__" || seg == "tests" || seg == "test" || seg == "testdata" || seg == "fixtures" {
			return true
		}
	}
	return false
}

type compiledTarget struct {
	Target
	tableNames     []string // lowercase exact table + singular
	tableModels    []string // PascalCase / model names
	colVariants    []string // snake_case, camelCase, PascalCase
	qualifiedRe    *regexp.Regexp
	tableSQLRe     *regexp.Regexp
	tableORMRe     *regexp.Regexp
	colWordRe      *regexp.Regexp
	colORMTagRe    *regexp.Regexp
	insertSQLRe    *regexp.Regexp
	ormCreateRe    *regexp.Regexp
	aliasExtractRe *regexp.Regexp
}

func compileTarget(t Target) compiledTarget {
	tbl := strings.ToLower(t.Table)
	col := strings.ToLower(t.Column)

	tableNames := uniqueStrings([]string{tbl, singularize(tbl)})
	tableModels := uniqueStrings([]string{toPascal(tbl), toPascal(singularize(tbl))})
	colVariants := uniqueStrings([]string{col, toCamel(col), toPascal(col)})

	tblEsc := regexp.QuoteMeta(tbl)
	colEsc := regexp.QuoteMeta(col)

	ct := compiledTarget{
		Target:      t,
		tableNames:  tableNames,
		tableModels: tableModels,
		colVariants: colVariants,
	}

	ct.tableSQLRe = regexp.MustCompile(`(?i)\b(?:from|join|into|update|table)\s+(?:["` + "`" + `\[]?[a-z0-9_]+["` + "`" + `\]]?\.)?["` + "`" + `\[]?` + tblEsc + `["` + "`" + `\]]?\b`)

	ct.aliasExtractRe = regexp.MustCompile(`(?i)\b(?:from|join|update)\s+(?:["` + "`" + `\[]?[a-z0-9_]+["` + "`" + `\]]?\.)?["` + "`" + `\[]?` + tblEsc + `["` + "`" + `\]]?(?:\s+as)?\s+([a-z][a-z0-9_]{0,15})\b`)

	modelAlts := make([]string, 0, len(tableModels))
	for _, m := range tableModels {
		modelAlts = append(modelAlts, regexp.QuoteMeta(m))
	}
	modelGroup := strings.Join(modelAlts, "|")
	ct.tableORMRe = regexp.MustCompile(
		`(?i)(?:` +
			`(?:table|tablename|__tablename__|@@map|@entity|pgtable|mysqltable|sqlitetable|db::table)\s*[\(\=:,\s]+['"` + "`" + `]` + tblEsc + `['"` + "`" + `]` +
			`|` + `return\s+['"` + "`" + `]` + tblEsc + `['"` + "`" + `]` +
			`|` + `\b(?:type|class|model|record|struct|interface)\s+(?:` + modelGroup + `)(?:Model|Entity|Row|Record|Schema)?\b` +
			`|` + `\bDbSet\s*<\s*(?:` + modelGroup + `)(?:Model|Entity)?\s*>` +
			`|` + `\bprisma\.(?:` + strings.ToLower(modelGroup) + `)\b` +
			`)`,
	)

	if col != "" {
		ct.qualifiedRe = regexp.MustCompile(`(?i)(?:["` + "`" + `\[]?` + tblEsc + `["` + "`" + `\]]?)\s*\.\s*(?:["` + "`" + `\[]?` + colEsc + `["` + "`" + `\]]?)\b`)
		ct.colWordRe = regexp.MustCompile(`(?i)\b` + colEsc + `\b`)

		colAlts := make([]string, 0, len(colVariants))
		for _, v := range colVariants {
			colAlts = append(colAlts, regexp.QuoteMeta(v))
		}
		colGroup := strings.Join(colAlts, "|")
		ct.colORMTagRe = regexp.MustCompile(
			`(?:` +
				`(?i)(?:db|sql|bun|json|column|hascolumnname|@map)\s*[:=(]\s*['"` + "`" + `][^'"` + "`" + `]*\b` + colEsc + `\b` +
				`|` + `(?i)gorm:"[^"]*column:` + colEsc + `\b` +
				`|` + `(?i)\[Column\(\s*"` + colEsc + `"\s*\)\]` +
				`|` + `(?i)(?:->|\.)(?:where|select|pluck|value|orderby|groupby)\s*\(\s*['"]` + colEsc + `['"]` +
				`|` + `\b(?:public|private|protected|internal)\s+[\w\?\<\>\[\]]+\s+(?:` + colGroup + `)\s*\{\s*get\b` +
				`|` + `^\s*(?:` + colGroup + `)\s+(?:String|Int|BigInt|Boolean|Float|Decimal|DateTime|Json|Bytes)\b` +
				`|` + `^\s*(?:` + colGroup + `)\s*:\s*(?:varchar|text|integer|bigint|boolean|timestamp|uuid|serial|numeric|jsonb)\s*\(` +
				`|` + `^\s*` + colEsc + `\s*=\s*(?:Column|mapped_column|models\.)` +
				`|` + `['"]` + colEsc + `['"]` +
				`)`,
		)
	}

	ct.insertSQLRe = regexp.MustCompile(`(?i)\binsert\s+(?:ignore\s+)?into\s+(?:["` + "`" + `\[]?[a-z0-9_]+["` + "`" + `\]]?\.)?["` + "`" + `\[]?` + tblEsc + `["` + "`" + `\]]?\b`)

	ct.ormCreateRe = regexp.MustCompile(
		`(?i)(?:` +
			`\.(?:create|insert)\s*\(\s*&?\s*(?:` + modelGroup + `)` +
			`|` + `\b(?:` + modelGroup + `)::create\s*\(` +
			`|` + `\bprisma\.(?:` + strings.ToLower(modelGroup) + `)\.create(?:many)?\s*\(` +
			`|` + `\.insert\s*\(\s*` + tblEsc + `\s*\)` +
			`|` + `\b(?:` + tblEsc + `)\.Add(?:Async)?\s*\(` +
			`)`,
	)

	return ct
}

// Scan inspects all files in files for references to targets and returns findings grouped by Target.ID.
func Scan(files []gitref.SourceFile, targets []Target) map[string][]Reference {
	out := make(map[string][]Reference, len(targets))
	if len(files) == 0 || len(targets) == 0 {
		return out
	}

	compiled := make([]compiledTarget, len(targets))
	for i, t := range targets {
		compiled[i] = compileTarget(t)
	}

	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}
	if workers > len(files) {
		workers = len(files)
	}

	jobs := make(chan gitref.SourceFile, len(files))
	for _, f := range files {
		jobs <- f
	}
	close(jobs)

	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(workers)

	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			local := make(map[string][]Reference)
			for f := range jobs {
				scanFile(f, compiled, local)
			}
			mu.Lock()
			for k, refs := range local {
				out[k] = append(out[k], refs...)
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	for k, refs := range out {
		out[k] = dedupeAndSort(refs)
	}
	return out
}

func scanFile(f gitref.SourceFile, targets []compiledTarget, out map[string][]Reference) {
	content := string(f.Content)
	lowContent := strings.ToLower(content)
	lines := strings.Split(content, "\n")

	for i := range targets {
		t := &targets[i]

		// Require table affinity before scanning column names so common words like id or status do not produce false positives.
		hasAnyTableHint := false
		for _, tn := range t.tableNames {
			if strings.Contains(lowContent, tn) {
				hasAnyTableHint = true
				break
			}
		}
		if !hasAnyTableHint {
			continue
		}

		switch t.Kind {
		case TargetTable:
			scanTableRefs(f.Path, lines, t, out)
		case TargetColumn:
			scanColumnRefs(f.Path, content, lines, t, out)
		case TargetInsert:
			scanInsertRefs(f.Path, lines, t, out)
		}
	}
}

func scanTableRefs(path string, lines []string, t *compiledTarget, out map[string][]Reference) {
	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if isCommentLine(trimmed) {
			continue
		}
		if t.tableSQLRe.MatchString(raw) {
			out[t.ID] = append(out[t.ID], Reference{
				TargetID: t.ID,
				File:     path,
				Line:     idx + 1,
				Snippet:  truncateSnippet(trimmed),
				Kind:     MatchSQL,
			})
			continue
		}
		if t.tableORMRe.MatchString(raw) {
			out[t.ID] = append(out[t.ID], Reference{
				TargetID: t.ID,
				File:     path,
				Line:     idx + 1,
				Snippet:  truncateSnippet(trimmed),
				Kind:     MatchORM,
			})
		}
	}
}

func scanColumnRefs(path, fullContent string, lines []string, t *compiledTarget, out map[string][]Reference) {
	fileHasSQLTable := t.tableSQLRe.MatchString(fullContent)
	fileHasORMTable := t.tableORMRe.MatchString(fullContent)

	aliases := extractSQLAliases(fullContent, t.aliasExtractRe)
	var aliasColRe *regexp.Regexp
	if len(aliases) > 0 {
		escaped := make([]string, len(aliases))
		for i, a := range aliases {
			escaped[i] = regexp.QuoteMeta(a)
		}
		aliasColRe = regexp.MustCompile(`(?i)\b(?:` + strings.Join(escaped, "|") + `)\.` + regexp.QuoteMeta(t.Column) + `\b`)
	}

	sqlTableLines := make([]int, 0)
	if fileHasSQLTable {
		for idx, raw := range lines {
			if t.tableSQLRe.MatchString(raw) {
				sqlTableLines = append(sqlTableLines, idx)
			}
		}
	}

	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || isCommentLine(trimmed) {
			continue
		}

		if t.qualifiedRe != nil && t.qualifiedRe.MatchString(raw) {
			out[t.ID] = append(out[t.ID], Reference{
				TargetID: t.ID,
				File:     path,
				Line:     idx + 1,
				Snippet:  truncateSnippet(trimmed),
				Kind:     MatchSQL,
			})
			continue
		}
		if aliasColRe != nil && aliasColRe.MatchString(raw) {
			out[t.ID] = append(out[t.ID], Reference{
				TargetID: t.ID,
				File:     path,
				Line:     idx + 1,
				Snippet:  truncateSnippet(trimmed),
				Kind:     MatchSQL,
			})
			continue
		}

		// Bound bare column matching to an 8-line SQL window so multi-line queries match without catching unrelated identifiers elsewhere in the file.
		if fileHasSQLTable && t.colWordRe != nil && t.colWordRe.MatchString(raw) {
			if nearAny(idx, sqlTableLines, 8) && looksLikeSQLContext(lines, idx) {
				out[t.ID] = append(out[t.ID], Reference{
					TargetID: t.ID,
					File:     path,
					Line:     idx + 1,
					Snippet:  truncateSnippet(trimmed),
					Kind:     MatchSQL,
				})
				continue
			}
		}

		if fileHasORMTable && t.colORMTagRe != nil && t.colORMTagRe.MatchString(raw) {
			// Require explicit ORM markers to avoid matching arbitrary string literals in model files.
			if isStrongORMOrModelLine(trimmed, t) {
				out[t.ID] = append(out[t.ID], Reference{
					TargetID: t.ID,
					File:     path,
					Line:     idx + 1,
					Snippet:  truncateSnippet(trimmed),
					Kind:     MatchORM,
				})
			}
		}
	}
}

func scanInsertRefs(path string, lines []string, t *compiledTarget, out map[string][]Reference) {
	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || isCommentLine(trimmed) {
			continue
		}
		if t.insertSQLRe.MatchString(raw) {
			window := joinWindow(lines, idx, idx+5)
			if t.colWordRe == nil || !t.colWordRe.MatchString(window) {
				out[t.ID] = append(out[t.ID], Reference{
					TargetID: t.ID,
					File:     path,
					Line:     idx + 1,
					Snippet:  truncateSnippet(trimmed),
					Kind:     MatchInsert,
				})
			}
			continue
		}
		if t.ormCreateRe.MatchString(raw) {
			window := joinWindow(lines, idx, idx+8)
			hasCol := false
			for _, v := range t.colVariants {
				if strings.Contains(strings.ToLower(window), strings.ToLower(v)) {
					hasCol = true
					break
				}
			}
			if !hasCol {
				out[t.ID] = append(out[t.ID], Reference{
					TargetID: t.ID,
					File:     path,
					Line:     idx + 1,
					Snippet:  truncateSnippet(trimmed),
					Kind:     MatchInsert,
				})
			}
		}
	}
}

func extractSQLAliases(content string, re *regexp.Regexp) []string {
	matches := re.FindAllStringSubmatch(content, -1)
	seen := make(map[string]bool)
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		alias := strings.ToLower(m[1])
		if isSQLKeyword(alias) || seen[alias] {
			continue
		}
		seen[alias] = true
		out = append(out, alias)
	}
	return out
}

func isSQLKeyword(w string) bool {
	switch w {
	case "where", "set", "values", "select", "from", "join", "inner", "left", "right",
		"outer", "cross", "on", "group", "order", "limit", "offset", "having", "union",
		"returning", "as", "into", "and", "or", "not", "null", "using", "with":
		return true
	}
	return false
}

func nearAny(line int, targets []int, radius int) bool {
	for _, t := range targets {
		diff := line - t
		if diff < 0 {
			diff = -diff
		}
		if diff <= radius {
			return true
		}
	}
	return false
}

var sqlContextRe = regexp.MustCompile(`(?i)\b(?:select|insert|update|delete|from|where|join|set|returning|order\s+by|group\s+by)\b`)

func looksLikeSQLContext(lines []string, idx int) bool {
	win := joinWindow(lines, idx-4, idx+4)
	return sqlContextRe.MatchString(win)
}

func isStrongORMOrModelLine(trimmed string, t *compiledTarget) bool {
	low := strings.ToLower(trimmed)
	for _, marker := range []string{
		`db:"`, `gorm:"`, `bun:"`, `sql:"`, `[column(`, `hascolumnname(`, `@map(`,
		`->where(`, `->select(`, `->pluck(`, `mapped_column`, `models.`, `column(`,
		`{ get;`, `$fillable`, `$guarded`, `$casts`,
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	for _, v := range t.colVariants {
		if strings.HasPrefix(trimmed, v+" ") || strings.HasPrefix(trimmed, v+":") {
			return true
		}
	}
	if strings.HasPrefix(trimmed, "'"+t.Column+"'") || strings.HasPrefix(trimmed, `"`+t.Column+`"`) {
		return true
	}
	return false
}

func joinWindow(lines []string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if end >= len(lines) {
		end = len(lines) - 1
	}
	if start > end {
		return ""
	}
	return strings.Join(lines[start:end+1], "\n")
}

func isCommentLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "//") ||
		strings.HasPrefix(trimmed, "/*") ||
		strings.HasPrefix(trimmed, "*") ||
		strings.HasPrefix(trimmed, "--") ||
		strings.HasPrefix(trimmed, "#")
}

func truncateSnippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		return s[:117] + "..."
	}
	return s
}

func dedupeAndSort(refs []Reference) []Reference {
	seen := make(map[string]bool, len(refs))
	out := make([]Reference, 0, len(refs))
	for _, r := range refs {
		key := r.File + "#" + itoa(r.Line)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func singularize(s string) string {
	if strings.HasSuffix(s, "ies") && len(s) > 3 {
		return s[:len(s)-3] + "y"
	}
	if strings.HasSuffix(s, "ses") && len(s) > 3 {
		return s[:len(s)-2]
	}
	if strings.HasSuffix(s, "s") && !strings.HasSuffix(s, "ss") && len(s) > 1 {
		return s[:len(s)-1]
	}
	return s
}

func toPascal(s string) string {
	parts := strings.Split(s, "_")
	var sb strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		sb.WriteString(strings.ToUpper(p[:1]))
		if len(p) > 1 {
			sb.WriteString(strings.ToLower(p[1:]))
		}
	}
	return sb.String()
}

func toCamel(s string) string {
	p := toPascal(s)
	if p == "" {
		return ""
	}
	return strings.ToLower(p[:1]) + p[1:]
}

func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
