package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/phuchautea/rollsafe/internal/config"
	"github.com/phuchautea/rollsafe/internal/ddl"
	"github.com/phuchautea/rollsafe/internal/engine"
	"github.com/phuchautea/rollsafe/internal/gitref"
	"github.com/phuchautea/rollsafe/internal/report"
	"github.com/phuchautea/rollsafe/internal/scanner"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "0.2.0"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "check":
		return runCheck(args[1:], stdout, stderr)
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "rollsafe %s\n", version)
		return 0
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "rollsafe: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `rollsafe: catch SQL migrations that break running code during zero-downtime rolling deploys.

Usage:
  rollsafe <command> [flags]

Commands:
  check    Analyze SQL migrations against production (base) and current (HEAD) code
  init     Create a starter .rollsafe.yml configuration file
  version  Print the rollsafe version
  help     Show this help message

Run "rollsafe check --help" for check flags.
`)
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("output", ".rollsafe.yml", "Path to write configuration file")
	force := fs.Bool("force", false, "Overwrite existing configuration file")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if !*force {
		if _, err := os.Stat(*outPath); err == nil {
			_, _ = fmt.Fprintf(stderr, "rollsafe: %s already exists (use --force to overwrite)\n", *outPath)
			return 2
		}
	}
	if err := os.WriteFile(*outPath, []byte(config.DefaultYAML), 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "rollsafe: failed writing %s: %v\n", *outPath, err)
		return 2
	}
	_, _ = fmt.Fprintf(stdout, "Created %s\n", *outPath)
	return 0
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		dirFlag      = fs.String("dir", ".", "Project or repository root directory")
		configFlag   = fs.String("config", ".rollsafe.yml", "Path to config file (relative to --dir if not absolute)")
		baseFlag     = fs.String("base", "", "Git ref representing code currently running in production (e.g. origin/main)")
		dialectFlag  = fs.String("dialect", "", "SQL dialect: auto | postgres | mysql | tsql | sqlite")
		formatFlag   = fs.String("format", "text", "Output format: text | json | sarif | markdown | gitlab")
		strictFlag   = fs.Bool("strict", false, "Treat warnings (e.g. RS006 lock hazards) as blocking errors")
		includeTests = fs.Bool("include-tests", false, "Also scan test files for schema references")
		noGit        = fs.Bool("no-git", false, "Scan all SQL files under --migrations against the current directory without git")
		migFlags     stringListFlag
		ignoreFlags  stringListFlag
		disableFlags stringListFlag
	)
	fs.Var(&migFlags, "migrations", "Migration directory or file (repeatable or comma-separated)")
	fs.Var(&ignoreFlags, "ignore", "Path or glob pattern to exclude from code scanning (repeatable)")
	fs.Var(&disableFlags, "disable", "Rule ID to disable, e.g. RS006 (repeatable)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	rootDir, err := filepath.Abs(*dirFlag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rollsafe: invalid --dir: %v\n", err)
		return 2
	}

	useGit := !*noGit
	repoRoot := rootDir
	if useGit {
		if gr, gErr := gitref.RepoRoot(rootDir); gErr == nil {
			repoRoot = gr
		} else {
			useGit = false
		}
	}

	cfgPath := *configFlag
	if !filepath.IsAbs(cfgPath) {
		cfgPath = filepath.Join(repoRoot, cfgPath)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rollsafe: failed loading config %s: %v\n", cfgPath, err)
		return 2
	}

	baseRef := cfg.Base
	if *baseFlag != "" {
		baseRef = *baseFlag
	}
	dialectStr := cfg.Dialect
	if *dialectFlag != "" {
		dialectStr = *dialectFlag
	}
	if dialectStr == "" {
		dialectStr = string(ddl.DialectAuto)
	}
	dialect := ddl.Dialect(strings.ToLower(dialectStr))

	migDirs := cfg.Migrations
	if len(migFlags) > 0 {
		migDirs = migFlags
	}
	if len(migDirs) == 0 {
		migDirs = autoDetectMigrationDirs(repoRoot)
	}
	if len(migDirs) == 0 {
		_, _ = fmt.Fprintf(stderr, "rollsafe: no migration directory found; pass --migrations <path> or create .rollsafe.yml\n")
		return 2
	}

	ignorePaths := append([]string{}, cfg.Ignore...)
	ignorePaths = append(ignorePaths, ignoreFlags...)

	disabledRules := make(map[string]bool)
	for _, r := range cfg.DisabledRules {
		disabledRules[strings.ToUpper(r)] = true
	}
	for _, r := range disableFlags {
		disabledRules[strings.ToUpper(r)] = true
	}

	strict := cfg.Strict || *strictFlag
	scanTests := cfg.IncludeTests || *includeTests

	var migFiles []string
	var baseFiles []gitref.SourceFile
	var headFiles []gitref.SourceFile
	var baseLabel string

	if useGit {
		if baseRef == "" {
			baseRef = gitref.DetectBaseRef(repoRoot)
		}
		if baseRef != "" {
			if err := gitref.VerifyRef(repoRoot, baseRef); err != nil {
				_, _ = fmt.Fprintf(stderr, "rollsafe: %v (pass --base <ref> or --no-git)\n", err)
				return 2
			}
			migFiles, err = gitref.ChangedMigrationFiles(repoRoot, baseRef, migDirs)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "rollsafe: %v\n", err)
				return 2
			}
			baseLabel = baseRef
		} else {
			migFiles, err = gitref.ListAllMigrationFiles(repoRoot, migDirs)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "rollsafe: %v\n", err)
				return 2
			}
		}
	} else {
		migFiles, err = gitref.ListAllMigrationFiles(repoRoot, migDirs)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "rollsafe: %v\n", err)
			return 2
		}
	}

	var changes []ddl.Change
	for _, relMig := range migFiles {
		absMig := filepath.Join(repoRoot, filepath.FromSlash(relMig))
		data, rErr := os.ReadFile(absMig)
		if rErr != nil {
			_, _ = fmt.Fprintf(stderr, "rollsafe: failed reading migration %s: %v\n", relMig, rErr)
			return 2
		}
		changes = append(changes, ddl.ParseFile(relMig, data, dialect)...)
	}

	// Skip loading full codebase snapshots when no DDL changes require cross-checking.
	if len(changes) > 0 {
		filter := scanner.FileFilter(scanner.Options{
			MigrationDirs: migDirs,
			IgnorePaths:   ignorePaths,
			IncludeTests:  scanTests,
		})
		wt := &gitref.WorktreeSnapshot{Root: repoRoot, DisplayName: "HEAD"}
		headFiles, err = wt.LoadFiles(filter)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "rollsafe: failed loading workspace files: %v\n", err)
			return 2
		}
		if useGit && baseRef != "" {
			gs := &gitref.GitSnapshot{RepoRoot: repoRoot, Ref: baseRef}
			baseFiles, err = gs.LoadFiles(filter)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "rollsafe: failed loading base snapshot %s: %v\n", baseRef, err)
				return 2
			}
		}
	}

	res := engine.Evaluate(changes, migFiles, baseFiles, headFiles, engine.Options{
		BaseLabel:     baseLabel,
		HeadLabel:     "HEAD",
		DisabledRules: disabledRules,
		Strict:        strict,
	})

	if err := report.Render(stdout, res, report.Format(*formatFlag), version); err != nil {
		_, _ = fmt.Fprintf(stderr, "rollsafe: %v\n", err)
		return 2
	}

	if res.Errors > 0 {
		return 1
	}
	return 0
}

func autoDetectMigrationDirs(root string) []string {
	candidates := []string{
		"migrations",
		"db/migrations",
		"sql/migrations",
		"prisma/migrations",
		"database/migrations",
	}
	var found []string
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(root, c)); err == nil && info.IsDir() {
			found = append(found, c)
		}
	}
	return found
}
