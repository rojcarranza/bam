package app

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/rojcarranza/bam/internal/atomicfile"
	"github.com/rojcarranza/bam/internal/filelock"
)

// cacheWait is how long a cache write waits for another bam's: short, since
// the terminal UI draws while it saves and a lost cache entry is only read
// again.
const cacheWait = time.Second

// treeTTL is how long a saved tree is drawn before it is dropped (#82).
const treeTTL = 7 * 24 * time.Hour

// TreeStore keeps the last tree read of each build on disk, one file per
// server origin, so the terminal UI draws a tree it has seen before at once,
// even after a restart. A saved tree that had not settled is only for
// drawing until it is read again: its reader must ask Tree.Settled. It is a
// cache: a missing, corrupt or expired file is rebuilt, never an error.
type TreeStore struct {
	Dir string

	mu       sync.Mutex
	files    map[string]map[string]savedTree // origin → root key → tree
	versions map[string]string               // origin → Bamboo version the trees were read from
}

type savedTree struct {
	Saved time.Time `json:"saved"`
	Tree  Tree      `json:"tree"`
}

// treeFileVersion is the format of a tree file; a file of another version
// is dropped. 2 records the depth each tree was read to.
const treeFileVersion = 2

type treeFile struct {
	Version int                  `json:"version"`
	Server  string               `json:"server,omitempty"` // Bamboo version; empty when not known yet
	Trees   map[string]savedTree `json:"trees"`
}

func (s *TreeStore) path(origin string) string {
	return filepath.Join(s.Dir, url.QueryEscape(origin)+".json")
}

// trees returns origin's saved trees, read from disk on first use. The
// caller holds s.mu.
func (s *TreeStore) trees(origin string, now time.Time) map[string]savedTree {
	if t, ok := s.files[origin]; ok {
		return t
	}
	return s.read(origin, now)
}

// read reads origin's trees from disk, without the expired ones. The caller
// holds s.mu.
func (s *TreeStore) read(origin string, now time.Time) map[string]savedTree {
	var f treeFile
	if data, err := os.ReadFile(s.path(origin)); err == nil {
		var read treeFile
		if json.Unmarshal(data, &read) == nil && read.Version == treeFileVersion {
			f = read
		}
		for k, t := range f.Trees {
			if now.Sub(t.Saved) > treeTTL || t.Tree.Root == nil {
				delete(f.Trees, k)
			}
		}
	}
	if f.Trees == nil {
		f.Trees = map[string]savedTree{}
	}
	if s.files == nil {
		s.files = map[string]map[string]savedTree{}
		s.versions = map[string]string{}
	}
	s.files[origin] = f.Trees
	s.versions[origin] = f.Server
	return f.Trees
}

// update reads origin's file again, so trees another bam saved are kept,
// applies change and saves it, all under the file's lock. A write error is
// dropped; the cache is only lost. The caller holds s.mu.
func (s *TreeStore) update(origin string, now time.Time, change func(trees map[string]savedTree)) {
	_ = filelock.Do(cacheWait, func() error {
		trees := s.read(origin, now)
		change(trees)
		s.save(origin, trees)
		return nil
	}, s.path(origin))
}

// Server records the Bamboo version origin runs. Trees saved from another
// version are dropped, since an upgrade may change what Bamboo reports.
func (s *TreeStore) Server(origin, version string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trees(origin, now)
	old := s.versions[origin]
	if version == "" || old == version {
		return
	}
	s.versions[origin] = version
	if old == "" {
		return // saved before the version was known: kept, and stamped on the next save
	}
	s.update(origin, now, func(trees map[string]savedTree) {
		if s.versions[origin] != version { // unless another bam saw the upgrade first
			clear(trees)
			s.versions[origin] = version
		}
	})
}

// Get returns the saved tree for root key on origin.
func (s *TreeStore) Get(origin, key string, now time.Time) (Tree, bool) {
	t, _, ok := s.GetAt(origin, key, now)
	return t, ok
}

// GetAt is Get with the time the tree was saved.
func (s *TreeStore) GetAt(origin, key string, now time.Time) (Tree, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.trees(origin, now)[key]
	if !ok || now.Sub(t.Saved) > treeTTL {
		return Tree{}, time.Time{}, false
	}
	return t.Tree, t.Saved, true
}

// Keep saves t for key and returns the tree it saved: t, or the saved one
// when t only confirms it (see confirms). A write error is dropped; the cache
// is only lost.
func (s *TreeStore) Keep(origin, key string, t Tree, now time.Time) Tree {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trees(origin, now)
	known := s.versions[origin]
	s.update(origin, now, func(trees map[string]savedTree) {
		if known != "" {
			s.versions[origin] = known
		}
		if held, ok := trees[key]; ok && t.confirms(held.Tree) {
			t = held.Tree
		}
		trees[key] = savedTree{Saved: now, Tree: t}
	})
	return t
}

// confirms reports whether t, read fewer levels deep than held, finds held's
// builds unchanged on the levels it read. The Tree panel reads one level, and
// must not replace the full tree the tree screen saved (#82).
func (t Tree) confirms(held Tree) bool {
	if t.Depth == 0 || (held.Depth > 0 && held.Depth <= t.Depth) || (t.Settled() && !held.Settled()) {
		return false
	}
	return slices.Equal(treeLevels(t.Root, t.Depth), treeLevels(held.Root, t.Depth))
}

// treeLevels is what identifies each node of the first depth levels below
// root, and its result: a rerun keeps a build's key and moves its end.
func treeLevels(root *TreeNode, depth int) []string {
	var out []string
	root.Walk(func(n *TreeNode, level int) {
		if level <= depth {
			out = append(out, fmt.Sprintf("%d %s %s %s %d", level, n.PlanKey, n.Build.Key, n.Build.State, n.Build.FinishedAt.UnixMilli()))
		}
	})
	return out
}

// save writes origin's trees. The caller holds s.mu.
func (s *TreeStore) save(origin string, trees map[string]savedTree) {
	data, err := json.Marshal(treeFile{Version: treeFileVersion, Server: s.versions[origin], Trees: trees})
	if err != nil {
		return
	}
	_ = atomicfile.Write(s.path(origin), data, 0o600) // the cache is best effort
}

// CachedTree returns the last tree saved for root key on this server, with no
// request. It may be out of date, and unless it has settled it may still
// change: read it again to be sure.
func (s *Service) CachedTree(key string) (Tree, bool) {
	if s.Trees == nil {
		return Tree{}, false
	}
	return s.Trees.Get(s.Origin, key, s.Clock.Now())
}

// TreeServer tells the tree store which Bamboo version this server runs, so
// trees saved from another version are dropped.
func (s *Service) TreeServer(version string) {
	if s.Trees != nil {
		s.Trees.Server(s.Origin, version, s.Clock.Now())
	}
}

// KeepTree saves t, read for key, and returns the tree to show for it: t, or
// the deeper one already saved when t only confirms it.
func (s *Service) KeepTree(key string, t Tree) Tree {
	if s.Trees == nil {
		return t
	}
	return s.Trees.Keep(s.Origin, key, t, s.Clock.Now())
}
