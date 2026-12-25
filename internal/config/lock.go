package config

import (
	"errors"
	"path/filepath"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/filelock"
)

// locked runs fn, which reads and then rewrites the files at paths, while
// holding their locks, so a change another bam saves in between is not lost.
// The lock is beside the file a path names, so a link and its target share
// one.
func locked(fn func() error, paths ...string) error {
	files := make([]string, len(paths))
	for i, p := range paths {
		files[i] = namedFile(p)
	}
	err := filelock.Do(filelock.Wait, fn, files...)
	var le *filelock.Error
	if errors.As(err, &le) {
		return errs.Configf("cannot write %s", le.Path).WithWhy(le.Err.Error()).Wrap(err)
	}
	return err
}

// namedFile is the file path names: the target of a symbolic link, and the
// path itself for a file that is not there yet.
func namedFile(path string) string {
	if file, err := filepath.EvalSymlinks(path); err == nil {
		return file
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(dir, filepath.Base(path))
	}
	return path
}
