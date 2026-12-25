package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/config"
	"github.com/rojcarranza/bam/internal/credential"
	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/view"
	"github.com/rojcarranza/bam/internal/view/tui"
	"github.com/spf13/cobra"
)

func init() { commandSets = append(commandSets, addPresets) }

func addPresets(root *cobra.Command, r *runtime) {
	p := subgroup(root, "preset", "Run presets: list, show, add, edit, rm, sync, migrate", groupRun)
	p.SuggestFor = []string{"target", "targets"} // bam target was renamed to bam preset
	p.AddCommand(newTargetListCmd(r), newTargetShowCmd(r), newTargetAddCmd(r), newPresetEditCmd(r), newPresetRmCmd(r), newTargetSyncCmd(r), newPresetMigrateCmd(r))
	c := newInitCmd(r)
	c.GroupID = groupSetup
	root.AddCommand(c)
}

// presetWord explains the words bam preset has no command for. Without it,
// "preset run" would suggest "preset rm", which deletes the preset.
func presetWord(args []string) error {
	if args[0] == "run" {
		try := "bam run <preset>"
		if len(args) > 1 {
			try = "bam run " + config.ShellWord(args[1])
		}
		return errs.Usagef("bam preset has no \"run\" command").
			WithWhy("presets run with bam run").
			WithTry(try)
	}
	if slices.Contains([]string{"update", "modify", "change", "set"}, args[0]) {
		try := "bam preset edit <name>"
		if len(args) > 1 {
			try = "bam preset edit " + config.ShellWord(args[1])
		}
		return errs.Usagef("bam preset has no %q command", args[0]).
			WithWhy("bam preset edit changes a saved preset").
			WithTry(try)
	}
	return nil
}

// defaultTargetName is the lowercased plan part of a plan key.
func defaultTargetName(planKey string) string {
	if i := strings.Index(planKey, "-"); i >= 0 {
		return strings.ToLower(planKey[i+1:])
	}
	return strings.ToLower(planKey)
}

func newTargetListCmd(r *runtime) *cobra.Command {
	return &cobra.Command{
		Use:     "list [text]",
		Aliases: []string{"ls"},
		Short:   "List run presets from your presets files, .bam.yaml and the machine config",
		Long: "List run presets from your presets files, .bam.yaml and the machine config.\n" +
			"With text, list only the presets whose name or plan contains it, ignoring case.",
		Example: "  bam preset list\n  bam preset list prov",
		Args:    cobra.MaximumNArgs(1),
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			cfg, err := r.config()
			if err != nil {
				return err
			}
			infos, err := app.DescribeTargets(cfg, r.env.Getenv)
			if err != nil {
				return err
			}
			if len(args) == 1 {
				infos = matching(infos, args[0], func(t app.TargetInfo) []string { return []string{t.Name, t.Plan} })
			}
			loc := r.presets()
			if !r.flags.json {
				fmt.Fprintln(r.env.Stderr, "presets file: "+loc.Path)
				fmt.Fprintln(r.env.Stderr, "presets dir:  "+config.PresetsDir(loc.Path))
				if loc.Note != "" {
					fmt.Fprintln(r.env.Stderr, "  note: "+loc.Note)
				}
			}
			if !r.flags.json && len(infos) == 0 {
				if len(args) == 1 {
					r.note(fmt.Sprintf("no presets match %q", args[0]), "bam preset list")
				} else {
					r.noPresets(cfg)
				}
				return nil
			}
			return r.show(view.Docs(infos, view.TargetJSON), func(o view.Out) error { return view.Targets(o, infos) })
		}),
	}
}

// noPresets explains an empty preset list, naming presets that only apply in other repositories.
func (r *runtime) noPresets(cfg *config.Config) {
	r.note(noPresetsMessage(cfg))
}

// noPresetsMessage is what noPresets says and the command it suggests.
func noPresetsMessage(cfg *config.Config) (msg, try string) {
	if other := cfg.OtherRepoTargets(); len(other) > 0 {
		n, roots := 0, []string{}
		for _, root := range slices.Sorted(maps.Keys(other)) {
			n += len(other[root])
			roots = append(roots, root+" ("+strings.Join(other[root], ", ")+")")
		}
		return fmt.Sprintf("no presets apply here; %d are defined for other repositories: %s", n, strings.Join(roots, ", ")),
			"run bam from that repository, or bam preset migrate to use them anywhere"
	}
	return "no presets configured", "bam preset add <name> --plan PROJ-PLAN"
}

func newTargetShowCmd(r *runtime) *cobra.Command {
	return &cobra.Command{
		Use:               "show <name>",
		Short:             "Show a run preset with its defaults, options and origin",
		Example:           "  bam preset show provision\n  bam preset show provision --json",
		SuggestFor:        showSuggest,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: r.completeTargets,
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			cfg, err := r.config()
			if err != nil {
				return err
			}
			info, err := app.DescribeTarget(cfg, r.env.Getenv, args[0])
			if err != nil {
				return err
			}
			return r.show(view.TargetJSON(info), func(o view.Out) error { return view.TargetDetail(o, info) })
		}),
	}
}

// presetAddFlags holds bam preset add's flags.
type presetAddFlags struct {
	plan, from, branch, file       string
	includeGlobals                 bool
	shared, printOnly, force, full bool
}

// pageLink turns page links in --from and --plan into keys and returns the
// link whose server bam connects to, or "" for the default server.
func (f *presetAddFlags) pageLink() (link, linkKey string, err error) {
	if key, ok := pageKey(f.from); ok {
		link, linkKey, f.from = f.from, key, key
	}
	key, ok := pageKey(f.plan)
	if !ok {
		return link, linkKey, nil
	}
	if link == "" {
		link, linkKey = f.plan, key
	} else if a, b := originOf(link), originOf(f.plan); a != b {
		return "", "", errs.Usagef("--plan is on %s but --from is on %s", b, a).
			WithTry("pass links to the same server, or plain keys")
	}
	f.plan = key
	return link, linkKey, nil
}

// originOf is the server origin of a link, or "" when it has none.
func originOf(link string) string {
	o, _ := credential.Origin(link)
	return o
}

// check validates the flags on their own, before any network.
func (f *presetAddFlags) check(r *runtime, name string) error {
	if f.plan == "" && !app.IsBuildKey(f.from) {
		try := fmt.Sprintf("bam preset add %s --plan PROJ-PLAN, or --from PROJ-PLAN-41", config.ShellWord(name))
		switch up := strings.ToUpper(f.from); {
		case app.IsSourcePlan(f.from):
			try = fmt.Sprintf("--from %s copies values; name the plan the preset runs: bam preset add %s --plan PROJ-PLAN --from %s", f.from, config.ShellWord(name), f.from)
		case app.IsBuildKey(up):
			try = "keys are uppercase: did you mean --from " + up + "?"
		case app.IsPlanKey(up):
			try = fmt.Sprintf("bam preset add %s --plan PROJ-PLAN --from %s", config.ShellWord(name), up)
		}
		return errs.Usagef("--plan is required").WithTry(try)
	}
	if f.shared && f.file != "" {
		return errs.Usagef("--shared and --file cannot be used together").
			WithTry("--file for a file in your presets directory, --shared for .bam.yaml")
	}
	if f.file != "" {
		if _, err := config.PresetsDirFile(r.presetsWritePath(), f.file); err != nil {
			return err
		}
	}
	return nil
}

// save writes the preset to .bam.yaml with --shared, else to the presets
// directory, and returns the file it wrote.
func (f *presetAddFlags) save(r *runtime, d config.TargetDraft) (string, error) {
	path, keyPath, err := f.target(r, d)
	if err != nil {
		return "", err
	}
	err = config.WriteTarget(path, keyPath, d, f.force)
	r.configChanged()
	return path, err
}

// presetServer is the alias a new preset names under server: the one bam
// connects to (the page link's server when link is set). It is empty for the
// BAM_URL server, which has no alias a file could name.
func (r *runtime) presetServer(link string) string {
	cfg, err := r.config()
	if err != nil {
		return ""
	}
	var s config.ResolvedServer
	if link != "" {
		origin, oerr := credential.Origin(link)
		if oerr != nil {
			return ""
		}
		s, _ = serverForOrigin(cfg, origin)
	} else if s, err = cfg.SelectServer(r.flags.server, ""); err != nil {
		return ""
	}
	if s.Alias == config.EnvServerAlias {
		return ""
	}
	return s.Alias
}

func (f *presetAddFlags) run(r *runtime, cmd *cobra.Command, name string) error {
	// A pasted page link names its server: connect there instead of the default.
	link, linkKey, err := f.pageLink()
	if err != nil {
		return err
	}
	var svc *app.Service
	asking := f.interactive(r)
	if asking && (name == "" || (f.plan == "" && !app.IsBuildKey(f.from))) {
		if svc, name, err = f.guide(r, cmd, name); err != nil {
			return err
		}
	}
	if err := f.check(r, name); err != nil {
		return err
	}
	o := app.GenerateOptions{Name: name, PlanKey: f.plan, From: f.from, IncludeUndeclared: f.includeGlobals, Branch: f.branch, Server: r.presetServer(link)}
	if err := app.CheckGenerate(o); err != nil {
		return err
	}
	if svc == nil {
		if link != "" {
			svc, err = r.connectPage(link, linkKey)
		} else {
			svc, _, err = r.connect(cmd.Context(), "")
		}
		if err != nil {
			return err
		}
	}
	d, err := svc.GenerateTarget(cmd.Context(), o)
	if err != nil {
		return err
	}
	if f.printOnly {
		key := "presets"
		if f.shared {
			key = "targets"
		}
		if _, err := fmt.Fprint(r.env.Stdout, config.DraftYAML(key, d)); err != nil {
			return err
		}
		printSourceSummary(r.env.Stderr, d)
		printRecentBox(r.env.Stderr, d.BuildPlan, svc.RecentValues(cmd.Context(), d))
		return nil
	}
	filled := false
	if asking && len(d.Vars) > 0 {
		if d, err = f.fillForm(r, cmd, svc, d); err != nil {
			return err
		}
		filled = true
	}
	path, err := f.save(r, d)
	if err != nil {
		return err
	}
	fmt.Fprintf(r.env.Stdout, "added preset %s to %s\n", d.Name, path)
	if n := keyShapedNameNote(d.Name); n != "" {
		fmt.Fprintln(r.env.Stderr, n)
	}
	if d.Note != "" {
		fmt.Fprintln(r.env.Stderr, "note: "+d.Note)
	}
	if len(d.Vars) > 0 {
		fmt.Fprintln(r.env.Stderr, "review before commit: values copied from Bamboo")
	}
	printSourceSummary(r.env.Stderr, d)
	if !filled {
		printRecentBox(r.env.Stdout, d.BuildPlan, svc.RecentValues(cmd.Context(), d))
	}
	return nil
}

// printSourceSummary says what bam preset add --from PLAN did with the
// source plan's variables: what it copied, which secrets kept the preset
// plan's own treatment, and which variables it left out. It prints nothing
// for a preset not copied from a plan.
func printSourceSummary(w io.Writer, d config.TargetDraft) {
	src := d.Source
	if src.Plan == "" {
		return
	}
	fmt.Fprintf(w, "copied %d of %d variables from %s\n", len(src.Copied), len(d.Vars), src.Plan)
	if len(src.Secrets) > 0 {
		fmt.Fprintf(w, "secrets keep %s's own treatment, Bamboo never returns their values: %s\n", d.Plan, strings.Join(src.Secrets, ", "))
	}
	if len(src.Left) > 0 {
		fmt.Fprintf(w, "not declared by %s, left out: %s\n", d.Plan, strings.Join(src.Left, ", "))
		fmt.Fprintf(w, "add one later with bam preset edit %s --var NAME=VALUE\n", config.ShellWord(d.Name))
	}
}

// printRecentBox lists the values recent builds of plan ran with, for the
// variables that varied, so a person can pick one when editing the preset.
// It prints nothing when no variable varied.
func printRecentBox(w io.Writer, plan string, vars []app.RecentVar) {
	if len(vars) == 0 {
		return
	}
	width := 0
	for _, v := range vars {
		width = max(width, len(v.Name))
	}
	rows := make([]string, len(vars))
	inner := 0
	for i, v := range vars {
		q := make([]string, len(v.Values))
		for j, val := range v.Values {
			q[j] = strconv.Quote(val)
		}
		rows[i] = fmt.Sprintf("%-*s  %s", width, v.Name, strings.Join(q, "  "))
		inner = max(inner, utf8.RuneCountInString(rows[i]))
	}
	title := fmt.Sprintf("values to choose from: recent builds of %s", plan)
	inner = max(inner, utf8.RuneCountInString(title)+1)
	fmt.Fprintf(w, "┌─ %s %s┐\n", title, strings.Repeat("─", inner-utf8.RuneCountInString(title)-1))
	for _, row := range rows {
		fmt.Fprintf(w, "│ %s%s │\n", row, strings.Repeat(" ", inner-utf8.RuneCountInString(row)))
	}
	fmt.Fprintf(w, "└─%s┘\n", strings.Repeat("─", inner+1))
}

func newTargetAddCmd(r *runtime) *cobra.Command {
	var fl presetAddFlags
	cmd := &cobra.Command{
		Use:        "add <name> --plan KEY",
		Short:      "Generate a run preset from a plan's declared variables",
		SuggestFor: []string{"new", "create"},
		Long: "add reads the plan's declared variables from Bamboo and writes a preset named <name>.\n" +
			"It writes the plan's project file in your presets directory (~/bam/presets/proj.yaml for\n" +
			"PROJ-DEPLOY, or beside BAM_PRESETS), creating it if needed; those presets work in every\n" +
			"directory. --file NAME writes NAME.yaml in that directory instead, for presets that belong to no\n" +
			"one project; --shared writes the repository's .bam.yaml. Change values later with bam preset edit,\n" +
			"then run it with bam run <name>. --from with a full build key implies --plan and the build's\n" +
			"branch. The preset lists every variable the plan declares, with its plan default filled in; a secret\n" +
			"the plan stores is a commented line. It also writes the server you connected to, the plan branch,\n" +
			"and watch: true, with no per-line comments except one on a variable the plan does not declare.\n" +
			"--from writes only the plan's declared variables; --include-globals adds the other variables\n" +
			"the build ran with, which Bamboo fills with every global.\n" +
			"--from with another plan's key, plan branch key or page link (PROJ-A) copies that plan's variable\n" +
			"values into the new preset, matched by name to the variables --plan declares; --plan is still\n" +
			"required, and branch and repositories come from it. Bamboo never returns a secret's value, so a\n" +
			"secret keeps the plan's own treatment. Variables only the source has are left out and listed.\n" +
			"On a terminal, add first opens a form with one row per variable: type a value, step through\n" +
			"the plan default and up to three values the last 10 builds ran with with the left and right\n" +
			"arrows, ctrl-s writes the file, esc writes nothing. A secret's row takes no value, only the name\n" +
			"of an environment variable your shell sets. With no name, or no --plan, it asks for them\n" +
			"first. With a pipe, --no-tui, --json or --print there is no form: add writes the plan's\n" +
			"values and prints a box, in the terminal only, with those recent values for each variable that varied.",
		Example: "  bam preset add deploy-qa --plan PROJ-DEPLOY\n" +
			"  bam preset add deploy-qa --plan PROJ-DEPLOY --branch main --from last\n" +
			"  bam preset add deploy-eu --from PROJ-DEPLOY-41\n" +
			"  bam preset add deploy-b --plan PROJ-B --from PROJ-A\n" +
			"  bam preset add deploy-package --plan PROJ-PKG --file custom-presets\n" +
			"  bam preset add provision-lab --plan PROJ-PROV --shared\n" +
			"  bam run deploy-qa --dry-run",
		Args: func(cmd *cobra.Command, args []string) error {
			// On a terminal, a missing name is asked for.
			if len(args) == 0 && fl.interactive(r) {
				return nil
			}
			// "bam preset add web PROJ-PLAN": the plan stands in for --plan.
			if len(args) == 2 && fl.plan == "" && app.IsPlanKey(args[1]) {
				fl.plan = args[1]
				return nil
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			return fl.run(r, cmd, name)
		}),
	}
	f := cmd.Flags()
	f.StringVar(&fl.plan, "plan", "", "plan key or plan page link to generate from; optional when --from is a build key")
	f.StringVar(&fl.from, "from", "", "build whose variable values fill the preset (number, key or last), or a plan, plan branch or plan page link to copy matching variable values from")
	f.BoolVar(&fl.includeGlobals, "include-globals", false, "with --from, also write the build's variables the plan does not declare (Bamboo globals)")
	f.StringVarP(&fl.branch, "branch", "b", "", "default branch for the preset; defaults to the --from build's branch")
	f.BoolVar(&fl.shared, "shared", false, "write to the repository's .bam.yaml instead of your presets directory")
	f.StringVar(&fl.file, "file", "", "write NAME.yaml in your presets directory instead of the plan's project file")
	f.BoolVar(&fl.printOnly, "print", false, "print the YAML and write nothing")
	f.BoolVar(&fl.force, "force", false, "replace an existing preset")
	f.BoolVar(&fl.full, "full", false, "no effect; the preset always lists every key")
	_ = f.MarkHidden("full")
	_ = cmd.RegisterFlagCompletionFunc("plan", r.completePlans)
	return cmd
}

func newPresetRmCmd(r *runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "rm [name]",
		Short: "Remove a run preset from every file that defines it",
		Long: "Remove a run preset from every file that defines it.\n" +
			"On a terminal, bam preset rm with no name opens the list of presets to pick from, and asks\n" +
			"before it removes one; --yes skips the question. With a pipe, --json, --no-tui or\n" +
			"BAM_NO_TUI, bam never asks: rm NAME removes at once and rm alone is a usage error.\n" +
			"A preset that a set uses is kept.",
		Example:           "  bam preset rm\n  bam preset rm deploy-qa\n  bam preset rm deploy-qa --yes",
		SuggestFor:        []string{"remove", "delete"},
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: r.completeTargets,
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			cfg, err := r.config()
			if err != nil {
				return err
			}
			canAsk := !r.flags.json && r.tuiAllowed()
			var name string
			if len(args) == 1 {
				name = args[0]
			} else if name, err = r.pickPresetToRemove(cmd, cfg, canAsk); err != nil {
				return err
			}
			t, err := removablePreset(cfg, name)
			if err != nil {
				return err
			}
			if canAsk && !yes {
				fmt.Fprint(r.env.Stderr, removeQuestion(t))
				answer, _ := bufio.NewReader(r.env.Stdin).ReadString('\n')
				if x := strings.ToLower(strings.TrimSpace(answer)); x != "y" && x != "yes" {
					r.note("nothing removed", "")
					return nil
				}
			}
			removed, err := deletePreset(t)
			for _, l := range removed {
				fmt.Fprintf(r.env.Stdout, "removed preset %s from %s\n", name, l)
			}
			if err == nil {
				r.notePinned(cfg, name)
			}
			return err
		}),
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask first")
	return cmd
}

// pickPresetToRemove is bare bam preset rm: on a terminal, the picker of bare
// bam run; anywhere else a usage error, because a script must never wait on
// a key.
func (r *runtime) pickPresetToRemove(cmd *cobra.Command, cfg *config.Config, canAsk bool) (string, error) {
	if !canAsk {
		return "", errs.Usagef("bam preset rm needs a preset name").
			WithWhy("the picker needs a terminal, and this is a pipe, --json or --no-tui").
			WithTry("bam preset list to see the presets, then bam preset rm NAME")
	}
	items, err := app.DescribeTargets(cfg, r.env.Getenv)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		why, try := noPresetsMessage(cfg)
		return "", errs.Usagef("bam preset rm needs a preset name").WithWhy(why).WithTry(try)
	}
	return r.env.PickPreset(cmd.Context(), r.env.Stdin, r.env.Stdout, items, tui.RemoveWords)
}

// removeQuestion is what bam asks before it removes t: the plan and branch
// tell presets with alike names apart, and every file it will change is named.
func removeQuestion(t config.ResolvedTarget) string {
	return fmt.Sprintf("Remove preset %s (%s) from %s? [y/N] ", t.Name, app.PresetSummary(t.Plan, t.Branch), strings.Join(t.DefinedIn, ", "))
}

// notePinned says which bam top groups still pin the preset name. Removing a
// preset leaves its pins in place, and the board then reports each as unknown.
func (r *runtime) notePinned(cfg *config.Config, name string) {
	groups, err := cfg.Monitor()
	if err != nil {
		return
	}
	var in []string
	for _, g := range groups {
		if slices.Contains(g.Pins, name) {
			in = append(in, g.Name)
		}
	}
	if len(in) == 1 {
		r.note(fmt.Sprintf("preset %s is still pinned in the bam top group %s", name, in[0]), "remove the pin from monitor."+in[0])
	} else if len(in) > 1 {
		r.note(fmt.Sprintf("preset %s is still pinned in the bam top groups %s", name, strings.Join(in, ", ")), "remove the pin from those groups")
	}
}

// removePreset deletes the preset name from every file that defines it and
// returns the files it changed. preset rm and the UI's D share it.
func removePreset(cfg *config.Config, name string) ([]string, error) {
	t, err := removablePreset(cfg, name)
	if err != nil {
		return nil, err
	}
	return deletePreset(t)
}

// removablePreset finds the preset name, or says why bam cannot remove it.
func removablePreset(cfg *config.Config, name string) (config.ResolvedTarget, error) {
	t, err := findPreset(cfg, name, "no presets are configured, so there is nothing to remove")
	if err != nil {
		return t, err
	}
	return t, presetUsedBySet(cfg, name)
}

// findPreset finds the preset name. When none is configured at all and
// noneWhy is set, that is the reason given instead of a hint to create one.
func findPreset(cfg *config.Config, name, noneWhy string) (config.ResolvedTarget, error) {
	t, ok, err := cfg.Target(name)
	if err != nil {
		return t, err
	}
	if ok {
		return t, nil
	}
	if all, _ := cfg.Targets(); noneWhy != "" && len(all) == 0 && len(cfg.OtherRepoTargets()) == 0 {
		return t, errs.Usagef("unknown preset %q", name).WithWhy(noneWhy)
	}
	return t, app.UnknownTarget(cfg, name)
}

// presetUsedBySet refuses a preset a set runs: it would fail every set
// command once the preset is gone.
func presetUsedBySet(cfg *config.Config, name string) error {
	sets, err := cfg.Sets()
	if err != nil {
		return err
	}
	for _, setName := range slices.Sorted(maps.Keys(sets)) {
		for _, st := range sets[setName].Stages {
			for _, run := range st {
				if run.Target == name {
					return errs.Usagef("preset %q is used by set %q", name, setName).
						WithWhy("defined in " + sets[setName].DefinedIn[len(sets[setName].DefinedIn)-1]).
						WithTry("remove it from the set first")
				}
			}
		}
	}
	return nil
}

// deletePreset removes t from each file that defines it and returns them.
func deletePreset(t config.ResolvedTarget) ([]string, error) {
	var removed []string
	for _, l := range t.Layers {
		if err := config.RemoveTarget(l.Path, l.KeyPath, t.Name); err != nil {
			return removed, err
		}
		removed = append(removed, l.Path)
	}
	return removed, nil
}

// writePreset adds d to file in the presets directory, by default the plan's
// project file, and returns the path it wrote. The UI uses it.
func (r *runtime) writePreset(cfg *config.Config, d config.TargetDraft, file string, force bool) (string, error) {
	path, err := r.presetsTarget(cfg, d, file)
	if err != nil {
		return "", err
	}
	err = config.WriteTarget(path, []string{"presets"}, d, force)
	r.configChanged()
	return path, err
}

// presetsTarget is the presets directory file d goes to, by default the
// plan's project file, refusing a name another presets file already holds.
func (r *runtime) presetsTarget(cfg *config.Config, d config.TargetDraft, file string) (string, error) {
	if file == "" {
		file = config.ProjectPresetsName(d.Plan)
	}
	path, err := config.PresetsDirFile(r.presetsWritePath(), file)
	if err != nil {
		return "", err
	}
	return path, checkPresetElsewhere(cfg, d.Name, path)
}

// checkPresetElsewhere refuses to add name to path when another presets file
// already defines it: names are global across presets files, and --force
// replaces a preset only in the file that holds it.
func checkPresetElsewhere(cfg *config.Config, name, path string) error {
	all, err := cfg.Targets()
	if err != nil {
		return err
	}
	for _, l := range all[name].Layers {
		if l.Path != path && cfg.IsPresetsPath(l.Path) {
			return errs.Usagef("preset %q already exists in %s", name, l.Path).
				WithWhy("preset names are shared by every presets file").
				WithTry("pick another name, or edit or remove it in " + l.Path)
		}
	}
	return nil
}

// presetSyncFlags holds bam preset sync's flags and runs it.
type presetSyncFlags struct {
	r           *runtime
	all, dryRun bool
}

func newTargetSyncCmd(r *runtime) *cobra.Command {
	s := &presetSyncFlags{r: r}
	cmd := &cobra.Command{
		Use:               "sync <name> | --all",
		Short:             "Add new plan variables to a preset and mark removed ones",
		Example:           "  bam preset sync provision --dry-run\n  bam preset sync provision\n  bam preset sync --all",
		Long:              "sync compares a preset with its plan's declared variables. New variables that preset add\nwould write (no plan default, or an empty secret) are added to the preset's variables (or\ndefaults, if the preset uses that older key) with the same values as preset add. Variables the plan no longer declares are kept and marked\n\"not declared on PLAN\". Existing values are never changed.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: r.completeTargets,
		RunE:              r.wrap(s.run),
	}
	f := cmd.Flags()
	f.BoolVar(&s.all, "all", false, "sync every preset")
	f.BoolVar(&s.dryRun, "dry-run", false, "show the changes and write nothing")
	return cmd
}

func (s *presetSyncFlags) run(cmd *cobra.Command, args []string) error {
	r := s.r
	if (len(args) == 1) == s.all {
		return errs.Usagef("pass a preset name or --all").WithTry("bam preset sync <name>, or bam preset sync --all")
	}
	cfg, err := r.config()
	if err != nil {
		return err
	}
	targets, err := s.targets(cfg, args)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		r.noPresets(cfg)
		return nil
	}
	services := map[string]*app.Service{}
	var results []view.SyncResult
	var worst error
	wrote := false
	for _, t := range targets {
		res := r.syncTarget(cmd, cfg, services, t, s.dryRun)
		if res.Err != nil && (worst == nil || exitCode(res.Err) > exitCode(worst)) {
			worst = res.Err
		}
		wrote = wrote || res.Status == view.SyncSynced
		results = append(results, res)
	}
	if err := s.print(results); err != nil {
		return err
	}
	if wrote {
		fmt.Fprintln(r.env.Stderr, "review before commit: values copied from Bamboo")
	}
	if worst != nil {
		return silentError{worst}
	}
	return nil
}

// targets returns the presets to sync: the named one, or every preset sorted
// by name with --all.
func (s *presetSyncFlags) targets(cfg *config.Config, args []string) ([]config.ResolvedTarget, error) {
	if !s.all {
		t, ok, err := cfg.Target(args[0])
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, app.UnknownTarget(cfg, args[0])
		}
		return []config.ResolvedTarget{t}, nil
	}
	m, err := cfg.Targets()
	if err != nil {
		return nil, err
	}
	var targets []config.ResolvedTarget
	for _, name := range slices.Sorted(maps.Keys(m)) {
		targets = append(targets, m[name])
	}
	return targets, nil
}

// print writes the sync results as JSON or a text table.
func (s *presetSyncFlags) print(results []view.SyncResult) error {
	if s.r.flags.json {
		return view.WriteJSON(s.r.env.Stdout, view.SyncJSON(results))
	}
	o, err := s.r.out()
	if err != nil {
		return err
	}
	return view.Sync(o, results, s.dryRun)
}

// syncTarget plans and applies the sync of one target. Errors land in the
// result so that --all can move on to the next target.
func (r *runtime) syncTarget(cmd *cobra.Command, cfg *config.Config, services map[string]*app.Service, t config.ResolvedTarget, dryRun bool) view.SyncResult {
	res := view.SyncResult{Sync: app.SyncPlan{Name: t.Name, Plan: t.Plan, Stale: []string{}}, Status: view.SyncError}
	server, err := cfg.SelectServer(r.flags.server, t.Server)
	if err != nil {
		res.Err = err
		return res
	}
	key := server.Alias + "\x00" + server.URL
	svc := services[key]
	if svc == nil {
		if svc, _, err = r.connectServer(server); err != nil {
			res.Err = err
			return res
		}
		services[key] = svc
	}
	p, err := svc.PlanSync(cmd.Context(), t)
	if err != nil {
		res.Err = err
		return res
	}
	res.Sync, res.File = p, displayPath(cfg.RepoRoot, p.File)
	changed := false
	for _, e := range p.Edits {
		ch, err := config.SyncTarget(e.Path, e.KeyPath, t.Name, e.Edit, !dryRun)
		if err != nil {
			res.Err, res.Status = err, view.SyncError
			return res
		}
		changed = changed || !ch.Empty()
		res.Redeclared = append(res.Redeclared, ch.Unmarked...)
	}
	switch {
	case !changed:
		res.Status = view.SyncUpToDate
	case dryRun:
		res.Status = view.SyncWouldSync
	default:
		res.Status = view.SyncSynced
	}
	return res
}

// displayPath shows path relative to the repository root when it is inside it.
func displayPath(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

// initTry is the init command the user typed, with the missing required
// flags filled in: --project defaults to the projects of the --plan keys.
func initTry(alias, url string, projects, plans []string) string {
	if len(projects) == 0 {
		for _, p := range plans {
			if proj, _, ok := strings.Cut(p, "-"); ok && !slices.Contains(projects, proj) {
				projects = append(projects, proj)
			}
		}
	}
	if len(projects) == 0 {
		projects = []string{"PROJ"}
	}
	try := "bam init --server " + alias
	if url != "" {
		try += " --url " + url
	}
	for _, p := range projects {
		try += " --project " + p
	}
	for _, p := range plans {
		try += " --plan " + p
	}
	return try
}

// initFlags are bam init's flags.
type initFlags struct {
	url             string
	projects, plans []string
	force           bool
}

// try is the corrected bam init command line for an error's try hint.
func (f *initFlags) try(alias, url string) string { return initTry(alias, url, f.projects, f.plans) }

// checkAlias rejects a missing --server, suggesting the server bam would
// pick anyway, and the reserved env alias, which .bam.yaml cannot name.
func (f *initFlags) checkAlias(r *runtime, alias string) error {
	if alias != "" && alias != config.EnvServerAlias {
		return nil
	}
	cfg, cerr := r.config()
	if alias == "" {
		// BAM_URL has no alias, so offer its URL instead.
		suggest, u := "work", f.url
		if cerr == nil {
			if s, err := cfg.SelectServer("", ""); err == nil {
				if s.Alias != config.EnvServerAlias {
					suggest = s.Alias
				} else if u == "" {
					u = s.URL
				}
			}
		}
		return errs.Usagef("--server ALIAS is required").WithTry(f.try(suggest, u))
	}
	// A .bam.yaml naming env fails validation and breaks every later command.
	u := f.url
	if cerr == nil && u == "" {
		u = cfg.Servers()[alias].URL
	}
	return errs.Usagef("server alias %q is reserved", alias).
		WithWhy("env is the server defined by BAM_URL; .bam.yaml needs a named server").
		WithTry(f.try("work", u))
}

// planOptions checks every --plan before connecting, so a typo fails offline.
func (f *initFlags) planOptions() ([]app.GenerateOptions, error) {
	var opts []app.GenerateOptions
	for _, p := range f.plans {
		key, name, _ := strings.Cut(p, "=")
		o := app.GenerateOptions{Name: name, PlanKey: key}
		if name == "" {
			o.Name = defaultTargetName(key)
		}
		if err := app.CheckGenerate(o); err != nil {
			if name == "" && !config.ValidPresetName(o.Name) {
				return nil, errs.Usagef("cannot derive a preset name from %s", key).WithTry(fmt.Sprintf("--plan %s=NAME", key))
			}
			return nil, err
		}
		opts = append(opts, o)
	}
	return opts, nil
}

// serverURL is --url, or the machine config's URL for alias.
func (f *initFlags) serverURL(cfg *config.Config, alias string) (string, error) {
	// Same normalisation as server add, so .bam.yaml never stores http://host/.
	url := strings.TrimRight(strings.TrimSpace(f.url), "/")
	if url == "" {
		url = cfg.Servers()[alias].URL
	}
	if url == "" {
		try := fmt.Sprintf("pass --url, or bam server add %s --url URL", alias)
		if near := errs.NearestKey(alias, cfg.Servers()); near != "" {
			try = "did you mean " + f.try(near, "") + "? Or pass --url to add " + alias
		}
		return "", errs.Configf("no URL for server alias %q", alias).WithTry(try)
	}
	if _, err := credential.Origin(url); err != nil {
		return "", schemeTry(err, url, func(u string) string { return f.try(alias, u) })
	}
	return url, nil
}

// sameOrigin reports whether both URLs parse to the same origin.
func sameOrigin(a, b string) bool {
	oa, aerr := credential.Origin(a)
	ob, berr := credential.Origin(b)
	return aerr == nil && berr == nil && oa == ob
}

// initDrafts connects to the server and generates one preset per --plan.
func initDrafts(ctx context.Context, r *runtime, known config.ResolvedServer, alias, url string, opts []app.GenerateOptions) ([]config.TargetDraft, error) {
	if len(opts) == 0 {
		return nil, nil
	}
	// known.AuthEnv was learned for known.URL; only carry it over when --url
	// still resolves to that same origin, so a --url override never pairs a
	// stored env token with a host it was not created for.
	authEnv := known.AuthEnv
	if authEnv != "" && !sameOrigin(known.URL, url) {
		authEnv = ""
	}
	svc, _, err := r.connectServer(config.ResolvedServer{Alias: alias, URL: url, AuthEnv: authEnv})
	if err != nil {
		return nil, err
	}
	var drafts []config.TargetDraft
	for _, o := range opts {
		o.Server = alias
		d, err := svc.GenerateTarget(ctx, o)
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, d)
	}
	return drafts, nil
}

func newInitCmd(r *runtime) *cobra.Command {
	var fl initFlags
	cmd := &cobra.Command{
		Use:        "init --server ALIAS --project KEY [--plan KEY[=name]]...",
		Short:      "Write .bam.yaml for this repository, with generated presets",
		Example:    "  bam init --server work --project PROJ\n  bam init --server work --project PROJ --plan PROJ-BUILD --plan PROJ-DEPLOY=deploy-qa",
		SuggestFor: []string{"setup", "config", "configure"},
		Args:       cobra.NoArgs,
		RunE: r.wrap(func(cmd *cobra.Command, _ []string) error {
			alias := r.flags.server
			if err := fl.checkAlias(r, alias); err != nil {
				return err
			}
			if len(fl.projects) == 0 {
				return errs.Usagef("--project is required").WithTry(fl.try(alias, fl.url))
			}
			if err := checkProjectKeys(fl.projects); err != nil {
				return err
			}
			opts, err := fl.planOptions()
			if err != nil {
				return err
			}
			cfg, err := r.config()
			if err != nil {
				return err
			}
			url, err := fl.serverURL(cfg, alias)
			if err != nil {
				return err
			}
			drafts, err := initDrafts(cmd.Context(), r, cfg.Servers()[alias], alias, url, opts)
			if err != nil {
				return err
			}
			path := filepath.Join(cfg.RepoRoot, config.ProjectFileName)
			if err := config.WriteInitFile(path, config.InitFile{ServerAlias: alias, ServerURL: url, Projects: fl.projects}, drafts, fl.force); err != nil {
				return err
			}
			fmt.Fprintf(r.env.Stdout, "wrote %s\n", path)
			if slices.ContainsFunc(drafts, func(d config.TargetDraft) bool { return len(d.Vars) > 0 }) {
				fmt.Fprintln(r.env.Stderr, "review before commit: values copied from Bamboo")
			}
			return nil
		}),
	}
	f := cmd.Flags()
	f.StringVar(&fl.url, "url", "", "server URL (default: the URL of --server in the machine config)")
	f.StringSliceVar(&fl.projects, "project", nil, "project key (repeatable; the first is the default)")
	f.StringArrayVar(&fl.plans, "plan", nil, "plan to generate a preset from, KEY or KEY=name (repeatable)")
	_ = cmd.RegisterFlagCompletionFunc("project", func(c *cobra.Command, _ []string, s string) ([]string, cobra.ShellCompDirective) {
		return r.completeProjects(c, fl.projects, s)
	})
	_ = cmd.RegisterFlagCompletionFunc("plan", r.completePlans)
	f.BoolVar(&fl.force, "force", false, "overwrite an existing .bam.yaml")
	return cmd
}

// migrateDoc is bam preset migrate --json.
type migrateDoc struct {
	PresetsFile string           `json:"presets_file"`
	MachineFile string           `json:"machine_file"`
	DryRun      bool             `json:"dry_run"`
	Moved       []migrateMoveDoc `json:"moved"`
	Skipped     []migrateSkipDoc `json:"skipped"`
}

type migrateMoveDoc struct {
	Name string `json:"name"`
	From string `json:"from"`
}

type migrateSkipDoc struct {
	Name   string `json:"name"`
	From   string `json:"from"`
	Reason string `json:"reason"`
}

func newPresetMigrateCmd(r *runtime) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Move presets from the machine config into your presets file",
		Long: "migrate moves the presets in your machine config (top-level targets and every repos entry)\n" +
			"into your presets file (~/bam/presets.yaml, or BAM_PRESETS), renaming defaults to variables\n" +
			"and keeping comments, so they work from every directory. A name already in the presets file or\n" +
			"the presets directory, or defined more than once in the machine config, stays where it is.\n" +
			".bam.yaml is never touched.",
		Example: "  bam preset migrate --dry-run\n  bam preset migrate",
		Args:    cobra.NoArgs,
		RunE: r.wrap(func(cmd *cobra.Command, _ []string) error {
			machine, presets := r.env.Paths.MachineConfig, r.presetsWritePath()
			res, err := config.MigrateTargets(machine, presets, !dryRun)
			if err != nil {
				return err
			}
			if r.flags.json {
				return view.WriteJSON(r.env.Stdout, migrateDoc{PresetsFile: presets, MachineFile: machine, DryRun: dryRun,
					Moved: view.Docs(res.Moved, func(m config.MigrateMove) migrateMoveDoc { return migrateMoveDoc{Name: m.Name, From: m.From} }),
					Skipped: view.Docs(res.Skipped, func(s config.MigrateSkip) migrateSkipDoc {
						return migrateSkipDoc{Name: s.Name, From: s.From, Reason: s.Reason}
					})})
			}
			if len(res.Moved) == 0 && len(res.Skipped) == 0 {
				fmt.Fprintf(r.env.Stdout, "no presets to migrate in %s\n", machine)
				return nil
			}
			verb := "moved"
			if dryRun {
				verb = "would move"
			}
			type row struct{ action, name, detail string }
			var rows []row
			for _, m := range res.Moved {
				rows = append(rows, row{verb, m.Name, "from " + m.From})
			}
			for _, s := range res.Skipped {
				rows = append(rows, row{"kept", s.Name, s.Reason})
			}
			aw, nw := 0, 0
			for _, x := range rows {
				aw, nw = max(aw, len(x.action)), max(nw, len(x.name))
			}
			for _, x := range rows {
				fmt.Fprintf(r.env.Stdout, "%-*s  %-*s  %s\n", aw, x.action, nw, x.name, x.detail)
			}
			noun := "presets"
			if len(res.Moved) == 1 {
				noun = "preset"
			}
			fmt.Fprintf(r.env.Stdout, "%s %d %s to %s\n", verb, len(res.Moved), noun, presets)
			if dryRun {
				fmt.Fprintln(r.env.Stdout, "dry run: nothing written")
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would move and write nothing")
	return cmd
}

// keyShapedNameNote warns that a preset name also reads as a Bamboo key or a
// build number. A preset is read first, so after this bam run NAME, bam logs
// NAME and the like mean the preset, not the key; "" when the name reads as
// no key. A lowercase name is left alone even when its uppercase form is a
// key: that shape is every ordinary name (deploy-qa, build), and the shadowing
// only shows when someone types the key in capitals.
func keyShapedNameNote(name string) string {
	name = strings.TrimSpace(name)
	n := strings.TrimPrefix(name, "#")
	digits := n != "" && strings.Trim(n, "0123456789") == ""
	if digits || app.IsPlanKey(name) || app.IsBuildKey(name) || app.IsProjectKey(name) {
		return "warning: " + name + " is also a Bamboo key or build number; bam run " + config.ShellWord(name) + " now runs this preset"
	}
	return ""
}
