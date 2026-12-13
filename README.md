# rollsafe

Code-aware SQL migration safety checker for zero-downtime rolling deploys.

Most migration linters (`squawk`, `atlas`, `strong_migrations`) only inspect files under
`migrations/` and cannot tell whether running application instances still depend on a dropped or
renamed column. `rollsafe` parses breaking DDL statements added in a pull request and cross-checks
them against two snapshots: the production code at `--base` (read directly via `git cat-file --batch`
without touching the working tree) and the current code at `HEAD`.

Pure Go (`CGO_ENABLED=0`), zero external dependencies, single static binary. Supports PostgreSQL,
MySQL, SQL Server (T-SQL), and SQLite.

## Requirements

- Go 1.24+ (pure Go, no CGO; Linux, macOS, Windows)
- `git` (optional; `--no-git` scans all migration files against the local directory)

## Quick start

```sh
go install github.com/phuchautea/rollsafe/cmd/rollsafe@latest

# Auto-detect base ref (origin/main) and migration directory
rollsafe check

# Explicit base ref, dialect, and output format
rollsafe check --base origin/main --migrations ./db/migrations --dialect postgres --format markdown

# Scan all migrations against the local workspace without git
rollsafe check --no-git --migrations ./migrations

# Write a starter .rollsafe.yml
rollsafe init
```

Example when a PR removes `User.Phone` from application code and runs `DROP COLUMN phone` in the
same deployment (breaking old instances still running `origin/main` during the rollout):

```text
FAIL  [RS001] DROP COLUMN users.phone
      migrations/0042_drop_phone.sql:1
      ALTER TABLE users DROP COLUMN phone;

  Rolling deploy will break: production code (origin/main) still references column users.phone even though HEAD removed it.

  References in production (origin/main):
    • internal/user/repo.go:6   Phone string `db:"phone"`
    • internal/user/repo.go:10  return "SELECT id, email, phone FROM users WHERE id = $1"

  Safe Expand-Contract plan:
    1. PR 1 (Contract code): Remove all code/ORM references to users.phone and deploy to production.
    2. PR 2 (Contract schema): Run DROP COLUMN users.phone only after old app instances are retired.

Summary: 1 error(s), 0 warning(s) | checked 1 DDL change(s), scanned 48 file(s) across origin/main & HEAD in 12ms
```

Once PR 1 is merged to `origin/main` and deployed, PR 2 (`DROP COLUMN users.phone`) exits `0`:

```text
PASS  All 1 DDL change(s) across 1 migration(s) are rolling-deploy safe (scanned 48 files in 9ms).
```

## Rules

| Rule | Severity | Trigger | Detail |
| --- | --- | --- | --- |
| `RS001` | error | `DROP COLUMN` | Fails if `base` or `HEAD` still references the column. |
| `RS002` | error | `RENAME COLUMN`, MySQL `CHANGE`, T-SQL `sp_rename` | Fails if `base` or `HEAD` still uses the old column name. |
| `RS003` | error | `DROP TABLE`, `RENAME TABLE` | Fails if `base` or `HEAD` still references the table. Transient SQLite table rebuilds are ignored automatically. |
| `RS004` | error / warning | `ADD COLUMN ... NOT NULL` without `DEFAULT` | Fails when writers omit the new column; warns otherwise. |
| `RS005` | warning | `SET NOT NULL`, `ALTER COLUMN TYPE`, MySQL `MODIFY` | Warns when running code reads or writes the column. |
| `RS006` | warning | `CREATE INDEX` without `CONCURRENTLY` (PG) / `ONLINE = ON` (T-SQL), or MySQL `ALGORITHM=COPY` | Skipped for tables created in the same migration and for SQLite. Pass `--strict` to fail on warnings. |

Down migrations (`*.down.sql`, `-- +goose Down`, `-- migrate:down`) are skipped automatically.
Suppress a specific rule on a verified statement with an inline comment:

```sql
-- rollsafe:ignore RS001 -- old pods already drained
ALTER TABLE users DROP COLUMN legacy_token;
```

## Reference scanning

Column matching requires file-level table affinity so common names (`id`, `status`, `name`) do not
produce false positives in unrelated files.

- Raw SQL queries across Go, TypeScript/JS, C#, PHP, Python, Java, Ruby, Rust, and `.sql` (including table aliases such as `FROM users u ... u.phone`)
- Go: `db:"..."`, `gorm:"column:..."`, `bun:"..."`, `sql:"..."` struct tags
- TypeScript/JS: Prisma (`schema.prisma`, `@@map`, `@map`), Drizzle (`pgTable`, `mysqlTable`), TypeORM
- C#: EF Core `[Table]`, `[Column]`, `HasColumnName`, `DbSet<T>`, entity properties
- PHP: Laravel `$table`, `$fillable`, `$casts`, query builder calls
- Python: SQLAlchemy (`__tablename__`, `Column`, `mapped_column`), Django models

## Output formats

`--format` accepts `text` (default), `json`, `sarif` (SARIF 2.1.0 for GitHub Code Scanning), and
`markdown` (collapsible PR comment table). Exit codes: `0` pass, `1` errors found, `2` usage or
runtime error.

## GitHub Actions

```yaml
name: Migration Safety
on: [pull_request]

jobs:
  rollsafe:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: phuchautea/rollsafe@v0.1.0
        with:
          migrations: migrations
```

## Develop

```sh
go vet ./...
go test -race ./...
CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/rollsafe ./cmd/rollsafe
```

## Layout

| Path | What |
| --- | --- |
| `cmd/rollsafe` | CLI entrypoint (`check`, `init`, `version`) and git E2E tests |
| `internal/ddl` | Pure-Go SQL tokenizer and DDL parser (PostgreSQL, MySQL, T-SQL, SQLite) |
| `internal/gitref` | Git diff and `cat-file --batch` snapshot reader |
| `internal/scanner` | Concurrent table-aware code and ORM reference scanner |
| `internal/engine` | Dual-snapshot rule evaluator (`RS001`..`RS006`) |
| `internal/report` | `text`, `json`, `sarif`, and `markdown` renderers |
| `internal/config` | `.rollsafe.yml` loader |

## License

[MIT](LICENSE)
