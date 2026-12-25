package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rojcarranza/bam/internal/toolcfg"
)

// notFromLab are the recordings no lab plan can produce, each with what it
// needs instead. A -lab run leaves them as they are.
var notFromLab = map[string]string{
	"plans_page1.json":                     "a project of more than 25 plans; -probe-plans records it",
	"plans_page2.json":                     "a project of more than 25 plans; -probe-plans records it",
	"plans_page2_index.json":               "a project of more than 25 plans; -probe-plans records it",
	"plans_all_page2.json":                 "a server of more than 25 plans; -probe-plans records it",
	"plans_latest_active.json":             "a running build of a plan branch",
	"vcsBranches.json":                     "a repository whose branch names may be published",
	"children_dependency_child_other.json": "a second project whose plan names may be published; -probe-children records it",
	"agents_one_remote.json":               "the server's agents, not a plan",
	"agent_detail_executable_jobs.json":    "the server's agents, not a plan",
	"agent_enable.json":                    "switching an agent of the server",
	"agent_disable.json":                   "switching an agent of the server",
	"agent_switch_forbidden.json":          "a token that may not switch agents",
	"queue_jobs_waiting.json":              "jobs that wait for an agent",
	"log_entries_stderr.json":              "a job that writes to its error output",
	"result_queued_hold.json":              "a job that waits for a busy agent",
	"result_queued_nocap.json":             "a job no agent can run",
}

// labTries is how often a lab run reads a build before it gives up: at two
// seconds apart, 15 minutes, since all the lab's builds may share one agent.
const labTries = 450

func (r *recorder) get(path string) ([]byte, int, error) {
	return r.call(http.MethodGet, path, nil)
}

// recordLab records every fixture a lab project produces, each from the plan
// whose outcome it needs. It runs TREE first: that starts OK, LEAF, FLAKY and
// SLOW, and a finished SLOW build is what gives the next one an estimate.
func (r *recorder) recordLab(project, as string) error {
	if err := toolcfg.CheckLab(r.get, project); err != nil {
		return err
	}
	r.only = project
	plan := func(short string) string { return project + "-" + short }

	_, tree, err := r.trigger(plan("TREE"))
	if err != nil {
		return err
	}
	fmt.Printf("%s and the builds it starts run for about four minutes\n", tree)
	if err := r.waitState(tree, "Successful"); err != nil {
		return err
	}
	ok, err := r.childBuild(tree, plan("OK"), "Successful")
	if err != nil {
		return err
	}
	flaky, err := r.childBuild(tree, plan("FLAKY"), "Failed")
	if err != nil {
		return err
	}
	if _, err := r.childBuild(tree, plan("SLOW"), "Successful"); err != nil {
		return err
	}
	if _, err := r.childBuild(ok, plan("LEAF"), "Successful"); err != nil {
		return err
	}
	if r.scrub.Names, err = r.placeholderNames(project, ok, as); err != nil {
		return err
	}
	if err := r.updateDenylist(); err != nil {
		return err
	}

	if err := r.recordPlan(project, plan("OK"), ok); err != nil {
		return err
	}
	if err := r.recordChildren(plan("TREE"), tree); err != nil {
		return err
	}
	if err := r.recordFailed(flaky); err != nil {
		return err
	}
	if err := r.clear("result_restart_*.json"); err != nil {
		return err
	}
	if err := r.rerun(plan("FLAKY"), flaky); err != nil {
		return err
	}
	_, vars, err := r.trigger(plan("VARS"))
	if err != nil {
		return err
	}
	if err := r.waitState(vars, "Successful"); err != nil {
		return err
	}
	if err := r.recordVariables(plan("VARS"), vars); err != nil {
		return err
	}
	if err := r.recordTriggerAndStop(plan("SLOW")); err != nil {
		return err
	}
	if err := r.probeRun(plan("LEAF")); err != nil {
		return err
	}
	// The search matches a term against "project name - plan name".
	name, err := r.projectName(project)
	if err != nil {
		return err
	}
	for _, s := range [][2]string{{"plan_search_none.json", "zzznomatch"}, {"plan_search_one.json", "Orphan"}, {"plan_search_two.json", name}} {
		if err := r.record(s[0], http.MethodGet, "/rest/api/latest/search/plans",
			url.Values{"searchTerm": {s[1]}, "fuzzy": {"true"}, "max-result": {"100"}}); err != nil {
			return err
		}
	}
	fmt.Println("kept from earlier recordings, because the lab has no plan for them:")
	for _, file := range slices.Sorted(maps.Keys(notFromLab)) {
		fmt.Printf("  %-38s needs %s\n", file, notFromLab[file])
	}
	return nil
}

// waitState waits for build to finish and returns an error unless it ended in
// the state its lab plan guarantees.
func (r *recorder) waitState(build, want string) error {
	_, state, err := r.waitFinished(build)
	if err != nil {
		return err
	}
	if state != want {
		return fmt.Errorf("%s ended %s; the lab plan guarantees %s", build, state, want)
	}
	return nil
}

// childBuild waits for the build of plan that parent triggered, and for that
// build to end in state want.
func (r *recorder) childBuild(parent, plan, want string) (string, error) {
	for range r.tries {
		body, status, err := r.call(http.MethodGet, "/rest/api/latest/result/"+plan,
			url.Values{"expand": {"results.result"}, "max-result": {"25"}, "includeAllStates": {"true"}})
		if err == nil && status == http.StatusOK {
			keys, err := childResults(body, parent)
			if err != nil {
				return "", err
			}
			if len(keys) > 0 {
				return keys[0], r.waitState(keys[0], want)
			}
		}
		time.Sleep(r.every)
	}
	return "", fmt.Errorf("%s triggered no build of %s", parent, plan)
}

// clear removes recordings of an earlier run that a new one may not replace,
// because how many it writes is up to the server.
func (r *recorder) clear(pattern string) error {
	old, err := filepath.Glob(filepath.Join(r.out, pattern))
	if err != nil {
		return err
	}
	for _, f := range old {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	return nil
}

// serverLists are the lists in which Bamboo answers for the whole server, so
// they name projects that have nothing to do with the lab.
var serverLists = [][2]string{{"projects", "project"}, {"plans", "plan"}, {"results", "result"}, {"dependencies", "plan"}, {"", "searchResults"}}

// keepProject drops the entries of other projects from a server-wide list,
// and corrects the list's own count. A body without such a list is unchanged.
func keepProject(body []byte, project string) ([]byte, error) {
	var root map[string]any
	if json.Unmarshal(body, &root) != nil {
		return body, nil // an array or no JSON at all: not one of the lists
	}
	for _, at := range serverLists {
		wrapper := root
		if at[0] != "" {
			wrapper, _ = root[at[0]].(map[string]any)
		}
		entries, ok := wrapper[at[1]].([]any)
		if !ok {
			continue
		}
		kept := slices.DeleteFunc(entries, func(e any) bool { return !inProject(e, project) })
		wrapper[at[1]] = kept
		for _, count := range []string{"size", "max-result"} {
			if _, ok := wrapper[count]; ok {
				wrapper[count] = len(kept)
			}
		}
	}
	return prettyJSON(root)
}

// inProject says whether a list entry is project itself or one of its plans
// or builds. An entry whose key cannot be read counts as another project's.
func inProject(entry any, project string) bool {
	e, _ := entry.(map[string]any)
	for _, field := range []string{"buildResultKey", "key", "id"} {
		if key, ok := e[field].(string); ok {
			return key == project || strings.HasPrefix(key, project+"-")
		}
	}
	return false
}
