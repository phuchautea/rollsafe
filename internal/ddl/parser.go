package ddl

import (
	"path/filepath"
	"strings"
)

// IsDownMigrationFile reports whether a filename follows standard rollback migration naming.
func IsDownMigrationFile(path string) bool {
	low := strings.ToLower(filepath.Base(path))
	return strings.HasSuffix(low, ".down.sql") ||
		strings.HasSuffix(low, "_down.sql") ||
		strings.HasSuffix(low, ".rollback.sql")
}

// ParseFile extracts DDL changes from a single SQL migration file.
func ParseFile(path string, content []byte, dialect Dialect) []Change {
	if IsDownMigrationFile(path) {
		return nil
	}
	src := string(content)
	if dialect == "" || dialect == DialectAuto {
		dialect = detectDialect(path, src)
	}
	lexed := lexSQL(src)
	ignoresByLine := extractIgnores(lexed.comments)
	srcLines := strings.Split(src, "\n")

	createdTables := make(map[string]bool)
	recreatedTables := make(map[string]bool)
	transientTables := make(map[string]bool)
	var changes []Change

	for _, stmt := range lexed.statements {
		if len(stmt) == 0 {
			continue
		}
		first := stmt[0].upper
		switch first {
		case "CREATE":
			if isCreateTable(stmt) {
				if _, tbl, ok := parseCreateTableName(stmt); ok {
					lowTbl := strings.ToLower(tbl)
					createdTables[lowTbl] = true
					recreatedTables[lowTbl] = true
				}
				continue
			}
			if ch, ok := parseCreateIndex(stmt, path, dialect, srcLines, ignoresByLine, createdTables); ok {
				changes = append(changes, ch)
			}
		case "ALTER":
			if len(stmt) >= 3 && stmt[1].upper == "TABLE" {
				chs := parseAlterTable(stmt, path, dialect, srcLines, ignoresByLine, createdTables)
				for _, ch := range chs {
					if ch.Kind == ChangeRenameTable && ch.NewName != "" {
						recreatedTables[ch.NewName] = true
						if !createdTables[ch.Table] {
							transientTables[ch.NewName] = true
						}
					}
				}
				changes = append(changes, chs...)
			}
		case "DROP":
			if len(stmt) >= 3 && stmt[1].upper == "TABLE" {
				chs := parseDropTable(stmt, path, dialect, srcLines, ignoresByLine, createdTables)
				changes = append(changes, chs...)
			}
		case "RENAME":
			if len(stmt) >= 5 && stmt[1].upper == "TABLE" {
				chs := parseRenameTable(stmt, path, dialect, srcLines, ignoresByLine, createdTables)
				for _, ch := range chs {
					if ch.NewName != "" {
						recreatedTables[ch.NewName] = true
					}
				}
				changes = append(changes, chs...)
			}
		case "EXEC", "EXECUTE":
			if ch, ok := parseTSQLSpRename(stmt, path, dialect, srcLines, ignoresByLine, createdTables); ok {
				changes = append(changes, ch)
			}
		}
	}

	// Filter out transient table drops/renames that are part of an in-migration table rebuild
	// (e.g. SQLite `ALTER TABLE t RENAME TO t_old; CREATE TABLE t ...; DROP TABLE t_old;` or
	// `CREATE TABLE t_new ...; DROP TABLE t; ALTER TABLE t_new RENAME TO t;`).
	filtered := make([]Change, 0, len(changes))
	for _, ch := range changes {
		if (ch.Kind == ChangeDropTable || ch.Kind == ChangeRenameTable) && (recreatedTables[ch.Table] || transientTables[ch.Table]) {
			continue
		}
		filtered = append(filtered, ch)
	}

	return filtered
}

func detectDialect(path, src string) Dialect {
	lowPath := strings.ToLower(filepath.ToSlash(path))
	up := strings.ToUpper(src)
	if strings.Contains(lowPath, "sqlite") ||
		strings.Contains(up, "PRAGMA ") ||
		strings.Contains(up, "AUTOINCREMENT") ||
		strings.Contains(up, "WITHOUT ROWID") ||
		strings.Contains(up, "INTEGER PRIMARY KEY") ||
		strings.Contains(up, "INSERT OR IGNORE") ||
		strings.Contains(up, "INSERT OR REPLACE") {
		return DialectSQLite
	}
	if strings.Contains(src, "[dbo]") || strings.Contains(up, "SP_RENAME") || strings.Contains(up, "NVARCHAR") || strings.Contains(up, "ONLINE = ON") {
		return DialectTSQL
	}
	if strings.Contains(src, "`") || strings.Contains(up, "AUTO_INCREMENT") || strings.Contains(up, "ALGORITHM=") || strings.Contains(up, "ENGINE=INNODB") {
		return DialectMySQL
	}
	if strings.Contains(up, "CONCURRENTLY") || strings.Contains(up, "TIMESTAMPTZ") || strings.Contains(up, "SERIAL") || strings.Contains(up, "JSONB") {
		return DialectPostgres
	}
	return DialectPostgres
}

func extractIgnores(comments []commentLine) map[int]map[string]bool {
	out := make(map[int]map[string]bool)
	for _, c := range comments {
		low := strings.ToLower(c.text)
		idx := strings.Index(low, "rollsafe:ignore")
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(c.text[idx+len("rollsafe:ignore"):])
		// Strip trailing reason after "--"
		if dash := strings.Index(rest, "--"); dash >= 0 {
			rest = strings.TrimSpace(rest[:dash])
		}
		set := make(map[string]bool)
		if rest == "" {
			set["ALL"] = true
		} else {
			fields := strings.FieldsFunc(rest, func(r rune) bool {
				return r == ',' || r == ' ' || r == '\t'
			})
			for _, f := range fields {
				f = strings.ToUpper(strings.TrimSpace(f))
				if f != "" {
					set[f] = true
				}
			}
		}
		if len(set) > 0 {
			out[c.line] = set
		}
	}
	return out
}

func ignoresForLine(ignores map[int]map[string]bool, line int) map[string]bool {
	var merged map[string]bool
	for _, l := range []int{line, line - 1} {
		if m, ok := ignores[l]; ok {
			if merged == nil {
				merged = make(map[string]bool, len(m))
			}
			for k, v := range m {
				merged[k] = v
			}
		}
	}
	return merged
}

func snippetAt(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[line-1])
}

// readQualifiedName reads `[schema.]name` starting at idx and returns (schema, name, nextIdx, ok).
func readQualifiedName(toks []token, idx int) (string, string, int, bool) {
	if idx >= len(toks) || !isNameToken(toks[idx]) {
		return "", "", idx, false
	}
	first := toks[idx].value
	idx++
	if idx+1 < len(toks) && toks[idx].kind == tokDot && isNameToken(toks[idx+1]) {
		second := toks[idx+1].value
		return strings.ToLower(first), strings.ToLower(second), idx + 2, true
	}
	return "", strings.ToLower(first), idx, true
}

func isNameToken(t token) bool {
	return t.kind == tokWord || t.kind == tokIdent
}

func skipIfExists(toks []token, idx int) int {
	if idx+1 < len(toks) && toks[idx].upper == "IF" && toks[idx+1].upper == "EXISTS" {
		return idx + 2
	}
	return idx
}

func skipIfNotExists(toks []token, idx int) int {
	if idx+2 < len(toks) && toks[idx].upper == "IF" && toks[idx+1].upper == "NOT" && toks[idx+2].upper == "EXISTS" {
		return idx + 3
	}
	return idx
}

func isCreateTable(stmt []token) bool {
	for i := 1; i < len(stmt) && i <= 4; i++ {
		if stmt[i].upper == "TABLE" {
			return true
		}
		if stmt[i].upper == "INDEX" || stmt[i].upper == "VIEW" || stmt[i].upper == "FUNCTION" || stmt[i].upper == "TRIGGER" {
			return false
		}
	}
	return false
}

func parseCreateTableName(stmt []token) (string, string, bool) {
	i := 1
	for i < len(stmt) && stmt[i].upper != "TABLE" {
		i++
	}
	if i >= len(stmt) {
		return "", "", false
	}
	i++ // skip TABLE
	i = skipIfNotExists(stmt, i)
	schema, tbl, _, ok := readQualifiedName(stmt, i)
	return schema, tbl, ok
}

func parseCreateIndex(stmt []token, path string, dialect Dialect, lines []string, ignores map[int]map[string]bool, created map[string]bool) (Change, bool) {
	hasIndex := false
	concurrent := false
	online := false
	onIdx := -1

	for i := 1; i < len(stmt); i++ {
		switch stmt[i].upper {
		case "INDEX":
			hasIndex = true
		case "CONCURRENTLY":
			concurrent = true
		case "ON":
			if hasIndex && onIdx < 0 {
				onIdx = i
			}
		case "ONLINE":
			if i+2 < len(stmt) && stmt[i+1].value == "=" && stmt[i+2].upper == "ON" {
				online = true
			}
		}
	}
	if !hasIndex || onIdx < 0 {
		return Change{}, false
	}

	tblIdx := onIdx + 1
	if tblIdx < len(stmt) && stmt[tblIdx].upper == "ONLY" {
		tblIdx++
	}
	schema, tbl, _, ok := readQualifiedName(stmt, tblIdx)
	if !ok {
		return Change{}, false
	}
	line := stmt[0].line
	return Change{
		Kind:       ChangeCreateIndex,
		File:       path,
		Line:       line,
		Schema:     schema,
		Table:      tbl,
		Raw:        snippetAt(lines, line),
		Concurrent: concurrent,
		Online:     online,
		NewTable:   created[tbl],
		Ignored:    ignoresForLine(ignores, line),
		Dialect:    dialect,
	}, true
}

func parseDropTable(stmt []token, path string, dialect Dialect, lines []string, ignores map[int]map[string]bool, created map[string]bool) []Change {
	i := 2 // skip DROP TABLE
	i = skipIfExists(stmt, i)

	var out []Change
	for i < len(stmt) {
		schema, tbl, next, ok := readQualifiedName(stmt, i)
		if !ok {
			break
		}
		line := stmt[i].line
		out = append(out, Change{
			Kind:     ChangeDropTable,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Raw:      snippetAt(lines, line),
			NewTable: created[tbl],
			Ignored:  ignoresForLine(ignores, stmt[0].line),
			Dialect:  dialect,
		})
		i = next
		if i < len(stmt) && stmt[i].kind == tokComma {
			i++
			continue
		}
		break
	}
	return out
}

func parseRenameTable(stmt []token, path string, dialect Dialect, lines []string, ignores map[int]map[string]bool, created map[string]bool) []Change {
	i := 2 // skip RENAME TABLE
	var out []Change
	for i < len(stmt) {
		schema, oldTbl, next, ok := readQualifiedName(stmt, i)
		if !ok {
			break
		}
		line := stmt[i].line
		i = next
		if i >= len(stmt) || stmt[i].upper != "TO" {
			break
		}
		i++
		_, newTbl, next2, ok := readQualifiedName(stmt, i)
		if !ok {
			break
		}
		out = append(out, Change{
			Kind:     ChangeRenameTable,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    oldTbl,
			NewName:  newTbl,
			Raw:      snippetAt(lines, line),
			NewTable: created[oldTbl],
			Ignored:  ignoresForLine(ignores, line),
			Dialect:  dialect,
		})
		i = next2
		if i < len(stmt) && stmt[i].kind == tokComma {
			i++
			continue
		}
		break
	}
	return out
}

// parseTSQLSpRename parses SQL Server `EXEC sp_rename 'dbo.users.phone', 'mobile', 'COLUMN'`.
func parseTSQLSpRename(stmt []token, path string, dialect Dialect, lines []string, ignores map[int]map[string]bool, created map[string]bool) (Change, bool) {
	if len(stmt) < 4 {
		return Change{}, false
	}
	procIdx := 1
	if procIdx+1 < len(stmt) && stmt[procIdx+1].kind == tokDot {
		procIdx += 2 // dbo.sp_rename
	}
	if procIdx >= len(stmt) || strings.ToLower(stmt[procIdx].value) != "sp_rename" {
		return Change{}, false
	}
	var args []string
	for i := procIdx + 1; i < len(stmt); i++ {
		if stmt[i].kind == tokString {
			args = append(args, stmt[i].value)
		}
	}
	if len(args) < 2 {
		return Change{}, false
	}
	objType := "OBJECT"
	if len(args) >= 3 {
		objType = strings.ToUpper(strings.TrimSpace(args[2]))
	}
	parts := splitTSQLObjectName(args[0])
	newName := cleanIdent(args[1])
	line := stmt[0].line

	if objType == "COLUMN" && len(parts) >= 2 {
		col := parts[len(parts)-1]
		tbl := parts[len(parts)-2]
		schema := ""
		if len(parts) >= 3 {
			schema = parts[len(parts)-3]
		}
		return Change{
			Kind:     ChangeRenameColumn,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   col,
			NewName:  newName,
			Raw:      snippetAt(lines, line),
			NewTable: created[tbl],
			Ignored:  ignoresForLine(ignores, line),
			Dialect:  DialectTSQL,
		}, true
	}

	if objType == "OBJECT" && len(parts) >= 1 {
		tbl := parts[len(parts)-1]
		schema := ""
		if len(parts) >= 2 {
			schema = parts[len(parts)-2]
		}
		return Change{
			Kind:     ChangeRenameTable,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			NewName:  newName,
			Raw:      snippetAt(lines, line),
			NewTable: created[tbl],
			Ignored:  ignoresForLine(ignores, line),
			Dialect:  DialectTSQL,
		}, true
	}

	return Change{}, false
}

func splitTSQLObjectName(raw string) []string {
	segments := strings.Split(raw, ".")
	out := make([]string, 0, len(segments))
	for _, s := range segments {
		c := cleanIdent(s)
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}

func cleanIdent(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "[]\"`")
	return strings.ToLower(s)
}

func parseAlterTable(stmt []token, path string, dialect Dialect, lines []string, ignores map[int]map[string]bool, created map[string]bool) []Change {
	i := 2 // skip ALTER TABLE
	i = skipIfExists(stmt, i)
	if i < len(stmt) && stmt[i].upper == "ONLY" {
		i++
	}
	schema, tbl, next, ok := readQualifiedName(stmt, i)
	if !ok {
		return nil
	}
	actions := splitTopLevelCommas(stmt[next:])
	stmtIgnores := ignoresForLine(ignores, stmt[0].line)

	var out []Change
	for _, act := range actions {
		if len(act) == 0 {
			continue
		}
		line := act[0].line
		actIgnores := mergeIgnores(stmtIgnores, ignoresForLine(ignores, line))

		if act[0].upper == "ALGORITHM" {
			alg := extractAssignedValue(act)
			if strings.EqualFold(alg, "COPY") {
				out = append(out, Change{
					Kind:      ChangeCopyAlgorithm,
					File:      path,
					Line:      line,
					Schema:    schema,
					Table:     tbl,
					Algorithm: "COPY",
					Raw:       snippetAt(lines, line),
					NewTable:  created[tbl],
					Ignored:   actIgnores,
					Dialect:   dialect,
				})
			}
			continue
		}

		switch act[0].upper {
		case "DROP":
			if ch, ok := parseAlterDrop(act, path, schema, tbl, dialect, lines, actIgnores, created[tbl]); ok {
				out = append(out, ch)
			}
		case "RENAME":
			if ch, ok := parseAlterRename(act, path, schema, tbl, dialect, lines, actIgnores, created[tbl]); ok {
				out = append(out, ch)
			}
		case "ADD":
			if ch, ok := parseAlterAdd(act, path, schema, tbl, dialect, lines, actIgnores, created[tbl]); ok {
				out = append(out, ch)
			}
		case "ALTER":
			if chs := parseAlterColumn(act, path, schema, tbl, dialect, lines, actIgnores, created[tbl]); len(chs) > 0 {
				out = append(out, chs...)
			}
		case "MODIFY":
			if chs := parseMySQLModify(act, path, schema, tbl, dialect, lines, actIgnores, created[tbl]); len(chs) > 0 {
				out = append(out, chs...)
			}
		case "CHANGE":
			if chs := parseMySQLChange(act, path, schema, tbl, dialect, lines, actIgnores, created[tbl]); len(chs) > 0 {
				out = append(out, chs...)
			}
		}
	}
	return out
}

func splitTopLevelCommas(toks []token) [][]token {
	var parts [][]token
	var cur []token
	depth := 0
	for _, t := range toks {
		switch t.kind {
		case tokLParen:
			depth++
			cur = append(cur, t)
		case tokRParen:
			if depth > 0 {
				depth--
			}
			cur = append(cur, t)
		case tokComma:
			if depth == 0 {
				if len(cur) > 0 {
					parts = append(parts, cur)
					cur = nil
				}
				continue
			}
			cur = append(cur, t)
		default:
			cur = append(cur, t)
		}
	}
	if len(cur) > 0 {
		parts = append(parts, cur)
	}
	return parts
}

func parseAlterDrop(act []token, path, schema, tbl string, dialect Dialect, lines []string, ignored map[string]bool, isNew bool) (Change, bool) {
	if len(act) < 2 {
		return Change{}, false
	}
	i := 1
	switch act[i].upper {
	case "CONSTRAINT", "INDEX", "KEY", "PRIMARY", "FOREIGN", "CHECK", "DEFAULT", "TRIGGER", "PARTITION":
		return Change{}, false
	case "COLUMN":
		i++
	}
	i = skipIfExists(act, i)
	if i >= len(act) || !isNameToken(act[i]) {
		return Change{}, false
	}
	col := strings.ToLower(act[i].value)
	line := act[0].line
	return Change{
		Kind:     ChangeDropColumn,
		File:     path,
		Line:     line,
		Schema:   schema,
		Table:    tbl,
		Column:   col,
		Raw:      snippetAt(lines, line),
		NewTable: isNew,
		Ignored:  ignored,
		Dialect:  dialect,
	}, true
}

func parseAlterRename(act []token, path, schema, tbl string, dialect Dialect, lines []string, ignored map[string]bool, isNew bool) (Change, bool) {
	if len(act) < 3 {
		return Change{}, false
	}
	line := act[0].line
	if act[1].upper == "TO" || act[1].upper == "AS" {
		_, newTbl, _, ok := readQualifiedName(act, 2)
		if !ok {
			return Change{}, false
		}
		return Change{
			Kind:     ChangeRenameTable,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			NewName:  newTbl,
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		}, true
	}

	if act[1].upper == "CONSTRAINT" || act[1].upper == "INDEX" || act[1].upper == "KEY" {
		return Change{}, false
	}

	i := 1
	if act[i].upper == "COLUMN" {
		i++
	}
	if i+2 >= len(act) || !isNameToken(act[i]) || act[i+1].upper != "TO" || !isNameToken(act[i+2]) {
		return Change{}, false
	}
	return Change{
		Kind:     ChangeRenameColumn,
		File:     path,
		Line:     line,
		Schema:   schema,
		Table:    tbl,
		Column:   strings.ToLower(act[i].value),
		NewName:  strings.ToLower(act[i+2].value),
		Raw:      snippetAt(lines, line),
		NewTable: isNew,
		Ignored:  ignored,
		Dialect:  dialect,
	}, true
}

func parseAlterAdd(act []token, path, schema, tbl string, dialect Dialect, lines []string, ignored map[string]bool, isNew bool) (Change, bool) {
	if len(act) < 3 {
		return Change{}, false
	}
	i := 1
	switch act[i].upper {
	case "CONSTRAINT", "PRIMARY", "FOREIGN", "UNIQUE", "CHECK", "INDEX", "KEY", "FULLTEXT", "SPATIAL", "PARTITION":
		return Change{}, false
	case "COLUMN":
		i++
	}
	i = skipIfNotExists(act, i)
	if i >= len(act) || !isNameToken(act[i]) {
		return Change{}, false
	}
	col := strings.ToLower(act[i].value)
	rest := act[i+1:]
	if hasNotNull(rest) && !hasDefaultOrGenerated(rest) {
		line := act[0].line
		return Change{
			Kind:     ChangeAddNotNullColumn,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   col,
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		}, true
	}
	return Change{}, false
}

func parseAlterColumn(act []token, path, schema, tbl string, dialect Dialect, lines []string, ignored map[string]bool, isNew bool) []Change {
	if len(act) < 4 {
		return nil
	}
	i := 1
	if act[i].upper == "COLUMN" {
		i++
	}
	if i >= len(act) || !isNameToken(act[i]) {
		return nil
	}
	col := strings.ToLower(act[i].value)
	rest := act[i+1:]
	line := act[0].line
	var out []Change

	if hasSeq(rest, "SET", "NOT", "NULL") {
		out = append(out, Change{
			Kind:     ChangeSetNotNull,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   col,
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		})
	}

	if idx := findWord(rest, "TYPE"); idx >= 0 {
		out = append(out, Change{
			Kind:     ChangeAlterColumnType,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   col,
			TypeExpr: joinTokens(rest[idx+1:]),
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		})
		return out
	}

	// T-SQL writes `ALTER COLUMN col <type> [NOT NULL]` without the TYPE keyword.
	if len(rest) > 0 && rest[0].upper != "SET" && rest[0].upper != "DROP" && rest[0].upper != "ADD" {
		if hasNotNull(rest) {
			out = append(out, Change{
				Kind:     ChangeSetNotNull,
				File:     path,
				Line:     line,
				Schema:   schema,
				Table:    tbl,
				Column:   col,
				Raw:      snippetAt(lines, line),
				NewTable: isNew,
				Ignored:  ignored,
				Dialect:  dialect,
			})
		}
		out = append(out, Change{
			Kind:     ChangeAlterColumnType,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   col,
			TypeExpr: joinTokens(rest),
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		})
	}
	return out
}

func parseMySQLModify(act []token, path, schema, tbl string, dialect Dialect, lines []string, ignored map[string]bool, isNew bool) []Change {
	i := 1
	if i < len(act) && act[i].upper == "COLUMN" {
		i++
	}
	if i >= len(act) || !isNameToken(act[i]) {
		return nil
	}
	col := strings.ToLower(act[i].value)
	rest := act[i+1:]
	line := act[0].line
	var out []Change

	if hasNotNull(rest) {
		out = append(out, Change{
			Kind:     ChangeSetNotNull,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   col,
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		})
	}
	if len(rest) > 0 {
		out = append(out, Change{
			Kind:     ChangeAlterColumnType,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   col,
			TypeExpr: joinTokens(rest),
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		})
	}
	return out
}

func parseMySQLChange(act []token, path, schema, tbl string, dialect Dialect, lines []string, ignored map[string]bool, isNew bool) []Change {
	i := 1
	if i < len(act) && act[i].upper == "COLUMN" {
		i++
	}
	if i+1 >= len(act) || !isNameToken(act[i]) || !isNameToken(act[i+1]) {
		return nil
	}
	oldCol := strings.ToLower(act[i].value)
	newCol := strings.ToLower(act[i+1].value)
	rest := act[i+2:]
	line := act[0].line
	var out []Change

	if oldCol != newCol {
		out = append(out, Change{
			Kind:     ChangeRenameColumn,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   oldCol,
			NewName:  newCol,
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		})
	}
	if hasNotNull(rest) {
		out = append(out, Change{
			Kind:     ChangeSetNotNull,
			File:     path,
			Line:     line,
			Schema:   schema,
			Table:    tbl,
			Column:   newCol,
			Raw:      snippetAt(lines, line),
			NewTable: isNew,
			Ignored:  ignored,
			Dialect:  dialect,
		})
	}
	return out
}

func hasNotNull(toks []token) bool {
	return hasSeq(toks, "NOT", "NULL")
}

func hasDefaultOrGenerated(toks []token) bool {
	for _, t := range toks {
		switch t.upper {
		case "DEFAULT", "GENERATED", "IDENTITY", "AUTO_INCREMENT", "SERIAL", "BIGSERIAL", "SMALLSERIAL":
			return true
		}
	}
	return false
}

func hasSeq(toks []token, seq ...string) bool {
	if len(seq) == 0 || len(toks) < len(seq) {
		return false
	}
	for i := 0; i <= len(toks)-len(seq); i++ {
		ok := true
		for j, want := range seq {
			if toks[i+j].upper != want {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func findWord(toks []token, word string) int {
	for i, t := range toks {
		if t.upper == word {
			return i
		}
	}
	return -1
}

func extractAssignedValue(toks []token) string {
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].value == "=" {
			return toks[i+1].value
		}
	}
	if len(toks) >= 2 {
		return toks[1].value
	}
	return ""
}

func joinTokens(toks []token) string {
	var parts []string
	for _, t := range toks {
		parts = append(parts, t.value)
	}
	return strings.Join(parts, " ")
}

func mergeIgnores(a, b map[string]bool) map[string]bool {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make(map[string]bool, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}
