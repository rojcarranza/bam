package cli

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecuteMovesConfigFromTheOldDirectory(t *testing.T) {
	h := newHarness(t)
	legacy := filepath.Join(h.home, "Library", "Application Support", "bam")
	h.env.Paths.LegacyConfigDir = legacy
	require.NoError(t, os.MkdirAll(legacy, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "config.yaml"), []byte(
		"version: 1\nservers:\n  home:\n    url: http://bamboo.lab.example:8085\n"), 0o644))

	assert.Equal(t, 0, h.run("server", "list"))
	assert.Regexp(t, `home\s+http://bamboo.lab.example:8085\s+machine`, h.stdout.String())
	assert.Equal(t, "moved config.yaml from "+legacy+" to "+filepath.Dir(h.env.Paths.MachineConfig)+"\n", h.stderr.String())
	assert.FileExists(t, h.env.Paths.MachineConfig)
	assert.NoFileExists(t, filepath.Join(legacy, "config.yaml"))

	assert.Equal(t, 0, h.run("server", "list"))
	assert.Empty(t, h.stderr.String(), "the move is reported once")
}

func TestExecuteLeavesFilesAnOverrideNames(t *testing.T) {
	h := newHarness(t)
	legacy := filepath.Join(h.home, "Library", "Application Support", "bam")
	h.env.Paths.LegacyConfigDir = legacy
	require.NoError(t, os.MkdirAll(legacy, 0o700))
	h.env.Paths.MachineConfig = filepath.Join(legacy, "config.yaml")
	require.NoError(t, os.WriteFile(h.env.Paths.MachineConfig, []byte(
		"version: 1\nservers:\n  home:\n    url: http://bamboo.lab.example:8085\n"), 0o644))
	denylist := filepath.Join(legacy, "fixture-denylist.txt")
	require.NoError(t, os.WriteFile(denylist, []byte("term\n"), 0o600))
	h.vars["BAM_FIXTURE_DENYLIST"] = denylist

	assert.Equal(t, 0, h.run("server", "list"))
	assert.Regexp(t, `home\s+http://bamboo.lab.example:8085\s+machine`, h.stdout.String())
	assert.Empty(t, h.stderr.String())
	assert.FileExists(t, h.env.Paths.MachineConfig)
	assert.FileExists(t, denylist)
}

func TestSystemEnvConfigPathsAreAbsoluteWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("BAM_CONFIG", "")

	env := SystemEnv()
	assert.True(t, filepath.IsAbs(env.Paths.MachineConfig), env.Paths.MachineConfig)
	assert.True(t, filepath.IsAbs(env.Paths.Credentials), env.Paths.Credentials)
}

// Issue #126: an upgrade keeps its servers and token when the move fails;
// bam warns and reads the files it could not move from the old directory.
func TestExecuteReadsTheOldConfigWhenTheMoveFails(t *testing.T) {
	h := newHarness(t)
	legacy := filepath.Join(h.home, "Library", "Application Support", "bam")
	h.env.Paths.LegacyConfigDir = legacy
	require.NoError(t, os.MkdirAll(legacy, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "config.yaml"), []byte(
		"version: 1\nservers:\n  home:\n    url: http://bamboo.lab.example:8085\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "credentials.yaml"), []byte(
		"http://bamboo.lab.example:8085: tok-home\n"), 0o600))
	// ~/.config is a file, so ~/.config/bam cannot be made.
	require.NoError(t, os.WriteFile(filepath.Join(h.home, ".config"), nil, 0o644))

	assert.Equal(t, 0, h.run("server", "list"))
	assert.Regexp(t, `home\s+http://bamboo.lab.example:8085\s+machine\s+yes`, h.stdout.String())
	stderr := h.stderr.String()
	assert.Contains(t, stderr, "warning: could not move config from "+legacy+": ")
	assert.Contains(t, stderr, "reading config.yaml from "+legacy+"\n")
	assert.Contains(t, stderr, "reading credentials.yaml from "+legacy+"\n")
	assert.FileExists(t, filepath.Join(legacy, "config.yaml"))
	assert.FileExists(t, filepath.Join(legacy, "credentials.yaml"))
}

// presetsBefore writes presets where bam 0.5 and older kept them in home.
func presetsBefore(t *testing.T, home string) (file, dir string) {
	t.Helper()
	file, dir = filepath.Join(home, "bam", "presets.yaml"), filepath.Join(home, "bam", "presets")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(file, []byte("presets:\n  smoke:\n    plan: OPS-SMOKE\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "proj.yaml"), []byte("presets:\n  deploy-qa:\n    plan: PROJ-DEPLOY\n"), 0o600))
	return file, dir
}

// Issue #121: "Presets in the old ~/bam/ location are migrated without loss,
// and bam says where they went"; "bam preset add writes under
// ~/.config/bam/presets/ by default".
func TestExecuteMovesPresetsOutOfTheOldFolder(t *testing.T) {
	h := newHarness(t)
	file, dir := presetsBefore(t, h.home)
	now := filepath.Join(h.home, ".config", "bam")

	assert.Equal(t, 0, h.run("preset", "list"))
	assert.Regexp(t, `deploy-qa\s+PROJ-DEPLOY`, h.stdout.String())
	assert.Regexp(t, `smoke\s+OPS-SMOKE`, h.stdout.String())
	assert.Contains(t, h.stderr.String(), "moved "+dir+" to "+filepath.Join(now, "presets")+"\n"+
		"moved "+file+" to "+filepath.Join(now, "presets.yaml")+"\n")
	assert.NoDirExists(t, filepath.Join(h.home, "bam"))

	assert.Equal(t, 0, h.run("preset", "add", "nightly", "--plan", "PROJ-BUILD"))
	assert.NotContains(t, h.stderr.String(), "moved", "the move is reported once")
	data, err := os.ReadFile(filepath.Join(now, "presets", "proj.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "nightly:")
	assert.Contains(t, string(data), "deploy-qa:")
}

// Issue #121, "bam says where they went": a shell throws away what bam prints
// while it completes a word, so Tab reads the old presets and moves nothing.
func TestCompletionReadsTheOldPresetsWithoutMovingThem(t *testing.T) {
	h := newHarness(t)
	file, _ := presetsBefore(t, h.home)
	for _, complete := range []string{"__complete", "__completeNoDesc"} {
		assert.Equal(t, 0, h.run(complete, "run", "smo"))
		assert.Contains(t, h.stdout.String(), "smoke")
		assert.FileExists(t, file)
	}
}

// Issue #121, "without loss": bam still reads presets it cannot move.
func TestExecuteReadsTheOldPresetsWhenTheMoveFails(t *testing.T) {
	if goruntime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("this account writes in a read-only folder")
	}
	h := newHarness(t)
	file, _ := presetsBefore(t, h.home)
	now := filepath.Join(h.home, ".config", "bam")
	require.NoError(t, os.MkdirAll(now, 0o755))
	require.NoError(t, os.Chmod(now, 0o555))
	t.Cleanup(func() { _ = os.Chmod(now, 0o755) })

	assert.Equal(t, 0, h.run("preset", "list"))
	assert.Regexp(t, `deploy-qa\s+PROJ-DEPLOY`, h.stdout.String())
	assert.Regexp(t, `smoke\s+OPS-SMOKE`, h.stdout.String())
	assert.Contains(t, h.stderr.String(), "warning: could not move your presets to "+now+": ")
	assert.Contains(t, h.stderr.String(), "\nreading them from "+filepath.Dir(file)+"\n")
}

// Issue #121, "without loss": presets an older bam wrote after the move are
// named on every run until someone brings them over.
func TestExecuteNamesOldPresetsItDoesNotRead(t *testing.T) {
	h := newHarness(t)
	_, dir := presetsBefore(t, h.home)
	now := filepath.Join(h.home, ".config", "bam", "presets")
	require.NoError(t, os.MkdirAll(now, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(now, "proj.yaml"), []byte("presets:\n  build-all:\n    plan: PROJ-ALL\n"), 0o600))

	for range 2 {
		assert.Equal(t, 0, h.run("preset", "list"))
		assert.Regexp(t, `build-all\s+PROJ-ALL`, h.stdout.String())
		assert.Contains(t, h.stderr.String(), "warning: bam does not read "+dir+": "+now+" is there already\n"+
			"  try: move its presets to "+now+", then remove it\n")
	}
	assert.FileExists(t, filepath.Join(dir, "proj.yaml"))
}

// Issue #121: "Git Bash and WSL can still share one presets directory",
// before and after bam.exe moves it.
func TestGitBashAndWSLShareOnePresetsDirectory(t *testing.T) {
	wsl, gitBash := newHarness(t), newHarness(t)
	presetsBefore(t, gitBash.home)
	wsl.vars["WSL_DISTRO_NAME"] = "Ubuntu"
	wsl.env.Glob = func(string) ([]string, error) { return []string{gitBash.home}, nil }

	assert.Equal(t, 0, wsl.run("preset", "list"))
	assert.Regexp(t, `deploy-qa\s+PROJ-DEPLOY`, wsl.stdout.String())
	assert.DirExists(t, filepath.Join(gitBash.home, "bam"), "an older bam.exe reads presets only there, so bam in WSL leaves them")

	assert.Equal(t, 0, gitBash.run("preset", "list"))
	assert.Contains(t, gitBash.stderr.String(), "moved ")
	assert.Equal(t, 0, wsl.run("preset", "add", "from-wsl", "--plan", "PROJ-BUILD"))
	assert.Equal(t, 0, gitBash.run("preset", "list"))
	for _, preset := range []string{"deploy-qa", "smoke", "from-wsl"} {
		assert.Contains(t, gitBash.stdout.String(), preset)
	}
	assert.NoDirExists(t, filepath.Join(wsl.home, ".config", "bam", "presets"))
}
