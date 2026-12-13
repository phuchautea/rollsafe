package config

import "testing"

func TestParseYAML(t *testing.T) {
	cfg := ParseYAML(DefaultYAML)
	if cfg.Base != "origin/main" {
		t.Errorf("base = %q, want origin/main", cfg.Base)
	}
	if cfg.Dialect != "auto" {
		t.Errorf("dialect = %q, want auto", cfg.Dialect)
	}
	if len(cfg.Migrations) != 1 || cfg.Migrations[0] != "migrations" {
		t.Errorf("migrations = %v, want [migrations]", cfg.Migrations)
	}
	if len(cfg.Ignore) != 2 || cfg.Ignore[0] != "docs" || cfg.Ignore[1] != "scripts" {
		t.Errorf("ignore = %v, want [docs scripts]", cfg.Ignore)
	}
	if cfg.Strict || cfg.IncludeTests {
		t.Errorf("expected strict=false include_tests=false")
	}

	custom := `
base: main
dialect: tsql # SQL Server
migrations: [db/migrations, sql/extra]
strict: true
disabled_rules: [rs006]
`
	c2 := ParseYAML(custom)
	if c2.Base != "main" || c2.Dialect != "tsql" || !c2.Strict {
		t.Errorf("unexpected custom config: %+v", c2)
	}
	if len(c2.Migrations) != 2 || c2.Migrations[1] != "sql/extra" {
		t.Errorf("unexpected migrations: %v", c2.Migrations)
	}
	if len(c2.DisabledRules) != 1 || c2.DisabledRules[0] != "RS006" {
		t.Errorf("unexpected disabled rules: %v", c2.DisabledRules)
	}
}
