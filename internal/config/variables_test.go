package config

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Issue #59: bam hides the secrets it knows wherever they were written, so a
// value in any layer, another repository's included, must be found.
func TestEachVariableReadsEveryLayer(t *testing.T) {
	preset := func(v string) map[string]Target {
		return map[string]Target{"deploy": {Defaults: StringMap{"key": v}, Options: StringListMap{"key": {v + "-option"}}}}
	}
	set := func(v string) map[string]Set {
		return map[string]Set{"release": {Stages: []Stage{{
			{Target: "deploy", Vars: StringMap{"key": v}},
			{Target: "deploy", Matrix: &Matrix{Product: map[string][]string{"key": {v + "-product"}}}},
			{Target: "deploy", Matrix: &Matrix{Sets: []StringMap{{"key": v + "-entry"}}}},
		}}}}
	}
	c := &Config{
		Project: &ProjectFile{Targets: preset("project"), Sets: set("project-set")},
		Machine: &MachineFile{Targets: preset("machine"), Sets: set("machine-set"),
			Repos: map[string]Repo{"~/src/other": {Targets: preset("repo"), Sets: set("repo-set")}}},
		Presets:         &PresetsFile{Presets: preset("personal")},
		PresetsDirFiles: []PresetsSource{{Presets: preset("directory")}},
	}
	var got []string
	c.EachVariable(func(name, value string) {
		assert.Equal(t, "key", name)
		got = append(got, value)
	})
	slices.Sort(got)
	assert.Equal(t, []string{
		"directory", "directory-option",
		"machine", "machine-option", "machine-set", "machine-set-entry", "machine-set-product",
		"personal", "personal-option",
		"project", "project-option", "project-set", "project-set-entry", "project-set-product",
		"repo", "repo-option", "repo-set", "repo-set-entry", "repo-set-product",
	}, got)
}
