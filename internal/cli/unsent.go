package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/view"
)

// queuedInterrupted reports a build Bamboo answered only after the interrupt:
// its key is the one thing the user still needs.
func (r *runtime) queuedInterrupted(ctx context.Context, o view.Out, b provider.Build, ref app.PlanRef, vs app.VarSet) error {
	if r.flags.json {
		if err := view.WriteJSON(r.env.Stdout, view.RunJSON(b, ref, vs)); err != nil {
			return err
		}
	} else {
		view.Queued(o, b, false, ref.RevisionShort())
	}
	return ctx.Err()
}

// buildChoices reads --build RUN=KEY flags. A matrix run's name holds "="
// itself, so the last one separates the key.
func buildChoices(flags []string) (map[string]string, error) {
	choices := map[string]string{}
	for _, f := range flags {
		i := strings.LastIndex(f, "=")
		if i <= 0 || i == len(f)-1 {
			return nil, errs.Usagef("--build needs RUN=KEY or RUN=%s, not %q", app.NewBuild, f)
		}
		choices[f[:i]] = f[i+1:]
	}
	return choices, nil
}

// resumeSet resumes a set run, asking on a terminal which build an unanswered
// trigger started.
func (r *runtime) resumeSet(ctx context.Context, svc *app.Service, id string, o app.SetOptions, lock app.SetLockOptions) (<-chan app.SetEvent, error) {
	events, err := svc.ResumeSet(ctx, id, o, lock)
	var ask *app.UnansweredError
	if !errors.As(err, &ask) || r.flags.json || !r.env.StdinTTY {
		return events, err
	}
	in := bufio.NewReader(r.env.Stdin)
	for _, run := range ask.Runs {
		choice, askErr := r.askBuild(ctx, in, run)
		if askErr != nil {
			return nil, askErr
		}
		if choice == "" {
			return nil, err
		}
		o.Builds[run.Name] = choice
	}
	return svc.ResumeSet(ctx, id, o, lock)
}

// askBuild returns the key or app.NewBuild the user picked for run, or ""
// when they stopped instead.
func (r *runtime) askBuild(ctx context.Context, in *bufio.Reader, run app.UnansweredRun) (string, error) {
	w := r.env.Stderr
	fmt.Fprintf(w, "bam sent a build of %s for %s and never recorded Bamboo's answer.\n", run.PlanKey, run.Name)
	for i, b := range run.Builds {
		when := ""
		if !b.QueuedAt.IsZero() {
			when = "  queued " + b.QueuedAt.Local().Format("Jan 2 15:04")
		}
		fmt.Fprintf(w, "  %d  %s  %s%s\n", i+1, b.Key, b.State, when)
	}
	fmt.Fprintln(w, "  n  start another build")
	for {
		fmt.Fprintf(w, "Which build is %s? (number, n, or Enter to stop): ", run.Name)
		line := make(chan string, 1)
		go func() {
			s, _ := in.ReadString('\n')
			line <- strings.TrimSpace(s)
		}()
		select {
		case <-ctx.Done():
			fmt.Fprintln(w)
			return "", ctx.Err()
		case s := <-line:
			switch n, err := strconv.Atoi(s); {
			case s == "":
				return "", nil
			case s == "n":
				return app.NewBuild, nil
			case err == nil && n >= 1 && n <= len(run.Builds):
				return run.Builds[n-1].Key, nil
			}
		}
	}
}
