// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/alibaba/open-code-review/internal/gitcmd"
)

// PreparerConfig controls how a review checkout is assembled.
//
// SnapshotDir holds AACR-Bench repository archives named <owner>__<repo>.tar.gz.
// RepoCacheDir holds extracted snapshot repositories. WorkDir is the parent of
// the per-instance scratch repositories. Empty WorkDir/RepoCacheDir defaults to
// a temporary directory owned by the Preparer.
type PreparerConfig struct {
	SnapshotDir  string
	RepoCacheDir string
	WorkDir      string
	KeepWork     bool
}

// Preparer materializes an AACR PR into an isolated git checkout.
type Preparer struct {
	snapshotDir  string
	repoCacheDir string
	workDir      string
	hooksDir     string
	keepWork     bool
	runner       *gitcmd.Runner
	ownsWorkDir  bool

	mu sync.Mutex // serializes snapshot extraction into the cache
}

// PreparedRepo is a scratch repository checked out at the PR head.
type PreparedRepo struct {
	Dir      string
	Base     string
	Head     string
	remove   bool
	source   string
	worktree bool
	runner   *gitcmd.Runner
	closeMu  sync.Mutex
}

// Close removes the scratch repository unless KeepWork is set. It is safe to
// call more than once.
func (p *PreparedRepo) Close() error {
	if p == nil {
		return nil
	}
	p.closeMu.Lock()
	defer p.closeMu.Unlock()
	if !p.remove {
		return nil
	}
	p.remove = false
	if p.worktree && p.source != "" && p.runner != nil {
		out, err := p.runner.Run(context.Background(), p.source, "worktree", "remove", "--force", p.Dir)
		if err == nil {
			return nil
		}
		// A worktree that review dirtied can still be removed; if Git refuses,
		// delete the directory and prune the stale administrative entry.
		removeErr := os.RemoveAll(p.Dir)
		_, _ = p.runner.Run(context.Background(), p.source, "worktree", "prune")
		if removeErr != nil {
			return fmt.Errorf("remove worktree: %w (git: %v)", removeErr, gitError("git worktree remove", out, err))
		}
		return nil
	}
	return os.RemoveAll(p.Dir)
}

// NewPreparer validates the cache configuration and creates a scratch parent
// directory when WorkDir is empty.
func NewPreparer(cfg PreparerConfig) (*Preparer, error) {
	workDir := strings.TrimSpace(cfg.WorkDir)
	owns := false
	if workDir == "" {
		dir, err := os.MkdirTemp("", "ocr-eval-")
		if err != nil {
			return nil, fmt.Errorf("create eval work dir: %w", err)
		}
		workDir = dir
		owns = true
	}
	repoCache := strings.TrimSpace(cfg.RepoCacheDir)
	if repoCache == "" {
		repoCache = filepath.Join(workDir, "repos")
	}
	if err := os.MkdirAll(repoCache, 0o755); err != nil {
		return nil, fmt.Errorf("create repo cache: %w", err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, fmt.Errorf("create work dir: %w", err)
	}
	hooksDir := filepath.Join(workDir, ".empty-hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return nil, fmt.Errorf("create empty hooks dir: %w", err)
	}
	return &Preparer{
		snapshotDir:  strings.TrimSpace(cfg.SnapshotDir),
		repoCacheDir: repoCache,
		workDir:      workDir,
		hooksDir:     hooksDir,
		keepWork:     cfg.KeepWork,
		runner:       gitcmd.New(2),
		ownsWorkDir:  owns,
	}, nil
}

// WorkDir is the parent directory for per-instance checkouts.
func (p *Preparer) WorkDir() string {
	if p == nil {
		return ""
	}
	return p.workDir
}

// Close removes the Preparer-owned temporary work directory.
func (p *Preparer) Close() error {
	if p == nil || !p.ownsWorkDir {
		return nil
	}
	p.ownsWorkDir = false
	if p.keepWork {
		// KeepWork is an explicit request to leave the scratch tree available
		// for inspection, including a Preparer-created temp parent.
		return nil
	}
	return os.RemoveAll(p.workDir)
}

// Prepare extracts (or reuses) the repository snapshot, then assembles a
// scratch repository with git init/fetch/checkout so both the base and head
// commits, and therefore the PR merge base, are locally available.
func (p *Preparer) Prepare(ctx context.Context, inst Instance) (*PreparedRepo, error) {
	source, err := p.sourceRepo(inst)
	if err != nil {
		return nil, err
	}

	dir, err := os.MkdirTemp(p.workDir, "instance-")
	if err != nil {
		return nil, fmt.Errorf("create instance work dir: %w", err)
	}
	prepared := &PreparedRepo{Dir: dir, Base: inst.BaseCommit, Head: inst.HeadCommit, remove: !p.keepWork}
	cleanup := func() {
		if !p.keepWork {
			_ = os.RemoveAll(dir)
		}
	}

	if err := p.prepareByFetch(ctx, source, dir, inst); err != nil {
		if ctx.Err() != nil {
			cleanup()
			return nil, ctx.Err()
		}
		// AACR snapshots intentionally retain only the objects needed for
		// merge-base/diff/checkout. Fetching them makes upload-pack walk the
		// full history and fail on pruned trees, so fall back to a worktree of
		// the snapshot repository. Normal full repositories still take the
		// init/fetch/checkout path above.
		_ = os.RemoveAll(dir)
		if worktreeErr := p.prepareByWorktree(ctx, source, dir, inst); worktreeErr != nil {
			cleanup()
			return nil, fmt.Errorf("prepare %s: fetch path: %v; worktree path: %w", inst.ID, err, worktreeErr)
		}
		prepared.worktree = true
		prepared.source = source
		prepared.runner = p.runner
	}
	return prepared, nil
}

func (p *Preparer) prepareByFetch(ctx context.Context, source, dir string, inst Instance) error {
	if out, err := p.runGit(ctx, dir, "init", "--quiet"); err != nil {
		return gitError("git init", out, err)
	}
	if out, err := p.runGit(ctx, dir, "fetch", "--quiet", "--no-tags", source, inst.BaseCommit, inst.HeadCommit); err != nil {
		return gitError(fmt.Sprintf("git fetch %s", inst.Repo), out, err)
	}
	if err := p.verifyCommits(ctx, dir, inst); err != nil {
		return err
	}
	if out, err := p.runGit(ctx, dir, "checkout", "--quiet", "--force", "--detach", inst.HeadCommit); err != nil {
		return gitError("git checkout "+shortCommit(inst.HeadCommit), out, err)
	}
	return nil
}

func (p *Preparer) prepareByWorktree(ctx context.Context, source, dir string, inst Instance) error {
	if out, err := p.runGit(ctx, source, "worktree", "add", "--quiet", "--detach", dir, inst.HeadCommit); err != nil {
		// A failing post-checkout hook can leave a registered worktree behind
		// even though add returned non-zero.
		_ = os.RemoveAll(dir)
		_, _ = p.runGit(ctx, source, "worktree", "prune")
		return gitError("git worktree add "+shortCommit(inst.HeadCommit), out, err)
	}
	if err := p.verifyCommits(ctx, dir, inst); err != nil {
		_ = os.RemoveAll(dir)
		_, _ = p.runGit(ctx, source, "worktree", "prune")
		return err
	}
	return nil
}

func (p *Preparer) verifyCommits(ctx context.Context, dir string, inst Instance) error {
	for _, commit := range []string{inst.BaseCommit, inst.HeadCommit} {
		if out, err := p.runGit(ctx, dir, "cat-file", "-e", commit+"^{commit}"); err != nil {
			return gitError(fmt.Sprintf("verify commit %s", shortCommit(commit)), out, err)
		}
	}
	return nil
}

// runGit disables repository hooks for eval-owned checkouts. Snapshots can
// carry LFS post-checkout hooks, and a missing git-lfs must not fail a review
// that only needs source files. The hook directory is an empty scratch dir, so
// the source repository's configuration is untouched.
func (p *Preparer) runGit(ctx context.Context, dir string, args ...string) (string, error) {
	full := make([]string, 0, len(args)+2)
	full = append(full, "-c", "core.hooksPath="+p.hooksDir)
	full = append(full, args...)
	return p.runner.Run(ctx, dir, full...)
}

func (p *Preparer) sourceRepo(inst Instance) (string, error) {
	cacheDir := filepath.Join(p.repoCacheDir, strings.ReplaceAll(inst.Repo, "/", "__"))
	if isGitRepository(cacheDir) {
		return cacheDir, nil
	}
	if p.snapshotDir == "" {
		return "", fmt.Errorf("repository %s is not cached at %s and --snapshot-dir is empty", inst.Repo, cacheDir)
	}

	snapshot := filepath.Join(p.snapshotDir, inst.SnapshotName)
	if _, err := os.Stat(snapshot); err != nil {
		return "", fmt.Errorf("repository snapshot %s: %w", snapshot, err)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if isGitRepository(cacheDir) {
		return cacheDir, nil
	}
	if err := os.MkdirAll(p.repoCacheDir, 0o755); err != nil {
		return "", fmt.Errorf("create repo cache: %w", err)
	}
	tmp, err := os.MkdirTemp(p.repoCacheDir, ".extract-")
	if err != nil {
		return "", fmt.Errorf("create extraction dir: %w", err)
	}
	defer os.RemoveAll(tmp)
	if err := extractTarGz(snapshot, tmp); err != nil {
		return "", fmt.Errorf("extract %s: %w", filepath.Base(snapshot), err)
	}
	root, err := findGitRoot(tmp)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Base(snapshot), err)
	}
	if err := os.Rename(root, cacheDir); err != nil {
		// Another process may have populated the cache while we extracted.
		if isGitRepository(cacheDir) {
			return cacheDir, nil
		}
		return "", fmt.Errorf("install repository cache %s: %w", cacheDir, err)
	}
	return cacheDir, nil
}

func isGitRepository(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

func findGitRoot(root string) (string, error) {
	if isGitRepository(root) {
		return root, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(root, entry.Name())
		if isGitRepository(candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("archive does not contain a git repository (no .git directory found)")
}

func extractTarGz(archivePath, dest string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(header.Name))
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe archive path %q", header.Name)
		}
		target := filepath.Join(dest, name)
		if target != dest && !strings.HasPrefix(target, dest+string(filepath.Separator)) {
			return fmt.Errorf("unsafe archive path %q", header.Name)
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, fileMode(header.Mode, 0o755)); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fileMode(header.Mode, 0o644))
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		default:
			// Links and device nodes are not needed for git object access; the
			// checkout step recreates the tracked working tree from Git metadata.
		}
	}
}

func fileMode(mode int64, fallback os.FileMode) os.FileMode {
	perm := os.FileMode(mode) & os.ModePerm
	if perm == 0 {
		return fallback
	}
	return perm
}

func gitError(action, output string, err error) error {
	output = strings.TrimSpace(output)
	if output == "" {
		return fmt.Errorf("%s: %w", action, err)
	}
	return fmt.Errorf("%s: %w: %s", action, err, output)
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
