package prepush_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The owner's ask: .githooks/pre-push takes a push to origin only, of a branch named
// <type>/<topic> (tmp/ included), and runs `make check` on it, except for a deleted branch, a tmp/
// branch and a commit already on origin's default branch.
//
// Every case below is pushed with git through the real hook: each remote, each ref name and each
// kind of commit. The stand-in `make check` fails on a commit that holds a file named broken.

type clone struct {
	t    *testing.T
	root string
}

func (c clone) try(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", c.root}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=jdoe", "GIT_AUTHOR_EMAIL=jdoe@example.com",
		"GIT_COMMITTER_NAME=jdoe", "GIT_COMMITTER_EMAIL=jdoe@example.com")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (c clone) git(args ...string) string {
	c.t.Helper()
	out, err := c.try(args...)
	if err != nil {
		c.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (c clone) write(rel, body string) {
	c.t.Helper()
	p := filepath.Join(c.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		c.t.Fatal(err)
	}
}

// newClone has a default branch whose commit fails the check, so a skipped check and a passed one
// differ, and one commit on top of it that passes (good) and one that still fails (bad).
func newClone(t *testing.T) (c clone, onMain, good, bad string) {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil && runtime.GOOS == "windows" {
		t.Skip("the hook runs make, which is not on PATH here (Git for Windows has none)")
	}
	hook, err := os.ReadFile(filepath.Join("..", "..", ".githooks", "pre-push"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	c = clone{t: t, root: dir}
	c.git("init", "-q", "--bare", "origin.git")
	c.git("init", "-q", "--bare", "fork.git")
	c.git("init", "-q", "-b", "main", "work")
	c.root = filepath.Join(dir, "work")
	c.git("remote", "add", "origin", filepath.Join(dir, "origin.git"))
	c.git("remote", "add", "fork", filepath.Join(dir, "fork.git"))

	c.write(".githooks/pre-push", string(hook))
	c.write("Makefile", "check:\n\t@test ! -e broken\n")
	c.write("broken", "")
	c.git("add", "-A")
	c.git("commit", "-qm", "main")
	onMain = c.git("rev-parse", "HEAD")
	c.git("push", "-q", "origin", "main")

	c.git("switch", "-qc", "good")
	c.git("rm", "-q", "broken")
	c.git("commit", "-qm", "good")
	good = c.git("rev-parse", "HEAD")
	c.git("switch", "-qc", "bad", "main")
	c.write("note", "")
	c.git("add", "note")
	c.git("commit", "-qm", "bad")
	bad = c.git("rev-parse", "HEAD")
	c.git("switch", "-q", "main")
	c.git("config", "core.hooksPath", ".githooks")
	return c, onMain, good, bad
}

const ran = "pre-push: make check on "

func TestEveryRemoteRefAndCommit(t *testing.T) {
	c, onMain, good, bad := newClone(t)
	refs := []struct {
		name       string
		named, tmp bool
	}{
		{"refs/heads/feat/a", true, false},
		{"refs/heads/fix/a", true, false},
		{"refs/heads/chore/a", true, false},
		{"refs/heads/test/a", true, false},
		{"refs/heads/refactor/a", true, false},
		{"refs/heads/docs/a", true, false},
		{"refs/heads/perf/a", true, false},
		{"refs/heads/ci/a", true, false},
		{"refs/heads/build/a", true, false},
		{"refs/heads/inf/a-b.c_1", true, false},
		{"refs/heads/tmp/check-a", true, true},
		{"refs/heads/wip", false, false},
		{"refs/heads/claude/a", false, false},
		{"refs/heads/feat/Upper", false, false},
		{"refs/heads/feat/-a", false, false},
		{"refs/heads/release/a", false, false},
		{"refs/tags/v1.0.0", false, false},
	}
	commits := []struct{ kind, sha string }{
		{"on the default branch", onMain}, {"good", good}, {"bad", bad}, {"deleted", ""},
	}
	for _, remote := range []string{"origin", "fork"} {
		for _, ref := range refs {
			for _, commit := range commits {
				deleted := commit.kind == "deleted"
				if deleted {
					c.git("push", "-q", "--no-verify", remote, onMain+":"+ref.name)
				}
				out, err := c.try("push", "--dry-run", remote, commit.sha+":"+ref.name)
				if deleted {
					c.git("push", "-q", "--no-verify", remote, ":"+ref.name)
				}

				checks := remote == "origin" && ref.named && !ref.tmp && (commit.kind == "good" || commit.kind == "bad")
				refused := remote != "origin" || (!deleted && !ref.named) || (checks && commit.kind == "bad")
				if (err != nil) != refused || strings.Contains(out, ran) != checks {
					t.Errorf("%s %s, %s commit: refused %v, checked %v; want %v, %v\n%s",
						remote, ref.name, commit.kind, err != nil, strings.Contains(out, ran), refused, checks, out)
				}
			}
		}
	}
}

func TestSeveralRefsAndUncommittedFiles(t *testing.T) {
	c, _, good, bad := newClone(t)

	if out, err := c.try("push", "--dry-run", "origin", good+":refs/heads/feat/a", bad+":refs/heads/feat/b"); err == nil {
		t.Errorf("a bad commit beside a good one was accepted\n%s", out)
	}
	if out, err := c.try("push", "--dry-run", "origin", good+":refs/heads/feat/a", good+":refs/heads/feat/b"); err != nil || strings.Count(out, ran) != 1 {
		t.Errorf("one good commit on two branches: %v, want accepted and checked once\n%s", err, out)
	}

	// The default branch holds broken: deleting it from the working copy must not rescue bad,
	// and leaving it there must not fail good.
	if out, err := c.try("push", "--dry-run", "origin", good+":refs/heads/feat/a"); err != nil {
		t.Errorf("good commit refused because of a file in the working copy\n%s", out)
	}
	if err := os.Remove(filepath.Join(c.root, "broken")); err != nil {
		t.Fatal(err)
	}
	if out, err := c.try("push", "--dry-run", "origin", bad+":refs/heads/feat/a"); err == nil {
		t.Errorf("bad commit accepted because the working copy is fixed\n%s", out)
	}

	if list := c.git("worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Errorf("the hook left a checkout behind:\n%s", list)
	}
}

// The owner's ask: the push hook runs the new-project skill's stage check and proof check once the
// project has them, since a push is where bam is checked. The skill's workflow takes both scripts
// from the default branch, so a branch cannot free itself by editing one.
//
// Stand-ins for the two scripts, as for make: the stage check refuses a commit that holds a file
// named unplanned, the proof check one that holds unproved.
func TestStageAndProofChecks(t *testing.T) {
	c, _, good, _ := newClone(t)
	guard := `[ "$1 $2" = "guard origin/main" ] || exit 2
test ! -e unplanned
`
	proofs := "test ! -e unproved\n"

	// commit returns a commit on a new branch from base that adds the files.
	commit := func(base, branch string, files map[string]string) string {
		t.Helper()
		c.git("switch", "-qc", branch, base)
		for name, body := range files {
			c.write(name, body)
		}
		c.git("add", "-A")
		c.git("commit", "-qm", branch)
		return c.git("rev-parse", "HEAD")
	}
	push := func(sha string) (bool, string) {
		t.Helper()
		out, err := c.try("push", "--dry-run", "origin", sha+":refs/heads/feat/a")
		return err == nil, out
	}
	expect := func(what, sha string, accepted bool) {
		t.Helper()
		if got, out := push(sha); got != accepted {
			t.Errorf("%s: accepted %v, want %v\n%s", what, got, accepted, out)
		}
	}

	scripts := map[string]string{"scripts/plan-first.sh": guard, "scripts/proofs.sh": proofs}
	bring := commit(good, "bring", scripts)
	expect("the branch that brings the scripts", bring, true)
	expect("its own stage check", commit(bring, "bring-unplanned", map[string]string{"unplanned": ""}), false)

	c.git("push", "-q", "--no-verify", "origin", bring+":main")
	c.git("fetch", "-q", "origin")
	expect("a change both checks accept", commit(bring, "fine", map[string]string{"note": "fine"}), true)
	expect("a change the stage check refuses", commit(bring, "unplanned", map[string]string{"unplanned": ""}), false)
	expect("a change the proof check refuses", commit(bring, "unproved", map[string]string{"unproved": ""}), false)
	expect("a branch that loosens both scripts", commit(bring, "loosened", map[string]string{
		"scripts/plan-first.sh": "exit 0\n", "scripts/proofs.sh": "exit 0\n", "unplanned": "", "unproved": "",
	}), false)
	c.git("switch", "-qc", "removed", bring)
	c.git("rm", "-qr", "scripts")
	c.write("unplanned", "")
	c.git("add", "-A")
	c.git("commit", "-qm", "removed")
	expect("a branch that removes both scripts", c.git("rev-parse", "HEAD"), false)
}
