// Command checknames keeps private names out of this public repository.
//
//	make check-names                     # what this branch adds to origin/main
//	go run ./tools/checknames -text      # the text on standard input
//
// A private name is a line of the private list make record fills and make check-fixtures reads
// (bamboo.DenylistPath), which stays outside the repository. A name origin/main already holds is
// let through: the list also collects everyday words, such as the project names of a lab.
//
// A link that looks like a real Bamboo is pointed out and never fails the check.
//
// Exit codes: 0 ok, 1 a private name, 2 the check could not run.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rojcarranza/bam/internal/provider/bamboo"
)

const base = "origin/main"

func main() {
	os.Exit(run(".", os.Args[1:], os.Stdin, os.Stdout, os.Getenv))
}

// piece is text that is or would be published, and where a person finds it.
type piece struct{ where, text string }

// run checks the working copy whose top folder is root, or the text on in, and prints one line
// per finding. It returns the exit code.
func run(root string, args []string, in io.Reader, out io.Writer, getenv func(string) string) int {
	isText := len(args) == 1 && args[0] == "-text"
	if len(args) > 0 && !isText {
		fmt.Fprintln(out, "usage: checknames [-text]")
		return 2
	}
	list := bamboo.DenylistPath(getenv)
	failures, notes, err := check(root, list, isText, in)
	if err != nil {
		fmt.Fprintln(out, "error:", err)
		return 2
	}
	for _, f := range failures {
		fmt.Fprintln(out, "fail: "+f)
	}
	for _, n := range notes {
		fmt.Fprintln(out, "note: "+n)
	}
	if !isText {
		fmt.Fprintf(out, "names: found in what this branch adds to %s: %d\n", base, len(failures))
	}
	if len(failures) > 0 {
		fmt.Fprintf(out, "next: this repository is public; write bamboo.example.com, bamboo.lab.example, PROJ, OPS, LAB or jdoe instead, "+
			"and amend or rebase a commit that holds the name. Your private names list is %s.\n", list)
		return 1
	}
	return 0
}

func check(root, list string, isText bool, in io.Reader) (failures, notes []string, err error) {
	terms, err := bamboo.LoadDenylist(list)
	if err != nil {
		return nil, nil, err
	}
	var pieces []piece
	if isText {
		text, err := io.ReadAll(in)
		if err != nil {
			return nil, nil, err
		}
		pieces = []piece{{"this text", string(text)}}
	} else {
		if pieces, err = added(root); err != nil {
			return nil, nil, err
		}
		if len(terms) == 0 {
			notes = append(notes, "no private names listed in "+list+"; add the hosts, project keys and user names to keep out, one per line")
		}
	}

	var all strings.Builder
	for _, p := range pieces {
		all.WriteString(p.text + "\n")
	}
	private, err := unpublished(root, bamboo.TermsIn([]byte(all.String()), terms))
	if err != nil {
		return nil, nil, err
	}
	bamboos, err := realBamboos(root, all.String())
	if err != nil {
		return nil, nil, err
	}
	for _, p := range pieces {
		for _, term := range bamboo.TermsIn([]byte(p.text), private) {
			failures = append(failures, fmt.Sprintf("%s: %q is on your private names list", p.where, term))
		}
		for _, link := range links(p.text) {
			if bamboos[link] {
				notes = append(notes, p.where+": "+link+" looks like a real Bamboo; write bamboo.example.com or bamboo.lab.example if it is")
			}
		}
	}
	return failures, notes, nil
}

// unpublished returns the names origin/main does not hold.
func unpublished(root string, names []string) ([]string, error) {
	var out []string
	for _, name := range names {
		lines, err := git(root, "grep", "-I", "-i", "-h", "-F", "-e", name, base, "--", ":/")
		var exit *exec.ExitError
		if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) { // 1: no line matches
			return nil, err
		}
		if len(bamboo.TermsIn([]byte(lines), []string{name})) == 0 {
			out = append(out, name)
		}
	}
	return out, nil
}

// added returns everything the branch would publish: the messages and changes of the commits
// origin/main does not have, a line a later commit removed included, and the uncommitted changes
// and new files.
func added(root string) ([]piece, error) {
	log, err := git(root, "log", "-z", "--no-show-signature", "--format=%h%n%B", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	var out []piece
	for _, entry := range strings.Split(log, "\x00") {
		if commit, message, ok := strings.Cut(entry, "\n"); ok {
			out = append(out, piece{"the message of commit " + commit, message})
		}
	}

	// --cc shows what a merge resolved by hand and nothing it only brought in.
	format := []string{"-p", "-U0", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/"}
	commits, err := git(root, append(append([]string{"log", "--cc", "--no-show-signature", "--format=commit %h"}, format...), base+"..HEAD")...)
	if err != nil {
		return nil, err
	}
	out = append(out, addedLines(commits)...)
	changes, err := git(root, append(append([]string{"diff"}, format...), "HEAD")...)
	if err != nil {
		return nil, err
	}
	out = append(out, addedLines(changes)...)

	files, err := git(root, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	for _, file := range strings.Split(strings.TrimSuffix(files, "\x00"), "\x00") {
		if file == "" {
			continue
		}
		body, err := newFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			return nil, err
		}
		out = append(out, piece{file, file + "\n" + body})
	}
	return out, nil
}

// addedLines returns one piece per file of a diff: its path and the lines the diff adds. Every
// line of a file's content starts with +, - or a space, so the headers are never mistaken for it.
func addedLines(diff string) []piece {
	var out []piece
	in := ""
	for _, line := range strings.Split(diff, "\n") {
		if commit, ok := strings.CutPrefix(line, "commit "); ok {
			in = " (commit " + commit + ")"
		} else if path, ok := diffPath(line); ok {
			out = append(out, piece{path + in, path + "\n"})
		} else if text, ok := strings.CutPrefix(line, "+"); ok && len(out) > 0 {
			out[len(out)-1].text += text + "\n"
		}
	}
	return out
}

// diffPath reads the path from a file's first header line. Without renames both sides of
// "diff --git a/PATH b/PATH" name the same path, so it is read by length, spaces and all.
func diffPath(line string) (string, bool) {
	if path, ok := strings.CutPrefix(line, "diff --cc "); ok {
		return path, true
	}
	sides, ok := strings.CutPrefix(line, "diff --git a/")
	if !ok {
		return "", false
	}
	return sides[:(len(sides)-len(" b/"))/2], true
}

// newFile returns the text of a file git does not track yet: a link's target, as git would store
// it, and nothing for a binary file, which git diff leaves out too.
func newFile(path string) (string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return os.Readlink(path)
	}
	if !fi.Mode().IsRegular() {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil || bytes.IndexByte(b, 0) >= 0 {
		return "", err
	}
	return string(b), nil
}

var (
	linkRe = regexp.MustCompile("(?i)\\bhttps?://[^\\s\"'`<>()\\[\\]]+")
	hostRe = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
	// bambooPathRe is a path only a Bamboo serves, or a tracker beside one, whose keys are as private.
	bambooPathRe = regexp.MustCompile(`/browse/[A-Z]|/rest/api/|\.action$`)
	// publicHostRe is a host that cannot be a private Bamboo: names reserved for examples and
	// tests (RFC 2606), this computer, and Atlassian's own sites.
	publicHostRe = regexp.MustCompile(`(^|\.)(example\.(com|net|org)|example|test|invalid|localhost|atlassian\.com)$|^127\.`)
)

// links returns each link in text once.
func links(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, link := range linkRe.FindAllString(text, -1) {
		link = strings.TrimRight(link, ".,;:!?*_")
		if !seen[link] {
			seen[link] = true
			out = append(out, link)
		}
	}
	return out
}

// realBamboos returns the links in text that look like a Bamboo no placeholder names and whose
// host origin/main does not hold.
func realBamboos(root, text string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, link := range links(text) {
		u, err := url.Parse(link)
		if err != nil || !hostRe.MatchString(u.Hostname()) {
			continue // a template such as https://${HOST}/
		}
		host := strings.ToLower(u.Hostname())
		if publicHostRe.MatchString(host) || !strings.Contains(host, "bamboo") && !bambooPathRe.MatchString(u.Path) {
			continue
		}
		unknown, err := unpublished(root, []string{host})
		if err != nil {
			return nil, err
		}
		if len(unknown) > 0 {
			out[link] = true
		}
	}
	return out, nil
}

func git(dir string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.quotePath=off"}, args...)...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
