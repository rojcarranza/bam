package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTargetCommandIsGone(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 2, h.run("target", "list"), "bam target was renamed to bam preset")
}

func TestTargetListAndShow(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 0, h.run("preset", "list"))
	assert.Regexp(t, `build\s+PROJ-BUILD`, h.stdout.String())
	assert.Regexp(t, `provision-lab\s+PROJ-PROV\s+develop`, h.stdout.String())

	assert.Equal(t, 0, h.run("preset", "list", "--json"))
	var docs []map[string]any
	require.NoError(t, json.Unmarshal(h.stdout.Bytes(), &docs))
	assert.Len(t, docs, 2)

	assert.Equal(t, 0, h.run("preset", "show", "provision-lab"))
	assert.Regexp(t, `Required\s+cluster_name`, h.stdout.String())
	assert.Regexp(t, `cluster_type\s+k8s, dcos`, h.stdout.String())
	assert.Equal(t, 2, h.run("preset", "show", "nope"))
}

func TestTargetAddWritesProjectFile(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 0, h.run("preset", "add", "prov2", "--plan", "PROJ-PROV", "--branch", "develop", "--shared"))
	assert.Contains(t, h.stdout.String(), "added preset prov2 to "+filepath.Join(h.root, ".bam.yaml"))
	assert.Contains(t, h.stderr.String(), "review before commit: values copied from Bamboo")
	data, err := os.ReadFile(filepath.Join(h.root, ".bam.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "prov2:")
	assert.NotContains(t, string(data), "last used", "preset add writes no per-variable comments")

	assert.Equal(t, 0, h.run("preset", "show", "prov2"), "the written file loads")
	assert.Equal(t, 2, h.run("preset", "add", "build", "--plan", "PROJ-BUILD", "--shared"), "exists without --force")
}

func TestTargetAddPrintWritesNothing(t *testing.T) {
	h := newHarness(t)
	before, _ := os.ReadFile(filepath.Join(h.root, ".bam.yaml"))
	assert.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--print"))
	assert.True(t, strings.HasPrefix(h.stdout.String(), "presets:\n  x:\n    plan: PROJ-PROV\n"), h.stdout.String())
	assert.Contains(t, h.stdout.String(), "    variables:\n")
	assert.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--print", "--shared"))
	assert.True(t, strings.HasPrefix(h.stdout.String(), "targets:\n  x:\n    plan: PROJ-PROV\n"), h.stdout.String())
	after, _ := os.ReadFile(filepath.Join(h.root, ".bam.yaml"))
	assert.Equal(t, before, after)
	assert.NoFileExists(t, filepath.Join(h.home, ".config", "bam", "presets.yaml"))
}

func TestPresetAddWritesTheProjectFileInThePresetsDirectory(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.home, ".config", "bam", "presets", "proj.yaml")
	assert.Equal(t, 0, h.run("preset", "add", "mine", "--plan", "PROJ-PROV"))
	assert.Contains(t, h.stdout.String(), "added preset mine to "+path)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(data), "presets:\n  mine:\n    plan: PROJ-PROV\n"), string(data))
	assert.Contains(t, string(data), "    variables:\n")
	project, _ := os.ReadFile(filepath.Join(h.root, ".bam.yaml"))
	assert.Equal(t, projectYAML, string(project), ".bam.yaml is untouched")

	assert.Contains(t, string(data), "    server: work\n", "the preset names the server it was added on")
	// The preset works from a directory outside the repository, where the
	// alias is not configured: only BAM_URL is, so drop the server pin.
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(data), "    server: work\n", "", 1)), 0o600))
	h.env.WorkDir = t.TempDir()
	h.vars["BAM_URL"] = workOrigin
	h.vars["BAM_TOKEN"] = "tok"
	assert.Equal(t, 0, h.run("preset", "show", "mine"))
	assert.Contains(t, h.stdout.String(), path)
	assert.Equal(t, 0, h.run("run", "mine", "--var", "cluster_name=x", "--dry-run"), h.stderr.String())
	assert.NoFileExists(t, filepath.Join(h.home, ".config", "bam", "presets.yaml"))
}

func TestPresetAddFileFlag(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 0, h.run("preset", "add", "deploy-package", "--plan", "PROJ-PROV", "--file", "custom-presets"))
	path := filepath.Join(h.home, ".config", "bam", "presets", "custom-presets.yaml")
	assert.Contains(t, h.stdout.String(), "added preset deploy-package to "+path)
	assert.FileExists(t, path)
	assert.NoFileExists(t, filepath.Join(h.home, ".config", "bam", "presets", "proj.yaml"))

	for _, bad := range []string{"../ops", "a/b", "..", ".hidden"} {
		assert.Equal(t, 2, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--file", bad), bad)
		assert.Contains(t, h.stderr.String(), "invalid presets file name", bad)
	}
	assert.Empty(t, h.connectOpts[1:], "a bad --file is refused before Bamboo is asked")
	assert.Equal(t, 2, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--file", "ops", "--shared"))
}

func TestPresetAddRefusesANameInAnotherPresetsFile(t *testing.T) {
	h := newHarness(t)
	old := filepath.Join(h.home, ".config", "bam", "presets.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0o700))
	require.NoError(t, os.WriteFile(old, []byte("presets:\n  mine:\n    plan: PROJ-BUILD\n"), 0o600))

	assert.Equal(t, 2, h.run("preset", "add", "mine", "--plan", "PROJ-PROV", "--force"))
	assert.Contains(t, h.stderr.String(), old)
	assert.NoFileExists(t, filepath.Join(h.home, ".config", "bam", "presets", "proj.yaml"))

	// The same file is fine with --force.
	assert.Equal(t, 0, h.run("preset", "add", "other", "--plan", "PROJ-PROV"))
	assert.Equal(t, 2, h.run("preset", "add", "other", "--plan", "PROJ-PROV"))
	assert.Equal(t, 0, h.run("preset", "add", "other", "--plan", "PROJ-PROV", "--force"))

	// The presets file still loads beside the directory.
	assert.Equal(t, 0, h.run("preset", "list"))
	assert.Regexp(t, `mine\s+PROJ-BUILD`, h.stdout.String())
	assert.Regexp(t, `other\s+PROJ-PROV`, h.stdout.String())
}

func TestPresetRm(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 0, h.run("preset", "add", "build", "--plan", "PROJ-BUILD", "--file", "mine"))
	personal := filepath.Join(h.home, ".config", "bam", "presets", "mine.yaml")

	assert.Equal(t, 0, h.run("preset", "rm", "build"), h.stderr.String())
	shared := filepath.Join(h.root, ".bam.yaml")
	assert.Equal(t, "removed preset build from "+shared+"\nremoved preset build from "+personal+"\n", h.stdout.String())
	project, _ := os.ReadFile(shared)
	assert.NotContains(t, string(project), "build:")
	assert.Contains(t, string(project), "provision-lab:", "other presets stay")
	assert.Equal(t, 2, h.run("preset", "show", "build"))
	assert.Equal(t, 2, h.run("preset", "rm", "build"), "already gone")
	assert.Equal(t, 2, h.run("preset", "remove", "x"))
	assert.Contains(t, h.stderr.String(), "bam preset rm")

	// A preset a set still names is kept.
	s := setHarness(t, provider.StateSuccess)
	assert.Equal(t, 2, s.run("preset", "rm", "provision-lab"))
	assert.Contains(t, s.stderr.String(), `preset "provision-lab" is used by set "release"`)
	assert.Equal(t, 0, s.run("preset", "show", "provision-lab"))
}

func TestPresetRmWithNoPresets(t *testing.T) {
	h := newHarness(t)
	h.env.WorkDir = t.TempDir()
	assert.Equal(t, 2, h.run("preset", "rm", "x"))
	assert.Equal(t, "error: unknown preset \"x\"\n  no presets are configured, so there is nothing to remove\n", h.stderr.String())
}

func TestPresetAddMachineFlagIsGone(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 2, h.run("preset", "add", "mine", "--plan", "PROJ-BUILD", "--machine"))
}

func TestPresetAddHonoursBAMPresets(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(t.TempDir(), "sync", "presets.yaml")
	h.vars["BAM_PRESETS"] = path
	assert.Equal(t, 0, h.run("preset", "add", "mine", "--plan", "PROJ-BUILD"))
	assert.FileExists(t, filepath.Join(filepath.Dir(path), "presets", "proj.yaml"))
	assert.NoDirExists(t, filepath.Join(h.home, "bam"))
}

func TestPresetAddInWSLCreatesTheFileInTheWindowsHome(t *testing.T) {
	h := newHarness(t)
	win := filepath.Join(t.TempDir(), "Users", "jdoe")
	h.vars["WSL_DISTRO_NAME"] = "Ubuntu"
	h.env.WindowsHome = func() (string, error) { return win, nil }
	assert.Equal(t, 0, h.run("preset", "add", "mine", "--plan", "PROJ-BUILD"))
	assert.FileExists(t, filepath.Join(win, ".config", "bam", "presets", "proj.yaml"))

	// Next time the glob finds it, and list says where it is.
	h.env.WindowsHome = func() (string, error) { return "", errors.New("must not be asked again") }
	h.env.Glob = func(string) ([]string, error) { return []string{win}, nil }
	assert.Equal(t, 0, h.run("preset", "list"))
	assert.Regexp(t, `mine\s+PROJ-BUILD`, h.stdout.String())
	assert.Contains(t, h.stderr.String(), "presets file: "+filepath.Join(win, ".config", "bam", "presets.yaml"))
}

func TestPresetListExplainsAmbiguousWSLFiles(t *testing.T) {
	h := newHarness(t)
	h.vars["WSL_DISTRO_NAME"] = "Ubuntu"
	users := t.TempDir()
	homes := []string{filepath.Join(users, "jdoe"), filepath.Join(users, "ops")}
	for _, home := range homes {
		require.NoError(t, os.MkdirAll(filepath.Join(home, ".config", "bam", "presets"), 0o700))
	}
	h.env.Glob = func(string) ([]string, error) { return homes, nil }
	assert.Equal(t, 0, h.run("preset", "list"))
	assert.Contains(t, h.stderr.String(), "BAM_PRESETS")
}

func TestTargetAddNeedsPlan(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 2, h.run("preset", "add", "x"))
}

func TestPresetAddChecksThePlanKeyBeforeConnecting(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 2, h.run("preset", "add", "x", "--plan", "proj-build"))
	assert.Equal(t, "error: \"proj-build\" is not a plan key\n  try: keys are uppercase: did you mean PROJ-BUILD?\n", h.stderr.String())
	assert.Equal(t, 2, h.run("preset", "add", "x", "--plan", "PROJ-BUILD-482"))
	assert.Equal(t, "error: \"PROJ-BUILD-482\" is not a plan key\n  try: its plan, PROJ-BUILD\n", h.stderr.String())
	assert.Equal(t, 2, h.run("preset", "add", "x", "--plan", "PROJ"))
	assert.Equal(t, "error: \"PROJ\" is not a plan key\n  try: bam plan list PROJ to see its plans\n", h.stderr.String())
	assert.Equal(t, 2, h.run("preset", "add", " ", "--plan", "PROJ-BUILD"))
	assert.Contains(t, h.stderr.String(), "a preset needs a name")
	assert.Empty(t, h.connectOpts, "bad input is reported before any server is picked")
}

func TestInitWithoutServerSuggestsTheSelectedOne(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.WriteFile(filepath.Join(h.root, ".bam.yaml"), []byte("version: 1\nservers:\n  lab:\n    url: https://bamboo.lab.example\n"), 0o644))
	assert.Equal(t, 2, h.run("init", "--project", "LAB"))
	assert.Equal(t, "error: --server ALIAS is required\n  try: bam init --server lab --project LAB\n", h.stderr.String())

	require.NoError(t, os.Remove(filepath.Join(h.root, ".bam.yaml")))
	h.vars["BAM_URL"] = workOrigin
	assert.Equal(t, 2, h.run("init", "--project", "PROJ"))
	assert.Equal(t, "error: --server ALIAS is required\n  try: bam init --server work --url "+workOrigin+" --project PROJ\n", h.stderr.String())
}

func TestInitRefusesTheBAMURLAlias(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.Remove(filepath.Join(h.root, ".bam.yaml")))
	h.vars["BAM_URL"] = workOrigin
	h.vars["BAM_TOKEN"] = "tok"
	assert.Equal(t, 2, h.run("init", "--server", "env", "--project", "PROJ"))
	assert.Equal(t, "error: server alias \"env\" is reserved\n  env is the server defined by BAM_URL; .bam.yaml needs a named server\n"+
		"  try: bam init --server work --url "+workOrigin+" --project PROJ\n", h.stderr.String())
	assert.NoFileExists(t, filepath.Join(h.root, ".bam.yaml"))
	assert.Equal(t, 2, h.run("init", "--server", "env", "--plan", "PROJ-BUILD"))
	assert.Empty(t, h.connectOpts, "refused before connecting")
}

func TestInit(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 2, h.run("init", "--server", "work", "--project", "PROJ"), ".bam.yaml exists")
	assert.Equal(t, 2, h.run("init", "--server", "work", "--force"), "--project is required")
	assert.Equal(t, 2, h.run("init", "--plan", "PROJ-PROV=lab", "--plan", "OPS-DEPLOY"))
	assert.Equal(t, "error: --server ALIAS is required\n  try: bam init --server work --project PROJ --project OPS --plan PROJ-PROV=lab --plan OPS-DEPLOY\n", h.stderr.String())
	assert.Equal(t, 2, h.run("init", "--server", "work", "--plan", "PROJ-PROV", "--force"))
	assert.Equal(t, "error: --project is required\n  try: bam init --server work --project PROJ --plan PROJ-PROV\n", h.stderr.String())

	assert.Equal(t, 3, h.run("init", "--server", "wrk", "--project", "PROJ", "--force"))
	assert.Equal(t, "error: no URL for server alias \"wrk\"\n  try: did you mean bam init --server work --project PROJ? Or pass --url to add wrk\n", h.stderr.String())
	assert.Equal(t, 3, h.run("init", "--server", "lab", "--project", "PROJ", "--force"))
	assert.Equal(t, "error: no URL for server alias \"lab\"\n  try: pass --url, or bam server add lab --url URL\n", h.stderr.String())

	require.NoError(t, os.Remove(filepath.Join(h.root, ".bam.yaml")))
	assert.Equal(t, 3, h.run("init", "--server", "work", "--url", "bamboo.example.com", "--project", "PROJ"))
	assert.Equal(t, "error: invalid server URL \"bamboo.example.com\"\n  try: bam init --server work --url https://bamboo.example.com --project PROJ\n", h.stderr.String())
	assert.Equal(t, 0, h.run("init", "--server", "work", "--url", "https://bamboo.example.com/", "--project", "PROJ", "--project", "OPS"))
	assert.Empty(t, h.connectOpts, "init without --plan makes no network call")
	data, _ := os.ReadFile(filepath.Join(h.root, ".bam.yaml"))
	assert.Contains(t, string(data), "projects: [PROJ, OPS]")
	assert.Contains(t, string(data), `url: "https://bamboo.example.com"`+"\n", "trailing slash dropped")

	assert.Equal(t, 0, h.run("init", "--server", "work", "--url", "https://bamboo.example.com", "--project", "PROJ",
		"--plan", "PROJ-PROV=lab", "--plan", "PROJ-BUILD", "--force"))
	data, _ = os.ReadFile(filepath.Join(h.root, ".bam.yaml"))
	assert.Contains(t, string(data), "  lab:\n    plan: PROJ-PROV\n")
	assert.Contains(t, string(data), "  build:\n    plan: PROJ-BUILD\n")
	assert.NotEmpty(t, h.connectOpts)
}

func TestInitChecksPlansBeforeConnecting(t *testing.T) {
	h := newHarness(t)
	base := []string{"init", "--server", "work", "--url", "https://bamboo.example.com", "--project", "PROJ", "--force"}
	assert.Equal(t, 2, h.run(append(base, "--plan", "proj-build")...))
	assert.Equal(t, "error: \"proj-build\" is not a plan key\n  try: keys are uppercase: did you mean PROJ-BUILD?\n", h.stderr.String())
	assert.Equal(t, 2, h.run(append(base, "--plan", "PROJ-BUILD= ")...))
	assert.Contains(t, h.stderr.String(), "a preset needs a name", "an explicit name is not derived")
	assert.Equal(t, 2, h.run(append(base, "--plan", "PROJ-2X")...))
	assert.Equal(t, "error: \"PROJ-2X\" is not a plan key\n  try: bam plan list\n", h.stderr.String())
	assert.Empty(t, h.connectOpts, "bad --plan input is reported before connecting")
}

func TestInitWithDifferentURLDropsMachineAuthEnv(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.env.Paths.MachineConfig), 0o755))
	require.NoError(t, os.WriteFile(h.env.Paths.MachineConfig,
		[]byte("version: 1\nservers:\n  work:\n    url: https://bamboo.example.com\n    auth_env: BAM_WORK_TOKEN\n"), 0o644))
	h.vars["BAM_WORK_TOKEN"] = "work-secret"
	h.kr.m["bam|https://other.example.com"] = "other-token"

	assert.Equal(t, 0, h.run("init", "--server", "work", "--url", "https://other.example.com",
		"--project", "PROJ", "--plan", "PROJ-BUILD", "--force"), h.stderr.String())
	require.NotEmpty(t, h.connectOpts)
	assert.Equal(t, "other-token", h.connectOpts[len(h.connectOpts)-1].Token,
		"must not use BAM_WORK_TOKEN, which was learned for a different origin")
}

func TestDefaultTargetName(t *testing.T) {
	assert.Equal(t, "prov", defaultTargetName("PROJ-PROV"))
	assert.Equal(t, "build2", defaultTargetName("PROJ-BUILD2"))
}

func TestTargetSyncAddsThenUpToDate(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, ".bam.yaml")
	assert.Equal(t, 0, h.run("preset", "sync", "provision-lab"))
	assert.Contains(t, h.stdout.String(), "provision-lab  PROJ-PROV  .bam.yaml\n")
	assert.Regexp(t, `\+\s+cluster_name\s+""`, h.stdout.String())
	assert.Contains(t, h.stderr.String(), "review before commit: values copied from Bamboo")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "      cluster_type: k8s\n      cluster_name: \"\"\n")
	assert.Contains(t, string(data), "    required: [cluster_name]\n", "required is untouched")

	assert.Equal(t, 0, h.run("preset", "sync", "provision-lab"))
	assert.Contains(t, h.stdout.String(), "provision-lab  PROJ-PROV  .bam.yaml  up to date\n")
	assert.NotContains(t, h.stderr.String(), "review before commit")
	again, _ := os.ReadFile(path)
	assert.Equal(t, data, again)
}

func TestPresetSyncKeepsALeanPresetLean(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.home, ".config", "bam", "presets", "proj.yaml")
	assert.Equal(t, 0, h.run("preset", "add", "lean", "--plan", "PROJ-PROV"))
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, 0, h.run("preset", "sync", "lean"), h.stderr.String())
	assert.Contains(t, h.stdout.String(), "up to date\n")
	after, _ := os.ReadFile(path)
	assert.Equal(t, string(before), string(after))
}

func TestTargetSyncMarksAndUnmarksStale(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, ".bam.yaml")
	h.fake.Variables["PROJ-PROV"] = []provider.Variable{{Name: "cluster_name", Value: ""}}
	assert.Equal(t, 0, h.run("preset", "sync", "provision-lab"))
	assert.Regexp(t, `!\s+cluster_type\s+not declared on PROJ-PROV \(kept\)`, h.stdout.String())
	data, _ := os.ReadFile(path)
	assert.Contains(t, string(data), "cluster_type: k8s # not declared on PROJ-PROV\n")

	h.fake.Variables["PROJ-PROV"] = []provider.Variable{{Name: "cluster_name", Value: ""}, {Name: "cluster_type", Value: "k8s"}}
	assert.Equal(t, 0, h.run("preset", "sync", "provision-lab"))
	assert.Regexp(t, `~\s+cluster_type\s+declared again on PROJ-PROV`, h.stdout.String())
	data, _ = os.ReadFile(path)
	assert.Contains(t, string(data), "cluster_type: k8s\n")
}

func TestTargetSyncDryRunWritesNothing(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, ".bam.yaml")
	before, _ := os.ReadFile(path)
	assert.Equal(t, 0, h.run("preset", "sync", "--all", "--dry-run"))
	assert.Contains(t, h.stdout.String(), "would sync: provision-lab  PROJ-PROV  .bam.yaml\n")
	assert.Contains(t, h.stdout.String(), "build  PROJ-BUILD  .bam.yaml  up to date\n")
	assert.Contains(t, h.stdout.String(), "dry run: no files written\n")
	after, _ := os.ReadFile(path)
	assert.Equal(t, before, after)
}

func TestTargetSyncAllContinuesPastFailure(t *testing.T) {
	h := newHarness(t)
	h.fake.Variables["PROJ-BUILD"] = nil
	h.fake.Plans["PROJ"] = h.fake.Plans["PROJ"][1:] // PROJ-BUILD no longer exists
	assert.Equal(t, 5, h.run("preset", "sync", "--all", "--json"))
	var docs []map[string]any
	require.NoError(t, json.Unmarshal(h.stdout.Bytes(), &docs))
	require.Len(t, docs, 2)
	assert.Equal(t, "build", docs[0]["name"])
	assert.Equal(t, "error", docs[0]["status"])
	assert.NotEmpty(t, docs[0]["error"])
	assert.Equal(t, "provision-lab", docs[1]["name"])
	assert.Equal(t, "synced", docs[1]["status"])
	assert.Equal(t, filepath.Join(h.root, ".bam.yaml"), docs[1]["file"])
	assert.Equal(t, []any{}, docs[1]["stale"])
}

func TestTargetSyncUnsupportedPlanVariables(t *testing.T) {
	h := newHarness(t)
	h.fake.VariablesErr = errs.Bamboof("no").Wrap(errs.ErrUnsupported)
	assert.Equal(t, 5, h.run("preset", "sync", "provision-lab"))
	assert.Contains(t, h.stdout.String(), "provision-lab  PROJ-PROV  error: cannot read plan variables of PROJ-PROV on this server")
}

func TestTargetSyncArgs(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 2, h.run("preset", "sync"))
	assert.Equal(t, 2, h.run("preset", "sync", "build", "--all"))
	assert.Equal(t, 2, h.run("preset", "sync", "nope"))
}

func TestPresetMigrate(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.env.Paths.MachineConfig), 0o755))
	require.NoError(t, os.WriteFile(h.env.Paths.MachineConfig, []byte(`version: 1
targets:
  pkg-a:
    plan: PROJ-BUILD
    defaults:
      env: qa # mine
repos:
  /somewhere/else:
    targets:
      prov-mine:
        plan: PROJ-PROV
`), 0o644))
	presets := filepath.Join(h.home, ".config", "bam", "presets.yaml")

	assert.Equal(t, 0, h.run("preset", "migrate", "--dry-run"))
	assert.Contains(t, h.stdout.String(), "would move  pkg-a")
	assert.Contains(t, h.stdout.String(), "would move  prov-mine")
	assert.Contains(t, h.stdout.String(), "dry run: nothing written")
	assert.NoFileExists(t, presets)

	assert.Equal(t, 0, h.run("preset", "migrate"))
	assert.Contains(t, h.stdout.String(), "moved  pkg-a      from targets")
	assert.Contains(t, h.stdout.String(), "moved 2 presets to "+presets)
	data, err := os.ReadFile(presets)
	require.NoError(t, err)
	assert.Contains(t, string(data), "    variables:\n      env: qa # mine\n")

	// Both now run from a directory outside any repository.
	h.env.WorkDir = t.TempDir()
	h.vars["BAM_URL"] = workOrigin
	h.vars["BAM_TOKEN"] = "tok"
	assert.Equal(t, 0, h.run("preset", "show", "prov-mine"))
	assert.Contains(t, h.stdout.String(), presets)

	assert.Equal(t, 0, h.run("preset", "migrate"))
	assert.Contains(t, h.stdout.String(), "no presets to migrate in "+h.env.Paths.MachineConfig)
}

func TestPresetMigrateJSONAndSkips(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.env.Paths.MachineConfig), 0o755))
	require.NoError(t, os.WriteFile(h.env.Paths.MachineConfig, []byte("version: 1\ntargets:\n  pkg-a:\n    plan: PROJ-BUILD\n"), 0o644))
	presets := filepath.Join(h.home, ".config", "bam", "presets.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(presets), 0o755))
	require.NoError(t, os.WriteFile(presets, []byte("presets:\n  pkg-a:\n    plan: PROJ-PROV\n"), 0o600))

	assert.Equal(t, 0, h.run("preset", "migrate", "--json"))
	var doc map[string]any
	require.NoError(t, json.Unmarshal(h.stdout.Bytes(), &doc))
	assert.Equal(t, presets, doc["presets_file"])
	assert.Equal(t, false, doc["dry_run"])
	assert.Empty(t, doc["moved"])
	skipped := doc["skipped"].([]any)
	require.Len(t, skipped, 1)
	assert.Equal(t, "pkg-a", skipped[0].(map[string]any)["name"])
	assert.Contains(t, skipped[0].(map[string]any)["reason"], "already in")
}

func TestPresetListAndSyncUseThePresetsDirectory(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.home, ".config", "bam", "presets")
	path := filepath.Join(dir, "proj.yaml")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(path, []byte(`# PROJ presets
presets:
  lab-dir:
    plan: PROJ-PROV # provisioning
    variables:
      cluster_type: dcos # the old one
`), 0o600))

	assert.Equal(t, 0, h.run("preset", "list"))
	assert.Regexp(t, `lab-dir\s+PROJ-PROV\s+\S+\s+\(default\)\s+no\s+`+regexp.QuoteMeta(path), h.stdout.String())
	assert.Regexp(t, `build\s+PROJ-BUILD.*`+regexp.QuoteMeta(filepath.Join(h.root, ".bam.yaml")), h.stdout.String())
	assert.Contains(t, h.stderr.String(), "presets dir:  "+dir)

	assert.Equal(t, 0, h.run("preset", "sync", "lab-dir"))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	s := string(data)
	assert.True(t, strings.HasPrefix(s, "# PROJ presets\npresets:\n  lab-dir:\n    plan: PROJ-PROV # provisioning\n"), s)
	assert.Contains(t, s, "      cluster_type: dcos # the old one\n      cluster_name: \"\"")
}

func TestPresetListFiltersByText(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 0, h.run("preset", "list", "BUILD"), h.stderr.String())
	assert.Regexp(t, `build\s+PROJ-BUILD`, h.stdout.String())
	assert.NotContains(t, h.stdout.String(), "provision-lab")

	h.stdout.Reset()
	assert.Equal(t, 0, h.run("preset", "list", "zzz"))
	assert.Empty(t, h.stdout.String())
	assert.Contains(t, h.stderr.String(), `no presets match "zzz"`)

	h.stdout.Reset()
	assert.Equal(t, 0, h.run("--json", "preset", "list", "zzz"))
	assert.Equal(t, "[]\n", h.stdout.String())
}

func TestRunPresetScopedToAnotherRepo(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.env.Paths.MachineConfig), 0o755))
	require.NoError(t, os.WriteFile(h.env.Paths.MachineConfig, []byte(`version: 1
repos:
  /somewhere/else:
    targets:
      prov-mine:
        plan: PROJ-PROV
`), 0o644))
	h.env.WorkDir = t.TempDir()
	h.vars["BAM_URL"] = workOrigin
	h.vars["BAM_TOKEN"] = "tok"

	assert.Equal(t, 2, h.run("run", "prov-mine"))
	assert.Contains(t, h.stderr.String(), "defined only for /somewhere/else (repos entry in "+h.env.Paths.MachineConfig+")")
	assert.Contains(t, h.stderr.String(), "bam preset migrate")

	h.stderr.Reset()
	assert.Equal(t, 2, h.run("run", "nope"))
	assert.Contains(t, h.stderr.String(), "no presets apply here; other repositories define some")
	assert.NotContains(t, h.stderr.String(), "no presets are configured")
}

func TestPresetCommandsNameTheRepoThatDefinesIt(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.env.Paths.MachineConfig), 0o755))
	require.NoError(t, os.WriteFile(h.env.Paths.MachineConfig, []byte(`version: 1
repos:
  /somewhere/else:
    targets:
      prov-mine:
        plan: PROJ-PROV
`), 0o644))
	h.env.WorkDir = t.TempDir()
	h.vars["BAM_URL"] = workOrigin

	for _, args := range [][]string{{"preset", "show", "prov-mine"}, {"preset", "sync", "prov-mine"}, {"open", "prov-mine"}} {
		h.stderr.Reset()
		assert.Equal(t, 2, h.run(args...), args)
		assert.Contains(t, h.stderr.String(), "defined only for /somewhere/else", args)
	}
}

func TestPresetListMentionsOtherRepos(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.env.Paths.MachineConfig), 0o755))
	require.NoError(t, os.WriteFile(h.env.Paths.MachineConfig, []byte(`version: 1
repos:
  /somewhere/else:
    targets:
      prov-mine:
        plan: PROJ-PROV
      prov-two:
        plan: PROJ-PROV
`), 0o644))
	h.env.WorkDir = t.TempDir()

	assert.Equal(t, 0, h.run("preset", "list"), h.stderr.String())
	assert.Contains(t, h.stderr.String(), "no presets apply here; 2 are defined for other repositories: /somewhere/else (prov-mine, prov-two)\n")
	assert.Contains(t, h.stderr.String(), "try: run bam from that repository, or bam preset migrate to use them anywhere")
	assert.NotContains(t, h.stderr.String(), "no presets configured")

	h.stderr.Reset()
	assert.Equal(t, 0, h.run("preset", "sync", "--all"), h.stderr.String())
	assert.Contains(t, h.stderr.String(), "no presets apply here; 2 are defined for other repositories")
	assert.NotContains(t, h.stderr.String(), "no presets configured")
}

func TestPresetAddFromBuildKeyNeedsNoPlan(t *testing.T) {
	h := newHarness(t)
	b := &h.fake.History["PROJ-PROV12"][0]
	b.Branch, b.MasterKey = "develop", "PROJ-PROV"
	assert.Equal(t, 0, h.run("preset", "add", "x", "--from", "PROJ-PROV12-8", "--print"), h.stderr.String())
	out := h.stdout.String()
	assert.Contains(t, out, "    plan: PROJ-PROV\n")
	assert.Contains(t, out, `    branch: "develop"`)
	assert.Contains(t, out, `cluster_type: "dcos"`)
	assert.Equal(t, 0, h.run("preset", "add", "x", "--from", workOrigin+"/browse/PROJ-PROV12-8", "--print"), h.stderr.String())
	assert.Equal(t, out, h.stdout.String(), "a build page link works like its key")
	assert.Equal(t, 2, h.run("preset", "add", "x", "--from", "last"), "--from last still needs --plan")
}

func TestPresetAddPlanAcceptsAPageLink(t *testing.T) {
	h := newHarness(t)
	require.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--print"), h.stderr.String())
	out := h.stdout.String()
	h.stdout.Reset()
	assert.Equal(t, 0, h.run("preset", "add", "x", "--plan", workOrigin+"/browse/PROJ-PROV", "--print"), h.stderr.String())
	assert.Equal(t, out, h.stdout.String(), "a plan page link works like its key")
	assert.Equal(t, 3, h.run("preset", "add", "x", "--plan", "https://bamboo.other.example/browse/PROJ-PROV", "--print"))
	assert.Contains(t, h.stderr.String(), "bam server add <alias> --url https://bamboo.other.example")
	h.stderr.Reset()
	assert.Equal(t, 2, h.run("preset", "add", "x", "--plan", "https://bamboo.other.example/browse/PROJ-PROV",
		"--from", workOrigin+"/browse/PROJ-PROV-8", "--print"), "links to two servers")
	assert.Contains(t, h.stderr.String(), "--plan is on https://bamboo.other.example")
}

func TestPresetAddMistypedKeysAndNamesGetHints(t *testing.T) {
	h := newHarness(t)
	for args, want := range map[string]string{
		"x --plan proj-prov":     "try: keys are uppercase: did you mean PROJ-PROV?",
		"x --from proj-prov12-8": "try: keys are uppercase: did you mean --from PROJ-PROV12-8?",
		"x --from PROJ-PROV":     "try: --from PROJ-PROV copies values; name the plan the preset runs: bam preset add x --plan PROJ-PLAN --from PROJ-PROV",
	} {
		h.stderr.Reset()
		assert.Equal(t, 2, h.run(append([]string{"preset", "add"}, strings.Fields(args)...)...), args)
		assert.Contains(t, h.stderr.String(), want, args)
	}
}

// Reported (BAM-31): preset add must write the plan's declared variables
// so they can be filled in; a stored secret stays a comment.
// BAM-40: it also writes every other preset key, whether or not --full is given.
func TestPresetAddWritesEveryPresetKey(t *testing.T) {
	h := newHarness(t)
	require.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--print"), h.stderr.String())
	out := h.stdout.String()
	assert.Contains(t, out, `cluster_type: "k8s"`+"\n")
	assert.Contains(t, out, `cluster_name: ""`)
	assert.Contains(t, out, "\n    watch: true\n")
	assert.NotContains(t, out, "#", "a plain preset carries no comments")
	for _, gone := range []string{"required", "options"} {
		assert.NotContains(t, out, gone)
	}
	prev := -1
	for _, k := range []string{"plan:", "server: work", "variables:", "watch: true"} {
		at := strings.Index(out, k)
		require.GreaterOrEqual(t, at, 0, k)
		assert.Greater(t, at, prev, "%s is out of order", k)
		prev = at
	}
	h.fake.Variables["PROJ-PROV"] = append(h.fake.Variables["PROJ-PROV"], provider.Variable{Name: "db_password", Value: "********", Masked: true})
	h.stdout.Reset()
	require.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--print"), h.stderr.String())
	withSecret := h.stdout.String()
	assert.Contains(t, withSecret, `# db_password: "${DB_PASSWORD}"`)
	assert.NotContains(t, withSecret, "\n      db_password:", "a stored secret is not an active line")
	h.stdout.Reset()
	require.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--full", "--print"), h.stderr.String())
	assert.Equal(t, withSecret, h.stdout.String(), "--full is accepted and changes nothing")
}

// BAM-40: the file preset add writes loads, shows Watch yes and follows the build.
func TestPresetAddWrittenFileWatchesByDefault(t *testing.T) {
	h := newHarness(t)
	require.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-BUILD"), h.stderr.String())
	h.stdout.Reset()
	require.Equal(t, 0, h.run("preset", "show", "x"), h.stderr.String())
	assert.Regexp(t, `(?i)watch\s+yes`, h.stdout.String())
	h.stdout.Reset()
	assert.Equal(t, 0, h.run("run", "x", "--dry-run"), h.stderr.String())
}

func TestPresetAddFromBranchKeyUsesShortName(t *testing.T) {
	h := newHarness(t)
	h.fake.Plans["PROJ"] = append(h.fake.Plans["PROJ"], provider.Plan{
		Key: "PROJ-PROV12", Name: "Provision lab - develop", ProjectKey: "PROJ", MasterKey: "PROJ-PROV",
	})
	h.fake.Branches["PROJ-PROV"] = []provider.Branch{{
		Key: "PROJ-PROV12", Name: "Example Project - Provision lab - develop", ShortName: "develop", PlanKey: "PROJ-PROV",
	}}
	require.Equal(t, 0, h.run("preset", "add", "dev", "--plan", "PROJ-PROV12"), h.stderr.String())
	data, err := os.ReadFile(filepath.Join(h.home, ".config", "bam", "presets", "proj.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "plan: PROJ-PROV\n")
	assert.Contains(t, string(data), `branch: "develop"`)
	assert.NotContains(t, string(data), "Example Project - Provision lab - develop")
}

func TestPresetAddWithNothingCopiedSkipsTheReviewHint(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, 0, h.run("preset", "add", "b2", "--plan", "PROJ-BUILD"))
	assert.Contains(t, h.stdout.String(), "added preset b2 to ")
	assert.NotContains(t, h.stderr.String(), "review before commit", "a preset with no variables copied nothing from Bamboo")
}

// When preset add finishes it prints a box of values the last builds
// ran with, for variables that varied; a plan whose builds never varied gets none.
func TestPresetAddPrintsBoxOfRecentValues(t *testing.T) {
	h := newHarness(t)
	h.fake.History["PROJ-PROV12"] = []provider.Build{{Key: "PROJ-PROV12-9", Number: 9}, {Key: "PROJ-PROV12-8", Number: 8}}
	h.fake.BuildVars["PROJ-PROV12-9"] = map[string]string{"cluster_type": "k8s", "cluster_name": "beta"}
	require.Equal(t, 0, h.run("preset", "add", "x", "--plan", "PROJ-PROV", "--branch", "develop"), h.stderr.String())
	out := h.stdout.String()
	assert.Contains(t, out, "values to choose from: recent builds of PROJ-PROV12")
	assert.Contains(t, out, `cluster_type  "k8s"  "dcos"`)
	assert.NotContains(t, out, "cluster_name", "a variable that never varied is not listed")
	data, err := os.ReadFile(filepath.Join(h.root, ".bam.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "values to choose from", "the box is not written to the file")

	h.stdout.Reset()
	h.fake.BuildVars["PROJ-PROV12-9"] = h.fake.BuildVars["PROJ-PROV12-8"]
	require.Equal(t, 0, h.run("preset", "add", "y", "--plan", "PROJ-PROV", "--branch", "develop"), h.stderr.String())
	assert.NotContains(t, h.stdout.String(), "values to choose from")
}

// Reported: preset add --from wrote every global the build inherited, since
// Bamboo lists them all among a build's variables. They are written only
// with --include-globals.
func TestPresetAddFromLeavesBuildGlobalsOutUnlessAsked(t *testing.T) {
	h := newHarness(t)
	h.fake.History["PROJ-PROV12"][0].MasterKey = "PROJ-PROV"
	h.fake.BuildVars["PROJ-PROV12-8"]["global_flag"] = "x"
	assert.Equal(t, 0, h.run("preset", "add", "x", "--from", "PROJ-PROV12-8", "--print"), h.stderr.String())
	assert.Contains(t, h.stdout.String(), `cluster_type: "dcos"`)
	assert.NotContains(t, h.stdout.String(), "global_flag")
	assert.NotContains(t, h.stdout.String(), "not declared by the plan")

	h = newHarness(t)
	h.fake.History["PROJ-PROV12"][0].MasterKey = "PROJ-PROV"
	h.fake.BuildVars["PROJ-PROV12-8"]["global_flag"] = "x"
	assert.Equal(t, 0, h.run("preset", "add", "x", "--from", "PROJ-PROV12-8", "--include-globals", "--print"), h.stderr.String())
	assert.Contains(t, h.stdout.String(), `global_flag: "x"  # not declared by the plan`)
}

// Source: the captain asked to use any name in bam preset add, no restriction.
// Each name is written to the file, listed, shown and run by exactly that
// spelling, and read back as the same name.
func TestPresetAddAcceptsAnyName(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.home, ".config", "bam", "presets", "proj.yaml")
	names := []string{"Deploy QA", "qa.eu", "2nd deploy", "2024", "yes", "Ünï: prod #1", "PROJ-BUILD", "null", "NULL"}
	for _, name := range names {
		require.Equal(t, 0, h.run("preset", "add", name, "--plan", "PROJ-PROV"), name+": "+h.stderr.String())
	}
	for _, name := range names {
		h.stdout.Reset()
		require.Equal(t, 0, h.run("preset", "show", name), name+": "+h.stderr.String())
		assert.Contains(t, h.stdout.String(), path, name)
		assert.Equal(t, 0, h.run("run", name, "--var", "cluster_name=x", "--dry-run"), name+": "+h.stderr.String())
	}
	h.stderr.Reset()
	require.Equal(t, 0, h.run("preset", "add", "PROJ-OTHER", "--plan", "PROJ-PROV"))
	assert.Contains(t, h.stderr.String(), "PROJ-OTHER is also a Bamboo key", "a key-shaped name warns")
	assert.Equal(t, 2, h.run("preset", "add", "Deploy QA", "--plan", "PROJ-PROV"), "a taken name is still refused")
	assert.Equal(t, 2, h.run("preset", "add", "   ", "--plan", "PROJ-PROV"), "a blank name is refused")
}

// Exact spelling is read before another case: both presets stay addressable,
// and bam run reaches each one's own plan.
func TestPresetNameExactMatchBeatsOtherCase(t *testing.T) {
	h := newHarness(t)
	require.Equal(t, 0, h.run("preset", "add", "qa", "--plan", "PROJ-PROV"), h.stderr.String())
	require.Equal(t, 0, h.run("preset", "add", "QA", "--plan", "PROJ-BUILD"), h.stderr.String())
	for name, plan := range map[string]string{"QA": "PROJ-BUILD", "qa": "PROJ-PROV"} {
		h.stdout.Reset()
		require.Equal(t, 0, h.run("run", name, "--var", "cluster_name=x", "--dry-run"), h.stderr.String())
		assert.Contains(t, h.stdout.String(), plan, name)
	}
}

func TestKeyShapedNameNote(t *testing.T) {
	for name, warns := range map[string]bool{
		"PROJ-DEPLOY": true, "proj-deploy": false, "2024": true, "#12": true, "PROJ": true,
		"PROJ-BUILD-12": true, "Deploy QA": false, "qa.eu": false, "deploy-qa": false,
	} {
		note := keyShapedNameNote(name)
		assert.Equal(t, warns, note != "", name)
		if warns {
			assert.Contains(t, note, "now runs this preset", name)
		}
	}
}

// A preset that cannot load must not stop commands that name only a Bamboo
// key: only a word that names a preset asks for the presets to be loaded.
func TestABrokenPresetDoesNotStopACommandNamingAKey(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.home, "bam")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "presets.yaml"), []byte("presets:\n  broken:\n    plan: not-a-plan\n"), 0o644))
	require.NotEqual(t, 0, h.run("preset", "list"), "the config really is refused")
	assert.Equal(t, 0, h.run("logs", "PROJ-BUILD-482", "--failed"), h.stderr.String())
}
