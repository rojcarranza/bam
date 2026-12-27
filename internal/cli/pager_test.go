package cli

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// capture runs f with os.Stdout replaced by a file and returns what it wrote.
// A pipe would block f once its buffer is full, which on Windows is soon.
func capture(t *testing.T, f func() error) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdout")
	out, err := os.Create(path)
	require.NoError(t, err)
	defer func() { _ = out.Close() }()
	saved := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = saved }()
	require.NoError(t, f())
	return read(t, path)
}

// stubCat puts a cat that prints its arguments and then its first input line
// first on PATH: Windows has no cat of its own.
func stubCat(t *testing.T) {
	t.Helper()
	name, script := "cat", "#!/bin/sh\necho \"args: $*\"\nread -r line\necho \"$line\"\n"
	if goruntime.GOOS == "windows" {
		name, script = "cat.bat", "@echo off\r\necho args: %*\r\nset /p line=\r\necho %line%\r\n"
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// PAGER='cat -n' must run cat with its arguments, unlike a bare cat.
func TestPagerKeepsArgumentsOfACatCommand(t *testing.T) {
	stubCat(t)
	out := capture(t, func() error { return runPager("cat -n", strings.NewReader("one\n")) })
	assert.Equal(t, []string{"args:", "-n", "one"}, strings.Fields(out))
}

func TestPagerCopiesWhenEmptyOrPlainCat(t *testing.T) {
	assert.Equal(t, "x\n", capture(t, func() error { return runPager("", strings.NewReader("x\n")) }))
	assert.Equal(t, "x\n", capture(t, func() error { return runPager("cat", strings.NewReader("x\n")) }))
}
