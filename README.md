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
- **CI-ready outputs** - renders terminal `text`, `json`, `sarif` (GitHub Code Scanning), `gitlab` (GitLab Code Quality MR annotations), and `markdown` reports with Expand-Contract steps.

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
      - uses: phuchautea/rollsafe@v0.2.0
        with:
          migrations: migrations
```

## GitLab CI

```yaml
rollsafe:
  stage: test
  image: golang:1.24-alpine
  variables:
    GIT_DEPTH: 0
  rules:
    - if: '$CI_PIPELINE_SOURCE == "merge_request_event"'
      changes:
        - "migrations/**/*.sql"
  before_script:
    - apk add --no-cache git
    - go install github.com/phuchautea/rollsafe/cmd/rollsafe@latest
  script:
    - git fetch origin "$CI_MERGE_REQUEST_TARGET_BRANCH_NAME"
    - rollsafe check --base "origin/$CI_MERGE_REQUEST_TARGET_BRANCH_NAME" --migrations ./migrations --format gitlab > gl-code-quality-report.json || true
    - rollsafe check --base "origin/$CI_MERGE_REQUEST_TARGET_BRANCH_NAME" --migrations ./migrations
  artifacts:
    when: always
    reports:
      codequality: gl-code-quality-report.json
```

See [templates/gitlab-ci.yml](templates/gitlab-ci.yml) and [Dockerfile](Dockerfile) for a reusable template and a minimal container image.

## Development

```bash
go vet ./...
go test -race ./...
CGO_ENABLED=0 go build -o bin/rollsafe ./cmd/rollsafe
```

## License

[MIT](LICENSE)
