package bamboo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var ctx = context.Background()

// TestRecordedShapesDecode checks recorded builds of a real server hold the
// fields the hand-written fixtures do.
func TestRecordedShapesDecode(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/result/REC-PLAN":   {fixture: "recorded/results.json"},
		"GET /rest/api/latest/result/REC-PLAN-1": {fixture: "recorded/result_detail.json"},
	})
	builds, err := c.ListBuilds(ctx, "REC-PLAN", provider.ListOptions{Limit: 5})
	require.NoError(t, err)
	require.NotEmpty(t, builds)
	for _, b := range builds {
		assert.NotEmpty(t, b.Key)
		assert.NotEmpty(t, b.PlanName, b.Key)
		assert.NotEqual(t, provider.StateUnknown, b.State, b.Key)
		assert.False(t, b.StartedAt.IsZero(), b.Key)
	}
	b, err := c.GetBuild(ctx, "REC-PLAN-1")
	require.NoError(t, err)
	assert.Equal(t, "OK", b.PlanName)
	assert.Equal(t, provider.StateSuccess, b.State)
	var jobs []string
	for _, s := range b.Stages {
		for _, j := range s.Jobs {
			jobs = append(jobs, s.Name+"/"+j.Name)
		}
	}
	assert.Equal(t, []string{"Build/Build", "Test/Test"}, jobs)
}

func TestCurrentUserAndInfo(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/currentUser": {fixture: "currentUser.json"},
		"GET /rest/api/latest/info":        {fixture: "info.json"},
	})
	u, err := c.CurrentUser(ctx)
	require.NoError(t, err)
	assert.Equal(t, provider.User{Name: "jdoe", FullName: "J Doe"}, u)
	info, err := c.ServerInfo(ctx)
	require.NoError(t, err)
	assert.Equal(t, "9.6.2", info.Version)
}

func TestListProjects(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{"GET /rest/api/latest/project": {fixture: "projects.json"}})
	ps, err := c.ListProjects(ctx)
	require.NoError(t, err)
	require.Len(t, ps, 2)
	assert.Equal(t, "PROJ", ps[0].Key)
	assert.Equal(t, "Example Project", ps[0].Name)
	assert.Equal(t, c.URL("PROJ"), ps[0].URL)
}

func TestListPlansWithLastBuild(t *testing.T) {
	c, rec := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/project/PROJ":      {fixture: "project_plans.json"},
		"GET /rest/api/latest/result/PROJ-BUILD": {fixture: "results.json"},
		"GET /rest/api/latest/result/PROJ-OLD":   {body: `{"results":{"size":0,"result":[]}}`},
	})
	plans, err := c.ListPlans(ctx, "PROJ")
	require.NoError(t, err)
	require.Len(t, plans, 2)
	assert.Equal(t, "PROJ-BUILD", plans[0].Key)
	assert.Equal(t, "Build and test", plans[0].Name)
	assert.Equal(t, "PROJ", plans[0].ProjectKey)
	require.NotNil(t, plans[0].LastBuild)
	assert.Equal(t, 482, plans[0].LastBuild.Number)
	assert.Equal(t, provider.StateSuccess, plans[0].LastBuild.State)
	assert.Equal(t, "Manual run by J Doe", plans[0].LastBuild.Reason)
	assert.Nil(t, plans[1].LastBuild, "never built")
	assert.False(t, plans[0].Disabled)
	assert.True(t, plans[1].Disabled, "enabled: false in Bamboo's answer")

	for _, r := range rec.all() {
		if r.URL.Path == "/rest/api/latest/project/PROJ" {
			assert.Equal(t, "plans.plan", r.URL.Query().Get("expand"))
		}
	}
}

func TestListPlansUnknownProject(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{})
	_, err := c.ListPlans(ctx, "NOPE")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project NOPE not found")
	assert.True(t, errors.Is(err, errs.ErrNotFound))
}

func TestGetPlanAndBranches(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/plan/PROJ-BUILD":        {fixture: "plan.json"},
		"GET /rest/api/latest/plan/PROJ-BUILD/branch": {fixture: "branches.json"},
	})
	p, err := c.GetPlan(ctx, "PROJ-BUILD")
	require.NoError(t, err)
	assert.Equal(t, "PROJ", p.ProjectKey)
	bs, err := c.ListBranches(ctx, "PROJ-BUILD")
	require.NoError(t, err)
	require.Len(t, bs, 2)
	assert.Equal(t, provider.Branch{Key: "PROJ-BUILD12", Name: "Example Project - Build and test - develop", ShortName: "develop",
		PlanKey: "PROJ-BUILD", URL: c.URL("PROJ-BUILD12")}, bs[0])
	assert.True(t, bs[1].Disabled, "enabled: false in Bamboo's answer")
}

func TestGetPlanNotFound(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{})
	_, err := c.GetPlan(ctx, "PROJ-NOPE")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "plan PROJ-NOPE not found")
	var e *errs.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, "bam plan list", e.Try)
}

func TestListBuildsFiltersState(t *testing.T) {
	c, rec := newTestServer(t, map[string]*route{"GET /rest/api/latest/result/PROJ-BUILD": {fixture: "results.json"}})
	bs, err := c.ListBuilds(ctx, "PROJ-BUILD", provider.ListOptions{Limit: 10, State: provider.StateFailed})
	require.NoError(t, err)
	require.Len(t, bs, 1)
	assert.Equal(t, 481, bs[0].Number)
	assert.Equal(t, "Failed", rec.all()[0].URL.Query().Get("buildstate"))
	assert.Equal(t, "results.result", rec.all()[0].URL.Query().Get("expand"))

	all, err := c.ListBuilds(ctx, "PROJ-BUILD", provider.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, []provider.State{provider.StateSuccess, provider.StateFailed, provider.StateStopped},
		[]provider.State{all[0].State, all[1].State, all[2].State})
	assert.Equal(t, "Build and test", all[0].PlanName)
}

func TestGetBuildMapsEverything(t *testing.T) {
	c, rec := newTestServer(t, map[string]*route{"GET /rest/api/latest/result/PROJ-BUILD12-44": {fixture: "result_detail.json"}})
	b, err := c.GetBuild(ctx, "PROJ-BUILD12-44")
	require.NoError(t, err)

	assert.Equal(t, "PROJ-BUILD12-44", b.Key)
	assert.Equal(t, c.URL("PROJ-BUILD12-44"), b.URL)
	assert.Equal(t, "PROJ-BUILD12", b.PlanKey)
	assert.Equal(t, "develop", b.Branch)
	assert.Equal(t, "PROJ-BUILD", b.MasterKey)
	assert.Equal(t, "Build and test", b.PlanName, "a branch build is named after its master plan, not the branch")
	assert.Equal(t, 44, b.Number)
	assert.Equal(t, provider.StateFailed, b.State)
	assert.Equal(t, "Custom build by J Doe", b.Reason)
	assert.True(t, b.CustomBuild)
	assert.Equal(t, []string{"nightly"}, b.Labels)
	assert.Equal(t, "a1b2c3d", b.Revisions[0].Short())
	assert.Equal(t, "app", b.Revisions[0].Repository)
	assert.Equal(t, 220*time.Second, b.Duration)
	assert.True(t, time.Date(2026, 9, 12, 9, 0, 0, 0, time.UTC).Equal(b.StartedAt))

	require.Len(t, b.Stages, 3)
	assert.Equal(t, provider.StateSuccess, b.Stages[0].State)
	assert.Equal(t, provider.StateFailed, b.Stages[1].State)
	assert.Equal(t, 31*time.Second, b.Stages[1].Duration, "stage duration is its longest job")
	assert.Equal(t, provider.StateNotBuilt, b.Stages[2].State)
	assert.Equal(t, provider.Job{Key: "PROJ-BUILD12-INT-44", Name: "Integration", State: provider.StateFailed,
		Duration: 31 * time.Second, URL: c.URL("PROJ-BUILD12-INT-44")}, b.Stages[1].Jobs[1])

	assert.Equal(t, buildExpand, rec.all()[0].URL.Query().Get("expand"))
}

func TestGetBuildNotFound(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{})
	_, err := c.GetBuild(ctx, "PROJ-BUILD-9")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "build PROJ-BUILD-9 not found")
	assert.True(t, errors.Is(err, errs.ErrNotFound))
}

// TestRecordedChildReason checks the reason of a recorded child build maps to
// the plain text the build tree matches on.
func TestRecordedChildReason(t *testing.T) {
	parent := recording[recordedBuild](t, "children_parent_result.json")
	c, _ := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/result/LAB-CHILD-1": {fixture: "recorded/children_child_0.json"},
	})
	b, err := c.GetBuild(ctx, "LAB-CHILD-1")
	require.NoError(t, err)
	assert.Equal(t, "Child of "+parent.Key, b.Reason)
}

func TestListBuildsAsksForUnfinishedBuildsOnlyWhenTold(t *testing.T) {
	// Without includeAllStates, Bamboo returns finished builds only, so a
	// queued or running child would never reach a build tree.
	c, rec := newTestServer(t, map[string]*route{"GET /rest/api/latest/result/OPS-DEPLOY": {fixture: "results_unfinished.json"}})
	bs, err := c.ListBuilds(ctx, "OPS-DEPLOY", provider.ListOptions{Unfinished: true})
	require.NoError(t, err)
	assert.Equal(t, "true", rec.all()[0].URL.Query().Get("includeAllStates"))
	require.Len(t, bs, 3)
	assert.Equal(t, []provider.State{provider.StateQueued, provider.StateRunning, provider.StateSuccess},
		[]provider.State{bs[0].State, bs[1].State, bs[2].State})
	assert.Equal(t, "Child of PROJ-API-142", bs[1].Reason)

	_, err = c.ListBuilds(ctx, "OPS-DEPLOY", provider.ListOptions{})
	require.NoError(t, err)
	assert.False(t, rec.all()[1].URL.Query().Has("includeAllStates"))
}

func TestGetBuildReadsTheParentFromMetadata(t *testing.T) {
	// A restart rewrites the reason to "Rebuilt by ..."; the parent is still
	// in the build's metadata.
	c, rec := newTestServer(t, map[string]*route{"GET /rest/api/latest/result/OPS-DEPLOY-88": {fixture: "result_rebuilt.json"}})
	b, err := c.GetBuild(ctx, "OPS-DEPLOY-88")
	require.NoError(t, err)
	assert.Equal(t, "PROJ-API-142", b.Parent)
	assert.Contains(t, strings.Split(rec.all()[0].URL.Query().Get("expand"), ","), "metadata")
}

func TestCurrentUserNotFoundPointsAtTheURL(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{})
	_, err := c.CurrentUser(ctx)
	require.ErrorIs(t, err, errs.ErrNotFound)
	var e *errs.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, errs.KindBamboo, e.Kind)
	assert.Equal(t, "no Bamboo REST API at "+strings.TrimSuffix(c.URL(""), "/browse/"), e.What)
	assert.Contains(t, e.Try, "context path")
}

// BAM-37: a plan branch answers with its main plan, so preset add can read that plan's variables.
func TestGetPlanReportsMasterOfBranch(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/plan/PROJ-BUILD12": {fixture: "plan_branch.json"},
		"GET /rest/api/latest/plan/PROJ-BUILD":   {fixture: "plan.json"},
	})
	b, err := c.GetPlan(ctx, "PROJ-BUILD12")
	require.NoError(t, err)
	assert.Equal(t, "PROJ-BUILD", b.MasterKey)
	m, err := c.GetPlan(ctx, "PROJ-BUILD")
	require.NoError(t, err)
	assert.Empty(t, m.MasterKey)
}

// BAW-7: a finished job records the branch each repository built in its
// metadata (planRepository.N.name and .branch, seen on Bamboo 12.1.8); a job
// still running has none, so it reads as unknown, not as a branch.
func TestGetBuildReadsTheBranchEachRepositoryBuilt(t *testing.T) {
	c, rec := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/result/PROJ-BRANCH-7": {fixture: "result_job_repositories.json"},
	})
	b, err := c.GetBuild(ctx, "PROJ-BRANCH-7")
	require.NoError(t, err)
	require.Len(t, b.Stages, 2)
	assert.Equal(t, map[string]string{"app": "develop", "scripts": "feature/cli-tools"}, b.Stages[0].Jobs[0].Branches)
	assert.Nil(t, b.Stages[1].Jobs[0].Branches)
	assert.Contains(t, rec.all()[0].URL.Query().Get("expand"), "stages.stage.results.result.metadata")
}

func TestRepositoriesURLIsTheBranchRepositoriesTab(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{})
	assert.Equal(t, c.URL("")[:len(c.URL(""))-len("/browse/")]+"/branch/admin/config/configureChainBranchRepositories.action?planKey=PROJ-BRANCH1",
		c.RepositoriesURL("PROJ-BRANCH1"))
}

func TestCreateBranchURLIsThePlanBranchCreatePage(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{})
	base := c.URL("")[:len(c.URL(""))-len("/browse/")]
	assert.Equal(t, base+"/chain/admin/newPlanBranch.action?planKey=PROJ-PLAN", c.CreateBranchURL("PROJ-PLAN"))
}

// Issue #239: the names Bamboo 13.0.1 and 9.6.27 gave the plan branches made
// on their Create plan branch page for these Git branches. Both refuse a Git
// branch name with symbols other than - / . and _, so / is the one replaced
// character a plan branch can come from there.
func TestPlanBranchNameIsTheNameBambooGivesIt(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{})
	for branch, want := range map[string]string{
		"feature/PROJ-101": "feature-PROJ-101",
		"release/2026.11":  "release-2026.11",
	} {
		assert.Equal(t, want, c.PlanBranchName(branch), branch)
	}
}

// Bamboo carries the queue figures on the job records of a build. The numbers
// are those of a real build: its first stage's slowest job waited 65 ms and
// its second stage's 59, and a job that skipped checkout reports -3.
func TestJobQueueFigures(t *testing.T) {
	c, _ := newTestServer(t, map[string]*route{"GET /rest/api/latest/result/PROJ-BUILD-10": {body: `{"key":"PROJ-BUILD-10","stages":{"stage":[
		{"name":"Validate","results":{"result":[
			{"buildResultKey":"PROJ-BUILD-JOB0-10","queueStartedTime":"2026-09-17T15:28:56.333Z","queueDuration":65,"vcsUpdateDuration":-3},
			{"buildResultKey":"PROJ-BUILD-JOB1-10","queueStartedTime":"2026-09-17T15:28:56.340Z","queueDuration":12,"vcsUpdateDuration":1200}]}},
		{"name":"Provision","results":{"result":[
			{"buildResultKey":"PROJ-BUILD-JOB2-10","queueStartedTime":"2026-09-17T15:28:57.913Z","queueDuration":59,"vcsUpdateDuration":0}]}}]}}`}})
	b, err := c.GetBuild(ctx, "PROJ-BUILD-10")
	require.NoError(t, err)
	require.Len(t, b.Stages, 2)
	first := b.Stages[0].Jobs[0]
	assert.Equal(t, 65*time.Millisecond, first.QueueDuration)
	assert.Equal(t, time.Duration(0), first.CheckoutDuration, "a checkout of -3 is no time")
	assert.Equal(t, 1200*time.Millisecond, b.Stages[0].Jobs[1].CheckoutDuration)
	// The build waited as long as each stage's slowest job did, stage after
	// stage, and was queued when its first job was.
	assert.Equal(t, (65+59)*time.Millisecond, b.QueueDuration)
	assert.Equal(t, time.Date(2026, 9, 17, 15, 28, 56, 333_000_000, time.UTC), b.QueuedAt.UTC())
}

// TestRecordedJobQueueFigures checks a real server puts each job's queue
// figures where bam reads them, and none on a job that was never queued.
func TestRecordedJobQueueFigures(t *testing.T) {
	never := map[string]int{}
	for _, f := range []string{"result_detail.json", "result_stopped.json"} {
		c, _ := newTestServer(t, map[string]*route{"GET /rest/api/latest/result/REC-PLAN-1": {fixture: "recorded/" + f}})
		b, err := c.GetBuild(ctx, "REC-PLAN-1")
		require.NoError(t, err)
		raw := recording[recordedBuild](t, f)
		require.Len(t, b.Stages, len(raw.Stages.Stage))
		for i, s := range raw.Stages.Stage {
			require.Len(t, b.Stages[i].Jobs, len(s.Results.Result))
			for k, want := range s.Results.Result {
				got := b.Stages[i].Jobs[k]
				assert.Equal(t, want.Key, got.Key)
				assert.True(t, want.QueuedAt.Equal(got.QueuedAt), "%s queued at %s, want %s", want.Key, got.QueuedAt, want.QueuedAt)
				assert.Equal(t, time.Duration(want.QueueMs)*time.Millisecond, got.QueueDuration, want.Key)
				if want.QueuedAt.IsZero() {
					never[f]++
				}
			}
		}
	}
	assert.Equal(t, map[string]int{"result_stopped.json": 2}, never, "a build stopped in its first stage of three leaves two jobs unqueued")
}

func TestRecordedFailedJobWait(t *testing.T) {
	raw := recording[recordedJob](t, "job_failed_tests.json")
	c, _ := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/result/LAB-FLAKY-3": {fixture: "recorded/job_failed_tests.json"},
	})
	b, err := c.GetBuild(ctx, "LAB-FLAKY-3")
	require.NoError(t, err)
	require.Positive(t, raw.QueueMs, "a job always waits a moment for its agent")
	assert.Equal(t, time.Duration(raw.QueueMs)*time.Millisecond, b.QueueDuration)
}
