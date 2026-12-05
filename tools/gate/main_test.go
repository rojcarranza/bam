package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// standIn does to Git what no-mistakes 1.111 does for the two commands make
// gate runs (internal/gate/gate.go and internal/cli/status.go): a worktree whose
// common git folder is a main checkout's .git shares that checkout's gate;
// any other worktree, such as one of a bare clone, gets a gate of its own. Init
// writes the "no-mistakes" remote with git remote add or set-url, which lands
// in the config every worktree shares, and refuses a remote that lists more
// than one URL, as a worktree with a pin lists it. Status prints the gate line
// as no-mistakes does; with STATUS_NO_GATE set it prints no gate line, as a
// no-mistakes whose status output changed would.
const standIn = `#!/bin/sh
set -eu
common=$(git rev-parse --path-format=absolute --git-common-dir)
case "$common" in
*/.git) top=${common%/.git} ;;
*) top=$(git rev-parse --show-toplevel) ;;
esac
gate="$GATES/$(basename "$top").git"
case "$1" in
init)
	[ -d "$gate" ] || git init -q --bare "$gate"
	if ! urls=$(git config --get-all remote.no-mistakes.url); then
		git remote add no-mistakes "$gate"
	elif [ "$(printf '%s\n' "$urls" | wc -l)" -ne 1 ]; then
		echo "init: add remote: remote \"no-mistakes\" has several urls configured; init does not rewrite it" >&2
		exit 1
	else
		git remote set-url no-mistakes "$gate"
	fi
	;;
status)
	[ -z "${STATUS_NO_GATE:-}" ] || exit 0
	[ -d "$gate" ] || { echo "repo not initialized (run 'no-mistakes init' first)"; exit 0; }
	printf '    repo:  %s\n  remote:  %s\n    gate:  %s\n' "$top" "$(git remote get-url origin)" "$gate"
	;;
esac
`

type lab struct {
	root   string
	common string // the bare clone's shared git folder
	tool   string // the no-mistakes stand-in
}

// newLab makes the layout the bug needs: a bare clone with linked worktrees,
// as a tool that keeps one worktree per task lays it out.
func newLab(t *testing.T, worktrees ...string) lab {
	t.Helper()
	requireGit(t)
	root := t.TempDir()
	l := lab{root: root, common: filepath.Join(root, "common"), tool: filepath.Join(root, "bin", "no-mistakes")}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "bin"), 0o755))
	script := strings.Replace(standIn, "set -eu\n", "set -eu\nGATES='"+filepath.Join(root, "gates")+"'\n", 1)
	require.NoError(t, os.WriteFile(l.tool, []byte(script), 0o755))

	src := filepath.Join(root, "src")
	gitIn(t, root, "init", "-q", "-b", "main", src)
	gitIn(t, src, "commit", "-q", "--allow-empty", "-m", "init")
	gitIn(t, root, "clone", "-q", "--bare", src, l.common)
	for _, w := range worktrees {
		gitIn(t, l.common, "worktree", "add", "-q", l.dir(w), "-b", w, "main")
	}
	return l
}

func (l lab) dir(worktree string) string { return filepath.Join(l.root, worktree) }

func (l lab) gate(worktree string) string { return filepath.Join(l.root, "gates", worktree+".git") }

// makeGate runs what make gate runs, in one worktree.
func (l lab) makeGate(t *testing.T, worktree string) string {
	t.Helper()
	var out bytes.Buffer
	s := setup{dir: l.dir(worktree), noMistakes: l.tool, out: &out, errOut: &out}
	require.NoError(t, s.run(), out.String())
	return out.String()
}

// plainInit runs no-mistakes init alone, as a task that skipped make gate does.
func (l lab) plainInit(t *testing.T, worktree string) {
	t.Helper()
	cmd := exec.Command(l.tool, "init")
	cmd.Dir = l.dir(worktree)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// remoteOf is what Git resolves the no-mistakes remote to in a worktree:
// the URL fetches use, and every URL a push goes to.
func remoteOf(t *testing.T, dir string) (fetch, push string) {
	t.Helper()
	return gitIn(t, dir, "remote", "get-url", "no-mistakes"),
		gitIn(t, dir, "remote", "get-url", "--push", "--all", "no-mistakes")
}

func TestMakeGateKeepsEachWorktreeOnItsOwnGate(t *testing.T) {
	l := newLab(t, "wa", "wb", "wc")
	l.makeGate(t, "wa")
	l.makeGate(t, "wb")
	// A task that later runs plain no-mistakes init in wc re-points the
	// shared remote; wa and wb must not follow it.
	l.plainInit(t, "wc")

	for _, w := range []string{"wa", "wb", "wc"} {
		fetch, push := remoteOf(t, l.dir(w))
		assert.Equal(t, l.gate(w), fetch, "%s fetches from", w)
		assert.Equal(t, l.gate(w), push, "%s pushes to", w)
	}

	gitIn(t, l.dir("wa"), "push", "-q", "no-mistakes", "HEAD:refs/heads/wa-branch")
	gitIn(t, l.dir("wb"), "push", "-q", "no-mistakes", "HEAD:refs/heads/wb-branch")
	assert.Equal(t, "wa-branch", branches(t, l.gate("wa")))
	assert.Equal(t, "wb-branch", branches(t, l.gate("wb")))
}

// A worktree's git folder can already hold a pin (#299): its own, when make
// gate runs again, or the one a worktree folder kept when it was moved on to
// new work with git worktree move. no-mistakes init refuses the extra URLs the
// pin lists, and a moved worktree's pin names the gate of the work it held
// before.
func TestMakeGateReplacesAnEarlierPin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		moved bool
	}{
		{name: "run again in the same worktree"},
		{name: "worktree moved on to new work", moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, "wa", "wb")
			l.makeGate(t, "wa")
			l.plainInit(t, "wb") // the shared remote names a gate, as it does once any task ran plain init
			w := "wa"
			if tc.moved {
				gitIn(t, l.common, "worktree", "move", l.dir("wa"), l.dir("wn"))
				w = "wn"
			}

			l.makeGate(t, w)

			for _, x := range []string{w, "wb"} {
				fetch, push := remoteOf(t, l.dir(x))
				assert.Equal(t, l.gate(x), fetch, "%s fetches from", x)
				assert.Equal(t, l.gate(x), push, "%s pushes to", x)
			}
			gitIn(t, l.dir(w), "push", "-q", "no-mistakes", "HEAD:refs/heads/new-work")
			assert.Equal(t, "new-work", branches(t, l.gate(w)))
			if tc.moved {
				assert.Empty(t, branches(t, l.gate("wa")), "the gate of the work wa held got the push")
			}
		})
	}
}

// A failed make gate says the remote was "put back as it was": that includes
// the worktree's earlier pin, which make gate sets aside while init runs.
func TestMakeGateFailingPutsTheEarlierPinBack(t *testing.T) {
	l := newLab(t, "wa", "wb")
	l.makeGate(t, "wa")
	l.plainInit(t, "wb")
	t.Setenv("STATUS_NO_GATE", "1")

	var out bytes.Buffer
	err := setup{dir: l.dir("wa"), noMistakes: l.tool, out: &out, errOut: &out}.run()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "put back as it was")
	fetch, push := remoteOf(t, l.dir("wa"))
	assert.Equal(t, l.gate("wa"), fetch, "wa fetches from")
	assert.Equal(t, l.gate("wa"), push, "wa pushes to")
}

func TestMakeGateLeavesTheSharedRemoteAsItWas(t *testing.T) {
	l := newLab(t, "wa", "wc")
	l.plainInit(t, "wc") // a task that never ran make gate

	out := l.makeGate(t, "wa")

	fetch, push := remoteOf(t, l.dir("wc"))
	assert.Equal(t, l.gate("wc"), fetch, "wc fetches from")
	assert.Equal(t, l.gate("wc"), push, "wc pushes to")
	assert.Contains(t, out, "gate: this worktree pushes to "+l.gate("wa"))
}

func TestMakeGateInANormalCloneOnlyRunsInit(t *testing.T) {
	l := newLab(t)
	src := l.dir("src")
	gitIn(t, src, "worktree", "add", "-q", l.dir("src-wt"), "-b", "wt", "main")

	for _, w := range []string{"src", "src-wt"} {
		out := l.makeGate(t, w)
		assert.NotContains(t, out, "gate: this worktree pushes to", w)
		fetch, push := remoteOf(t, l.dir(w))
		assert.Equal(t, l.gate("src"), fetch, "%s fetches from", w)
		assert.Equal(t, l.gate("src"), push, "%s pushes to", w)
	}
	assert.Empty(t, includes(t, filepath.Join(src, ".git", "config")))
}

func TestRemovedWorktreeLeavesNoPinBehind(t *testing.T) {
	l := newLab(t, "wa", "wb")
	l.makeGate(t, "wa")
	l.makeGate(t, "wb")
	shared := filepath.Join(l.common, "config")
	require.Len(t, includes(t, shared), 2)

	gitIn(t, l.common, "worktree", "remove", "--force", l.dir("wb"))
	l.makeGate(t, "wa")

	assert.Equal(t, []string{filepath.Join(gitIn(t, l.dir("wa"), "rev-parse", "--absolute-git-dir"), pinFile)}, includes(t, shared))
}

func TestMakeGateInAFreshCloneLeavesOtherWorktreesWithoutARemote(t *testing.T) {
	l := newLab(t, "wa", "wb")
	l.makeGate(t, "wa")

	cmd := exec.Command("git", "remote", "get-url", "no-mistakes")
	cmd.Dir = l.dir("wb")
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "wb has a no-mistakes remote: %s", out)
	fetch, push := remoteOf(t, l.dir("wa"))
	assert.Equal(t, l.gate("wa"), fetch, "wa fetches from")
	assert.Equal(t, l.gate("wa"), push, "wa pushes to")
	gitIn(t, l.dir("wa"), "push", "-q", "no-mistakes", "HEAD:refs/heads/wa-branch")
	assert.Equal(t, "wa-branch", branches(t, l.gate("wa")))

	l.plainInit(t, "wb")
	for _, w := range []string{"wa", "wb"} {
		fetch, push := remoteOf(t, l.dir(w))
		assert.Equal(t, l.gate(w), fetch, "%s fetches from", w)
		assert.Equal(t, l.gate(w), push, "%s pushes to", w)
	}
}

func TestMakeGateFailingAfterInitPutsTheSharedRemoteBack(t *testing.T) {
	l := newLab(t, "wa", "wc")
	l.plainInit(t, "wc")
	wantFetch, wantPush := remoteOf(t, l.dir("wc"))
	t.Setenv("STATUS_NO_GATE", "1")

	var out bytes.Buffer
	err := setup{dir: l.dir("wa"), noMistakes: l.tool, out: &out, errOut: &out}.run()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "put back as it was")
	assert.Contains(t, err.Error(), "run make gate again")
	fetch, push := remoteOf(t, l.dir("wc"))
	assert.Equal(t, wantFetch, fetch, "wc fetches from")
	assert.Equal(t, wantPush, push, "wc pushes to")
}

func TestMakeGateRefusesOnGitOlderThan246(t *testing.T) {
	l := newLab(t, "wa")
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	// Git 2.43 keeps the first URL instead of clearing the list on an
	// empty value, so the probe answers /first.
	fake := "#!/bin/sh\n" +
		"case \"$*\" in\n" +
		"--version) echo 'git version 2.43.0'; exit 0 ;;\n" +
		"*'ls-remote --get-url probe') echo /first; exit 0 ;;\n" +
		"esac\n" +
		"exec '" + realGit + "' \"$@\"\n"
	fakeBin := filepath.Join(l.root, "fakegit")
	require.NoError(t, os.MkdirAll(fakeBin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fakeBin, "git"), []byte(fake), 0o755))
	shared := filepath.Join(l.common, "config")
	before, err := os.ReadFile(shared)
	require.NoError(t, err)
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var out bytes.Buffer
	err = setup{dir: l.dir("wa"), noMistakes: l.tool, out: &out, errOut: &out}.run()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Git 2.46")
	assert.NoDirExists(t, l.gate("wa"), "no-mistakes init ran")
	after, err := os.ReadFile(shared)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// includes lists the files a config file includes conditionally.
func includes(t *testing.T, config string) []string {
	t.Helper()
	cmd := exec.Command("git", "config", "--file", config, "--get-regexp", `^includeif\.`)
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
		return nil
	}
	require.NoError(t, err)
	var files []string
	for line := range strings.Lines(strings.TrimSpace(string(out))) {
		_, file, _ := strings.Cut(strings.TrimSpace(line), " ")
		files = append(files, file)
	}
	return files
}

func branches(t *testing.T, gate string) string {
	t.Helper()
	return gitIn(t, gate, "for-each-ref", "--format=%(refname:short)", "refs/heads")
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// requireGit skips unless git can clear a remote's URL list, which it does
// from 2.46, and keeps the user's own git config out of the test.
func requireGit(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the no-mistakes stand-in is a shell script")
	}
	out, err := exec.Command("git", "--version").Output()
	if err != nil {
		t.Skip("git is not installed")
	}
	m := regexp.MustCompile(`(\d+)\.(\d+)`).FindStringSubmatch(string(out))
	require.NotNil(t, m, "git --version: %s", out)
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || major == 2 && minor < 46 {
		t.Skipf("%s cannot clear a remote's URL list; make gate needs 2.46 or later", strings.TrimSpace(string(out)))
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "jdoe")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "jdoe@example.com")
	}
}
