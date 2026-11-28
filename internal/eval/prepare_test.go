// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	base := []string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func makeFixtureRepo(t *testing.T) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	gitOutput(t, dir, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, dir, "add", "a.txt")
	gitOutput(t, dir, "commit", "--quiet", "-m", "base")
	base = gitOutput(t, dir, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, dir, "add", "b.txt")
	gitOutput(t, dir, "commit", "--quiet", "-m", "head")
	head = gitOutput(t, dir, "rev-parse", "HEAD")
	return dir, base, head
}

func tarGzDir(t *testing.T, src, dest string) {
	t.Helper()
	file, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	walkErr := filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(filepath.Join("repo", rel))
		if info.IsDir() {
			header.Name += "/"
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(tw, in)
		return err
	})
	if walkErr != nil {
		t.Fatal(walkErr)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func fixtureInstance(repo, base, head string) Instance {
	short := head
	if len(short) > 7 {
		short = short[:7]
	}
	return Instance{
		ID:           "acme__app-pr1@" + short,
		Repo:         repo,
		BaseCommit:   base,
		HeadCommit:   head,
		SnapshotName: SnapshotName(repo),
	}
}

func TestPrepareFromSnapshot(t *testing.T) {
	source, base, head := makeFixtureRepo(t)
	root := t.TempDir()
	snapshotDir := filepath.Join(root, "snapshots")
	if err := os.MkdirAll(snapshotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tarGzDir(t, source, filepath.Join(snapshotDir, "acme__app.tar.gz"))

	preparer, err := NewPreparer(PreparerConfig{
		SnapshotDir:  snapshotDir,
		RepoCacheDir: filepath.Join(root, "cache"),
		WorkDir:      filepath.Join(root, "work"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer preparer.Close()

	prepared, err := preparer.Prepare(context.Background(), fixtureInstance("acme/app", base, head))
	if err != nil {
		t.Fatal(err)
	}
	dir := prepared.Dir
	if got := gitOutput(t, dir, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD = %s, want %s", got, head)
	}
	gitOutput(t, dir, "cat-file", "-e", base+"^{commit}")
	if data, err := os.ReadFile(filepath.Join(dir, "b.txt")); err != nil || string(data) != "head\n" {
		t.Fatalf("working tree not checked out at head: %q, %v", data, err)
	}
	if err := prepared.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("scratch repo still exists after Close: %v", err)
	}
}

func TestPrepareReusesExtractedCacheWithoutSnapshot(t *testing.T) {
	source, base, head := makeFixtureRepo(t)
	root := t.TempDir()
	snapshotDir := filepath.Join(root, "snapshots")
	if err := os.MkdirAll(snapshotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(snapshotDir, "acme__app.tar.gz")
	tarGzDir(t, source, snapshot)

	preparer, err := NewPreparer(PreparerConfig{
		SnapshotDir:  snapshotDir,
		RepoCacheDir: filepath.Join(root, "cache"),
		WorkDir:      filepath.Join(root, "work"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer preparer.Close()

	first, err := preparer.Prepare(context.Background(), fixtureInstance("acme/app", base, head))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	second, err := preparer.Prepare(context.Background(), fixtureInstance("acme/app", base, head))
	if err != nil {
		t.Fatalf("cache reuse failed: %v", err)
	}
	defer second.Close()
	if got := gitOutput(t, second.Dir, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD = %s, want %s", got, head)
	}
}

func TestPrepareFallsBackToWorktreeForPartialSnapshot(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "cache", "acme__app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(repo, "old.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", "old.txt")
	gitOutput(t, repo, "commit", "--quiet", "-m", "old")
	old := gitOutput(t, repo, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", "a.txt")
	gitOutput(t, repo, "commit", "--quiet", "-m", "base")
	base := gitOutput(t, repo, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", "b.txt")
	gitOutput(t, repo, "commit", "--quiet", "-m", "head")
	head := gitOutput(t, repo, "rev-parse", "HEAD")

	// Remove a tree that only the root commit needs. The AACR snapshots prune
	// exactly this kind of historical object; fetch walks it, worktree checkout
	// of head does not.
	oldTree := gitOutput(t, repo, "rev-parse", old+"^{tree}")
	object := filepath.Join(repo, ".git", "objects", oldTree[:2], oldTree[2:])
	if err := os.Remove(object); err != nil {
		t.Fatal(err)
	}

	preparer, err := NewPreparer(PreparerConfig{
		RepoCacheDir: filepath.Join(root, "cache"),
		WorkDir:      filepath.Join(root, "work"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer preparer.Close()

	prepared, err := preparer.Prepare(context.Background(), fixtureInstance("acme/app", base, head))
	if err != nil {
		t.Fatal(err)
	}
	if !prepared.worktree {
		t.Fatal("expected the worktree fallback")
	}
	if got := gitOutput(t, prepared.Dir, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD = %s, want %s", got, head)
	}
	if got := gitOutput(t, prepared.Dir, "diff", "--name-only", base, head); got != "b.txt" {
		t.Fatalf("diff = %q, want b.txt", got)
	}
	if err := prepared.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(prepared.Dir); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
	if listed := gitOutput(t, repo, "worktree", "list", "--porcelain"); strings.Contains(listed, prepared.Dir) {
		t.Fatalf("worktree still registered:\n%s", listed)
	}
}

func TestPrepareMissingSnapshotNamesPath(t *testing.T) {
	preparer, err := NewPreparer(PreparerConfig{
		SnapshotDir:  t.TempDir(),
		RepoCacheDir: filepath.Join(t.TempDir(), "cache"),
		WorkDir:      t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer preparer.Close()

	_, err = preparer.Prepare(context.Background(), fixtureInstance("acme/app", "base", "head"))
	if err == nil || !strings.Contains(err.Error(), "acme__app.tar.gz") {
		t.Fatalf("error = %v, want snapshot path", err)
	}
}

func TestExtractTarGzRejectsTraversal(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "evil.tar.gz")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "../evil", Mode: 0o644, Size: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	if err := extractTarGz(archive, dest); err == nil || !strings.Contains(err.Error(), "unsafe archive path") {
		t.Fatalf("error = %v, want unsafe archive path", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "evil")); !os.IsNotExist(err) {
		t.Fatalf("traversal target was created: %v", err)
	}
}

func TestKeepWorkKeepsOwnedWorkDir(t *testing.T) {
	preparer, err := NewPreparer(PreparerConfig{KeepWork: true})
	if err != nil {
		t.Fatal(err)
	}
	workDir := preparer.workDir
	defer os.RemoveAll(workDir)
	if err := preparer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(workDir); err != nil {
		t.Fatalf("KeepWork work dir was removed: %v", err)
	}
}

func TestFindGitRootNested(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "repo", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := findGitRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(root, "repo") {
		t.Fatalf("findGitRoot = %q", got)
	}
}
