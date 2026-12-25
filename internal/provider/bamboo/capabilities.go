package bamboo

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/rojcarranza/bam/internal/atomicfile"
	"github.com/rojcarranza/bam/internal/filelock"
)

// Capabilities records which optional Bamboo REST features a server supports.
// Empty strings mean "not yet known".
type Capabilities struct {
	Version   string    `json:"version,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitempty"`
	PlanVars  string    `json:"plan_vars,omitempty"`  // variables | variable | none
	BuildVars string    `json:"build_vars,omitempty"` // yes | no
	// FailedTestsFrom is where failed tests are read: the build's result, or
	// each failed job's (Bamboo 12 reports them per job only). It replaced
	// failed_tests, which learned "no" from build results on such servers.
	FailedTestsFrom string `json:"failed_tests_from,omitempty"` // build | jobs | no
	Log             string `json:"log,omitempty"`               // entries | download
	// LogEnd is which end of a log longer than max-result the entries
	// return: Bamboo 12 returns the last ones, so a follow can read only
	// what a log gained.
	LogEnd string `json:"log_end,omitempty"` // last | first
	Stop   string `json:"stop,omitempty"`    // yes | no
	Rerun  string `json:"rerun,omitempty"`   // yes | no
	// Progress is whether the server reports build progress. It replaced
	// progress, which learned "no" from Bamboo's 404 for a result it was
	// not building at that moment.
	Progress string `json:"progress_status,omitempty"` // yes | no
	// Queue is whether the server lists its build queue (GET queue).
	Queue string `json:"queue,omitempty"` // yes | no
	// Agents is whether the agent list is readable (it needs an administrator).
	Agents string `json:"agents,omitempty"` // yes | no
	// AgentJobs is whether the jobs each agent can run are readable (it
	// needs an administrator).
	AgentJobs string `json:"agent_jobs,omitempty"` // yes | no
	// RunningMain is whether the result list names the builds in progress on
	// main plans, and RunningBranches whether the plan list names each
	// branch's current build.
	RunningMain     string `json:"running_main,omitempty"`     // yes | no
	RunningBranches string `json:"running_branches,omitempty"` // yes | no
	// PlanSearch is whether the server searches plans by name.
	PlanSearch string `json:"plan_search,omitempty"` // yes | no
	// Activity is whether the server gives the list behind its Build
	// activity page, which names what each agent runs.
	Activity string `json:"activity,omitempty"` // yes | no
}

const capsMaxAge = 7 * 24 * time.Hour

// LoadCapabilities reads the cached capabilities of origin from path.
func LoadCapabilities(path, origin string) (Capabilities, error) {
	all, err := readCapsFile(path)
	if err != nil {
		return Capabilities{}, err
	}
	return all[origin], nil
}

// CannotRestart reports whether c, learned within the last week, records
// that the server refuses restarts. It reads only the cache, never the server.
func (c Capabilities) CannotRestart(now time.Time) bool {
	return c.Rerun == "no" && now.Sub(c.CheckedAt) <= capsMaxAge
}

// CannotStop is CannotRestart for stopping a build.
func (c Capabilities) CannotStop(now time.Time) bool {
	return c.Stop == "no" && now.Sub(c.CheckedAt) <= capsMaxAge
}

// SaveCapabilities writes the capabilities of origin into path, keeping other origins.
func SaveCapabilities(path, origin string, c Capabilities) error {
	return UpdateCapabilities(path, origin, func(saved *Capabilities) { *saved = c })
}

// UpdateCapabilities changes the saved capabilities of origin, read and
// written in one step.
func UpdateCapabilities(path, origin string, change func(saved *Capabilities)) error {
	return filelock.Do(filelock.Wait, func() error { return updateCapabilities(path, origin, change) }, path)
}

func updateCapabilities(path, origin string, change func(saved *Capabilities)) error {
	all, err := readCapsFile(path)
	if err != nil {
		all = map[string]Capabilities{} // a corrupt cache is rebuilt, not fatal
	}
	c := all[origin]
	change(&c)
	all[origin] = c
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, data, 0o644)
}

func readCapsFile(path string) (map[string]Capabilities, error) {
	all := map[string]Capabilities{}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	return all, nil
}

// Capabilities returns what the client currently knows.
func (c *Client) Capabilities() Capabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// fresh returns the capabilities, discarding a cached set once per process
// when it is older than seven days or the server version changed.
func (c *Client) fresh(ctx context.Context) Capabilities {
	c.mu.Lock()
	check := !c.versionChecked && c.caps != (Capabilities{})
	c.versionChecked = true
	caps := c.caps
	c.mu.Unlock()
	if !check {
		return caps
	}
	stale := c.now().Sub(caps.CheckedAt) > capsMaxAge
	if !stale {
		if info, err := c.ServerInfo(ctx); err == nil && info.Version != caps.Version {
			stale = true
		}
	}
	if stale {
		c.mu.Lock()
		c.caps = Capabilities{}
		caps = c.caps
		c.mu.Unlock()
	}
	return caps
}

// learn records a capability, stamps the version and time, and saves.
func (c *Client) learn(ctx context.Context, set func(*Capabilities)) {
	c.mu.Lock()
	needVersion := c.caps.Version == ""
	c.mu.Unlock()
	version := ""
	if needVersion {
		if info, err := c.ServerInfo(ctx); err == nil {
			version = info.Version
		}
	}
	now := c.now()
	apply := func(caps *Capabilities) {
		set(caps)
		if version != "" {
			caps.Version = version
		}
		caps.CheckedAt = now
	}
	c.mu.Lock()
	apply(&c.caps)
	snapshot := c.caps
	c.mu.Unlock()
	c.saveCaps(func(saved *Capabilities) {
		// What another bam saved stays, unless it is too old to trust or was
		// learned from another version of the server.
		if now.Sub(saved.CheckedAt) > capsMaxAge || snapshot.Version != "" && saved.Version != snapshot.Version {
			*saved = snapshot
			return
		}
		apply(saved)
	})
}

// isUnsupportedStatus reports statuses that mean "this endpoint does not exist here".
func isUnsupportedStatus(err error) bool {
	switch statusOf(err) {
	case 400, 404, 405, 501:
		return true
	}
	return false
}
