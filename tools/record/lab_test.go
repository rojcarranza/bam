package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/rojcarranza/bam/internal/provider/bamboo"
	"github.com/rojcarranza/bam/internal/toolcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// identity is what a real server would leak into a recording.
type identity struct {
	project, projectName, repository, host, user, fullName string
	otherProject, otherName, otherPlan                     string // a project that is not the lab
}

var workLab = identity{
	project: "WORK", projectName: "work test lab", repository: "work-infra", host: "bamboo.lab.example:8085",
	user: "rsmith", fullName: "Rita Smith", otherProject: "PAYROLL", otherName: "payroll and pensions",
	otherPlan: "Yearly bonus",
}

type fakeBuild struct {
	plan, key, reason string
	life, state       string
	attempts, polls   int
	stopped           bool
}

// fakeLab is a Bamboo with the lab plans and one project that is not the
// lab's. A build moves on each time its result is read: queued, in progress,
// then the outcome its plan guarantees.
type fakeLab struct {
	identity
	agentOnline bool

	mu       sync.Mutex
	builds   []*fakeBuild
	requests []string
}

func (l *fakeLab) link(path string) map[string]string {
	return map[string]string{"href": "http://" + l.host + path, "rel": "self"}
}

func (l *fakeLab) queue(plan, reason string) *fakeBuild {
	n := 1
	for _, b := range l.builds {
		if b.plan == plan {
			n++
		}
	}
	b := &fakeBuild{plan: plan, key: fmt.Sprintf("%s-%d", plan, n), reason: reason, life: "Queued", state: "Unknown", attempts: 1}
	l.builds = append(l.builds, b)
	return b
}

func (l *fakeLab) build(key string) *fakeBuild {
	for _, b := range l.builds {
		if b.key == key || strings.HasPrefix(key, b.plan+"-JOB") && strings.HasSuffix(key, strings.TrimPrefix(b.key, b.plan)) {
			return b
		}
	}
	return nil
}

func (l *fakeLab) step(b *fakeBuild) {
	if b.life == "Finished" || b.life == "NotBuilt" {
		return
	}
	b.polls++
	short := strings.TrimPrefix(b.plan, l.project+"-")
	switch {
	case b.stopped:
		b.life = "NotBuilt"
	case b.polls < 2:
		b.life = "Queued"
	case b.polls < 4:
		b.life = "InProgress"
	default:
		b.life, b.state = "Finished", "Successful"
		if short == "FAIL" || short == "FLAKY" && b.attempts == 1 {
			b.state = "Failed"
		}
		for _, child := range map[string][]string{"TREE": {"OK", "FLAKY", "SLOW"}, "OK": {"LEAF"}}[short] {
			l.queue(l.project+"-"+child, fmt.Sprintf(`Child of <a href="http://%s/browse/%s">%s</a>`, l.host, b.key, b.key))
		}
	}
}

func (l *fakeLab) result(b *fakeBuild) map[string]any {
	number := strings.TrimPrefix(b.key, b.plan)
	return map[string]any{
		"key": b.key, "buildResultKey": b.key, "link": l.link("/rest/api/latest/result/" + b.key),
		"projectName": l.projectName, "lifeCycleState": b.life, "state": b.state, "buildState": b.state, "buildReason": b.reason,
		"vcsRevisions": map[string]any{"vcsRevision": []any{map[string]any{
			"repositoryName": l.repository, "vcsRevisionKey": "4f2a9c1d7e8b3a6f5c0d9e8b7a6f5c4d3e2b1a09"}}},
		"variables": map[string]any{"variable": []any{map[string]any{"name": "env", "value": "dev"}}},
		"stages": map[string]any{"stage": []any{map[string]any{"name": "Run", "results": map[string]any{"result": []any{
			map[string]any{"buildResultKey": b.plan + "-JOB" + number, "lifeCycleState": b.life, "state": b.state}}}}}},
		"testResults": map[string]any{"failedTests": map[string]any{"testResult": []any{}}},
		"logEntries":  map[string]any{"logEntry": []any{map[string]any{"log": "Build " + l.projectName, "unstyledLog": l.repository}}},
	}
}

func list(name, item string, entries []any) map[string]any {
	return map[string]any{name: map[string]any{"size": len(entries), "max-result": len(entries), "start-index": 0, item: entries}}
}

func (l *fakeLab) plans() []any {
	var out []any
	for _, short := range toolcfg.LabPlans {
		out = append(out, map[string]any{"key": l.project + "-" + short, "enabled": true, "name": l.projectName + " - " + short})
	}
	return out
}

func (l *fakeLab) foreign() map[string]any {
	key := l.otherProject + "-DEPLOY"
	return map[string]any{"key": key, "id": key, "buildResultKey": key + "-3", "projectName": l.otherName,
		"planName": l.otherPlan, "name": l.otherName + " - " + l.otherPlan, "lifeCycleState": "InProgress"}
}

func (l *fakeLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = append(l.requests, r.Method+" "+r.URL.Path)
	path := strings.TrimPrefix(r.URL.Path, "/rest/api/latest")
	last := path[strings.LastIndex(path, "/")+1:]
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	refuse := func(status int, message string) {
		w.WriteHeader(status)
		answer(map[string]any{"message": message, "status-code": status})
	}

	switch {
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/queue/"):
		b := l.queue(last, fmt.Sprintf(`Manual run by <a href="http://%s/browse/user/%s">%s</a>`, l.host, l.user, l.fullName))
		answer(map[string]any{"buildResultKey": b.key, "planKey": b.plan, "triggerReason": b.reason, "link": l.link("/rest/api/latest/result/" + b.key)})
	case r.Method == http.MethodPut && strings.HasPrefix(path, "/queue/"):
		b := l.build(last)
		if b.state != "Failed" {
			refuse(http.StatusBadRequest, "Build "+b.key+" cannot be restarted")
			return
		}
		b.life, b.state, b.polls = "Queued", "Unknown", 0
		b.attempts++
		answer(map[string]any{"buildResultKey": b.key, "planKey": b.plan, "link": l.link("/rest/api/latest/result/" + b.key)})
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/queue/"):
		l.build(last).stopped = true
		w.WriteHeader(http.StatusNoContent)
	case r.Method != http.MethodGet:
		w.WriteHeader(http.StatusMethodNotAllowed)
	case path == "/currentUser":
		answer(map[string]any{"name": l.user, "fullName": l.fullName, "email": l.user + "@" + "corp.example"})
	case path == "/info":
		answer(map[string]any{"version": "12.1.8"})
	case path == "/application.wadl":
		_, _ = w.Write([]byte(dependencyWADL))
	case path == "/agent":
		answer([]any{map[string]any{"id": 1, "name": "agent on " + l.host, "active": l.agentOnline, "enabled": true}})
	case path == "/project":
		answer(list("projects", "project", []any{
			map[string]any{"key": l.project, "name": l.projectName, "link": l.link("/rest/api/latest/project/" + l.project)},
			map[string]any{"key": l.otherProject, "name": l.otherName, "description": "for " + l.otherName}}))
	case path == "/project/"+l.project:
		doc := list("plans", "plan", l.plans())
		doc["key"], doc["name"] = l.project, l.projectName
		answer(doc)
	case path == "/plan":
		answer(list("plans", "plan", append(l.plans(), l.foreign())))
	case path == "/search/plans":
		term := strings.ToUpper(r.URL.Query().Get("searchTerm"))
		found := []any{l.foreign()}
		for _, short := range toolcfg.LabPlans {
			if strings.Contains(strings.ToUpper(l.projectName+" - "+short), term) {
				key := l.project + "-" + short
				found = append(found, map[string]any{"id": key, "type": "chain", "searchEntity": map[string]any{"key": key, "projectName": l.projectName}})
			}
		}
		answer(map[string]any{"mayHaveMore": false, "size": len(found), "max-result": len(found), "searchResults": found})
	case strings.HasPrefix(path, "/dependency/search/"):
		answer(list("dependencies", "plan", []any{map[string]any{"key": l.project + "-OK"}, l.foreign()}))
	case strings.HasPrefix(path, "/plan/") && strings.HasSuffix(path, "/variables"):
		answer([]any{map[string]any{"name": "env", "value": "dev"}, map[string]any{"name": "db_password", "value": bamboo.MaskedValue}})
	case strings.HasPrefix(path, "/plan/") && strings.HasSuffix(path, "/branch"):
		answer(list("branches", "branch", []any{}))
	case strings.HasPrefix(path, "/plan/") && strings.Count(path, "/") == 2:
		answer(map[string]any{"key": last, "projectName": l.projectName, "link": l.link("/rest/api/latest/plan/" + last)})
	case strings.HasPrefix(path, "/result/status/"):
		answer(map[string]any{"key": last, "progress": map[string]any{"isValid": true}})
	case path == "/result":
		running := r.URL.Query().Get("lifeCycleState") == "InProgress"
		found := []any{l.foreign()}
		for _, b := range l.builds {
			if !running || b.life == "InProgress" {
				found = append(found, l.result(b))
			}
		}
		answer(list("results", "result", found))
	case strings.HasPrefix(path, "/result/") && l.build(last) != nil:
		b := l.build(last)
		if b.key == last {
			l.step(b)
		}
		answer(l.result(b))
	case strings.HasPrefix(path, "/result/"):
		found := []any{}
		for i := len(l.builds) - 1; i >= 0; i-- {
			b, want := l.builds[i], r.URL.Query().Get("buildstate")
			if b.plan == last && (want == "" || b.state == want) {
				found = append(found, l.result(b))
			}
		}
		answer(list("results", "result", found))
	case strings.HasPrefix(path, "/download/"):
		_, _ = fmt.Fprintf(w, "simple\t17-Sep-2026 17:28:58\tBuild %s is being prepared\n", l.projectName)
	default:
		refuse(http.StatusNotFound, "HTTP 404 Not Found")
	}
}

// recorder records from the fake into an empty directory, without waiting
// between two reads of a build.
func (l *fakeLab) recorder(t *testing.T) *recorder {
	t.Helper()
	t.Setenv("BAM_FIXTURE_DENYLIST", filepath.Join(t.TempDir(), "denylist.txt"))
	srv := httptest.NewServer(l)
	t.Cleanup(srv.Close)
	return &recorder{base: srv.URL, token: "test-token", http: srv.Client(), out: t.TempDir(), tries: 20,
		scrub: bamboo.Scrubber{Host: l.host, Users: []string{l.fullName, l.user}}}
}

func (l *fakeLab) writes() []string {
	var out []string
	for _, r := range l.requests {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r)
		}
	}
	return out
}

// Intent (issue #67): one -lab run records every fixture under
// testdata/recorded, or notFromLab says why the lab cannot produce it. How
// many states a restart passes through is up to the server, so those files
// count as one.
func TestLabRunRecordsEveryFixture(t *testing.T) {
	lab := &fakeLab{identity: workLab, agentOnline: true}
	r := lab.recorder(t)
	captureStdout(t, func() { require.NoError(t, r.recordLab(lab.project, "LAB")) })

	restarts := regexp.MustCompile(`^result_restart_\d+`)
	names := func(dir string) map[string]bool {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		out := map[string]bool{}
		for _, e := range entries {
			out[restarts.ReplaceAllString(e.Name(), "result_restart_N")] = true
		}
		return out
	}
	covered := names(r.out)
	for file, why := range notFromLab {
		assert.False(t, covered[file], "%s is recorded, yet notFromLab says %q", file, why)
		covered[file] = true
	}
	assert.Equal(t, names(filepath.Join("..", "..", "internal", "provider", "bamboo", "testdata", "recorded")), covered)
}

// Intent (issue #67): the restart answer comes from the build that failed its
// first attempt, and no run touches the plan nothing triggers.
func TestLabRunRestartsTheFlakyBuildAndLeavesTheOrphanAlone(t *testing.T) {
	lab := &fakeLab{identity: workLab, agentOnline: true}
	r := lab.recorder(t)
	captureStdout(t, func() { require.NoError(t, r.recordLab(lab.project, "LAB")) })

	answer, err := os.ReadFile(filepath.Join(r.out, "queue_restart.json"))
	require.NoError(t, err)
	assert.Contains(t, string(answer), `"buildResultKey": "LAB-FLAKY-1"`)
	failed, err := os.ReadFile(filepath.Join(r.out, "failed_detail.json"))
	require.NoError(t, err)
	assert.Contains(t, string(failed), `"state": "Failed"`)
	stopped, err := os.ReadFile(filepath.Join(r.out, "result_stopped.json"))
	require.NoError(t, err)
	assert.Contains(t, string(stopped), `"lifeCycleState": "NotBuilt"`)
	for _, w := range lab.writes() {
		assert.NotContains(t, w, "ORPHAN")
	}
}

// Intent (issue #67): recordings carry the placeholder project key and host
// only. Whatever the server's project, plans, repository, host and user are
// called, and whatever other project it holds, no recorded file names them.
func TestLabRecordingsNeverNameTheServer(t *testing.T) {
	const cases, seed = 50, 67
	rnd := rand.New(rand.NewPCG(seed, seed))
	word := func(letters string) string {
		b := make([]byte, 5+rnd.IntN(8))
		for i := range b {
			b[i] = letters[rnd.IntN(len(letters))]
		}
		return string(b)
	}
	const upper, lower = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "abcdefghijklmnopqrstuvwxyz"
	joints := []string{" ", "-", "_", ".", " - "}
	name := func() string { return word(lower) + joints[rnd.IntN(len(joints))] + word(lower+upper) }
	hosts := []string{".lab.example", ".lab.example:8085", ""}
	for i := range cases {
		id := identity{
			project: word(upper), projectName: name(), repository: name(), host: word(lower) + hosts[rnd.IntN(len(hosts))],
			user: word(lower), fullName: word(lower+upper) + " " + word(lower+upper), otherProject: word(upper), otherName: name(), otherPlan: name(),
		}
		if i%2 == 0 { // a neighbour whose key starts with the lab's is not the lab
			id.otherProject = id.project + id.otherProject
		}
		lab := &fakeLab{identity: id, agentOnline: true}
		r := lab.recorder(t)
		captureStdout(t, func() { require.NoError(t, r.recordLab(id.project, "LAB"), "case %d: %+v", i, id) })
		files, err := filepath.Glob(filepath.Join(r.out, "*"))
		require.NoError(t, err)
		require.NotEmpty(t, files)
		for _, f := range files {
			data, err := os.ReadFile(f)
			require.NoError(t, err)
			text := strings.ToLower(string(data))
			for _, real := range []string{id.project, id.projectName, id.repository, id.host, id.user, id.fullName, id.otherProject, id.otherName, id.otherPlan} {
				if strings.Contains(text, strings.ToLower(real)) {
					t.Fatalf("case %d: %s names %q of %+v:\n%s", i, filepath.Base(f), real, id, data)
				}
			}
		}
	}
}

// Intent (issue #67): a lab that cannot run a build is refused before
// anything is triggered.
func TestLabRunTriggersNothingWithoutAnAgent(t *testing.T) {
	lab := &fakeLab{identity: workLab}
	r := lab.recorder(t)
	err := r.recordLab(lab.project, "LAB")
	require.ErrorContains(t, err, "no build agent is online")
	assert.Empty(t, lab.writes())
	files, err := os.ReadDir(r.out)
	require.NoError(t, err)
	assert.Empty(t, files)
}

// A recording replaces what an earlier run left for the same request, also
// when the earlier answer was a refusal and this one is not.
func TestRecordReplacesAnEarlierRefusal(t *testing.T) {
	r := testRecorder(t, map[string]string{"/rest/api/latest/info": `{"version":"12.1.8"}`})
	require.NoError(t, os.WriteFile(filepath.Join(r.out, "info.json.status"), []byte("404\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(r.out, "gone.json"), []byte("{}"), 0o644))
	captureStdout(t, func() {
		require.NoError(t, r.record("info.json", http.MethodGet, "/rest/api/latest/info", nil))
		require.NoError(t, r.record("gone.json", http.MethodGet, "/rest/api/latest/gone", nil))
	})
	entries, err := os.ReadDir(r.out)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"gone.json.status", "info.json"}, names)
}
