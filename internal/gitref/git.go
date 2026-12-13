package gitref

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const maxFileSizeBytes = 1 << 20 // 1 MiB

// SourceFile represents a single source file loaded from a snapshot.
type SourceFile struct {
	Path    string // slash-separated path relative to repo root
	Content []byte
}

// Snapshot provides read-only access to source files at a specific revision or working tree.
type Snapshot interface {
	Label() string
	LoadFiles(filter func(relPath string) bool) ([]SourceFile, error)
}

// RepoRoot resolves the git repository top-level directory containing dir.
func RepoRoot(dir string) (string, error) {
	out, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// DetectBaseRef returns the best default base ref (origin/main, origin/master, main, master, HEAD~1).
func DetectBaseRef(repoRoot string) string {
	candidates := []string{"origin/main", "origin/master", "main", "master", "HEAD~1"}
	for _, ref := range candidates {
		if _, err := runGit(repoRoot, "rev-parse", "--verify", "--quiet", ref); err == nil {
			return ref
		}
	}
	return ""
}

// VerifyRef confirms that ref exists in the git repository.
func VerifyRef(repoRoot, ref string) error {
	_, err := runGit(repoRoot, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return fmt.Errorf("git ref %q not found", ref)
	}
	return nil
}

// ChangedMigrationFiles returns slash-separated relative paths of added or modified .sql files
// under migrationDirs comparing baseRef against the current working tree (including untracked files).
func ChangedMigrationFiles(repoRoot, baseRef string, migrationDirs []string) ([]string, error) {
	seen := make(map[string]bool)

	// 1. Diff baseRef against working tree (covers committed branch changes + staged + unstaged).
	diffArgs := []string{"diff", "--name-only", "--diff-filter=AMR", baseRef, "--"}
	diffArgs = append(diffArgs, migrationDirs...)
	out, err := runGit(repoRoot, diffArgs...)
	if err != nil {
		return nil, fmt.Errorf("git diff %s: %w", baseRef, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = filepath.ToSlash(strings.TrimSpace(line))
		if line != "" && strings.HasSuffix(strings.ToLower(line), ".sql") {
			seen[line] = true
		}
	}

	// 2. Include untracked .sql migration files created locally before git add.
	untrackedArgs := []string{"ls-files", "--others", "--exclude-standard", "--"}
	untrackedArgs = append(untrackedArgs, migrationDirs...)
	if uOut, uErr := runGit(repoRoot, untrackedArgs...); uErr == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(uOut)), "\n") {
			line = filepath.ToSlash(strings.TrimSpace(line))
			if line != "" && strings.HasSuffix(strings.ToLower(line), ".sql") {
				seen[line] = true
			}
		}
	}

	files := make([]string, 0, len(seen))
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	return files, nil
}

// ListAllMigrationFiles walks migrationDirs on disk and returns all .sql files relative to root.
func ListAllMigrationFiles(root string, migrationDirs []string) ([]string, error) {
	seen := make(map[string]bool)
	for _, dir := range migrationDirs {
		abs := dir
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(root, dir)
		}
		info, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			if strings.HasSuffix(strings.ToLower(abs), ".sql") {
				rel, rErr := filepath.Rel(root, abs)
				if rErr == nil {
					seen[filepath.ToSlash(rel)] = true
				}
			}
			continue
		}
		err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".sql") {
				rel, rErr := filepath.Rel(root, p)
				if rErr == nil {
					seen[filepath.ToSlash(rel)] = true
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	files := make([]string, 0, len(seen))
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	return files, nil
}

// GitSnapshot reads files directly from a git revision via `git ls-tree` and `git cat-file --batch`
// without modifying the working tree.
type GitSnapshot struct {
	RepoRoot string
	Ref      string
}

func (g *GitSnapshot) Label() string {
	return g.Ref
}

func (g *GitSnapshot) LoadFiles(filter func(relPath string) bool) ([]SourceFile, error) {
	out, err := runGit(g.RepoRoot, "ls-tree", "-r", "-z", "--name-only", g.Ref)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", g.Ref, err)
	}

	rawPaths := bytes.Split(out, []byte{0})
	var wanted []string
	for _, rp := range rawPaths {
		if len(rp) == 0 {
			continue
		}
		p := filepath.ToSlash(string(rp))
		if filter != nil && !filter(p) {
			continue
		}
		wanted = append(wanted, p)
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	sort.Strings(wanted)

	return g.batchRead(wanted)
}

func (g *GitSnapshot) batchRead(paths []string) ([]SourceFile, error) {
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = g.RepoRoot

	var inBuf bytes.Buffer
	for _, p := range paths {
		inBuf.WriteString(g.Ref)
		inBuf.WriteByte(':')
		inBuf.WriteString(p)
		inBuf.WriteByte('\n')
	}
	cmd.Stdin = &inBuf

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	br := bufio.NewReaderSize(stdout, 64*1024)
	results := make([]SourceFile, 0, len(paths))

	for _, p := range paths {
		header, err := br.ReadString('\n')
		if err != nil {
			_ = cmd.Wait()
			return nil, fmt.Errorf("reading git cat-file header for %s: %w", p, err)
		}
		header = strings.TrimRight(header, "\r\n")
		if strings.HasSuffix(header, " missing") {
			continue
		}
		fields := strings.Fields(header)
		if len(fields) < 3 {
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 {
			continue
		}
		if size > maxFileSizeBytes {
			// Discard oversized blob + trailing newline.
			if _, err := io.CopyN(io.Discard, br, int64(size)+1); err != nil {
				_ = cmd.Wait()
				return nil, err
			}
			continue
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(br, data); err != nil {
			_ = cmd.Wait()
			return nil, err
		}
		// Consume trailing LF written by git cat-file --batch.
		if _, err := br.ReadByte(); err != nil && !errors.Is(err, io.EOF) {
			_ = cmd.Wait()
			return nil, err
		}
		if isBinary(data) {
			continue
		}
		results = append(results, SourceFile{Path: p, Content: data})
	}

	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git cat-file --batch failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return results, nil
}

// WorktreeSnapshot reads files from the current workspace directory on disk.
type WorktreeSnapshot struct {
	Root        string
	DisplayName string
}

func (w *WorktreeSnapshot) Label() string {
	if w.DisplayName != "" {
		return w.DisplayName
	}
	return "HEAD"
}

func (w *WorktreeSnapshot) LoadFiles(filter func(relPath string) bool) ([]SourceFile, error) {
	var files []SourceFile
	err := filepath.WalkDir(w.Root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if shouldSkipDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(w.Root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if filter != nil && !filter(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxFileSizeBytes || !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || isBinary(data) {
			return nil
		}
		files = append(files, SourceFile{Path: rel, Content: data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func shouldSkipDir(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "dist", "build", "bin", "obj", "target", ".next", ".nuxt", ".venv", "__pycache__", ".idea", ".vscode":
		return true
	}
	return false
}

func isBinary(data []byte) bool {
	limit := len(data)
	if limit > 8000 {
		limit = 8000
	}
	return bytes.IndexByte(data[:limit], 0) >= 0
}

func runGit(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}
