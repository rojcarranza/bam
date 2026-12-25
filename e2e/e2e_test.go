//go:build e2e

// Package e2e runs bam against a real Bamboo. The server and its token come
// from your bam configuration (the alias in ~/.config/bam/config.yaml and
// the token stored by "bam login"); the plan comes from a flag or from a
// configured target. Each test triggers builds only when its flag is given,
// so name plans that are safe to run.
//
//	make e2e ARGS='-lab LAB'
//	make e2e ARGS='-target smoke'
//	make e2e ARGS='-server lab -plan LAB-SMOKE -revision abc1234'
//	make e2e ARGS='-test.run TestSetSmoke -set-plans LAB-LEAF,LAB-VARS'
//
// The flags go to the test binary, so go test's own need the test. prefix, as
// in -test.run TestLab/tree.
package e2e

import (
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strings"
	"testing"
)

var (
	serverAlias  = flag.String("server", "", "server alias (default: the one bam would use in this directory)")
	targetName   = flag.String("target", "", "configured target to take the plan key from")
	planKey      = flag.String("plan", "", "plan key that is safe to run (wins over -target)")
	revision     = flag.String("revision", "", "an older commit of the plan's repository; runs the plan at it and checks the build used it")
	setPlans     = flag.String("set-plans", "", "two or more comma-separated plan keys that succeed and are safe to run; TestSetSmoke runs them as a set")
	labProject   = flag.String("lab", "", "project key of the lab plans (internal/toolcfg.LabPlans); TestLab runs them and checks each one's fixed outcome")
	setRerunPlan = flag.String("set-rerun-plan", "", "plan key whose build fails, safe to run; TestSetRerunSmoke runs it as a set and reruns it")
)

func TestSmoke(t *testing.T) {
	if *planKey == "" && *targetName == "" {
		t.Skip("pass -plan KEY or -target NAME, e.g. make e2e ARGS='-target smoke'")
	}
	e := labEnv(t, *planKey, *targetName)
	run, plan := e.bam(t), e.plan

	if code, out, _ := run("whoami"); code != 0 || !strings.Contains(out, "env") {
		t.Fatalf("whoami failed")
	}
	if code, _, _ := run("doctor", "--plan", plan); code != 0 {
		t.Fatalf("doctor failed")
	}
	for _, args := range [][]string{{"plan", "show", plan}, {"plan", "vars", plan}, {"build", "list", plan}, {"build", "list", plan, "--json"}} {
		if code, _, _ := run(args...); code != 0 {
			t.Fatalf("%v failed", args)
		}
	}
	code, _, _ := run("run", plan, "--watch", "--timeout", "20m")
	if code != 0 && code != 1 {
		t.Fatalf("run --watch exited %d; want 0 or 1 (the build result)", code)
	}
	if code, out, _ := run("url", "--last"); code != 0 || !strings.Contains(out, "/browse/") {
		t.Fatalf("url --last failed")
	}
	if code, _, _ := run("logs", "--last"); code != 0 {
		t.Fatalf("logs --last failed")
	}
	if *revision != "" {
		code, _, _ := run("run", plan, "--revision", *revision, "--watch", "--timeout", "20m")
		if code != 0 && code != 1 {
			t.Fatalf("run --revision --watch exited %d; want 0 or 1", code)
		}
		code, out, _ := run("build", "show", "--last", "--json")
		if code != 0 || !strings.Contains(out, `"revision": "`+*revision) {
			t.Fatalf("build show --last does not report revision %s", *revision)
		}
		// The build just run is a custom build, so --from last picks it.
		code, out, _ = run("run", plan, "--from", "last", "--revision", "from", "--dry-run", "--json")
		if code != 0 {
			t.Fatalf("run --revision from --dry-run exited %d", code)
		}
		var doc struct {
			Revision     string `json:"revision"`
			RevisionFrom string `json:"revision_from"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.RevisionFrom == "" || !strings.HasPrefix(doc.Revision, *revision) {
			t.Fatalf("run --revision from did not reuse revision %s: %s", *revision, out)
		}
	}
}

// TestSetSmoke runs the -set-plans plans as a set and requires every run of it
// to succeed. Each plan is one stage, except that the first two share the first
// stage and the first one runs again in the second, with another value of a
// variable it ignores. No stage starts a plan twice: a Bamboo plan allows one
// build at a time unless it is set otherwise, and refuses the second.
func TestSetSmoke(t *testing.T) {
	if *setPlans == "" {
		t.Skip("pass -set-plans KEY1,KEY2, e.g. make e2e ARGS='-test.run TestSetSmoke -set-plans LAB-LEAF,LAB-VARS'")
	}
	plans := strings.Split(*setPlans, ",")
	for i := range plans {
		plans[i] = strings.TrimSpace(plans[i])
	}
	if len(plans) < 2 || plans[0] == plans[1] {
		t.Fatalf("-set-plans %s: name at least two plans, the first two different", *setPlans)
	}
	e := labEnv(t, "", "")
	run := e.bam(t)
	var yaml strings.Builder
	yaml.WriteString("version: 1\ntargets:\n")
	for i, plan := range plans {
		fmt.Fprintf(&yaml, "  run%d: {plan: %s}\n", i+1, plan)
	}
	stages := []string{"[{target: run1, matrix: [{bam_e2e: a}]}, run2]", "[{target: run1, matrix: [{bam_e2e: b}]}]"}
	want := [][]string{{"run1[bam_e2e=a]", "run2"}, {"run1[bam_e2e=b]"}}
	for i := 3; i <= len(plans); i++ {
		stages = append(stages, fmt.Sprintf("[run%d]", i))
		want = append(want, []string{fmt.Sprintf("run%d", i)})
	}
	fmt.Fprintf(&yaml, "sets:\n  e2e-train:\n    timeout: 40m\n    stages: [%s]\n", strings.Join(stages, ", "))
	e.config(t, yaml.String())

	if code, out, _ := run("set", "run", "e2e-train", "--dry-run"); code != 0 || !strings.Contains(out, "dry run") {
		t.Fatalf("set run --dry-run failed")
	}
	setCode, out, _ := run("set", "run", "e2e-train", "--json")
	if setCode != 0 {
		t.Fatalf("set run exited %d; want 0, every build successful", setCode)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || last["type"] != "set_done" {
		t.Fatalf("last NDJSON line is not set_done: %s", lines[len(lines)-1])
	}
	code, out, _ := run("set", "status", "--json")
	if code != 0 {
		t.Fatalf("set status failed")
	}
	var rec struct {
		Status string `json:"status"`
		Stages []struct {
			Runs []struct {
				Name     string `json:"name"`
				BuildKey string `json:"build_key"`
				State    string `json:"state"`
			} `json:"runs"`
		} `json:"stages"`
	}
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatalf("set status --json: %v", err)
	}
	var got [][]string
	for _, stage := range rec.Stages {
		var names []string
		for _, r := range stage.Runs {
			names = append(names, r.Name)
			if r.State != "success" || r.BuildKey == "" {
				t.Errorf("run %s is %q with build %q; want success and a build", r.Name, r.State, r.BuildKey)
			}
		}
		got = append(got, names)
	}
	if rec.Status != "successful" || !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("set %s with runs %v; want successful with %v", rec.Status, got, want)
	}
}

func TestSetRerunSmoke(t *testing.T) {
	if *setRerunPlan == "" {
		t.Skip("pass -set-rerun-plan KEY (a plan whose build fails), e.g. make e2e ARGS='-test.run TestSetRerunSmoke -set-rerun-plan LAB-FLAKY'")
	}
	e := labEnv(t, "", "")
	run := e.bam(t)
	yaml := fmt.Sprintf("version: 1\ntargets:\n  flaky: {plan: %s}\nsets:\n  e2e-rerun:\n    timeout: 40m\n    stages: [[flaky]]\n", *setRerunPlan)
	e.config(t, yaml)

	if code, _, _ := run("set", "run", "e2e-rerun"); code != 1 {
		t.Skipf("set run exited %d; the plan did not fail, so there is nothing to rerun", code)
	}
	_, before, _ := run("set", "status", "--json")
	code, _, _ := run("set", "rerun", "--failed", "--json")
	if code != 0 && code != 1 {
		t.Fatalf("set rerun --failed exited %d; want 0 or 1 (the set result)", code)
	}
	_, after, _ := run("set", "status", "--json")
	var b, a struct {
		Stages []struct {
			Runs []struct {
				BuildKey string `json:"build_key"`
				Reruns   int    `json:"reruns"`
			} `json:"runs"`
		} `json:"stages"`
	}
	if json.Unmarshal([]byte(before), &b) != nil || json.Unmarshal([]byte(after), &a) != nil {
		t.Fatalf("set status --json is not JSON")
	}
	if a.Stages[0].Runs[0].Reruns != 1 || a.Stages[0].Runs[0].BuildKey != b.Stages[0].Runs[0].BuildKey {
		t.Fatalf("want the same build rerun once: before %+v, after %+v", b.Stages[0].Runs[0], a.Stages[0].Runs[0])
	}
}
