// Package atomicfile writes files so that readers never see a half-written
// one, even when several bam processes write the same file at once, and reads
// them while another replaces them.
package atomicfile

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/rojcarranza/bam/internal/filelock"
)

// openWait is how long Write and Read wait out another process that has the
// file open or is replacing it.
const openWait = 2 * time.Second

// Write replaces path with data, readable with perm. It creates the parent
// directory (0700) when missing, writes a uniquely named temporary file next
// to path, and renames it into place. The temporary file never outlives a
// failed write.
func Write(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // a no-op after the rename
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), perm)
	}
	if err == nil {
		err = replace(tmp.Name(), path)
	}
	return err
}

// Read returns path's content. Windows refuses to open a file in the moment
// it is being replaced, so it tries again.
func Read(path string) (data []byte, err error) {
	err = retry(func() error {
		data, err = os.ReadFile(path)
		return err
	})
	return data, err
}

// replace renames from over to. Windows refuses that while any process has to
// open, also one that only reads it, so it tries again.
func replace(from, to string) error {
	return retry(func() error { return os.Rename(from, to) })
}

func retry(op func() error) error {
	start := time.Now()
	for {
		err := op()
		if err == nil || !filelock.Transient(err) || time.Since(start) > openWait {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}
