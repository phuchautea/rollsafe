package ddl

import "testing"

func TestParseFile_Postgres(t *testing.T) {
	sql := `
-- Create brand new table; index on it should be marked NewTable=true
CREATE TABLE IF NOT EXISTS invoices (
  id BIGSERIAL PRIMARY KEY,
  total BIGINT NOT NULL
);
CREATE INDEX idx_invoices_total ON invoices (total);

-- Breaking operations on existing tables
ALTER TABLE public.users
  DROP COLUMN IF EXISTS phone,
  RENAME COLUMN full_name TO display_name,
  ADD COLUMN tenant_id UUID NOT NULL,
  ADD COLUMN locale TEXT NOT NULL DEFAULT 'en';

ALTER TABLE "users" ALTER COLUMN email SET NOT NULL;
ALTER TABLE users ALTER COLUMN age TYPE SMALLINT;

CREATE INDEX idx_users_email ON users (email);
CREATE INDEX CONCURRENTLY idx_users_created ON users (created_at);

DROP TABLE legacy_sessions;

-- +goose Down
DROP TABLE users;
`

	changes := ParseFile("migrations/0042_users.sql", []byte(sql), DialectPostgres)

	want := []struct {
		kind       ChangeKind
		table      string
		col        string
		newName    string
		newTable   bool
		concurrent bool
	}{
		{ChangeCreateIndex, "invoices", "", "", true, false},
		{ChangeDropColumn, "users", "phone", "", false, false},
		{ChangeRenameColumn, "users", "full_name", "display_name", false, false},
		{ChangeAddNotNullColumn, "users", "tenant_id", "", false, false},
		{ChangeSetNotNull, "users", "email", "", false, false},
		{ChangeAlterColumnType, "users", "age", "", false, false},
		{ChangeCreateIndex, "users", "", "", false, false},
		{ChangeCreateIndex, "users", "", "", false, true},
		{ChangeDropTable, "legacy_sessions", "", "", false, false},
	}

	if len(changes) != len(want) {
		t.Fatalf("got %d changes, want %d: %+v", len(changes), len(want), changes)
	}
	for i, w := range want {
		got := changes[i]
		if got.Kind != w.kind || got.Table != w.table || got.Column != w.col || got.NewName != w.newName || got.NewTable != w.newTable || got.Concurrent != w.concurrent {
			t.Errorf("change[%d] = %+v, want %+v", i, got, w)
		}
	}
}

func TestParseFile_MySQLAndTSQL(t *testing.T) {
	mysqlSQL := "ALTER TABLE `orders` CHANGE COLUMN `ship_addr` `shipping_address` VARCHAR(255) NOT NULL, ALGORITHM=COPY;\nRENAME TABLE `old_logs` TO `archive_logs`;"
	mChanges := ParseFile("migrations/001_mysql.sql", []byte(mysqlSQL), DialectMySQL)
	if len(mChanges) != 4 {
		t.Fatalf("mysql: got %d changes (%+v), want 4", len(mChanges), mChanges)
	}
	if mChanges[0].Kind != ChangeRenameColumn || mChanges[0].Column != "ship_addr" || mChanges[0].NewName != "shipping_address" {
		t.Errorf("unexpected mysql change[0]: %+v", mChanges[0])
	}
	if mChanges[2].Kind != ChangeCopyAlgorithm || mChanges[2].Algorithm != "COPY" {
		t.Errorf("unexpected mysql change[2]: %+v", mChanges[2])
	}
	if mChanges[3].Kind != ChangeRenameTable || mChanges[3].Table != "old_logs" || mChanges[3].NewName != "archive_logs" {
		t.Errorf("unexpected mysql change[3]: %+v", mChanges[3])
	}

	tsql := `
EXEC sp_rename 'dbo.Users.PhoneNumber', 'MobilePhone', 'COLUMN';
GO
CREATE INDEX IX_Users_Email ON [dbo].[Users] ([Email]) WITH (ONLINE = ON);
CREATE INDEX IX_Users_Org ON [dbo].[Users] ([OrgId]);
`
	tChanges := ParseFile("migrations/002_tsql.sql", []byte(tsql), DialectTSQL)
	if len(tChanges) != 3 {
		t.Fatalf("tsql: got %d changes (%+v), want 3", len(tChanges), tChanges)
	}
	if tChanges[0].Kind != ChangeRenameColumn || tChanges[0].Table != "users" || tChanges[0].Column != "phonenumber" || tChanges[0].NewName != "mobilephone" {
		t.Errorf("unexpected tsql change[0]: %+v", tChanges[0])
	}
	if !tChanges[1].Online || tChanges[2].Online {
		t.Errorf("expected online=true on change[1] and false on change[2]: %+v, %+v", tChanges[1], tChanges[2])
	}
}

func TestParseFile_IgnoresAndDownFiles(t *testing.T) {
	if got := ParseFile("migrations/001_init.down.sql", []byte("DROP TABLE users;"), DialectPostgres); len(got) != 0 {
		t.Fatalf("expected down file to be ignored, got %+v", got)
	}

	sql := `
-- rollsafe:ignore RS001 -- old pods already drained
ALTER TABLE users DROP COLUMN legacy_token;
`
	changes := ParseFile("migrations/002_drop.sql", []byte(sql), DialectPostgres)
	if len(changes) != 1 || !changes[0].IsIgnored("RS001") || changes[0].IsIgnored("RS002") {
		t.Fatalf("unexpected ignore state: %+v", changes)
	}
}

func TestParseFile_SQLiteTableRebuild(t *testing.T) {
	sql := `
PRAGMA foreign_keys = OFF;
ALTER TABLE games RENAME TO games_old;
CREATE TABLE games (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  state TEXT NOT NULL
);
INSERT INTO games (id, state) SELECT id, state FROM games_old;
DROP TABLE games_old;
CREATE INDEX idx_games_state ON games (state);
`
	changes := ParseFile("migrations/sqlite/0003_rebuild.sql", []byte(sql), DialectAuto)
	for _, ch := range changes {
		if ch.Kind == ChangeDropTable || ch.Kind == ChangeRenameTable {
			t.Fatalf("expected transient SQLite table rebuild drop/rename to be filtered out, got %+v", ch)
		}
		if ch.Dialect != DialectSQLite {
			t.Errorf("expected DialectSQLite, got %s", ch.Dialect)
		}
	}
}
