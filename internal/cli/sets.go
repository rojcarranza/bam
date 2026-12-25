package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/config"
	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/bamboo"
	"github.com/rojcarranza/bam/internal/view"
	"github.com/spf13/cobra"
)

func init() { commandSets = append(commandSets, addSets) }

func addSets(root *cobra.Command, r *runtime) {
	set := subgroup(root, "set", "Release trains: presets run in ordered stages", groupRun)
	set.AddCommand(newSetListCmd(r), newSetShowCmd(r), newSetRunCmd(r), newSetStatusCmd(r), newSetHistoryCmd(r), newSetResumeCmd(r), newSetRerunCmd(r))
}

// setWord explains the words bam set has no command for. Sets are edited as
// YAML; without it, "set rm" would suggest "set run", which starts a train.
func setWord(args []string) error {
	if slices.Contains([]string{"add", "new", "create", "rm", "remove", "delete", "edit"}, args[0]) {
		return errs.Usagef("bam set has no %q command", args[0]).
			WithWhy("sets are edited in YAML: under sets: in .bam.yaml, or in a train file").
			WithTry("see bam set run --help")
	}
	return nil
}

func (r *runtime) setStore() *app.SetStore {
	return &app.SetStore{Dir: r.env.Paths.Sets, Host: os.Hostname, PID: os.Getpid, Alive: processAlive,
		RepoLock: r.env.GOOS == "windows" || r.env.WSLKernel || config.IsWSL(r.env.Getenv)}
}

func newSetListCmd(r *runtime) *cobra.Command {
	return &cobra.Command{
		Use:     "list [text]",
		Aliases: []string{"ls"},
		Short:   "List release train sets",
		Long: "List release train sets.\n" +
			"With text, list only the sets whose name or one of whose presets contains it, ignoring case.",
		Example: "  bam set list\n  bam set list prov",
		Args:    cobra.MaximumNArgs(1),
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			cfg, err := r.config()
			if err != nil {
				return err
			}
			infos, err := app.DescribeSets(cfg, r.env.Getenv)
			if err != nil {
				return err
			}
			if len(args) == 1 {
				infos = matching(infos, args[0], func(s app.SetInfo) []string {
					fields := []string{s.Name}
					for _, stage := range s.Stages {
						for _, run := range stage {
							fields = append(fields, run.Target)
						}
					}
					return fields
				})
			}
			if !r.flags.json && len(infos) == 0 {
				if len(args) == 1 {
					r.note(fmt.Sprintf("no sets match %q", args[0]), "bam set list")
				} else {
					r.note("no sets configured", "add sets: to .bam.yaml; see bam set run --help")
				}
				return nil
			}
			return r.show(view.Docs(infos, view.SetJSON), func(o view.Out) error { return view.Sets(o, infos) })
		}),
	}
}

func newSetShowCmd(r *runtime) *cobra.Command {
	return &cobra.Command{
		Use:               "show <set>",
		Short:             "Show a set's stages and variables",
		Example:           "  bam set show release\n  bam set show release --json",
		SuggestFor:        showSuggest,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: r.completeSets(false),
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			cfg, err := r.config()
			if err != nil {
				return err
			}
			info, err := app.DescribeSet(cfg, r.env.Getenv, args[0])
			if err != nil {
				return err
			}
			return r.show(view.SetJSON(info), func(o view.Out) error { return view.SetDetail(o, info) })
		}),
	}
}

func newSetRunCmd(r *runtime) *cobra.Command {
	var vars []string
	var file string
	var dryRun, force bool
	cmd := &cobra.Command{
		Use:   "run [set] [-f FILE]",
		Short: "Run a set: each stage starts when every build of the one before succeeded",
		Long: `Run a set: each stage starts when every build of the one before succeeded.

A failed build ends the set once its stage has finished; no build is ever
stopped. Interrupting stops watching only; continue with bam set resume.

A set is a list of stages, each a list of presets, under sets: in .bam.yaml:

  sets:
    release:
      - [publish-specs]
      - [provision, deploy]

A train file (-f) holds one set with the same stages. The full format,
with per-run vars, matrix and timeout, is in docs/configuration.md.`,
		Example:           "  bam set run release\n  bam set run release --dry-run\n  bam set run release --var version=1.4.0\n  bam set run -f train.yaml",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: r.completeSets(false),
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			switch {
			case name != "" && file != "":
				return errs.Usagef("give a set name or -f, not both").
					WithWhy("a train file holds one set").WithTry("bam set run -f " + file)
			case name == "" && file == "":
				return errs.Usagef("give a set name or -f FILE").WithTry("bam set list")
			}
			if !dryRun {
				if err := r.refuseWrite("run a set"); err != nil {
					return err
				}
			}
			ctx := cmd.Context()
			var svc *app.Service
			var err error
			if file != "" {
				svc, err = r.connectSetFile(ctx, file)
			} else {
				svc, err = r.connectSet(ctx, name)
			}
			if err != nil {
				return err
			}
			p, err := svc.PlanSet(ctx, name, app.SetOptions{Vars: vars, Server: r.flags.server, File: file})
			if err != nil {
				return err
			}
			if dryRun {
				seen := map[string]bool{}
				for _, st := range p.Stages {
					for _, run := range st {
						if k := run.Ref.PlanKey; !seen[k] {
							seen[k] = true
							if w := svc.DisabledWarning(ctx, k); w != "" {
								p.Warnings = append(p.Warnings, w)
							}
						}
					}
				}
			}
			view.PrintWarnings(r.env.Stderr, p.Warnings)
			if dryRun {
				if err := r.checkSetRepositories(ctx, svc, p, true); err != nil {
					return err
				}
				return r.show(view.SetPlanJSON(p), func(o view.Out) error { return view.SetDryRun(o, p) })
			}
			if err := r.checkSetRepositories(ctx, svc, p, false); err != nil {
				return err
			}
			id, events, err := svc.RunSet(ctx, p, app.SetLockOptions{Force: force})
			if err != nil {
				return err
			}
			return r.setLoop(ctx, svc, id, p, nil, events)
		}),
	}
	f := cmd.Flags()
	f.StringArrayVar(&vars, "var", nil, "variable name=value for every run that declares it (repeatable)")
	f.StringVarP(&file, "file", "f", "", "run the set defined in this train file instead of a configured set")
	f.BoolVar(&dryRun, "dry-run", false, "resolve and check every run, trigger nothing")
	f.BoolVar(&force, "force", false, "take over the lock of a set run on another computer that is gone")
	_ = cmd.RegisterFlagCompletionFunc("var", r.completeSetVar)
	return cmd
}

func newSetStatusCmd(r *runtime) *cobra.Command {
	return &cobra.Command{
		Use:               "status [set|id]",
		Short:             "Show a set run and the current state of its builds",
		Example:           "  bam set status\n  bam set status release\n  bam set status release-20260929T101500Z",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: r.completeSets(true),
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			rec, err := r.findSetRun(args, nil, nil)
			if err != nil {
				return err
			}
			svc, err := r.connectOrigin(cmd.Context(), rec.Origin)
			if err != nil {
				return err
			}
			rec, builds, err := svc.SetStatus(cmd.Context(), rec.ID)
			if err != nil {
				return err
			}
			if rec.Origin != svc.Origin {
				fmt.Fprintf(r.env.Stderr, "note: build states not read: the run was on %s, not %s\n", rec.Origin, svc.Origin)
			}
			// The run's own server says whether it restarts builds, not the one asked.
			caps, _ := bamboo.LoadCapabilities(r.env.Paths.Capabilities, rec.Origin)
			noRerun := caps.CannotRestart(r.env.Clock.Now())
			return r.show(view.SetRecordJSON(rec, builds), func(o view.Out) error { return view.SetStatusView(o, rec, builds, noRerun) })
		}),
	}
}

func newSetHistoryCmd(r *runtime) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "history [set]",
		Short: "List past set runs of this repository, newest first",
		Long: "List past set runs of this repository, newest first, with the states bam recorded.\n" +
			"bam keeps the last 20 runs of each set. Use bam set status <id> for a run's live build states.",
		Example:           "  bam set history\n  bam set history release -n 5",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: r.completeSets(true),
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			if limit < 1 {
				return errs.Usagef("--limit takes 1 or more, not %d", limit).WithTry("--limit 1 lists only the newest run")
			}
			cfg, err := r.config()
			if err != nil {
				return err
			}
			set := ""
			if len(args) == 1 {
				set = args[0]
			}
			recs, err := r.setStore().History(cfg.RepoRoot, set)
			if err != nil {
				return err
			}
			if len(recs) > limit {
				recs = recs[:limit]
			}
			// A name no layer defines and no run recorded is a typo.
			if len(recs) == 0 && set != "" {
				if _, known, err := cfg.Set(set); err == nil && !known {
					return app.UnknownSet(cfg, set)
				}
			}
			if !r.flags.json && len(recs) == 0 {
				what := "no set runs in this repository"
				if set != "" {
					what += fmt.Sprintf(" for %q", set)
				}
				r.note(what, setRunTry(cfg, set))
				return nil
			}
			docs := view.Docs(recs, func(rec app.SetRecord) view.SetRecordDoc {
				return view.SetRecordJSON(rec, nil)
			})
			return r.show(docs, func(o view.Out) error { return view.SetHistory(o, recs) })
		}),
	}
	cmd.Flags().IntVarP(&limit, "limit", "n", 20, "number of runs")
	return cmd
}

func newSetResumeCmd(r *runtime) *cobra.Command {
	var vars []string
	var file, build string
	var force bool
	cmd := &cobra.Command{
		Use:   "resume [set|id]",
		Short: "Continue an interrupted or timed-out set run",
		Long: `Continue an interrupted or timed-out set run under its own id: the runs that
have a build are watched, and the ones that never started are triggered.
A run is also interrupted when Bamboo stayed out of reach for 10 minutes or
its answer to a trigger or restart was lost.
When a trigger went out and bam never got Bamboo's answer,
resume lists the plan's builds that could be that run's and asks which it is.
Without a terminal it exits 2 and names them; answer with --build.`,
		Example:           "  bam set resume\n  bam set resume release\n  bam set resume release-20260929T101500Z --var version=1.4.0\n  bam set resume release --build PROJ-BUILD-482",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: r.completeSets(true),
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			if err := r.refuseWrite("resume a set run"); err != nil {
				return err
			}
			ctx := cmd.Context()
			rec, err := r.findSetRun(args, resumable, r.notResumable)
			if err != nil {
				return err
			}
			svc, err := r.connectOrigin(ctx, rec.Origin)
			if err != nil {
				return err
			}
			events, err := r.resumeSet(ctx, svc, rec.ID, app.SetOptions{Vars: vars, Server: r.flags.server, File: file, Build: build}, app.SetLockOptions{Force: force})
			if err != nil {
				return err
			}
			return r.setLoop(ctx, svc, rec.ID, planFromRecord(rec), &rec, events)
		}),
	}
	f := cmd.Flags()
	f.StringArrayVar(&vars, "var", nil, "variable name=value; give again every --var the run was started with (repeatable)")
	f.StringVar(&file, "file", "", "the train file of a file set, when it has moved since the run")
	f.BoolVar(&force, "force", false, "take over the lock of a set run on another computer that is gone")
	f.StringVar(&build, "build", "", "for a run whose trigger went unanswered: the key of the build to watch, or new to start one")
	_ = cmd.RegisterFlagCompletionFunc("var", r.completeRecordVar)
	return cmd
}

func newSetRerunCmd(r *runtime) *cobra.Command {
	var vars []string
	var file string
	var force, failed bool
	cmd := &cobra.Command{
		Use:   "rerun [set|id] --failed",
		Short: "Retry the failed runs of a set run, then finish the train",
		Long: `Retry a failed set run under its own id. In the stage that failed, Bamboo
restarts each failed build: its failed jobs run again, with the same variables
and commit, under the same build key. A run that never triggered is triggered.
When that stage succeeds, the later stages run. Runs that succeeded are left
alone, and no build is ever stopped.`,
		Example:           "  bam set rerun --failed\n  bam set rerun release --failed\n  bam set rerun release-20260929T101500Z --failed --var version=1.4.0",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: r.completeSets(true),
		SuggestFor:        []string{"retry", "restart"},
		RunE: r.wrap(func(cmd *cobra.Command, args []string) error {
			// Checked before any config or network: --failed is what keeps a
			// future bare rerun (every run again) from changing meaning.
			if !failed {
				return errs.Usagef("rerun needs --failed").WithTry(strings.Join(append([]string{"bam set rerun"}, args...), " ") + " --failed")
			}
			if err := r.refuseWrite("rerun a set run"); err != nil {
				return err
			}
			ctx := cmd.Context()
			rec, err := r.findSetRun(args, isFailedRun, noFailedRun)
			if err != nil {
				return err
			}
			svc, err := r.connectOrigin(ctx, rec.Origin)
			if err != nil {
				return err
			}
			events, err := svc.RerunSet(ctx, rec.ID, app.SetOptions{Vars: vars, Server: r.flags.server, File: file}, app.SetLockOptions{Force: force})
			if err != nil {
				return err
			}
			return r.setLoop(ctx, svc, rec.ID, planFromRecord(rec), &rec, events)
		}),
	}
	f := cmd.Flags()
	f.BoolVar(&failed, "failed", false, "retry the runs that failed (required)")
	f.StringArrayVar(&vars, "var", nil, "variable name=value; give again every --var the run was started with (repeatable)")
	f.StringVar(&file, "file", "", "the train file of a file set, when it has moved since the run")
	f.BoolVar(&force, "force", false, "take over the lock of a set run on another computer that is gone")
	_ = cmd.RegisterFlagCompletionFunc("var", r.completeRecordVar)
	return cmd
}

func isFailedRun(rec app.SetRecord) bool { return rec.Status == app.SetFailed }

func noFailedRun(arg string) error {
	if arg == "" {
		return errs.Usagef("no failed set run to rerun in this repository").WithTry("bam set status")
	}
	return errs.Usagef("no failed run of %s to rerun", arg).WithTry("bam set status " + arg)
}

func resumable(rec app.SetRecord) bool { return rec.Resumable() }

// notResumable explains a resume that finds nothing to continue by the newest
// run it would otherwise have taken, or returns nil when there is none.
func (r *runtime) notResumable(arg string) error {
	cfg, err := r.config()
	if err != nil {
		return err
	}
	rec, ok, err := r.setStore().Latest(cfg.RepoRoot, arg, nil)
	if err != nil || !ok {
		return err
	}
	caps, _ := bamboo.LoadCapabilities(r.env.Paths.Capabilities, rec.Origin)
	return app.NotResumable(rec, caps.CannotRestart(r.env.Clock.Now()))
}

// planFromRecord is enough of a plan for the live display: the set's name
// and every stage's presets.
func planFromRecord(rec app.SetRecord) app.SetPlan {
	p := app.SetPlan{Name: rec.Set}
	for _, st := range rec.Stages {
		var runs []app.SetRunPlan
		for _, run := range st.Runs {
			runs = append(runs, app.SetRunPlan{Name: run.RunName(), Target: run.Target, Ref: app.PlanRef{PlanKey: run.PlanKey}})
		}
		p.Stages = append(p.Stages, runs)
	}
	return p
}

// connectSetFile connects to the server of a train file's first preset, as
// connectSet does for a configured set.
func (r *runtime) connectSetFile(ctx context.Context, path string) (*app.Service, error) {
	cfg, err := r.config()
	if err != nil {
		return nil, err
	}
	s, err := cfg.LoadSetFile(path)
	if err != nil {
		return nil, err
	}
	return r.connectFirstPreset(ctx, cfg, s)
}

// connectSet connects to the server of the set's first preset. PlanSet then
// checks that every other preset resolves to the same server.
func (r *runtime) connectSet(ctx context.Context, name string) (*app.Service, error) {
	cfg, err := r.config()
	if err != nil {
		return nil, err
	}
	s, ok, err := cfg.Set(name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, app.UnknownSet(cfg, name)
	}
	return r.connectFirstPreset(ctx, cfg, s)
}

func (r *runtime) connectFirstPreset(ctx context.Context, cfg *config.Config, s config.ResolvedSet) (*app.Service, error) {
	t, _, err := cfg.Target(s.Stages[0][0].Target)
	if err != nil {
		return nil, err
	}
	svc, _, err := r.connect(ctx, t.Server)
	return svc, err
}

// connectOrigin connects to the configured server whose origin a set run
// recorded; --server overrides it and ResumeSet checks the origin.
func (r *runtime) connectOrigin(ctx context.Context, origin string) (*app.Service, error) {
	if r.flags.server != "" {
		svc, _, err := r.connect(ctx, "")
		return svc, err
	}
	cfg, err := r.config()
	if err != nil {
		return nil, err
	}
	if s, ok := serverForOrigin(cfg, origin); ok {
		svc, _, err := r.connectServer(s)
		return svc, err
	}
	return nil, errs.Configf("the set run ran on %s, which no configured server matches", origin).
		WithTry("bam server add <alias> --url " + origin)
}

// findSetRun resolves [set|id]: a record id, else this repository's newest
// record of that set, else its newest record of any set; match filters, and
// missing, when set, words the error when nothing matches.
func (r *runtime) findSetRun(args []string, match func(app.SetRecord) bool, missing func(arg string) error) (app.SetRecord, error) {
	cfg, err := r.config()
	if err != nil {
		return app.SetRecord{}, err
	}
	store := r.setStore()
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}
	if arg != "" {
		ids, err := store.IDs()
		if err != nil {
			return app.SetRecord{}, err
		}
		if slices.Contains(ids, arg) {
			return store.Load(arg)
		}
	}
	rec, ok, err := store.Latest(cfg.RepoRoot, arg, match)
	if err != nil {
		return app.SetRecord{}, err
	}
	if !ok {
		// A name no layer defines is a typo, not a set that never ran.
		if arg != "" {
			if _, known, err := cfg.Set(arg); err == nil && !known {
				return app.SetRecord{}, app.UnknownSet(cfg, arg)
			}
		}
		if missing != nil {
			if err := missing(arg); err != nil {
				return app.SetRecord{}, err
			}
		}
		what := "no set runs in this repository"
		if match != nil {
			what = "no set run to resume in this repository"
		}
		if arg != "" {
			what += fmt.Sprintf(" for %q", arg)
		}
		return app.SetRecord{}, errs.Usagef("%s", what).WithTry(setRunTry(cfg, arg))
	}
	return rec, nil
}

// setRunTry is the hint after "no set runs": the named set, the only set,
// or how to configure one when there are none.
func setRunTry(cfg *config.Config, set string) string {
	if set != "" {
		return "bam set run " + set
	}
	all, err := cfg.Sets()
	switch {
	case err != nil || len(all) > 1:
		return "bam set run <set>"
	case len(all) == 0:
		return "add sets: to .bam.yaml; see bam set run --help"
	}
	for name := range all {
		return "bam set run " + name
	}
	return ""
}

// setLoop renders a set run until it ends. An interrupt or timeout stops
// watching only; the builds keep running and the run can be resumed.
func (r *runtime) setLoop(ctx context.Context, svc *app.Service, id string, p app.SetPlan, seed *app.SetRecord, events <-chan app.SetEvent) error {
	var rend view.SetRenderer
	var tick <-chan time.Time
	if r.flags.json {
		rend = view.NewSetNDJSON(view.Out{W: r.env.Stdout})
	} else {
		o, err := r.out()
		if err != nil {
			return err
		}
		if o.TTY {
			live := view.NewSetLive(o, p)
			live.Cause = func(b provider.Build) string { return svc.ExplainBuild(ctx, b) }
			if seed != nil {
				live.Seed(*seed)
			}
			rend = live
			defer r.tellThrough(func(line string) { live.Note(r.env.Stderr, line) })()
			t := time.NewTicker(time.Second)
			defer t.Stop()
			tick = t.C
		} else {
			lines := view.NewSetLines(o)
			lines.Cause = func(b provider.Build) string { return svc.ExplainBuild(ctx, b) }
			rend = lines
		}
	}
	for {
		select {
		case e, ok := <-events:
			if !ok {
				if ctx.Err() != nil {
					fmt.Fprintf(r.env.Stderr, "still running: bam set resume %s\n", id)
					return ctx.Err()
				}
				return nil
			}
			rend.Event(e)
			switch e.Type {
			case app.SetDone:
				drain(events)
				if e.State != provider.StateSuccess {
					return &resultError{State: e.State}
				}
				return nil
			case app.SetError:
				drain(events)
				return e.Err
			}
		case <-tick:
			rend.Tick()
		}
	}
}

// drain waits for the set's goroutine to finish, so its lock is released
// before the command returns.
func drain(events <-chan app.SetEvent) {
	for range events {
	}
}
