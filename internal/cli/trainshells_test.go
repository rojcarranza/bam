package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/stretchr/testify/require"
)

// meanwhileClock runs meanwhile the first time bam waits, which a set run does
// between looks at its builds, with its locks held.
type meanwhileClock struct {
	app.Clock
	meanwhile func()
}

func (c *meanwhileClock) After(d time.Duration) <-chan time.Time {
	if f := c.meanwhile; f != nil {
		c.meanwhile = nil
		f()
	}
	return c.Clock.After(d)
}

// Intent (BAM-37's goal): a train run from Git Bash and the same repository's
// train run from WSL never both trigger builds, and the second says why. The
// two share the repository's folder and nothing else bam keeps.
func TestOneTrainAcrossGitBashAndWSL(t *testing.T) {
	gitBash := func(h *harness) { h.env.GOOS = "windows" }
	wsl := func(h *harness) { h.vars["WSL_DISTRO_NAME"] = "Ubuntu" }
	for name, sides := range map[string]struct {
		first, second func(*harness)
		gitDir        bool
	}{
		"Git Bash first":                   {gitBash, wsl, true},
		"WSL first":                        {wsl, gitBash, true},
		"a worktree, where .git is a file": {gitBash, wsl, false},
	} {
		t.Run(name, func(t *testing.T) {
			first, second := setHarness(t, provider.StateSuccess), setHarness(t, provider.StateSuccess)
			sides.first(first)
			sides.second(second)
			second.env.WorkDir = first.root
			dotGit := filepath.Join(first.root, ".git")
			if !sides.gitDir {
				require.NoError(t, os.Remove(dotGit))
				require.NoError(t, os.WriteFile(dotGit, []byte("gitdir: C:/src/app/.git/worktrees/x\n"), 0o644))
			}
			code := -1
			first.env.Clock = &meanwhileClock{Clock: first.env.Clock, meanwhile: func() {
				code = second.run("set", "run", "release")
			}}

			require.Equal(t, 0, first.run("set", "run", "release"), first.stderr.String())
			require.Equal(t, 2, code, second.stdout.String())
			require.Contains(t, second.stderr.String(), "set run in progress")
			require.Contains(t, second.stderr.String(), "Git Bash or WSL")
			require.Empty(t, second.fake.Triggered)

			require.Equal(t, 0, second.run("set", "run", "release"), second.stderr.String())
			left, err := filepath.Glob(filepath.Join(first.root, "*train*"))
			require.NoError(t, err)
			require.Empty(t, left)
			left, err = filepath.Glob(filepath.Join(first.root, ".*train*"))
			require.NoError(t, err)
			require.Empty(t, left)
			if sides.gitDir {
				left, err = filepath.Glob(filepath.Join(dotGit, "*train*"))
				require.NoError(t, err)
				require.Empty(t, left)
			}
		})
	}
}

// Intent: the same from a WSL session without WSL_DISTRO_NAME, such as cron or
// ssh: the kernel's release says it is WSL.
func TestWSLKernelIsKnownByItsRelease(t *testing.T) {
	for release, want := range map[string]bool{
		"6.6.87.2-microsoft-standard-WSL2\n": true,
		"4.4.0-19041-Microsoft\n":            true,
		"7.0.0-44-generic\n":                 false,
	} {
		p := filepath.Join(t.TempDir(), "osrelease")
		require.NoError(t, os.WriteFile(p, []byte(release), 0o600))
		require.Equal(t, want, wslKernel(p), release)
	}
	require.False(t, wslKernel(filepath.Join(t.TempDir(), "none")))
}
