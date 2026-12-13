package ddl

import "strings"

// Dialect identifies the target SQL dialect.
type Dialect string

const (
	DialectAuto     Dialect = "auto"
	DialectPostgres Dialect = "postgres"
	DialectMySQL    Dialect = "mysql"
	DialectTSQL     Dialect = "tsql"
	DialectSQLite   Dialect = "sqlite"
)

// ChangeKind classifies a potentially breaking or locking DDL operation.
type ChangeKind string

const (
	ChangeDropColumn       ChangeKind = "DROP_COLUMN"
	ChangeRenameColumn     ChangeKind = "RENAME_COLUMN"
	ChangeDropTable        ChangeKind = "DROP_TABLE"
	ChangeRenameTable      ChangeKind = "RENAME_TABLE"
	ChangeAddNotNullColumn ChangeKind = "ADD_NOT_NULL_COLUMN"
	ChangeSetNotNull       ChangeKind = "SET_NOT_NULL"
	ChangeAlterColumnType  ChangeKind = "ALTER_COLUMN_TYPE"
	ChangeCreateIndex      ChangeKind = "CREATE_INDEX"
	ChangeCopyAlgorithm    ChangeKind = "ALGORITHM_COPY"
)

// Change represents a single extracted DDL operation from a migration file.
type Change struct {
	Kind       ChangeKind
	File       string
	Line       int
	Schema     string
	Table      string
	Column     string
	NewName    string
	TypeExpr   string
	Raw        string
	Concurrent bool
	Online     bool
	Algorithm  string
	NewTable   bool // true if table was created earlier in the same migration
	Ignored    map[string]bool
	Dialect    Dialect
}

// Target returns a human-readable target name such as "users.phone" or "users".
func (c Change) Target() string {
	table := c.Table
	if c.Schema != "" && !isDefaultSchema(c.Schema) {
		table = c.Schema + "." + table
	}
	if c.Column != "" {
		return table + "." + c.Column
	}
	return table
}

// IsIgnored reports whether ruleID is suppressed by an inline rollsafe:ignore directive.
func (c Change) IsIgnored(ruleID string) bool {
	if len(c.Ignored) == 0 {
		return false
	}
	return c.Ignored["ALL"] || c.Ignored[strings.ToUpper(ruleID)]
}

func isDefaultSchema(s string) bool {
	switch strings.ToLower(s) {
	case "public", "dbo":
		return true
	default:
		return false
	}
}
