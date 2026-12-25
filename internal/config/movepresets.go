package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// PresetsMove says what MovePresets did with one path of ~/bam, the presets
// file or the presets directory.
type PresetsMove struct {
	From, To string
	// Linked is where the files stay when To is a symbolic link to them.
	Linked string
	// Left is why From stays where it is, unread; empty when bam reads To.
	Left string
}

// MovePresets takes the presets of releases up to 0.5.0, ~/bam/presets.yaml
// and ~/bam/presets/, to the config directory, and returns what it did with
// each. It never replaces a file. An error means that nothing moved and that
// LocatePresets still finds the presets in ~/bam.
//
// BAM_PRESETS moves nothing. Neither does a config directory other than
// ~/.config/bam: an XDG_CONFIG_HOME set for one run must not carry the
// presets into a folder that is about to be deleted.
func MovePresets(l PresetsLookup) ([]PresetsMove, error) {
	from, to := oldPresetsPath(l.Home), DefaultPresetsPath(l.Home)
	if l.Getenv(PresetsEnv) != "" || !filepath.IsAbs(l.Home) || filepath.Clean(l.ConfigDir) != filepath.Dir(to) {
		return nil, nil
	}
	if settled(PresetsMove{From: from, To: to}) && settled(PresetsMove{From: PresetsDir(from), To: PresetsDir(to)}) {
		return nil, nil // most runs: no lock and no config folder for them
	}
	// The presets file's own lock, so no bam reads or saves it half moved.
	var done []PresetsMove
	err := locked(func() (err error) {
		done, err = movePresets(from, to)
		return err
	}, to)
	return done, err
}

func movePresets(from, to string) ([]PresetsMove, error) {
	items := []PresetsMove{{From: from, To: to}}
	if dir := PresetsDir(from); isDir(dir) {
		// The directory goes first: on Windows an open file in it stops its
		// rename, and then nothing has moved yet.
		items = slices.Insert(items, 0, PresetsMove{From: dir, To: PresetsDir(to)})
	}
	joining := presetsExist(to)
	var done []PresetsMove
	for _, m := range items {
		if settled(m) {
			continue
		}
		if err := m.place(to, joining); err != nil {
			if settled(m) {
				continue // another bam process moved it between the checks
			}
			if !joining {
				// bam reads one place, so one place must hold every preset.
				return nil, errors.Join(err, undo(done))
			}
			if !holdsPresets(m.From) {
				continue
			}
			m.Left = err.Error()
		}
		done = append(done, m)
	}
	if slices.ContainsFunc(done, func(m PresetsMove) bool { return m.Left == "" && m.Linked == "" }) {
		_ = os.Remove(filepath.Dir(from)) // fails, as it should, while other files are in it
	}
	return done, nil
}

// settled reports whether there is nothing to move: From is not there, or a
// link makes From and To the same file.
func settled(m PresetsMove) bool {
	from, err := os.Stat(m.From)
	if err != nil {
		return true
	}
	to, err := os.Stat(m.To)
	return err == nil && os.SameFile(from, to)
}

// holdsPresets reports whether path is a presets file, or a directory with one.
func holdsPresets(path string) bool {
	entries, err := os.ReadDir(path)
	return err != nil || slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return IsPresetsFileName(e.Name()) })
}

// place renames From to To, or links To to From's files when a rename would
// lose some or is refused. joining says that file, the presets file of the
// config directory, or the directory beside it is there already; From then
// has to load together with them.
func (m *PresetsMove) place(file string, joining bool) error {
	if _, err := os.Lstat(m.To); err == nil {
		return fmt.Errorf("%s is there already", m.To)
	}
	if joining {
		dir := PresetsDir(file)
		if m.To == dir {
			dir = m.From
		} else {
			file = m.From
		}
		if err := loadTogether(file, dir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(m.To), 0o700); err != nil {
		return err
	}
	var refused error
	if !throughLinks(m.From) {
		if refused = os.Rename(m.From, m.To); refused == nil {
			return nil
		}
	}
	files, err := filepath.EvalSymlinks(m.From)
	if err == nil {
		err = os.Symlink(files, m.To)
	}
	if err != nil {
		if refused != nil {
			return refused
		}
		return err
	}
	m.Linked = files
	return nil
}

// loadTogether checks that a presets file and a presets directory load as one
// presets layer.
func loadTogether(file, dir string) error {
	pf, err := loadPresets(file)
	if err != nil {
		return err
	}
	files, err := loadPresetsDir(dir)
	if err != nil {
		return err
	}
	c := &Config{Machine: &MachineFile{}, Presets: pf, PresetsPath: file, PresetsDirFiles: files}
	if err := checkDuplicatePresets(c); err != nil {
		return err
	}
	return validateFiles(c)
}

// throughLinks reports whether ~/bam, path in it, or anything below path is a
// symbolic link. A relative link breaks when it moves, and a file reached
// through a link belongs to the folder it is kept in, such as a dotfiles
// repository.
func throughLinks(path string) bool {
	if st, err := os.Lstat(filepath.Dir(path)); err != nil || st.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	found := false
	err := filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&fs.ModeSymlink != 0 {
			found = true
			return fs.SkipAll
		}
		return err
	})
	return found || err != nil
}

// undo puts back what place did, so that ~/bam holds every preset again.
func undo(done []PresetsMove) error {
	var errs []error
	for _, m := range slices.Backward(done) {
		if m.Linked != "" {
			errs = append(errs, os.Remove(m.To))
		} else {
			errs = append(errs, os.Rename(m.To, m.From))
		}
	}
	return errors.Join(errs...)
}
