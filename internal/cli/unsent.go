package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/rojcarranza/bam/internal/app"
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

// resumeSet resumes a set run, asking on a terminal which build an unanswered
// trigger started.
func (r *runtime) resumeSet(ctx context.Context, svc *app.Service, id string, o app.SetOptions, lock app.SetLockOptions) (<-chan app.SetEvent, error) {
	in := bufio.NewReader(r.env.Stdin)
	for {
		events, err := svc.ResumeSet(ctx, id, o, lock)
		var ask *app.UnansweredError
		if !errors.As(err, &ask) || r.flags.json || !r.env.StdinTTY {
			return events, err
		}
		choice, askErr := r.askBuild(ctx, in, ask.Run)
		if askErr != nil {
			return nil, askErr
		}
		if choice == "" {
			return nil, err
		}
		o.Build = choice
	}
}

// askBuild returns the key or app.NewBuild the user picked for run, or ""
// when they stopped instead.
func (r *runtime) askBuild(ctx context.Context, in *bufio.Reader, run app.UnansweredRun) (string, error) {
	w := r.env.Stderr
	fmt.Fprintf(w, "bam sent a build of %s for %s %s and never recorded Bamboo's answer.\n", run.PlanKey, run.Name, run.Sent())
	nearest := run.Nearest()
	for i, b := range run.Builds {
		line := fmt.Sprintf("  %d  %s  %s", i+1, b.Key, b.State)
		if when := app.QueuedText(b); when != "" {
			line += "  " + when
		}
		if i == nearest {
			line += "  (nearest the time sent)"
		}
		fmt.Fprintln(w, line)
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
