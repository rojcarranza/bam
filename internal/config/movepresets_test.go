package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// presetsHome is a home directory holding presets where releases up to 0.5.0
// kept them, where bam keeps them now, or in both places.
type presetsHome struct {
	bam     string // ~/bam: "folder", or "link" to a dotfiles folder
	oldFile string // ~/bam/presets.yaml: "", "file" or "link"
	oldDir  string // ~/bam/presets/: "", "folder", "link" or "holds link"
	newFile string // ~/.config/bam/presets.yaml: "", "other", "same name" or "dangling link"
	newDir  string // ~/.config/bam/presets/: "", "other" or "same name"
	locked  string // the folder bam cannot write in: "", "old" or "new"
}

func (h presetsHome) String() string {
	return fmt.Sprintf("bam=%s oldFile=%s oldDir=%s newFile=%s newDir=%s locked=%s", h.bam, h.oldFile, h.oldDir, h.newFile, h.newDir, h.locked)
}

func onePreset(name, plan string) string {
	return "# kept\npresets:\n  " + name + ":\n    plan: " + plan + "\n"
}

// build writes the home and returns the plans that ~/bam and ~/.config/bam
// name, by preset. The links are relative, as GNU Stow writes them.
func (h presetsHome) build(t *testing.T, home string) (old, current map[string]string) {
	t.Helper()
	old, current = map[string]string{}, map[string]string{}
	bam, stored := filepath.Join(home, "bam"), filepath.Join(home, "dotfiles", "stored")
	link := func(target, at string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(at), 0o755))
		require.NoError(t, os.Symlink(target, at))
	}
	if h.bam == "link" {
		require.NoError(t, os.MkdirAll(filepath.Join(home, "dotfiles", "bam"), 0o755))
		link(filepath.Join("dotfiles", "bam"), bam)
	} else {
		require.NoError(t, os.MkdirAll(bam, 0o755))
	}
	up := ".." // from ~/bam to the folder that holds stored
	if h.bam != "link" {
		up = filepath.Join("..", "dotfiles")
	}
	switch h.oldFile {
	case "file":
		writeFile(t, filepath.Join(bam, "presets.yaml"), onePreset("smoke", "OLD-FILE"))
	case "link":
		writeFile(t, filepath.Join(stored, "smoke.yaml"), onePreset("smoke", "OLD-FILE"))
		link(filepath.Join(up, "stored", "smoke.yaml"), filepath.Join(bam, "presets.yaml"))
	}
	if h.oldFile != "" {
		old["smoke"] = "OLD-FILE"
	}
	switch h.oldDir {
	case "folder":
		writeFile(t, filepath.Join(bam, "presets", "proj.yaml"), onePreset("deploy", "OLD-DIR"))
		writeFile(t, filepath.Join(bam, "presets", "notes", "README.md"), "kept\n")
	case "link":
		writeFile(t, filepath.Join(stored, "presets", "proj.yaml"), onePreset("deploy", "OLD-DIR"))
		link(filepath.Join(up, "stored", "presets"), filepath.Join(bam, "presets"))
	case "holds link":
		writeFile(t, filepath.Join(stored, "proj.yaml"), onePreset("deploy", "OLD-DIR"))
		link(filepath.Join("..", up, "stored", "proj.yaml"), filepath.Join(bam, "presets", "proj.yaml"))
	}
	if h.oldDir != "" {
		old["deploy"] = "OLD-DIR"
	}

	dir := filepath.Join(home, ".config", "bam")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	switch h.newFile {
	case "other":
		writeFile(t, filepath.Join(dir, "presets.yaml"), onePreset("build", "NEW-FILE"))
		current["build"] = "NEW-FILE"
	case "same name":
		writeFile(t, filepath.Join(dir, "presets.yaml"), onePreset("deploy", "NEW-FILE"))
		current["deploy"] = "NEW-FILE"
	case "dangling link":
		link("nowhere.yaml", filepath.Join(dir, "presets.yaml"))
	}
	switch h.newDir {
	case "other":
		writeFile(t, filepath.Join(dir, "presets", "ops.yaml"), onePreset("provision", "NEW-DIR"))
		current["provision"] = "NEW-DIR"
	case "same name":
		writeFile(t, filepath.Join(dir, "presets", "ops.yaml"), onePreset("smoke", "NEW-DIR"))
		current["smoke"] = "NEW-DIR"
	}
	for name, locked := range map[string]string{"old": bam, "new": dir} {
		if h.locked == name {
			require.NoError(t, os.Chmod(locked, 0o555))
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		}
	}
	return old, current
}

func homeLookup(home string) PresetsLookup {
	return PresetsLookup{Home: home, ConfigDir: filepath.Join(home, ".config", "bam"), Getenv: noEnv}
}

// plansRead are the plans of the presets bam reads in home, by preset.
func plansRead(t *testing.T, l PresetsLookup) map[string]string {
	t.Helper()
	cfg, err := Load(LoadOptions{WorkDir: l.Home, Home: l.Home, PresetsFile: LocatePresets(l).Path, Getenv: noEnv})
	require.NoError(t, err)
	all, err := cfg.Targets()
	require.NoError(t, err)
	plans := map[string]string{}
	for name, preset := range all {
		plans[name] = preset.Plan
	}
	return plans
}

// Issue #121: "Presets in the old ~/bam/ location are migrated without loss,
// and bam says where they went." Every combination of what the old and the
// new place can hold keeps this rule: a preset of ~/bam is read afterwards
// with the plan it had, or bam names the file it left; a preset already in
// ~/.config/bam is read as before; and the presets always load.
func TestMovePresetsLosesNoPresetInAnyState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links and read-only folders need rights a Windows account does not have")
	}
	locks := []string{"", "old", "new"}
	if os.Geteuid() == 0 {
		locks = locks[:1] // root writes in a read-only folder
	}
	for _, bam := range []string{"folder", "link"} {
		for _, oldFile := range []string{"", "file", "link"} {
			for _, oldDir := range []string{"", "folder", "link", "holds link"} {
				for _, newFile := range []string{"", "other", "same name", "dangling link"} {
					for _, newDir := range []string{"", "other", "same name"} {
						for _, locked := range locks {
							h := presetsHome{bam, oldFile, oldDir, newFile, newDir, locked}
							t.Run(h.String(), func(t *testing.T) { checkMoveKeeps(t, h) })
						}
					}
				}
			}
		}
	}
}

func checkMoveKeeps(t *testing.T, h presetsHome) {
	home := t.TempDir()
	old, current := h.build(t, home)
	l := homeLookup(home)

	moves, err := MovePresets(l)
	read := plansRead(t, l)

	left := map[string]bool{}
	for _, m := range moves {
		if m.Left != "" {
			left[m.From] = true
		}
	}
	for name, plan := range current {
		assert.Equal(t, plan, read[name], "a preset already in ~/.config/bam")
	}
	for name, plan := range old {
		from := filepath.Join(home, "bam", map[string]string{"smoke": "presets.yaml", "deploy": "presets"}[name])
		if left[from] {
			assert.NotEmpty(t, current, "bam leaves a preset unread only when it reads others in ~/.config/bam")
			_, statErr := os.Stat(from)
			assert.NoError(t, statErr, "bam names %s, so it must be there", from)
			continue
		}
		assert.Equal(t, plan, read[name], "a preset of ~/bam that bam does not name as left")
	}
	if h.oldDir == "folder" {
		found := false
		for _, dir := range []string{filepath.Join(home, "bam"), l.ConfigDir} {
			if data, readErr := os.ReadFile(filepath.Join(dir, "presets", "notes", "README.md")); readErr == nil {
				found = found || string(data) == "kept\n"
			}
		}
		assert.True(t, found, "a file that is no preset stays beside the presets")
	}

	// A second start finds the same presets, and moves nothing more.
	again, againErr := MovePresets(l)
	assert.Equal(t, err == nil, againErr == nil)
	for _, m := range again {
		assert.NotEmpty(t, m.Left, "%s moved twice", m.From)
	}
	assert.Equal(t, read, plansRead(t, l))
}

// Issue #121: the move takes presets.yaml and presets/ as they are, comments
// and permissions included, and reports each path.
func TestMovePresetsTakesTheFilesAsTheyAre(t *testing.T) {
	home := t.TempDir()
	l := homeLookup(home)
	file, dir := filepath.Join(home, "bam", "presets.yaml"), filepath.Join(home, "bam", "presets")
	writeFile(t, file, onePreset("smoke", "OPS-SMOKE"))
	writeFile(t, filepath.Join(dir, "proj.yaml"), onePreset("deploy-qa", "PROJ-DEPLOY"))
	require.NoError(t, os.Chmod(filepath.Join(dir, "proj.yaml"), 0o600))

	moves, err := MovePresets(l)
	require.NoError(t, err)
	newFile, newDir := filepath.Join(home, ".config", "bam", "presets.yaml"), filepath.Join(home, ".config", "bam", "presets")
	assert.Equal(t, []PresetsMove{{From: dir, To: newDir}, {From: file, To: newFile}}, moves)
	data, err := os.ReadFile(filepath.Join(newDir, "proj.yaml"))
	require.NoError(t, err)
	assert.Equal(t, onePreset("deploy-qa", "PROJ-DEPLOY"), string(data))
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(newDir, "proj.yaml"))
		require.NoError(t, err)
		assert.Equal(t, fs.FileMode(0o600), st.Mode().Perm(), "a presets file may hold a literal secret")
	}
	assert.NoDirExists(t, filepath.Join(home, "bam"), "the emptied folder goes too")
}

// Issue #121: files that someone keeps elsewhere and links into ~/bam stay in
// their folder, so a dotfiles repository does not lose them, and what bam
// writes afterwards still reaches that folder.
func TestMovePresetsLinksWhatIsLinked(t *testing.T) {
	home := t.TempDir()
	l := homeLookup(home)
	kept, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)
	kept = filepath.Join(kept, "dotfiles", "bam")
	writeFile(t, filepath.Join(kept, "presets", "proj.yaml"), onePreset("deploy-qa", "PROJ-DEPLOY"))
	writeFile(t, filepath.Join(kept, "presets.yaml"), onePreset("smoke", "OPS-SMOKE"))
	require.NoError(t, os.Symlink(filepath.Join("dotfiles", "bam"), filepath.Join(home, "bam")))

	moves, err := MovePresets(l)
	require.NoError(t, err)
	file := DefaultPresetsPath(home)
	assert.Equal(t, []PresetsMove{
		{From: filepath.Join(home, "bam", "presets"), To: PresetsDir(file), Linked: filepath.Join(kept, "presets")},
		{From: filepath.Join(home, "bam", "presets.yaml"), To: file, Linked: filepath.Join(kept, "presets.yaml")},
	}, moves)

	for path, stored := range map[string]string{
		file: filepath.Join(kept, "presets.yaml"),
		filepath.Join(PresetsDir(file), "proj.yaml"): filepath.Join(kept, "presets", "proj.yaml"),
	} {
		name := "added-to-" + filepath.Base(path)
		require.NoError(t, WriteTarget(path, []string{"presets"}, TargetDraft{Name: name, Plan: "PROJ-NEW"}, false))
		data, err := os.ReadFile(stored)
		require.NoError(t, err)
		assert.Contains(t, string(data), name)
	}
	moves, err = MovePresets(l)
	require.NoError(t, err)
	assert.Empty(t, moves, "both paths still name one file")
}

// Issue #121, "without loss": a ~/bam that cannot give its files away, such as
// a read-only or mounted folder, keeps them, and bam reads them through a link.
func TestMovePresetsLinksWhenARenameIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("this account writes in a read-only folder")
	}
	home := t.TempDir()
	l := homeLookup(home)
	bam := filepath.Join(home, "bam")
	writeFile(t, filepath.Join(bam, "presets.yaml"), onePreset("smoke", "OPS-SMOKE"))
	require.NoError(t, os.Chmod(bam, 0o555))
	t.Cleanup(func() { _ = os.Chmod(bam, 0o755) })

	moves, err := MovePresets(l)
	require.NoError(t, err)
	require.Len(t, moves, 1)
	assert.NotEmpty(t, moves[0].Linked)
	assert.FileExists(t, filepath.Join(bam, "presets.yaml"))
	assert.Equal(t, DefaultPresetsPath(home), LocatePresets(l).Path)
	assert.Equal(t, map[string]string{"smoke": "OPS-SMOKE"}, plansRead(t, l))
}

// Issue #121: presets that would stop every command when bam reads them
// beside the ones in ~/.config/bam stay where they are, and bam says why.
func TestMovePresetsLeavesWhatWouldNotLoad(t *testing.T) {
	for body, why := range map[string]string{
		"presets: [\n":                           "invalid ",
		"presets:\n  \" \":\n    plan: PROJ-X\n": "preset",
		onePreset("build", "PROJ-OTHER-BUILD"):   `preset "build" is defined in both `,
	} {
		home := t.TempDir()
		l := homeLookup(home)
		writeFile(t, DefaultPresetsPath(home), onePreset("build", "PROJ-BUILD"))
		dir := filepath.Join(home, "bam", "presets")
		writeFile(t, filepath.Join(dir, "proj.yaml"), body)

		moves, err := MovePresets(l)
		require.NoError(t, err)
		require.Len(t, moves, 1, body)
		assert.Equal(t, dir, moves[0].From)
		assert.Contains(t, moves[0].Left, why)
		assert.Contains(t, moves[0].Left, filepath.Join(dir, "proj.yaml"))
		assert.Equal(t, map[string]string{"build": "PROJ-BUILD"}, plansRead(t, l))
	}
}

// Issue #121, "BAM_PRESETS still overrides": a file the variable names stays
// where it is. An XDG_CONFIG_HOME set for one run, as a test or a sandbox
// does, must not take the presets into a folder that is about to go.
func TestMovePresetsStaysOutOf(t *testing.T) {
	for name, change := range map[string]func(l *PresetsLookup){
		"BAM_PRESETS": func(l *PresetsLookup) {
			l.Getenv = envOf(map[string]string{"BAM_PRESETS": filepath.Join(l.Home, "bam", "presets.yaml")})
		},
		"another config directory": func(l *PresetsLookup) { l.ConfigDir = filepath.Join(l.Home, "throwaway", "bam") },
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			l := homeLookup(home)
			change(&l)
			writeFile(t, filepath.Join(home, "bam", "presets", "proj.yaml"), onePreset("deploy-qa", "PROJ-DEPLOY"))

			moves, err := MovePresets(l)
			require.NoError(t, err)
			assert.Empty(t, moves)
			assert.FileExists(t, filepath.Join(home, "bam", "presets", "proj.yaml"))
			assert.Equal(t, map[string]string{"deploy-qa": "PROJ-DEPLOY"}, plansRead(t, l))
		})
	}
}

// Issue #121: several shells or a set run can start bam at the same moment
// after an upgrade. Together they lose no preset; on Linux and macOS they also
// move each path once and report no trouble.
func TestMovePresetsFromSeveralProcessesAtOnce(t *testing.T) {
	for range 25 {
		home := t.TempDir()
		l := homeLookup(home)
		writeFile(t, filepath.Join(home, "bam", "presets.yaml"), onePreset("smoke", "OPS-SMOKE"))
		writeFile(t, filepath.Join(home, "bam", "presets", "proj.yaml"), onePreset("deploy-qa", "PROJ-DEPLOY"))
		var wg sync.WaitGroup
		results := make([][]PresetsMove, 8)
		errs := make([]error, len(results))
		for i := range results {
			wg.Go(func() { results[i], errs[i] = MovePresets(l) })
		}
		wg.Wait()
		// Windows renames no file that another process reads. There a process
		// may say so, or repeat a notice, and the next run moves the rest.
		if runtime.GOOS != "windows" {
			moved := map[string]int{}
			for i := range results {
				require.NoError(t, errs[i])
				for _, m := range results[i] {
					require.Empty(t, m.Left)
					moved[filepath.Base(m.From)]++
				}
			}
			assert.Equal(t, map[string]int{"presets": 1, "presets.yaml": 1}, moved)
		}
		next, err := MovePresets(l)
		require.NoError(t, err)
		for _, m := range next {
			require.Empty(t, m.Left)
		}
		assert.Equal(t, map[string]string{"smoke": "OPS-SMOKE", "deploy-qa": "PROJ-DEPLOY"}, plansRead(t, l))
	}
}
