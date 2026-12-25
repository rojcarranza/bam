// Package provider holds the CI-neutral domain types and the Provider
// interface. Nothing Bamboo-shaped appears here.
package provider

import (
	"fmt"
	"strings"
	"time"
)

// State is the neutral state of a build, stage or job.
type State string

const (
	StateQueued   State = "queued"
	StateRunning  State = "running"
	StateSuccess  State = "success"
	StateFailed   State = "failed"
	StateStopped  State = "stopped"
	StateSkipped  State = "skipped"
	StateNotBuilt State = "not_built"
	StateUnknown  State = "unknown"
)

// AllStates lists every state, for exhaustive tests and renderers.
func AllStates() []State {
	return []State{StateQueued, StateRunning, StateSuccess, StateFailed, StateStopped, StateSkipped, StateNotBuilt, StateUnknown}
}

// Finished reports whether a build in this state will not change again.
func (s State) Finished() bool {
	switch s {
	case StateSuccess, StateFailed, StateStopped, StateNotBuilt:
		return true
	}
	return false
}

type User struct {
	Name     string
	FullName string
}

type ServerInfo struct {
	Version string
}

type Project struct {
	Key  string
	Name string
	URL  string
}

// BuildSummary is the last build shown next to a plan in listings.
type BuildSummary struct {
	Key        string
	Number     int
	State      State
	FinishedAt time.Time
	Reason     string
}

type Plan struct {
	Key        string
	Name       string
	ProjectKey string
	URL        string
	LastBuild  *BuildSummary
	Disabled   bool   // Bamboo will not build it until it is enabled again
	MasterKey  string // set when Key is a plan branch: the plan it belongs to
}

type Branch struct {
	Key       string // branch plan key, e.g. PROJ-PLAN12
	Name      string
	ShortName string
	PlanKey   string // master plan key
	URL       string
	Disabled  bool // Bamboo will not build it until it is enabled again
}

type Variable struct {
	Name   string
	Value  string
	Masked bool
}

type Job struct {
	Key      string // job result key, e.g. PROJ-PLAN-JOB1-44
	Name     string
	State    State
	Duration time.Duration
	URL      string
	// QueuedAt is when the job joined the queue, QueueDuration how long it
	// waited for an agent and CheckoutDuration how long checkout took. All
	// are zero when Bamboo's record does not say.
	QueuedAt         time.Time
	QueueDuration    time.Duration
	CheckoutDuration time.Duration
	// Agent is the agent that ran the job; empty until bam reads it from the
	// job's log (see JobAgentReader).
	Agent string
	// Branches is the branch each repository built, by repository name, as
	// the finished job recorded it; nil while the job has not finished.
	Branches map[string]string
}

type Stage struct {
	Name     string
	State    State
	Duration time.Duration
	Jobs     []Job
}

type Revision struct {
	Repository string
	Revision   string
}

// Short returns the first seven characters of the revision.
func (r Revision) Short() string {
	if len(r.Revision) > 7 {
		return r.Revision[:7]
	}
	return r.Revision
}

type Build struct {
	Key           string // e.g. PROJ-PLAN-44 or PROJ-PLAN12-5
	URL           string
	PlanKey       string // plan (or branch plan) the build belongs to
	PlanName      string // the plan's short name; for a branch build, its master plan's, not the branch's
	Branch        string // branch short name; empty for the default branch
	MasterKey     string // for a branch build, the plan its branch belongs to; GetBuild only
	Number        int
	State         State
	Reason        string // plain text, no HTML
	Parent        string // the build that triggered this one as a child; GetBuild only, empty when none
	CustomBuild   bool
	Labels        []string
	QueuedAt      time.Time
	StartedAt     time.Time
	FinishedAt    time.Time
	QueueDuration time.Duration
	Duration      time.Duration
	Agent         string
	Revision      string // default repository's commit; empty when Bamboo reports none
	Revisions     []Revision
	Stages        []Stage
	// QueuePosition is the build's place in the server's queue, counted from
	// 1, and QueueLength how many builds are queued; both 0 when the build is
	// not queued or the server cannot say. Set by app.Service.BuildWithQueue
	// and the build tree.
	QueuePosition int
	QueueLength   int
	// Why says why a queued build waits; nil when not asked or not queued.
	// Set by app.Service.BuildWithQueue and the build tree.
	Why         *Why
	FailedTests []string
	// FailedTestDetails is FailedTests with each test's message; GetBuild only.
	FailedTestDetails []FailedTest
}

// FailedTest is one failed test and the message Bamboo reports for it.
// Message is empty when the server gives none. It is raw server text: show
// it through the view package, which masks secrets.
type FailedTest struct {
	Name    string
	Message string
}

// FailedJobs returns failed jobs in stage order.
func (b Build) FailedJobs() []Job {
	var out []Job
	for _, s := range b.Stages {
		for _, j := range s.Jobs {
			if j.State == StateFailed {
				out = append(out, j)
			}
		}
	}
	return out
}

// Progress is how far a running build has got, as the server reports it. The
// zero value means "no estimate", which is not an error.
type Progress struct {
	Valid     bool          // the server had a usable estimate
	Average   time.Duration // the plan's average build duration
	Elapsed   time.Duration // build time so far, as the server counts it
	Remaining time.Duration // Average - Elapsed, floored at zero
	Percent   float64       // 0..1, clamped; 1 once Elapsed >= Average
	Stage     string        // the stage running now; may be empty
	Source    string        // "bamboo" or "history"; empty without an estimate
}

type ListOptions struct {
	Limit int   // 0 means the provider default
	State State // empty means all states
	// Unfinished also lists queued and running builds. Without it a provider
	// lists finished builds only, as Bamboo does by default.
	Unfinished bool
}

type TriggerRequest struct {
	PlanKey   string
	Variables map[string]string
	Secret    map[string]bool // names whose values must be redacted in logs
	Revision  string          // commit to build; empty builds the newest
}

type LogOptions struct {
	Offset int // number of lines already read
}

type LogChunk struct {
	Lines []string
	// Stderr marks the Lines the job wrote to its error output. It is as long
	// as Lines, or nil when the server does not say.
	Stderr []bool
	Next   int // offset for the next call
}

// QueueEntry is one build waiting in the server's queue, in queue order.
type QueueEntry struct {
	Key     string // build result key, e.g. PROJ-PLAN-44
	PlanKey string
	Number  int
	Reason  string // plain text
}

// Agent is one build agent of the server.
type Agent struct {
	ID      int
	Name    string
	Type    string // "LOCAL" or "REMOTE", as Bamboo reports it
	Online  bool   // Bamboo's "active": the agent is connected
	Enabled bool   // the agent accepts builds
	Busy    bool   // the agent is building now
}

// The cases Why names, from most to least blocked.
const (
	WhyNoAgent = "no_agent" // no agent can run a job of the build
	WhyBusy    = "busy"     // agents can run it; none is free
	WhyNext    = "next"     // agents are free and the build is next
	WhyAhead   = "ahead"    // agents are free, but other builds come first
)

// Why says why a queued build is not running. Every part is optional: a
// source the server refused leaves its part empty and the rest stands.
type Why struct {
	Case     string   // one of the Why constants; "" when bam cannot tell
	AnyAgent *bool    // whether any agent can run the build's jobs; nil when unknown
	Count    int      // how many agents can run it; 0 when unknown
	Agents   []string // their names, when Count is 3 or fewer
	Ahead    int      // WhyAhead: builds queued before this one
	// Mine is true when only the agents you support were looked at, so
	// "no agent" means none of yours.
	Mine bool
}

// Text says why a build waits, or "" when bam could not tell. The agents are
// named when three or fewer can run the job.
func (w *Why) Text() string {
	if w == nil {
		return ""
	}
	var who string
	switch {
	case w.Count == 1:
		who = "1 agent can run it"
	case w.Count > 1:
		who = fmt.Sprintf("%d agents can run it", w.Count)
	}
	if who != "" && len(w.Agents) > 0 {
		who += " (" + strings.Join(w.Agents, ", ") + ")"
	}
	switch w.Case {
	case WhyNoAgent:
		if w.Mine {
			return "none of your agents can run it"
		}
		return "no agent can run it"
	case WhyBusy:
		switch {
		case w.Count == 1:
			return who + ", busy, offline or disabled"
		case w.Count > 1:
			return who + ", all busy, offline or disabled"
		}
		return "every agent is busy, offline or disabled"
	case WhyNext:
		return "agents are free, it is next"
	case WhyAhead:
		return fmt.Sprintf("agents are free, %d before it", w.Ahead)
	}
	return who
}
