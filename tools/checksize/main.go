// Command checksize fails the gate when a code file passes 1,000 lines and is not on
// .baseline-long-files, or when a listed file grew. A listed file may shrink but never grow.
//
//	make check-size
//
// It copies, with the Go standard library only, the size check the owner's projects share, so
// the gate needs no program beyond Go and git. Keep what counts as a code file, the list format
// and the messages equal to that shared check, so every project reads its list the same way.
//
// Exit codes: 0 ok, 1 a new or grown file over the limit, 2 the check could not run.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	limit    = 1000
	listFile = ".baseline-long-files"
)

var codeExtensions = map[string]bool{
	".swift": true, ".go": true, ".py": true, ".ts": true, ".tsx": true, ".js": true,
	".jsx": true, ".mjs": true, ".sh": true, ".bash": true, ".nix": true, ".rs": true,
	".kt": true, ".java": true, ".c": true, ".h": true, ".cc": true, ".cpp": true,
	".m": true, ".rb": true,
}

// Dependency, build and bundle output never counts as project-written code.
var (
	skippedParts = map[string]bool{
		"node_modules": true, "vendor": true, "dist": true, "build": true, "Pods": true,
		".build": true, "DerivedData": true, "third_party": true,
	}
	skippedSuffixes = []string{".min.js", ".bundle.js", ".pb.go", ".generated.swift"}
)

func main() {
	os.Exit(run(".", os.Stdout))
}

// run checks the working copy whose top folder is root and prints one line per failure and
// note, then a summary. It returns the exit code.
func run(root string, out io.Writer) int {
	over, problems, notes, err := measure(root)
	if err != nil {
		fmt.Fprintln(out, "error:", err)
		return 2
	}
	for _, p := range problems {
		fmt.Fprintln(out, "fail: "+p)
	}
	for _, n := range notes {
		fmt.Fprintln(out, "note: "+n)
	}
	fmt.Fprintf(out, "size: %d files over %d lines, %d problems\n", len(over), limit, len(problems))
	if len(problems) > 0 {
		fmt.Fprintln(out, "next: split the file; listed files may shrink but never grow")
		return 1
	}
	return 0
}

// measure returns the code files over the limit with their line counts, the failures, and the
// notes about listed files that shrank or no longer need listing.
func measure(root string) (map[string]int, []string, []string, error) {
	top, err := topFolder(root)
	if err != nil {
		return nil, nil, nil, err
	}
	listed, err := readList(filepath.Join(top, listFile))
	if err != nil {
		return nil, nil, nil, err
	}
	files, err := codeFiles(top)
	if err != nil {
		return nil, nil, nil, err
	}
	over := map[string]int{}
	for _, rel := range files {
		n, err := lineCount(filepath.Join(top, filepath.FromSlash(rel)))
		if err != nil {
			return nil, nil, nil, err
		}
		if n > limit {
			over[rel] = n
		}
	}
	var problems, notes []string
	for _, rel := range sortedKeys(over) {
		n := over[rel]
		was, ok := listed[rel]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("%s has %d lines and is not on the list", rel, n))
		case n > was:
			problems = append(problems, fmt.Sprintf("%s grew from %d to %d lines", rel, was, n))
		case n < was:
			notes = append(notes, fmt.Sprintf("%s shrank from %d to %d lines; update the list", rel, was, n))
		}
	}
	for _, rel := range sortedKeys(listed) {
		if _, ok := over[rel]; !ok {
			notes = append(notes, fmt.Sprintf("%s is under the limit or gone; remove it from the list", rel))
		}
	}
	return over, problems, notes, nil
}

// topFolder resolves root and refuses a folder below the top of its working copy, where
// git would list only part of the project and the check would pass on what it never saw.
func topFolder(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("not a folder: %s", root)
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	top, err := git(abs, "rev-parse", "--show-toplevel")
	if err == nil {
		top, err = filepath.EvalSymlinks(strings.TrimSpace(top))
	}
	if err != nil || top != abs {
		return "", fmt.Errorf("not the top of a git working copy: %s", abs)
	}
	return abs, nil
}

// codeFiles lists tracked files plus untracked files that are not ignored, so a new file
// fails before anyone commits it, keeping only regular files that count as code.
func codeFiles(top string) ([]string, error) {
	listing, err := git(top, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, rel := range strings.Split(listing, "\x00") {
		if rel == "" || seen[rel] || !isCode(rel) {
			continue
		}
		seen[rel] = true
		// A tracked file deleted from the working copy is still in the index; it has no lines.
		fi, err := os.Stat(filepath.Join(top, filepath.FromSlash(rel)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if fi.Mode().IsRegular() {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out, nil
}

func isCode(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if skippedParts[part] {
			return false
		}
	}
	for _, s := range skippedSuffixes {
		if strings.HasSuffix(rel, s) {
			return false
		}
	}
	return codeExtensions[suffix(rel)]
}

// suffix is Python's Path.suffix, which the shared check uses: a name whose only dot comes first,
// such as .bashrc, has no suffix, where filepath.Ext would answer ".bashrc".
func suffix(rel string) string {
	name := path.Base(rel)
	i := strings.LastIndex(name, ".")
	if i > 0 && i < len(name)-1 {
		return name[i:]
	}
	return ""
}

// lineCount counts lines the way the shared check does: every newline ends a line, and text after
// the last newline is one more line.
func lineCount(file string) (int, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	n := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n, nil
}

// readList reads the list file: lines of path, tab, line count. A missing file is an empty
// list. Comment lines and lines without a tab and a number are skipped, which can only make
// a long file fail as unlisted, never pass.
func readList(file string) (map[string]int, error) {
	listed := map[string]int{}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return listed, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.LastIndex(line, "\t")
		if i <= 0 {
			continue
		}
		count := strings.TrimSpace(line[i+1:])
		if !isDigits(count) {
			continue
		}
		n, err := strconv.Atoi(count)
		if err != nil {
			continue
		}
		listed[line[:i]] = n
	}
	return listed, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func git(dir string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s failed: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
