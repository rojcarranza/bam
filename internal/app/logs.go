package app

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
)

// LogsOptions selects which job logs to fetch.
type LogsOptions struct {
	Failed bool   // only failed jobs
	Job    string // JOB1, PROJ-PLAN-JOB1 or PROJ-PLAN-JOB1-44
	Stage  string // one stage's jobs, read while they run; wins over Failed
	Tail   int    // last N lines per job; 0 = all
}

// JobLog is the log of one job.
type JobLog struct {
	Job   provider.Job
	Stage string
	Lines []string
	// Stderr marks the Lines the job wrote to its error output; nil when the
	// server does not say.
	Stderr []bool
	Next   int // offset for FollowLog
}

type stagedJob struct {
	stage string
	job   provider.Job
}

func buildNumber(b provider.Build) string {
	if b.Number > 0 {
		return strconv.Itoa(b.Number)
	}
	return b.Key[strings.LastIndex(b.Key, "-")+1:]
}

// ShortJobKey returns the job part of a job result key: PROJ-PLAN-INT-44 → INT.
func ShortJobKey(b provider.Build, j provider.Job) string {
	k := strings.TrimSuffix(j.Key, "-"+buildNumber(b))
	return strings.TrimPrefix(k, b.PlanKey+"-")
}

func selectJobs(b provider.Build, o LogsOptions) ([]stagedJob, error) {
	var all []stagedJob
	for _, s := range b.Stages {
		for _, j := range s.Jobs {
			all = append(all, stagedJob{s.Name, j})
		}
	}
	if o.Job != "" {
		n := buildNumber(b)
		job := strings.ToUpper(o.Job) // Bamboo keys are uppercase; --job int means INT
		for _, sj := range all {
			k := sj.job.Key
			if k == job || k == job+"-"+n || k == b.PlanKey+"-"+job+"-"+n {
				return []stagedJob{sj}, nil
			}
		}
		names := make([]string, 0, len(all))
		keys := make([]string, 0, len(all))
		byName := ""
		for _, sj := range all {
			keys = append(keys, ShortJobKey(b, sj.job))
			names = append(names, keys[len(keys)-1]+" ("+sj.job.Name+")")
			if strings.EqualFold(sj.job.Name, o.Job) {
				byName = keys[len(keys)-1]
			}
		}
		e := errs.Usagef("job %q is not in %s", o.Job, b.Key).WithWhy("jobs: " + strings.Join(names, ", "))
		if byName != "" { // --job Integration: the user typed the job's name, not its key
			e = e.WithTry("--job takes the job key: --job " + byName)
		} else if c := errs.Nearest(o.Job, keys); c != "" {
			e = e.WithTry("did you mean --job " + c + "?")
		}
		if parts := strings.FieldsFunc(job, func(r rune) bool { return r == ',' || r == ' ' }); len(parts) > 1 {
			e = e.WithTry("--job takes one job: --job " + strings.Join(parts, ", then --job ") + "; --failed reads every failed job")
		}
		return nil, e
	}
	if o.Stage != "" {
		names := make([]string, 0, len(b.Stages))
		for _, st := range b.Stages {
			if st.Name == o.Stage {
				out := make([]stagedJob, 0, len(st.Jobs))
				for _, j := range st.Jobs {
					out = append(out, stagedJob{st.Name, j})
				}
				return out, nil
			}
			names = append(names, st.Name)
		}
		return nil, errs.Usagef("stage %q is not in %s", o.Stage, b.Key).WithWhy("stages: " + strings.Join(names, ", "))
	}
	if !o.Failed {
		return all, nil
	}
	var failed []stagedJob
	for _, sj := range all {
		if sj.job.State == provider.StateFailed {
			failed = append(failed, sj)
		}
	}
	return failed, nil
}

// Logs fetches the logs of the selected jobs of b, in stage order.
func (s *Service) Logs(ctx context.Context, b provider.Build, o LogsOptions) ([]JobLog, error) {
	jobs, err := selectJobs(b, o)
	if err != nil {
		return nil, err
	}
	out := make([]JobLog, 0, len(jobs))
	for _, sj := range jobs {
		// A stage is read while it runs: a job that has not started has no
		// log, and a running one may not have one yet. Only then; bam logs
		// keeps reporting a missing log.
		if o.Stage != "" && notStarted(sj.job.State) {
			out = append(out, JobLog{Job: sj.job, Stage: sj.stage})
			continue
		}
		chunk, err := s.P.FetchLog(ctx, sj.job.Key, provider.LogOptions{})
		if err != nil {
			if o.Stage == "" || !errors.Is(err, errs.ErrNotFound) {
				return nil, err
			}
			chunk = provider.LogChunk{}
		}
		lines, stderr := chunk.Lines, chunk.Stderr
		if o.Tail > 0 && len(lines) > o.Tail {
			cut := len(lines) - o.Tail
			lines = lines[cut:]
			if stderr != nil {
				stderr = stderr[cut:]
			}
		}
		out = append(out, JobLog{Job: sj.job, Stage: sj.stage, Lines: lines, Stderr: stderr, Next: chunk.Next})
	}
	return out, nil
}

func notStarted(s provider.State) bool {
	return s == provider.StateQueued || s == provider.StateSkipped || s == provider.StateNotBuilt
}

// CurrentStage names the stage a live log shows: the first running stage, or
// else the first that has neither finished nor been skipped.
func CurrentStage(b provider.Build) (string, bool) {
	for _, st := range b.Stages {
		if st.State == provider.StateRunning {
			return st.Name, true
		}
	}
	for _, st := range b.Stages {
		if !st.State.Finished() && st.State != provider.StateSkipped {
			return st.Name, true
		}
	}
	return "", false
}

// FollowLog emits new lines of job from offset until the job finishes. The
// caller has already read the build, so a failed first poll is retried.
func (s *Service) FollowLog(ctx context.Context, buildKey string, job provider.Job, offset int, emit func([]string)) error {
	sess := livePoll()
	for {
		done, next, err := s.followLogOnce(ctx, buildKey, job, offset, emit)
		// Lines already emitted move the offset even when a later read
		// fails, so a retry repeats no line and skips none.
		offset = next
		if err != nil {
			if ctx.Err() != nil || !sess.fail(err) {
				return err
			}
		} else {
			sess.ok()
			if done {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Clock.After(MinPoll):
		}
	}
}

// followLogOnce reads job's new lines once and reports whether the job has
// finished and its log is fully read, and the offset to read from next.
func (s *Service) followLogOnce(ctx context.Context, buildKey string, job provider.Job, offset int, emit func([]string)) (bool, int, error) {
	chunk, err := s.P.FetchLog(ctx, job.Key, provider.LogOptions{Offset: offset})
	if err != nil {
		return false, offset, err
	}
	if len(chunk.Lines) > 0 {
		emit(chunk.Lines)
	}
	offset = chunk.Next
	b, err := s.Build(ctx, buildKey)
	if err != nil {
		return false, offset, err
	}
	if !jobFinished(b, job.Key) {
		return false, offset, nil
	}
	last, err := s.P.FetchLog(ctx, job.Key, provider.LogOptions{Offset: offset})
	if err != nil {
		return false, offset, err
	}
	if len(last.Lines) > 0 {
		emit(last.Lines)
	}
	return true, last.Next, nil
}

// LogEventKind tells a FollowLogs consumer what a LogEvent carries.
type LogEventKind int

const (
	LogLines   LogEventKind = iota // new lines of one job
	StageStart                     // following moved on to a new stage
	LogStatus                      // the followed stage's or the build's state changed
)

// LogEvent is one thing FollowLogs saw.
type LogEvent struct {
	Kind  LogEventKind
	Stage string         // the stage the event belongs to
	Job   provider.Job   // LogLines only
	Lines []string       // LogLines only
	Next  int            // LogLines only: the job's offset after these lines
	Build provider.Build // LogStatus and StageStart: the poll's snapshot
}

// FollowLogs emits new log lines of the jobs in from (job result key →
// offset) until every one of them has finished. With advance set, while the
// build is still running it then follows the next stage's jobs from offset 0,
// emitting StageStart first. It polls the build once per tick, however many
// jobs it follows, and never stops the build. The caller has already read the
// build, so a failed first poll is retried.
func (s *Service) FollowLogs(ctx context.Context, buildKey string, from map[string]int, advance bool, emit func(LogEvent)) error {
	offsets := maps.Clone(from)
	if offsets == nil {
		offsets = map[string]int{}
	}
	stage := ""
	var lastStage, lastBuild provider.State
	first := true
	sess := livePoll()
	for {
		b, err := s.Build(ctx, buildKey)
		if err != nil {
			if ctx.Err() != nil || !sess.fail(err) {
				return err
			}
			if err := s.pollPause(ctx); err != nil {
				return err
			}
			continue
		}
		if stage == "" {
			stage = followedStage(b, offsets)
		}
		if st := stageState(b, stage); first || st != lastStage || b.State != lastBuild {
			emit(LogEvent{Kind: LogStatus, Stage: stage, Build: b})
			first, lastStage, lastBuild = false, st, b.State
		}
		failed := false
		for {
			if err := s.readFollowed(ctx, b, offsets, emit); err != nil {
				// readFollowed keeps each offset it reached, so the retry
				// repeats no line.
				if ctx.Err() != nil || !sess.fail(err) {
					return err
				}
				failed = true
				break
			}
			if len(offsets) > 0 {
				break
			}
			if !advance || stage == "" || b.State.Finished() {
				return nil
			}
			next, ok := stageAfter(b, stage)
			if !ok {
				return nil
			}
			stage, lastStage = next.Name, next.State
			emit(LogEvent{Kind: StageStart, Stage: stage, Build: b})
			for _, j := range next.Jobs {
				offsets[j.Key] = 0
			}
		}
		if !failed {
			sess.ok()
		}
		if err := s.pollPause(ctx); err != nil {
			return err
		}
	}
}

// pollPause waits one poll interval, or reports why ctx ended first.
func (s *Service) pollPause(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.Clock.After(MinPoll):
		return nil
	}
}

// readFollowed reads every followed job once, in stage order, and drops the
// jobs whose log will not grow again.
func (s *Service) readFollowed(ctx context.Context, b provider.Build, offsets map[string]int, emit func(LogEvent)) error {
	seen := make(map[string]bool, len(offsets))
	for _, st := range b.Stages {
		for _, j := range st.Jobs {
			off, ok := offsets[j.Key]
			if !ok {
				continue
			}
			seen[j.Key] = true
			if j.State == provider.StateSkipped || j.State == provider.StateNotBuilt {
				delete(offsets, j.Key) // it will never have a log
				continue
			}
			if j.State == provider.StateQueued && !b.State.Finished() {
				continue
			}
			chunk, err := s.P.FetchLog(ctx, j.Key, provider.LogOptions{Offset: off})
			if err != nil {
				if !errors.Is(err, errs.ErrNotFound) {
					return err
				}
				chunk = provider.LogChunk{Next: off} // no log yet
			}
			if len(chunk.Lines) > 0 {
				emit(LogEvent{Kind: LogLines, Stage: st.Name, Job: j, Lines: chunk.Lines, Next: chunk.Next})
			}
			offsets[j.Key] = chunk.Next
			// A finished job, or any job of a finished build, has had its
			// last read. The second case ends a build stopped before some
			// jobs ran.
			if j.State.Finished() || b.State.Finished() {
				delete(offsets, j.Key)
			}
		}
	}
	for k := range offsets {
		if !seen[k] {
			delete(offsets, k)
		}
	}
	return nil
}

// followedStage is the last stage, in build order, holding a followed job.
func followedStage(b provider.Build, offsets map[string]int) string {
	name := ""
	for _, st := range b.Stages {
		for _, j := range st.Jobs {
			if _, ok := offsets[j.Key]; ok {
				name = st.Name
			}
		}
	}
	return name
}

func stageState(b provider.Build, name string) provider.State {
	for _, st := range b.Stages {
		if st.Name == name {
			return st.State
		}
	}
	return ""
}

func stageAfter(b provider.Build, name string) (provider.Stage, bool) {
	for i, st := range b.Stages {
		if st.Name == name && i+1 < len(b.Stages) {
			return b.Stages[i+1], true
		}
	}
	return provider.Stage{}, false
}

func jobFinished(b provider.Build, key string) bool {
	if b.State.Finished() {
		return true
	}
	for _, st := range b.Stages {
		for _, j := range st.Jobs {
			if j.Key == key {
				return j.State.Finished()
			}
		}
	}
	return false
}

// Cancel stops a queued or running build. A finished build is left alone and
// reported with alreadyFinished.
func (s *Service) Cancel(ctx context.Context, key string) (provider.Build, bool, error) {
	b, err := s.Build(ctx, key)
	if err != nil {
		return b, false, err
	}
	if b.State.Finished() {
		return b, true, nil
	}
	if err := s.P.StopBuild(ctx, key); err != nil {
		return b, false, err
	}
	return b, false, nil
}
