//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/toolcfg"
)

// labBuild is what TestLab reads of a build in bam's JSON.
type labBuild struct {
	Key    string `json:"key"`
	Number int    `json:"number"`
	State  string `json:"state"`
	Reason string `json:"reason"`
	Stages []struct {
		Name  string `json:"name"`
		State string `json:"state"`
		Jobs  []struct {
			Key   string `json:"key"`
			State string `json:"state"`
		} `json:"jobs"`
	} `json:"stages"`
	FailedTests       []string `json:"failed_tests"`
	FailedTestDetails []struct {
		Name    string `json:"name"`
		Message string `json:"message"`
	} `json:"failed_test_details"`
}

// labNode is one build of bam build tree --json.
type labNode struct {
	PlanKey  string    `json:"plan_key"`
	Status   string    `json:"status"`
	Build    *labBuild `json:"build"`
	Children []labNode `json:"children"`
}

func (n labNode) child(t *testing.T, plan string) labNode {
	t.Helper()
	i := slices.IndexFunc(n.Children, func(c labNode) bool { return c.PlanKey == plan })
	if i < 0 {
		t.Fatalf("%s has no child %s: %+v", n.PlanKey, plan, n.Children)
	}
	return n.Children[i]
}

func decode[T any](t *testing.T, doc string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, doc)
	}
	return v
}

// labConfig is the .bam.yaml bam runs the lab with. treeChildren are the
// plans listed under TREE.
func labConfig(project string, treeChildren ...string) string {
	for i, c := range treeChildren {
		treeChildren[i] = project + "-" + c
	}
	return fmt.Sprintf(`version: 1
projects: [%[1]s]
children:
  %[1]s-TREE: [%[2]s]
  %[1]s-OK: [%[1]s-LEAF]
targets:
  vars:
    plan: %[1]s-VARS
    required: [release]
    options:
      env: [dev, stage, prod]
`, project, strings.Join(treeChildren, ", "))
}

// newest is the number of plan's newest build in any state, 0 without one.
func (e env) newest(t *testing.T, plan string) int {
	t.Helper()
	body, status, err := e.get("/rest/api/latest/result/" + plan + "?includeAllStates=true&max-result=1")
	if err != nil || status != 200 {
		t.Fatalf("newest build of %s: status %d: %v", plan, status, err)
	}
	doc := decode[struct {
		Results struct {
			Result []struct {
				Number int `json:"buildNumber"`
			} `json:"result"`
		} `json:"results"`
	}](t, string(body))
	if len(doc.Results.Result) == 0 {
		return 0
	}
	return doc.Results.Result[0].Number
}

// labWait bounds every build TestLab follows. The longest, a whole TREE on
// one agent, takes about five minutes.
const labWait = "15m"

// Intent (issue #67): bam is checked against real builds whose outcome is
// known before they run, not only by exit code. The outcomes are those of
// toolcfg.LabPlans.
func TestLab(t *testing.T) {
	if *labProject == "" {
		t.Skip("pass -lab KEY, the project that holds the lab plans, e.g. make e2e ARGS='-lab LAB'")
	}
	e := labEnv(t, "", "")
	if err := toolcfg.CheckLab(e.get, *labProject); err != nil {
		t.Fatalf("nothing was triggered: %v", err)
	}
	key := func(plan string) string { return *labProject + "-" + plan }
	e.config(t, labConfig(*labProject, "OK", "FLAKY", "SLOW", "ORPHAN"))

	// A watch ends one quiet minute after its last build, in case Bamboo starts
	// a child. FAIL has nothing to do with the VARS build, so the two share it.
	other := e
	other.dir = t.TempDir()
	failing := other.start("run", key("FAIL"), "--watch", "--timeout", labWait)

	// The lab's own db_password is "changeme"; the other value is this test's.
	const planValue, runValue = "changeme", "lab-e2e-value"
	var ran string // all that bam printed about the VARS build
	t.Run("variable rules", func(t *testing.T) {
		run := e.bam(t)
		before := e.newest(t, key("VARS"))
		if code, _, stderr := run("run", "vars"); code != 2 || !strings.Contains(stderr, "release") {
			t.Errorf("without the required release: exit %d, want 2 and a message naming it", code)
		}
		code, _, stderr := run("run", "vars", "--var", "release=1.2", "--var", "env=qa")
		if code != 2 || !strings.Contains(stderr, "dev, stage, prod") {
			t.Errorf("with env=qa: exit %d, want 2 and a message listing dev, stage, prod", code)
		}
		if after := e.newest(t, key("VARS")); after != before {
			t.Errorf("a refused run triggered build %d", after)
		}

		code, out, stderr := run("run", "vars", "--var", "release=1.2", "--var", "env=stage", "--var", "db_password="+runValue,
			"--watch", "--timeout", labWait, "--debug")
		if code != 0 {
			t.Fatalf("run vars exited %d, want 0", code)
		}
		_, log, logErr := run("logs", "--last")
		for _, want := range []string{"bamboo_release=1.2", "bamboo_env=stage", "bamboo_outcome=pass"} {
			if !strings.Contains(log, want) {
				t.Errorf("the build did not get %s", want)
			}
		}
		ran = out + stderr + log + logErr
	})

	t.Run("masking", func(t *testing.T) {
		if ran == "" {
			t.Skip("the variable rules subtest ran no build")
		}
		run := e.bam(t)
		if !strings.Contains(ran, "bamboo_db_password=********") {
			t.Errorf("the log does not print db_password as ********")
		}
		_, vars, varsErr := run("plan", "vars", key("VARS"), "--json")
		if !strings.Contains(vars, `"db_password"`) || !strings.Contains(vars, "********") {
			t.Errorf("plan vars does not list db_password as ********")
		}
		_, show, showErr := run("build", "show", "--last", "--json")
		_, from, fromErr := run("run", "vars", "--from", "last", "--dry-run", "--json")
		for name, text := range map[string]string{"run --debug or logs": ran, "plan vars": vars + varsErr, "build show": show + showErr, "run --from": from + fromErr} {
			for _, secret := range []string{planValue, runValue} {
				if strings.Contains(text, secret) {
					t.Errorf("%s prints the value of db_password", name)
				}
			}
		}
	})

	t.Run("whole log of a failed build", func(t *testing.T) {
		if code := failing.wait(t); code != 1 {
			t.Fatalf("run %s exited %d, want 1", key("FAIL"), code)
		}
		code, log, _ := other.bam(t)("logs", "--last")
		if code != 0 {
			t.Fatalf("logs exited %d", code)
		}
		inOrder(t, log, "tick 1/3", "tick 2/3", "tick 3/3", "deliberate failure ("+key("FAIL")+")")
		if b := other.build(t, "--last"); b.State != "failed" || len(b.FailedTests) != 0 {
			t.Errorf("%s is %s with failed tests %v, want failed and none", b.Key, b.State, b.FailedTests)
		}
	})

	t.Run("follow and cancel", func(t *testing.T) {
		run := e.bam(t)
		code, out, _ := run("run", key("SLOW"), "--json")
		if code != 0 {
			t.Fatalf("run %s exited %d", key("SLOW"), code)
		}
		slow := decode[labBuild](t, out).Key
		// Bamboo drops a triggered child while a build of its plan runs, so a
		// SLOW build left behind would cost TREE its own.
		t.Cleanup(func() { e.execute([]string{"build", "cancel", slow}, io.Discard, io.Discard) })
		watch := e.start("watch", slow, "--no-tui")
		await(t, watch, "running")
		follow := e.start("logs", slow, "--job", "ONE", "--follow")
		await(t, follow, "tick 3/30")
		if b := e.build(t, slow); b.State != "running" {
			t.Errorf("%s is %s while its log is followed, want running", slow, b.State)
		}
		if code, out, _ := run("build", "cancel", slow, "--json"); code != 0 || !decode[struct{ Stopped bool }](t, out).Stopped {
			t.Fatalf("cancel exited %d and did not stop %s", code, slow)
		}
		if code := follow.wait(t); code != 0 {
			t.Errorf("logs --follow exited %d after the cancel, want 0", code)
		}
		if code := watch.wait(t); code != 1 {
			t.Errorf("watch exited %d after the cancel, want 1", code)
		}
		inOrder(t, follow.out.String(), "tick 1/30", "tick 2/30", "tick 3/30")
		if strings.Contains(follow.out.String(), "tick 30/30") {
			t.Errorf("%s ran its first stage to the end, so the cancel stopped nothing", slow)
		}
		b := e.build(t, slow)
		if b.State != "stopped" {
			t.Errorf("%s is %s after the cancel, want stopped", slow, b.State)
		}
		for _, s := range b.Stages[1:] {
			if s.State != "not_built" {
				t.Errorf("stage %s is %s after the cancel, want not_built", s.Name, s.State)
			}
		}
		if code, out, _ := run("build", "cancel", slow, "--json"); code != 0 || decode[struct{ Stopped bool }](t, out).Stopped {
			t.Errorf("a second cancel exited %d, want 0 with nothing stopped", code)
		}
	})

	var root, flaky string // the TREE build, and the FLAKY build it triggered
	t.Run("tree", func(t *testing.T) {
		run := e.bam(t)
		if code, _, _ := run("run", key("TREE"), "--watch", "--timeout", labWait); code != 1 {
			t.Fatalf("run %s --watch exited %d, want 1: FLAKY fails its first attempt", key("TREE"), code)
		}
		code, out, _ := run("build", "tree", "--last", "--json")
		if code != 1 {
			t.Errorf("build tree exited %d, want 1", code)
		}
		doc := decode[struct {
			State string  `json:"state"`
			Root  labNode `json:"root"`
		}](t, out)
		if doc.State != "failed" || doc.Root.PlanKey != key("TREE") || doc.Root.Status != "success" {
			t.Fatalf("tree %s with root %s %s, want failed with %s success", doc.State, doc.Root.PlanKey, doc.Root.Status, key("TREE"))
		}
		root = doc.Root.Build.Key
		if len(doc.Root.Children) != 4 {
			t.Errorf("%d children, want OK, FLAKY, SLOW and ORPHAN", len(doc.Root.Children))
		}
		ok := doc.Root.child(t, key("OK"))
		leaf := ok.child(t, key("LEAF"))
		for want, n := range map[string]labNode{"OK success": ok, "LEAF success": leaf, "SLOW success": doc.Root.child(t, key("SLOW")),
			"FLAKY failed": doc.Root.child(t, key("FLAKY")), "ORPHAN not_run": doc.Root.child(t, key("ORPHAN"))} {
			if got := strings.TrimPrefix(n.PlanKey, *labProject+"-") + " " + n.Status; got != want {
				t.Errorf("tree has %s, want %s", got, want)
			}
		}
		if leaf.Build != nil && leaf.Build.Reason != "Child of "+ok.Build.Key {
			t.Errorf("LEAF's reason is %q, want child of %s", leaf.Build.Reason, ok.Build.Key)
		}
		if orphan := doc.Root.child(t, key("ORPHAN")); orphan.Build != nil {
			t.Errorf("ORPHAN has build %s, want none", orphan.Build.Key)
		}
		if b := doc.Root.child(t, key("FLAKY")).Build; b != nil {
			flaky = b.Key
		}
	})

	t.Run("whole logs of every job", func(t *testing.T) {
		if root == "" {
			t.Skip("the tree subtest did not finish")
		}
		_, out, _ := e.bam(t)("logs", key("SLOW"), "--json")
		logs := decode[[]struct {
			Stage string   `json:"stage"`
			Lines []string `json:"lines"`
		}](t, out)
		if len(logs) != 3 {
			t.Fatalf("logs of %d jobs, want 3", len(logs))
		}
		for _, l := range logs {
			var ticks []string
			for k := 1; k <= 30; k++ {
				ticks = append(ticks, fmt.Sprintf("tick %d/30", k))
			}
			inOrder(t, strings.Join(l.Lines, "\n"), append(ticks, key("SLOW")+" passed")...)
		}
	})

	t.Run("failed tests", func(t *testing.T) {
		if flaky == "" {
			t.Skip("the tree subtest found no FLAKY build")
		}
		wantFailedTests(t, e.build(t, flaky))
		code, out, _ := e.bam(t)("build", "show", flaky)
		if code != 0 || !strings.Contains(out, "parses_config") || !strings.Contains(out, "talks_to_bamboo") || strings.Contains(out, "compiles") {
			t.Errorf("build show does not name the two failed tests alone")
		}
	})

	t.Run("rerun to green", func(t *testing.T) {
		if flaky == "" {
			t.Skip("the tree subtest found no FLAKY build")
		}
		run := e.bam(t)
		// ORPHAN never runs, and a child that did not run fails the tree.
		e.config(t, labConfig(*labProject, "OK", "FLAKY", "SLOW"))
		if code, _, _ := run("build", "tree", root, "--rerun-failed", "--yes"); code != 0 {
			t.Fatalf("build tree --rerun-failed exited %d, want 0: a restarted FLAKY passes", code)
		}
		code, out, _ := run("build", "tree", root, "--json")
		doc := decode[struct {
			State string  `json:"state"`
			Root  labNode `json:"root"`
		}](t, out)
		if code != 0 || doc.State != "success" {
			t.Errorf("tree is %s (exit %d) after the rerun, want success", doc.State, code)
		}
		if n := doc.Root.child(t, key("FLAKY")); n.Status != "success" || n.Build == nil || n.Build.Key != flaky {
			t.Errorf("FLAKY is %s, want %s itself restarted to success", n.Status, flaky)
		}
	})
}

// wantFailedTests checks a first FLAKY attempt: two of its three tests fail,
// each with its own message.
func wantFailedTests(t *testing.T, b labBuild) {
	t.Helper()
	if len(b.FailedTests) != 2 || len(b.FailedTestDetails) != 2 {
		t.Fatalf("%s has failed tests %v, want parses_config and talks_to_bamboo", b.Key, b.FailedTests)
	}
	for _, name := range []string{"parses_config", "talks_to_bamboo"} {
		if !slices.ContainsFunc(b.FailedTestDetails, func(d struct {
			Name    string `json:"name"`
			Message string `json:"message"`
		}) bool {
			return strings.HasSuffix(d.Name, name) && strings.Contains(d.Message, name+" failed on purpose")
		}) {
			t.Errorf("%s has no failed test %s with its message: %+v", b.Key, name, b.FailedTestDetails)
		}
	}
}

// build reads a build with bam build show.
func (e env) build(t *testing.T, arg string) labBuild {
	t.Helper()
	code, out, _ := e.bam(t)("build", "show", arg, "--json")
	if code != 0 {
		t.Fatalf("build show %s exited %d", arg, code)
	}
	return decode[labBuild](t, out)
}

// inOrder checks that text holds the parts, each after the one before it.
func inOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	rest := text
	for _, p := range parts {
		i := strings.Index(rest, p)
		if i < 0 {
			t.Errorf("no %q after the parts before it in:\n%s", p, text)
			return
		}
		rest = rest[i+len(p):]
	}
}

// await waits for a running bam to print text.
func await(t *testing.T, l liveBam, text string) {
	t.Helper()
	select {
	case <-l.out.saw(text):
	case code := <-l.done:
		t.Fatalf("bam exited %d before printing %q:\n%s", code, text, l.out)
	case <-time.After(5 * time.Minute):
		t.Fatalf("bam did not print %q in 5 minutes:\n%s", text, l.out)
	}
}

func (l liveBam) wait(t *testing.T) int {
	t.Helper()
	select {
	case code := <-l.done:
		t.Logf("exit %d:\n%s", code, l.out)
		return code
	case <-time.After(5 * time.Minute):
		t.Fatalf("bam did not end in 5 minutes:\n%s", l.out)
		return -1
	}
}
