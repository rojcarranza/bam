package app

import (
	"regexp"
	"strings"
)

// ErrorBlock is one error found in a job log, with the lines around it.
type ErrorBlock struct {
	Line    int      // 1-based line number of the error
	Text    string   // the error line, without terminal colors
	Pattern string   // name of the logPattern that matched
	Start   int      // 1-based line number of Context[0]
	Context []string // the error line and up to n lines either side
	Count   int      // times the same text appears in the log
}

// logPatterns are the error lines bam knows, by tool. The first match names
// the line; Bamboo's own "Failing task" line comes last because tools print
// the real cause before it.
var logPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"error", regexp.MustCompile(`^[\s│|]*Error: `)}, // Terraform, Helm, kubectl
	{"fatal", regexp.MustCompile(`^\s*fatal: `)},     // Ansible, git
	{"maven", regexp.MustCompile(`^\s*\[ERROR\] `)},
	{"gradle", regexp.MustCompile(`^FAILURE: `)},
	{"go-test", regexp.MustCompile(`^\s*--- FAIL: `)},
	{"unittest", regexp.MustCompile(`^(FAIL|ERROR): `)},
	{"pytest", regexp.MustCompile(`^(FAILED|ERROR) \S+::`)},
	{"npm", regexp.MustCompile(`^npm (ERR!|error) `)},
	{"panic", regexp.MustCompile(`^panic: `)},
	{"traceback", regexp.MustCompile(`^Traceback \(most recent call last\):`)},
	{"exception", regexp.MustCompile(`\b[\w.$]*(Exception|Error)(: |$)`)},
	{bambooTask, regexp.MustCompile(`^Failing task since return code`)},
}

const (
	bambooTask  = "bamboo-task"  // Bamboo's own line that a task failed
	bambooError = "bamboo-error" // a line Bamboo recorded as error output, named by no tool
)

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

// ErrorBlocks finds the error lines in a job log, in log order, so the first
// block is the likely cause. A text seen again only raises the first block's
// Count. Each block has n lines of context either side.
func ErrorBlocks(lines []string, n int) []ErrorBlock {
	clean := withoutColors(lines)
	var out []ErrorBlock
	seen := map[string]int{}
	for i, l := range clean {
		name := matchPattern(l)
		if name == "" {
			continue
		}
		text := strings.TrimSpace(l)
		if j, ok := seen[text]; ok {
			out[j].Count++
			continue
		}
		seen[text] = len(out)
		out = append(out, newErrorBlock(clean, i, n, name))
	}
	return out
}

func withoutColors(lines []string) []string {
	clean := make([]string, len(lines))
	for i, l := range lines {
		clean[i] = ansiRe.ReplaceAllString(l, "")
	}
	return clean
}

// newErrorBlock is the error on line i of clean, with n lines either side.
func newErrorBlock(clean []string, i, n int, pattern string) ErrorBlock {
	n = max(n, 0) // a negative context would slice backwards and panic
	from, to := max(0, i-n), min(len(clean), i+n+1)
	return ErrorBlock{
		Line: i + 1, Text: strings.TrimSpace(clean[i]), Pattern: pattern,
		Start: from + 1, Context: clean[from:to], Count: 1,
	}
}

// jobErrorBlocks is ErrorBlocks of a job's log, led by the job's error output
// when no tool named the error. Only then: tools also write progress and
// warnings there, and the whole of it would bury the line that matters.
func jobErrorBlocks(l JobLog, n int) []ErrorBlock {
	blocks := ErrorBlocks(l.Lines, n)
	end := len(l.Lines)
	for _, b := range blocks {
		if b.Pattern != bambooTask {
			return blocks
		}
		end = min(end, b.Line-1)
	}
	i := lastErrorOutput(l, end)
	if i < 0 {
		return blocks
	}
	clean := withoutColors(l.Lines)
	cause := newErrorBlock(clean, i, n, bambooError)
	for j, line := range clean {
		if j != i && strings.TrimSpace(line) == cause.Text {
			cause.Count++
		}
	}
	return append([]ErrorBlock{cause}, blocks...)
}

// lastErrorOutput is the index of the last error output line before end, the
// closest to the failure, or -1. A blank line says nothing, and neither does
// a "+ command" line, which is a shell's trace (set -x).
func lastErrorOutput(l JobLog, end int) int {
	for i := min(end, len(l.Stderr)) - 1; i >= 0; i-- {
		line := strings.TrimSpace(ansiRe.ReplaceAllString(l.Lines[i], ""))
		if l.Stderr[i] && line != "" && !strings.HasPrefix(line, "+ ") {
			return i
		}
	}
	return -1
}

func matchPattern(line string) string {
	for _, p := range logPatterns {
		if p.re.MatchString(line) {
			return p.name
		}
	}
	return ""
}
