# rollsafe

<p align="center">
  <img src="assets/rollsafe-hero.png" alt="rollsafe" width="100%" />
</p>

Single-binary Go CLI and code-aware SQL migration safety checker for zero-downtime rolling deploys.

Cross-check breaking DDL changes in a pull request against both production code (`--base origin/main`, read directly from git objects without touching the working tree) and current code (`HEAD`) across PostgreSQL, MySQL, SQL Server (T-SQL), and SQLite.

## Features

- **Zero-dependency static binary** - pure Go (`CGO_ENABLED=0`), no runtime dependencies, runs in milliseconds across large repositories.
- **Dual-snapshot git analysis** - reads production code via `git cat-file --batch` alongside `HEAD` to distinguish `ROLLING_BREAK` from `BROKEN_HEAD`.
- **Table-aware code & ORM scanning** - matches raw SQL (with table aliases) plus Go (`db`/`gorm`/`bun`), Prisma, Drizzle, TypeORM, EF Core, Laravel Eloquent, SQLAlchemy, and Django without false positives on common column names.
- **Multi-dialect DDL parser** - handles PostgreSQL, MySQL (`CHANGE`/`MODIFY`/`ALGORITHM=COPY`), T-SQL (`sp_rename`, `ONLINE = ON`), and SQLite (automatically filtering transient table rebuilds).
- **CI-ready outputs** - renders terminal `text`, `json`, `sarif` (SARIF 2.1.0 for GitHub Code Scanning), and `markdown` PR reports with Expand-Contract remediation steps.

## Quick Start

```bash
go install github.com/phuchautea/rollsafe/cmd/rollsafe@latest

rollsafe init
rollsafe check --base origin/main --migrations ./migrations
rollsafe check --base origin/main --format sarif
rollsafe check --no-git --migrations ./migrations
```

## Rules

| Rule | Severity | Trigger |
| --- | --- | --- |
| `RS001` | error | `DROP COLUMN` still referenced by `base` or `HEAD` |
| `RS002` | error | `RENAME COLUMN` / `CHANGE` / `sp_rename` with references to the old name |
| `RS003` | error | `DROP TABLE` / `RENAME TABLE` still referenced by code |
| `RS004` | error / warning | `ADD COLUMN ... NOT NULL` without `DEFAULT` omitted by existing writers |
| `RS005` | warning | `SET NOT NULL` / `ALTER COLUMN TYPE` / `MODIFY` on referenced columns |
| `RS006` | warning | `CREATE INDEX` without `CONCURRENTLY` (PG) / `ONLINE = ON` (T-SQL), or `ALGORITHM=COPY` |

Down migrations (`*.down.sql`, `-- +goose Down`, `-- migrate:down`) are skipped automatically. Suppress a verified line inline with `-- rollsafe:ignore RS001`.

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

## Development

```bash
go vet ./...
go test -race ./...
CGO_ENABLED=0 go build -o bin/rollsafe ./cmd/rollsafe
```

## License

[MIT](LICENSE)
