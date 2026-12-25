package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/fake"
	"github.com/stretchr/testify/require"
)

// branchBuildService has build 8 of the develop plan branch of PROJ-PROV, run
// with cluster_name=beta over the plan's alpha. As in Bamboo, the branch plan
// names its main plan, and only the main plan lists variables.
func branchBuildService() (*app.Service, *fake.Provider) {
	svc := testService()
	f := svc.P.(*fake.Provider)
	f.Plans["branch plans"] = []provider.Plan{{Key: "PROJ-PROV12", MasterKey: "PROJ-PROV"}}
	f.Variables = map[string][]provider.Variable{"PROJ-PROV": {{Name: "cluster_name", Value: "alpha"}}}
	f.BuildVars = map[string]map[string]string{"PROJ-PROV12-8": {"cluster_name": "beta"}}
	return svc, f
}

// Bug: R on a build of a plan branch opened the form with no variables, so the
// run it started queued the branch without the build's values.
func TestROnABranchBuildRunsItsValuesOnTheMainPlanAndBranch(t *testing.T) {
	svc, f := branchBuildService()
	m := goldenModel(80, 24)
	m.svc = svc
	m.focus = focusBuilds
	m, _ = send(m, buildsLoadedMsg{Gen: m.buildsGen, PlanKey: "PROJ-PROV12", Builds: f.History["PROJ-PROV12"]})

	m, cmd := send(m, mkKey("R"))
	require.NotNil(t, cmd)
	m, _ = send(m, cmd())
	require.Equal(t, "PROJ-PROV", m.form.ref.MasterKey)
	require.Equal(t, "develop", m.form.ref.Branch)
	require.Contains(t, m.View(), "beta")

	_, cmd = send(m, tea.KeyMsg{Type: tea.KeyCtrlR})
	require.NotNil(t, cmd)
	msg := cmd()
	if checked, ok := msg.(repoCheckedMsg); ok {
		_, cmd = send(m, checked)
		require.NotNil(t, cmd)
		cmd()
	}
	require.Len(t, f.Triggered, 1)
	require.Equal(t, "PROJ-PROV12", f.Triggered[0].PlanKey)
	require.Equal(t, map[string]string{"cluster_name": "beta"}, f.Triggered[0].Variables)
}

// bam run --from starts nothing when Bamboo cannot name the main plan and
// branch of the build; the form must not open on the branch key either.
func TestROnABranchBuildOpensNoFormWithoutItsMainPlan(t *testing.T) {
	for name, breakIt := range map[string]func(*fake.Provider){
		"the plan cannot be read":   func(f *fake.Provider) { f.PlanErr = errBoom },
		"branches cannot be listed": func(f *fake.Provider) { f.BranchesErr = errBoom },
		"the branch is not listed":  func(f *fake.Provider) { f.Branches = nil },
	} {
		t.Run(name, func(t *testing.T) {
			svc, f := branchBuildService()
			breakIt(f)
			requireTaggedRunError(t, openFormCmd(t.Context(), svc, "PROJ-PROV12", nil, "PROJ-PROV12-8", 7), streamRun, 7)
		})
	}
}

// R with no build selected asks for no particular build's values, so a plan
// Bamboo cannot read still opens its form, as bam run without --from goes on.
func TestROnAPlanOpensTheFormWhenThePlanCannotBeRead(t *testing.T) {
	svc, f := branchBuildService()
	f.PlanErr = errBoom
	msg := openFormCmd(t.Context(), svc, "PROJ-PROV", nil, "last", 1)()
	require.IsType(t, formLoadedMsg{}, msg)
}
