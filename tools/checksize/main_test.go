package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The owner's ask: a 1,000-line limit per code file. A code file over 1,000 lines fails unless
// .baseline-long-files lists it, and a listed file may shrink but never grow.

type repo struct {
	t    *testing.T
	root string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	r := repo{t: t, root: t.TempDir()}
	r.git("init", "-q")
	return r
}

func (r repo) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.root}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (r repo) write(rel, body string) {
	r.t.Helper()
	p := filepath.Join(r.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// goFile is a Go source file of exactly n newline-terminated lines.
func goFile(n int) string {
	var b strings.Builder
	b.WriteString("package app\n")
	for i := 2; i <= n; i++ {
		fmt.Fprintf(&b, "// line %d\n", i)
	}
	return b.String()
}

func (r repo) check() (int, string) {
	r.t.Helper()
	var out strings.Builder
	code := run(r.root, &out)
	return code, out.String()
}

func TestNewCodeFileOverTheLimitFails(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "/bin/\n")
	r.write("internal/app/tracked.go", goFile(1001))
	r.git("add", "internal/app/tracked.go")
	r.write("internal/app/new.go", goFile(1001))
	// 1,000 full lines and a closing brace with no newline after it: 1,001 lines.
	r.write("internal/app/unterminated.go", goFile(1000)+"}")
	r.write("internal/app/at_limit.go", goFile(1000))
	r.write("docs/plan.md", strings.Repeat("prose\n", 1500))
	r.write("vendor/example.com/dep/dep.go", goFile(1500))
	r.write("internal/api/api.pb.go", goFile(1500))
	r.write("bin/generated.go", goFile(1500))

	code, out := r.check()
	want := "fail: internal/app/new.go has 1001 lines and is not on the list\n" +
		"fail: internal/app/tracked.go has 1001 lines and is not on the list\n" +
		"fail: internal/app/unterminated.go has 1001 lines and is not on the list\n" +
		"size: 3 files over 1000 lines, 3 problems\n" +
		"next: split the file; listed files may shrink but never grow\n"
	if code != 1 || out != want {
		t.Errorf("exit %d, output:\n%s\nwant exit 1, output:\n%s", code, out, want)
	}
}

func TestListedFileMayShrinkButNeverGrow(t *testing.T) {
	list := "# Code files over the size limit when this list was written: path, tab, lines.\n" +
		"internal/view/tui/board.go\t1311\n"
	for _, tc := range []struct {
		name  string
		lines int
		code  int
		want  string
	}{
		{"unchanged", 1311, 0, "size: 1 files over 1000 lines, 0 problems\n"},
		{"grew by a line", 1312, 1, "fail: internal/view/tui/board.go grew from 1311 to 1312 lines\n" +
			"size: 1 files over 1000 lines, 1 problems\n" +
			"next: split the file; listed files may shrink but never grow\n"},
		{"shrank by a line", 1310, 0, "note: internal/view/tui/board.go shrank from 1311 to 1310 lines; update the list\n" +
			"size: 1 files over 1000 lines, 0 problems\n"},
		{"shrank under the limit", 1000, 0, "note: internal/view/tui/board.go is under the limit or gone; remove it from the list\n" +
			"size: 0 files over 1000 lines, 0 problems\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo(t)
			r.write(".baseline-long-files", list)
			r.write("internal/view/tui/board.go", goFile(tc.lines))
			code, out := r.check()
			if code != tc.code || out != tc.want {
				t.Errorf("exit %d, output:\n%s\nwant exit %d, output:\n%s", code, out, tc.code, tc.want)
			}
		})
	}
}
