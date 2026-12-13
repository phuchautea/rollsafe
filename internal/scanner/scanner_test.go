package scanner

import (
	"testing"

	"github.com/phuchautea/rollsafe/internal/gitref"
)

func TestScan_MultiLanguageAndNoFalsePositives(t *testing.T) {
	files := []gitref.SourceFile{
		{
			Path: "internal/user/repo.go",
			Content: []byte(`package user

type User struct {
	ID    int64  ` + "`db:\"id\"`" + `
	Email string ` + "`db:\"email\"`" + `
	Phone string ` + "`db:\"phone\"`" + `
}

func Find(id int64) string {
	return "SELECT u.id, u.email, u.phone FROM users u WHERE u.id = $1"
}

func Create() string {
	return "INSERT INTO users (email, phone) VALUES ($1, $2)"
}
`),
		},
		{
			Path: "prisma/schema.prisma",
			Content: []byte(`model User {
  id    Int    @id @default(autoincrement())
  email String
  phone String?
  @@map("users")
}
`),
		},
		{
			Path: "src/Entities/User.cs",
			Content: []byte(`using System.ComponentModel.DataAnnotations.Schema;

[Table("users")]
public class User
{
    public int Id { get; set; }
    [Column("phone")]
    public string Phone { get; set; }
}
`),
		},
		{
			Path: "app/Models/User.php",
			Content: []byte(`<?php
class User extends Model {
    protected $table = 'users';
    protected $fillable = [
        'email',
        'phone',
    ];
}
`),
		},
		{
			Path: "internal/billing/invoice.go",
			Content: []byte(`package billing

// Completely unrelated file that happens to have a variable named phone.
type Invoice struct {
	ID    int64  ` + "`db:\"id\"`" + `
	Phone string ` + "`db:\"phone\"`" + `
}

func FindInvoice() string {
	return "SELECT id, phone FROM invoices WHERE id = $1"
}
`),
		},
	}

	targets := []Target{
		{ID: "drop_phone", Kind: TargetColumn, Table: "users", Column: "phone"},
		{ID: "add_tenant", Kind: TargetInsert, Table: "users", Column: "tenant_id"},
	}

	res := Scan(files, targets)

	dropRefs := res["drop_phone"]
	filesFound := make(map[string]bool)
	for _, r := range dropRefs {
		filesFound[r.File] = true
	}

	for _, wantFile := range []string{
		"internal/user/repo.go",
		"prisma/schema.prisma",
		"src/Entities/User.cs",
		"app/Models/User.php",
	} {
		if !filesFound[wantFile] {
			t.Errorf("expected reference in %s, got refs=%+v", wantFile, dropRefs)
		}
	}
	if filesFound["internal/billing/invoice.go"] {
		t.Errorf("false positive in unrelated invoice.go: %+v", dropRefs)
	}

	insertRefs := res["add_tenant"]
	if len(insertRefs) != 1 || insertRefs[0].File != "internal/user/repo.go" || insertRefs[0].Kind != MatchInsert {
		t.Errorf("expected 1 insert ref in internal/user/repo.go, got %+v", insertRefs)
	}
}

func TestFileFilter_ExcludesSingleSQLFile(t *testing.T) {
	filter := FileFilter(Options{
		MigrationDirs: []string{"scripts/alter_users.sql", "db/migrations"},
	})
	if filter("scripts/alter_users.sql") {
		t.Errorf("expected single SQL input file to be excluded from code scan")
	}
	if filter("db/migrations/001_init.sql") {
		t.Errorf("expected migration directory file to be excluded from code scan")
	}
	if !filter("scripts/queries.sql") {
		t.Errorf("expected other SQL query files in scripts/ to remain scannable")
	}
}
