package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"time"

	"github.com/rojcarranza/bam/internal/atomicfile"
	"github.com/rojcarranza/bam/internal/filelock"
)

// LastRecord is the last build bam triggered from one repository. It holds no
// variable values.
type LastRecord struct {
	BuildKey    string    `json:"build_key"`
	Origin      string    `json:"origin"`
	PlanKey     string    `json:"plan_key"`
	Target      string    `json:"target,omitempty"`
	TriggeredAt time.Time `json:"triggered_at"`
}

// JournalRun is one build bam started, kept in the journal that bam status
// reads. It holds no variable values.
type JournalRun struct {
	BuildKey  string    `json:"build_key"`
	Origin    string    `json:"origin"`
	Server    string    `json:"server,omitempty"` // the alias it was started on
	PlanKey   string    `json:"plan_key"`
	Branch    string    `json:"branch,omitempty"` // plan branch short name; empty for the default branch
	Target    string    `json:"target,omitempty"` // the preset
	RepoRoot  string    `json:"repo_root,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// JournalMax is how many runs the journal keeps, newest first.
const JournalMax = 50

type stateFile struct {
	Version int                   `json:"version"`
	Repos   map[string]LastRecord `json:"repos"`
	// Runs is the journal; absent from state files written before it.
	Runs []JournalRun `json:"runs,omitempty"`
	// Agents holds, per server origin, the agent names bam saw listed and
	// when it last did, so an agent Bamboo drops can still show as down.
	Agents map[string]map[string]time.Time `json:"agents,omitempty"`
}

// StateStore reads and writes $XDG_STATE_HOME/bam/state.json.
type StateStore struct {
	Path string
}

// update loads the state file, applies change and saves it, all under the
// file's lock so that two bam processes writing at once lose neither change.
func (s *StateStore) update(change func(*stateFile)) error {
	return filelock.Do(filelock.Wait, func() error {
		f, err := s.load()
		if err != nil {
			return err
		}
		change(&f)
		return s.save(f)
	}, s.Path)
}

func (s *StateStore) load() (stateFile, error) {
	f := stateFile{Version: 1, Repos: map[string]LastRecord{}}
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return stateFile{Version: 1, Repos: map[string]LastRecord{}}, nil // a corrupt state file is rebuilt
	}
	if f.Repos == nil {
		f.Repos = map[string]LastRecord{}
	}
	return f, nil
}

func (s *StateStore) save(f stateFile) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.Path, data, 0o600)
}

// Last returns the record for a repository root.
func (s *StateStore) Last(root string) (LastRecord, bool, error) {
	f, err := s.load()
	if err != nil {
		return LastRecord{}, false, err
	}
	r, ok := f.Repos[root]
	return r, ok, nil
}

// SetLast replaces the record for a repository root.
func (s *StateStore) SetLast(root string, r LastRecord) error {
	return s.update(func(f *stateFile) { f.Repos[root] = r })
}

// Record replaces the last build of a repository and adds the run to the
// journal, newest first, keeping JournalMax runs.
func (s *StateStore) Record(root string, last LastRecord, run JournalRun) error {
	return s.update(func(f *stateFile) {
		f.Repos[root] = last
		f.Runs = append([]JournalRun{run}, f.Runs...)
		if len(f.Runs) > JournalMax {
			f.Runs = f.Runs[:JournalMax]
		}
	})
}

// Runs returns the journal, newest first.
func (s *StateStore) Runs() ([]JournalRun, error) {
	f, err := s.load()
	return f.Runs, err
}

// Forget removes the record for a repository root.
func (s *StateStore) Forget(root string) error {
	return s.update(func(f *stateFile) { delete(f.Repos, root) })
}

// UpdateSeenAgents replaces the agent names remembered for origin with what
// change returns for them, read and written in one step.
func (s *StateStore) UpdateSeenAgents(origin string, change func(seen map[string]time.Time) map[string]time.Time) error {
	return s.update(func(f *stateFile) {
		seen := change(maps.Clone(f.Agents[origin]))
		if len(seen) == 0 {
			delete(f.Agents, origin)
			return
		}
		if f.Agents == nil {
			f.Agents = map[string]map[string]time.Time{}
		}
		f.Agents[origin] = seen
	})
}

// SeenAgents is the agent names bam saw listed on the server with origin,
// each with when it was last listed.
func (s *StateStore) SeenAgents(origin string) (map[string]time.Time, error) {
	f, err := s.load()
	return maps.Clone(f.Agents[origin]), err
}

// ForgetAgents removes names from those remembered for origin and returns the
// ones it knew.
func (s *StateStore) ForgetAgents(origin string, names []string) ([]string, error) {
	var gone []string
	err := s.update(func(f *stateFile) {
		for _, n := range names {
			if _, ok := f.Agents[origin][n]; ok {
				delete(f.Agents[origin], n)
				gone = append(gone, n)
			}
		}
	})
	return gone, err
}
