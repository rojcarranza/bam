package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The owner's asks (issue #69 and AGENTS.md, "Public repository: placeholders only"): a private
// name never reaches this repository through code, documents, tests or commit messages, and a
// link that looks like a real Bamboo is pointed out but not refused.

// repo is a clone whose origin/main holds one commit, on a branch with nothing new yet.
type repo struct {
	t       *testing.T
	root    string
	private string
}

func newRepo(t *testing.T, published string, private ...string) repo {
	t.Helper()
	dir := t.TempDir()
	r := repo{t: t, root: filepath.Join(dir, "work"), private: filepath.Join(dir, "private.txt")}
	require.NoError(t, os.WriteFile(r.private, []byte(strings.Join(private, "\n")), 0o600))
	require.NoError(t, os.Mkdir(r.root, 0o755))
	r.git("init", "-q", "-b", "main")
	r.write(".gitignore", "/ignored/\n")
	r.write("README.md", published+"\n")
	r.commit("chore: start")
	r.git("update-ref", "refs/remotes/origin/main", "HEAD")
	r.git("switch", "-qc", "feat/a")
	return r
}

func (r repo) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.root}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=jdoe", "GIT_AUTHOR_EMAIL=jdoe@example.com",
		"GIT_COMMITTER_NAME=jdoe", "GIT_COMMITTER_EMAIL=jdoe@example.com")
	out, err := cmd.CombinedOutput()
	require.NoError(r.t, err, "git %v: %s", args, out)
}

func (r repo) write(rel, body string) {
	r.t.Helper()
	p := filepath.Join(r.root, rel)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(r.t, os.WriteFile(p, []byte(body), 0o644))
}

func (r repo) commit(message string) {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-qm", message)
}

func (r repo) check(stdin string, args ...string) (int, string) {
	r.t.Helper()
	var out bytes.Buffer
	code := run(r.root, args, strings.NewReader(stdin), &out, func(k string) string {
		if k == "BAM_FIXTURE_DENYLIST" {
			return r.private
		}
		return ""
	})
	return code, out.String()
}

// Every way a name can enter the repository, for every spelling of it, with and without the name
// already on origin/main.
func TestEveryWayInAndEverySpelling(t *testing.T) {
	const private = "proj-ci"
	ways := []struct {
		name string
		put  func(r repo, text string)
		in   string // what the finding points at
	}{
		{"a commit message", func(r repo, s string) { r.write("a.go", "package a\n"); r.commit("feat: a\n\n- run " + s) }, "the message of commit "},
		{"a committed line", func(r repo, s string) { r.write("a.go", "// "+s+"\n"); r.commit("feat: a") }, "a.go (commit "},
		{"a line a later commit removes", func(r repo, s string) {
			r.write("a.go", "// "+s+"\n")
			r.commit("feat: a")
			r.write("a.go", "// jdoe\n")
			r.commit("fix: a")
		}, "a.go (commit "},
		{"a line that resolves a merge", func(r repo, s string) {
			r.write("a.go", "// one\n")
			r.commit("feat: a")
			r.git("switch", "-qc", "feat/b", "origin/main")
			r.write("a.go", "// two\n")
			r.commit("feat: b")
			r.git("merge", "-q", "-s", "ours", "--no-commit", "feat/a")
			r.write("a.go", "// "+s+"\n")
			r.commit("chore: merge")
		}, "a.go (commit "},
		{"a staged line", func(r repo, s string) { r.write("README.md", "// "+s+"\n"); r.git("add", "-A") }, "README.md"},
		{"an unstaged line", func(r repo, s string) { r.write("README.md", "// "+s+"\n") }, "README.md"},
		{"a new file", func(r repo, s string) { r.write("docs/new.md", s) }, "docs/new.md"},
	}
	spellings := []struct {
		name, text string
		names      bool
	}{
		{"alone", "proj-ci", true},
		{"in capitals", "PROJ-CI", true},
		{"in a link", "see https://git.example.com/proj-ci/x", true},
		{"in a build key", "ABC-proj-ci-12", true},
		{"beside an underscore", "old_proj-ci_name", true},
		{"with a letter before it", "xproj-ci", false},
		{"with a digit after it", "proj-ci2", false},
	}
	mains := []struct {
		name, text string
		published  bool
	}{
		{"new", "bam", false},
		{"on main only inside a word", "bam builds proj-cinema", false},
		{"on main", "bam builds Proj-CI", true},
	}
	for _, main := range mains {
		for _, way := range ways {
			for _, s := range spellings {
				t.Run(fmt.Sprintf("%s, %s, %s", way.name, s.name, main.name), func(t *testing.T) {
					t.Parallel()
					r := newRepo(t, main.text, "# lab", "", private)
					way.put(r, s.text)

					code, out := r.check("")

					if s.names && !main.published {
						assert.Equal(t, 1, code, out)
						assert.Contains(t, out, "fail: "+way.in)
						assert.Contains(t, out, `"proj-ci" is on your private names list`)
					} else {
						assert.Equal(t, 0, code, out)
						assert.NotContains(t, out, "fail:")
					}

					code, out = r.check(s.text, "-text")
					if s.names && !main.published {
						assert.Equal(t, 1, code, out)
						assert.Contains(t, out, `fail: this text: "proj-ci"`)
					} else {
						assert.Equal(t, 0, code, out)
						assert.Empty(t, out)
					}
				})
			}
		}
	}
}

func TestNamesAFileByItsPathWhateverItHolds(t *testing.T) {
	r := newRepo(t, "bam", "proj-ci")
	r.write("docs/proj-ci.gif", "GIF89a\x00\x00")
	code, out := r.check("")
	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "fail: docs/proj-ci.gif: ")

	r.commit("docs: add a picture")
	code, out = r.check("")
	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "fail: docs/proj-ci.gif (commit ")
}

func TestAnIgnoredFileMayHoldAPrivateName(t *testing.T) {
	r := newRepo(t, "bam", "proj-ci")
	r.write("ignored/env", "BAM_URL=https://proj-ci/\n")
	code, out := r.check("")
	assert.Equal(t, 0, code, out)
}

func TestSaysWhatToUseInstead(t *testing.T) {
	r := newRepo(t, "bam", "proj-ci")
	_, out := r.check("proj-ci", "-text")
	for _, placeholder := range []string{"bamboo.example.com", "bamboo.lab.example", "PROJ", "OPS", "LAB", "jdoe"} {
		assert.Contains(t, out, placeholder)
	}
	assert.Contains(t, out, r.private, "a name listed by mistake can be taken off")
}

// A missing list must not look like a list with nothing on it.
func TestSaysWhenThereIsNoPrivateList(t *testing.T) {
	r := newRepo(t, "bam")
	require.NoError(t, os.Remove(r.private))
	code, out := r.check("")
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "note: no private names listed in "+r.private)
}

func TestPointsOutALinkToARealBamboo(t *testing.T) {
	r := newRepo(t, "bam talks to https://bamboo.corp.internal")
	for link, looksReal := range map[string]bool{
		"https://bamboo.work.internal":                     true,
		"http://user@my-bamboo.work.internal:8085/x":       true,
		"https://ci.work.internal/browse/ABC-DEF-12":       true,
		"https://ci.work.internal/bamboo/rest/api/latest/": true,
		"https://ci.work.internal/allPlans.action":         true,
		"https://bamboo.example.com/browse/PROJ-PLAN":      false,
		"https://bamboo.lab.example/rest/api/latest":       false,
		"https://bamboo-eu.example.com":                    false,
		"http://localhost:8085/browse/LAB-PROV":            false,
		"http://127.0.0.1:8085/rest/api/latest":            false,
		"https://bamboo.corp.internal/browse/PROJ-PLAN":    false, // on origin/main
		"https://jira.atlassian.com/browse/BAM-1":          false,
		"https://${BAMBOO_HOST}/browse/PROJ-PLAN":          false,
		"https://github.com/rojcarranza/bam":               false,
	} {
		code, out := r.check("see "+link+".", "-text")
		assert.Equal(t, 0, code, "a link never fails the check: %s", link)
		if looksReal {
			assert.Contains(t, out, "note: this text: "+link, link)
		} else {
			assert.Empty(t, out, link)
		}
	}
}

func TestSaysWhenItCouldNotCheck(t *testing.T) {
	r := newRepo(t, "bam", "proj-ci")
	r.git("update-ref", "-d", "refs/remotes/origin/main")
	for _, args := range [][]string{nil, {"-text"}} {
		code, out := r.check("proj-ci", args...)
		assert.Equal(t, 2, code, out)
		assert.Contains(t, out, "origin/main")
	}
	code, _ := r.check("", "-nonsense")
	assert.Equal(t, 2, code)
}
