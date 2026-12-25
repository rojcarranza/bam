package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestErrorBlocksPatterns(t *testing.T) {
	cases := map[string]string{
		"│ Error: creating S3 Bucket (bam-artifacts): BucketAlreadyExists":     "error",
		"Error: UPGRADE FAILED: another operation is in progress":              "error",
		"fatal: [web-01]: FAILED! => {\"msg\": \"unreachable\"}":               "fatal",
		"fatal: could not read Username for 'https://example.com'":             "fatal",
		"[ERROR] Failed to execute goal on project app":                        "maven",
		"FAILURE: Build failed with an exception.":                             "gradle",
		"--- FAIL: TestLogin (0.01s)":                                          "go-test",
		"FAIL: test_login (tests.test_auth.LoginTest)":                         "unittest",
		"ERROR: test_db (tests.test_db.DbTest)":                                "unittest",
		"FAILED tests/test_auth.py::test_login - AssertionError":               "pytest",
		"npm ERR! code ELIFECYCLE":                                             "npm",
		"panic: runtime error: index out of range":                             "panic",
		"Traceback (most recent call last):":                                   "traceback",
		"java.lang.IllegalStateException: no agent":                            "exception",
		"ValueError: bad input":                                                "exception",
		"Failing task since return code of [terraform] was 1 while expected 0": "bamboo-task",
		"\x1b[31m│\x1b[0m \x1b[1m\x1b[31mError: \x1b[0mtimeout":                "error",
	}
	for line, want := range cases {
		got := ErrorBlocks([]string{line}, 0)
		if assert.Len(t, got, 1, line) {
			assert.Equal(t, want, got[0].Pattern, line)
		}
	}
	for _, line := range []string{"Starting integration tests", "0 errors, 0 warnings", "error handling enabled", "ok  example.com/app 0.2s", "FAILED (failures=1)"} {
		assert.Empty(t, ErrorBlocks([]string{line}, 0), line)
	}
}

func TestErrorBlocksContextAndDedupe(t *testing.T) {
	lines := []string{
		"terraform apply -auto-approve tfplan", // 1
		"aws_s3_bucket.artifacts: Creating...", // 2
		"Error: BucketAlreadyExists",           // 3
		"",                                     // 4
		"Error: BucketAlreadyExists",           // 5
		"retrying",                             // 6
		"Failing task since return code of [terraform] was 1 while expected 0", // 7
	}
	got := ErrorBlocks(lines, 1)
	assert.Equal(t, []ErrorBlock{
		{Line: 3, Text: "Error: BucketAlreadyExists", Pattern: "error", Start: 2, Context: lines[1:4], Count: 2},
		{Line: 7, Text: lines[6], Pattern: "bamboo-task", Start: 6, Context: lines[5:7], Count: 1},
	}, got)
}

func TestErrorBlocksNegativeContextIsNone(t *testing.T) {
	b := ErrorBlocks([]string{"start", "Error: boom", "end"}, -2)
	if assert.Len(t, b, 1) {
		assert.Equal(t, []string{"Error: boom"}, b[0].Context)
	}
}

// Issue #59: Bamboo's own error lines are errors too. They name the cause when
// no tool's line does; a tool's line wins, because progress goes to stderr too.
func TestErrorOutputNamesTheCauseWhenNoToolDoes(t *testing.T) {
	const failing = "Failing task since return code of [/opt/agent/deploy.sh] was 127 while expected 0"
	for name, c := range map[string]struct {
		lines  []string
		stderr []int
		want   []ErrorBlock
	}{
		"the last one before the failing task": {
			lines:  []string{"Cloning into 'manifests'...", "Rendering", "deploy.sh: line 14: kubectl: command not found", failing, "Unable to publish artifact"},
			stderr: []int{0, 2, 4},
			want: []ErrorBlock{
				{Line: 3, Text: "deploy.sh: line 14: kubectl: command not found", Pattern: "bamboo-error", Start: 3, Context: []string{"deploy.sh: line 14: kubectl: command not found"}, Count: 1},
				{Line: 4, Text: failing, Pattern: "bamboo-task", Start: 4, Context: []string{failing}, Count: 1},
			},
		},
		"not a blank line or a shell trace": {
			lines:  []string{"error: the path \"app.yaml\" does not exist", "error: the path \"app.yaml\" does not exist", "+ exit 1", "", failing},
			stderr: []int{0, 1, 2, 3},
			want: []ErrorBlock{
				{Line: 2, Text: "error: the path \"app.yaml\" does not exist", Pattern: "bamboo-error", Start: 2, Context: []string{"error: the path \"app.yaml\" does not exist"}, Count: 2},
				{Line: 5, Text: failing, Pattern: "bamboo-task", Start: 5, Context: []string{failing}, Count: 1},
			},
		},
		"a tool's line wins": {
			lines:  []string{"Cloning into 'manifests'...", "Error: BucketAlreadyExists", "with aws_s3_bucket.artifacts"},
			stderr: []int{0, 1, 2},
			want:   []ErrorBlock{{Line: 2, Text: "Error: BucketAlreadyExists", Pattern: "error", Start: 2, Context: []string{"Error: BucketAlreadyExists"}, Count: 1}},
		},
		"no failing task line": {
			lines:  []string{"cp: cannot stat 'dist': No such file or directory", "done"},
			stderr: []int{0},
			want:   []ErrorBlock{{Line: 1, Text: "cp: cannot stat 'dist': No such file or directory", Pattern: "bamboo-error", Start: 1, Context: []string{"cp: cannot stat 'dist': No such file or directory"}, Count: 1}},
		},
	} {
		p := logsProvider()
		p.Logs["PROJ-BUILD12-INT-44"] = c.lines
		marks := make([]bool, len(c.lines))
		for _, i := range c.stderr {
			marks[i] = true
		}
		p.LogStderr = map[string][]bool{"PROJ-BUILD12-INT-44": marks}
		inv, err := newService(t, p).Investigate(bg, failedBuild(), InvestigateOptions{})
		require.NoError(t, err, name)
		assert.Equal(t, c.want, inv.Jobs[1].Errors, name)
		assert.Equal(t, c.want[0].Text+" (job INT)", inv.LikelyCause, name)
	}
}
