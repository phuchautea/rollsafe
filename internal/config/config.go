package config

import (
	"errors"
	"os"
	"strings"
)

// Config holds rollsafe project settings loaded from .rollsafe.yml.
type Config struct {
	Base          string
	Dialect       string
	Migrations    []string
	Ignore        []string
	DisabledRules []string
	Strict        bool
	IncludeTests  bool
}

// DefaultYAML is written by `rollsafe init`.
const DefaultYAML = `# rollsafe configuration (https://github.com/phuchautea/rollsafe)
# Compare PR migrations against production code on this git ref:
base: origin/main

# Target SQL dialect: auto | postgres | mysql | tsql
dialect: auto

# Directories containing SQL migration files:
migrations:
  - migrations

# Paths or globs excluded from application code scanning:
ignore:
  - docs
  - scripts

# Fail on lock warnings (RS006) as well as errors:
strict: false

# Include test files when scanning for schema references:
include_tests: false

# Optionally disable specific rules (e.g. RS006):
disabled_rules: []
`

// Load parses a simple YAML configuration file if it exists.
// Missing files return an empty Config and nil error.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, err
	}
	return ParseYAML(string(data)), nil
}

// ParseYAML parses the flat key-value and string-list YAML subset used by .rollsafe.yml.
func ParseYAML(src string) Config {
	var cfg Config
	var currentList string

	for _, rawLine := range strings.Split(src, "\n") {
		line := stripInlineComment(rawLine)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		if strings.HasPrefix(trimmed, "- ") && currentList != "" {
			val := unquote(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			if val != "" {
				appendList(&cfg, currentList, val)
			}
			continue
		}

		colon := strings.IndexByte(trimmed, ':')
		if colon < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(trimmed[:colon]))
		val := strings.TrimSpace(trimmed[colon+1:])
		currentList = ""

		switch key {
		case "base":
			cfg.Base = unquote(val)
		case "dialect":
			cfg.Dialect = unquote(val)
		case "strict":
			cfg.Strict = strings.EqualFold(val, "true")
		case "include_tests":
			cfg.IncludeTests = strings.EqualFold(val, "true")
		case "migrations", "ignore", "disabled_rules":
			if val == "" {
				currentList = key
			} else if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
				inner := strings.TrimSpace(val[1 : len(val)-1])
				if inner != "" {
					for _, part := range strings.Split(inner, ",") {
						item := unquote(strings.TrimSpace(part))
						if item != "" {
							appendList(&cfg, key, item)
						}
					}
				}
			} else {
				appendList(&cfg, key, unquote(val))
			}
		}
	}
	return cfg
}

func appendList(cfg *Config, key, val string) {
	switch key {
	case "migrations":
		cfg.Migrations = append(cfg.Migrations, val)
	case "ignore":
		cfg.Ignore = append(cfg.Ignore, val)
	case "disabled_rules":
		cfg.DisabledRules = append(cfg.DisabledRules, strings.ToUpper(val))
	}
}

func stripInlineComment(s string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return s[:i]
			}
		}
	}
	return s
}

func unquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}
