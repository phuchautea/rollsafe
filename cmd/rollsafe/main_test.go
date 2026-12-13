package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/phuchautea/rollsafe/internal/engine"
)

func TestCLI_EndToEndGitRollingDeploy(t *testing.T) {
	repo := t.TempDir()

	gitMust := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Initialize main branch representing code currently running in production.
	gitMust("init", "-b", "main")
	writeFile("migrations/0001_init.sql", `CREATE TABLE users (
  id BIGSERIAL PRIMARY KEY,
  email TEXT NOT NULL,
  phone TEXT
);
`)
	writeFile("internal/user/repo.go", `package user

type User struct {
	ID    int64  `+"`db:\"id\"`"+`
	Email string `+"`db:\"email\"`"+`
	Phone string `+"`db:\"phone\"`"+`
}

func GetUser() string {
	return "SELECT id, email, phone FROM users WHERE id = $1"
}
`)
	gitMust("add", ".")
	gitMust("commit", "-m", "initial production release")

	// 2. Create a PR branch that removes Phone from code AND drops users.phone in the same PR.
	gitMust("checkout", "-b", "feat/drop-phone")
	writeFile("internal/user/repo.go", `package user

type User struct {
	ID    int64  `+"`db:\"id\"`"+`
	Email string `+"`db:\"email\"`"+`
}

func GetUser() string {
	return "SELECT id, email FROM users WHERE id = $1"
}
`)
	writeFile("migrations/0002_drop_phone.sql", `ALTER TABLE users DROP COLUMN phone;`)

	// Must detect untracked migration files before git add/commit.
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--dir", repo, "--base", "main", "--format", "json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var res engine.Result
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, stdout.String())
	}
	if res.Errors != 1 || len(res.Findings) != 1 {
		t.Fatalf("expected 1 error finding, got %+v", res)
	}
	f := res.Findings[0]
	if f.RuleID != "RS001" || f.Impact != engine.ImpactRollingBreak || len(f.BaseRefs) == 0 || len(f.HeadRefs) != 0 {
		t.Fatalf("unexpected finding: %+v", f)
	}

	for _, fmtName := range []string{"text", "sarif", "markdown", "gitlab"} {
		stdout.Reset()
		stderr.Reset()
		c := run([]string{"check", "--dir", repo, "--base", "main", "--format", fmtName}, &stdout, &stderr)
		if c != 1 || !strings.Contains(stdout.String(), "RS001") {
			t.Errorf("format %s: code=%d stdout=%s stderr=%s", fmtName, c, stdout.String(), stderr.String())
		}
	}

	// 3. Simulate Expand-Contract properly: merge code removal to main first, then drop column in PR 2.
	gitMust("checkout", "main")
	writeFile("internal/user/repo.go", `package user

type User struct {
	ID    int64  `+"`db:\"id\"`"+`
	Email string `+"`db:\"email\"`"+`
}

func GetUser() string {
	return "SELECT id, email FROM users WHERE id = $1"
}
`)
	gitMust("add", ".")
	gitMust("commit", "-m", "PR 1: stop reading users.phone")

	gitMust("checkout", "-b", "feat/contract-drop-phone")
	writeFile("migrations/0002_drop_phone.sql", `ALTER TABLE users DROP COLUMN phone;`)

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"check", "--dir", repo, "--base", "main"}, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "PASS") {
		t.Fatalf("expected exit 0 PASS for safe contract PR, got code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}
