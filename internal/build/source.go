package build

import (
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2" //nolint:revive,staticcheck // dot-import is the Ginkgo idiom.

	"github.com/oteldb/e2e/internal/shell"
)

// Source resolves the source tree to build a sibling repo from.
//
// With ref empty it returns dir unchanged — the local working tree, which is the fast local loop
// this suite is built around. With ref set it clones repoURL into a cache directory and checks that
// ref out detached, so the suite can run against an unmerged branch (or a pinned commit) without
// touching, or even needing, the developer's own checkout. The cache is reused across runs, so the
// second run costs a fetch.
//
// The clone is blobless (--filter=blob:none): the whole history's trees are cheap and the build only
// ever materializes one commit's blobs.
func Source(name, dir, repoURL, ref, cacheDir string) (string, error) {
	if ref == "" {
		return dir, nil
	}
	if repoURL == "" {
		return "", fmt.Errorf("%s: a ref (%q) was requested but no repository URL is configured", name, ref)
	}

	target := filepath.Join(cacheDir, name)
	if _, err := os.Stat(filepath.Join(target, ".git")); err != nil {
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			return "", fmt.Errorf("create source cache %s: %w", cacheDir, err)
		}
		By(fmt.Sprintf("cloning %s into %s", repoURL, target))
		clone := shell.Command("git", "clone", "--quiet", "--filter=blob:none", repoURL, target)
		if _, err := shell.Run(clone); err != nil {
			return "", fmt.Errorf("clone %s: %w", repoURL, err)
		}
	}

	By(fmt.Sprintf("checking out %s@%s", name, ref))
	// Fetching the ref by name covers a branch, a tag and a full SHA alike, and FETCH_HEAD then
	// resolves it without assuming a local branch exists or is current.
	if _, err := shell.Run(shell.InDir(target, "git", "fetch", "--quiet", "origin", ref)); err != nil {
		return "", fmt.Errorf("fetch %s %s: %w", repoURL, ref, err)
	}
	if _, err := shell.Run(shell.InDir(target, "git", "checkout", "--quiet", "--detach", "FETCH_HEAD")); err != nil {
		return "", fmt.Errorf("checkout %s %s: %w", repoURL, ref, err)
	}
	return target, nil
}
