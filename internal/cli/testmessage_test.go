package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rojcarranza/bam/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The project's secret rule (AGENTS.md, "******** everywhere, including JSON
// and --debug"): a failed test's message never shows a value a preset reads
// from ${ENV}, also where no secret-looking name stands before it. Each command
// reads the build on its own path: the build itself, a set's runs, a tree's
// child builds, and the child a tree watch reads again once it ends.
func TestNoCommandPrintsAnEnvironmentValueFromATestMessage(t *testing.T) {
	h := setHarness(t, provider.StateFailed)
	require.NoError(t, os.WriteFile(filepath.Join(h.root, ".bam.yaml"), []byte(projectYAML+`  publish-specs:
    plan: PROJ-BUILD
    defaults:
      hook: "${DEPLOY_HOOK}"
sets:
  release:
    stages:
      - [publish-specs]
`), 0o644))
	h.vars["DEPLOY_HOOK"] = "s3cr3t-hook"
	failed := []provider.FailedTest{{Name: "app.ApiTest.deploys", Message: "POST https://hooks.example.com/T0/s3cr3t-hook refused"}}
	h.fake.Sequences["PROJ-BUILD-1"][1].FailedTests = []string{"app.ApiTest.deploys"}
	h.fake.Sequences["PROJ-BUILD-1"][1].FailedTestDetails = failed
	child := provider.Build{Key: "PROJ-PROV-3", PlanKey: "PROJ-PROV", Number: 3, State: provider.StateRunning,
		Reason: "Child of PROJ-BUILD-1", StartedAt: fixedNow}
	ended := child
	ended.State, ended.FinishedAt = provider.StateFailed, fixedNow
	ended.FailedTests, ended.FailedTestDetails = []string{"app.ApiTest.deploys"}, failed
	h.fake.History["PROJ-PROV"] = []provider.Build{child}
	require.Equal(t, 1, h.run("set", "run", "release"), h.stderr.String())

	masked := "https://hooks.example.com/T0/******** refused"
	check := func(exit int, args ...string) {
		t.Helper()
		h.fake.Sequences["PROJ-PROV-3"] = []provider.Build{ended}
		if args[len(args)-1] == "--watch" {
			// The second read of a child comes from the watch's own refresh.
			h.fake.Sequences["PROJ-PROV-3"] = []provider.Build{child, ended}
		}
		require.Equal(t, exit, h.run(args...), "%v: %s", args, h.stderr.String())
		out := h.stdout.String() + h.stderr.String()
		assert.NotContains(t, out, "s3cr3t-hook", "%v", args)
		assert.Contains(t, out, masked, "%v", args)
	}
	// First, while the fake has not yet answered a read of the child: the watch
	// must see it running, then read it again.
	check(1, "build", "tree", "PROJ-BUILD-1", "--json", "--watch")
	check(0, "build", "show", "PROJ-BUILD-1")
	check(0, "build", "show", "PROJ-BUILD-1", "--json")
	check(0, "build", "show", "PROJ-BUILD-1", "--debug")
	check(1, "build", "watch", "PROJ-BUILD-1", "--json")
	check(0, "set", "status", "--json")
	check(1, "build", "tree", "PROJ-BUILD-1", "--json")
}
