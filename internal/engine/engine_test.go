package engine

import (
	"testing"

	"github.com/phuchautea/rollsafe/internal/ddl"
	"github.com/phuchautea/rollsafe/internal/gitref"
)

func TestEvaluate_RollingBreakVsSafeContract(t *testing.T) {
	mig := `
ALTER TABLE users DROP COLUMN phone;
ALTER TABLE users ADD COLUMN tenant_id UUID NOT NULL;
CREATE INDEX idx_users_email ON users (email);
`
	changes := ddl.ParseFile("migrations/0042_users.sql", []byte(mig), ddl.DialectPostgres)

	baseFiles := []gitref.SourceFile{
		{
			Path: "internal/user/repo.go",
			Content: []byte(`package user
type User struct {
	ID    int64  ` + "`db:\"id\"`" + `
	Phone string ` + "`db:\"phone\"`" + `
}
func Create() string { return "INSERT INTO users (email, phone) VALUES ($1, $2)" }
`),
		},
	}

	// PR removed phone from User struct and switched insert to include tenant_id,
	// BUT old production pods (baseFiles) still run the old code during rolling deploy!
	headFiles := []gitref.SourceFile{
		{
			Path: "internal/user/repo.go",
			Content: []byte(`package user
type User struct {
	ID       int64  ` + "`db:\"id\"`" + `
	TenantID string ` + "`db:\"tenant_id\"`" + `
}
func Create() string { return "INSERT INTO users (email, tenant_id) VALUES ($1, $2)" }
`),
		},
	}

	res := Evaluate(changes, []string{"migrations/0042_users.sql"}, baseFiles, headFiles, Options{
		BaseLabel: "origin/main",
		HeadLabel: "HEAD",
	})

	if res.Errors != 2 || res.Warnings != 1 {
		t.Fatalf("got errors=%d warnings=%d, want errors=2 warnings=1; findings=%+v", res.Errors, res.Warnings, res.Findings)
	}

	// RS001 must be ROLLING_BREAK (base has refs, head has 0 refs)
	f0 := res.Findings[0]
	if f0.RuleID != "RS001" || f0.Impact != ImpactRollingBreak || len(f0.BaseRefs) == 0 || len(f0.HeadRefs) != 0 {
		t.Errorf("unexpected RS001 finding: %+v", f0)
	}

	// RS004 must be ROLLING_BREAK (base INSERT omits tenant_id, head includes it)
	f1 := res.Findings[1]
	if f1.RuleID != "RS004" || f1.Impact != ImpactRollingBreak || len(f1.BaseRefs) == 0 {
		t.Errorf("unexpected RS004 finding: %+v", f1)
	}

	// RS006 lock hazard warning
	f2 := res.Findings[2]
	if f2.RuleID != "RS006" || f2.Severity != SeverityWarning {
		t.Errorf("unexpected RS006 finding: %+v", f2)
	}

	// Safe Contract phase: once production (baseFiles) also removed phone, DROP COLUMN passes!
	safeMig := `ALTER TABLE users DROP COLUMN phone;`
	safeChanges := ddl.ParseFile("migrations/0043_drop_phone.sql", []byte(safeMig), ddl.DialectPostgres)
	safeRes := Evaluate(safeChanges, []string{"migrations/0043_drop_phone.sql"}, headFiles, headFiles, Options{
		BaseLabel: "origin/main",
		HeadLabel: "HEAD",
	})
	if len(safeRes.Findings) != 0 {
		t.Fatalf("expected 0 findings for safe contract migration, got %+v", safeRes.Findings)
	}
}
