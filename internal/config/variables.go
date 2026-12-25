package config

// EachVariable calls f with every variable value written in the
// configuration: each layer's own presets, their options, and the sets with
// their matrices. It covers the layers a merge hides and the entries of
// other repositories, because a secret is one wherever it is written.
func (c *Config) EachVariable(f func(name, value string)) {
	each := func(m map[string]string) {
		for name, value := range m {
			f(name, value)
		}
	}
	lists := func(m map[string][]string) {
		for name, values := range m {
			for _, value := range values {
				f(name, value)
			}
		}
	}
	presets := func(targets map[string]Target) {
		for _, t := range targets {
			each(t.Defaults)
			lists(t.Options)
		}
	}
	sets := func(sets map[string]Set) {
		for _, s := range sets {
			for _, stage := range s.Stages {
				for _, run := range stage {
					each(run.Vars)
					if run.Matrix == nil {
						continue
					}
					lists(run.Matrix.Product)
					for _, entry := range run.Matrix.Sets {
						each(entry)
					}
				}
			}
		}
	}
	if c.Project != nil {
		presets(c.Project.Targets)
		sets(c.Project.Sets)
	}
	if c.Machine != nil {
		presets(c.Machine.Targets)
		sets(c.Machine.Sets)
		for _, repo := range c.Machine.Repos {
			presets(repo.Targets)
			sets(repo.Sets)
		}
	}
	for _, s := range c.presetsSources() {
		presets(s.Presets)
	}
}
