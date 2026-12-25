package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rojcarranza/bam/internal/errs"
)

// PresetsEnv names the variable that overrides the presets file's path.
const PresetsEnv = "BAM_PRESETS"

// WSLHomesGlob finds the Windows homes from WSL, so bam in WSL and bam.exe in
// Git Bash share one presets directory.
const WSLHomesGlob = "/mnt/c/Users/*"

// PresetsLookup is what LocatePresets reads. Glob is filepath.Glob outside
// tests; nil means no matches.
type PresetsLookup struct {
	Home      string
	ConfigDir string // bam's own config directory, Dirs.Config
	Getenv    func(string) string
	Glob      func(pattern string) ([]string, error)
}

// PresetsLocation is the presets file bam reads and writes. The presets
// directory is always PresetsDir(Path).
type PresetsLocation struct {
	Path string
	// Exists reports whether the file or the directory beside it exists.
	Exists bool
	// Note explains why a candidate was passed over, for preset list.
	Note string
}

// DefaultPresetsPath is the presets file of the user at home, on Linux, macOS
// and Windows alike, when XDG_CONFIG_HOME names no other directory.
func DefaultPresetsPath(home string) string {
	return filepath.Join(home, ".config", "bam", "presets.yaml")
}

// oldPresetsPath is where releases up to 0.5.0 kept the presets file.
func oldPresetsPath(home string) string { return filepath.Join(home, "bam", "presets.yaml") }

// PresetsDir is the presets directory beside the presets file: every *.yaml
// and *.yml in it holds presets too, one file per Bamboo project by convention.
func PresetsDir(presetsFile string) string {
	return filepath.Join(filepath.Dir(presetsFile), "presets")
}

// presetsExist reports whether the presets file or its directory exists.
func presetsExist(presetsFile string) bool {
	if _, err := os.Stat(presetsFile); err == nil {
		return true
	}
	st, err := os.Stat(PresetsDir(presetsFile))
	return err == nil && st.IsDir()
}

// IsWSL reports whether bam runs inside Windows Subsystem for Linux.
func IsWSL(getenv func(string) string) bool { return getenv("WSL_DISTRO_NAME") != "" }

// LocatePresets picks the presets file: BAM_PRESETS, else the one in the
// config directory when it or presets/ beside it exists, else the old
// ~/bam/presets.yaml that MovePresets could not move, else (in WSL only) the
// one of the only Windows home that has presets, else the one in the config
// directory, to be created.
func LocatePresets(l PresetsLookup) PresetsLocation {
	if p := l.Getenv(PresetsEnv); p != "" {
		return PresetsLocation{Path: p, Exists: presetsExist(p)}
	}
	path := filepath.Join(l.ConfigDir, "presets.yaml")
	for _, p := range []string{path, oldPresetsPath(l.Home)} {
		if presetsExist(p) {
			return PresetsLocation{Path: p, Exists: true}
		}
	}
	if IsWSL(l.Getenv) && l.Glob != nil {
		switch found := windowsPresets(l.Glob); len(found) {
		case 0:
		case 1:
			return PresetsLocation{Path: found[0], Exists: true}
		default:
			return PresetsLocation{Path: path, Note: "several Windows homes have presets (" + strings.Join(found, ", ") +
				"); set " + PresetsEnv + " to the one to use"}
		}
	}
	return PresetsLocation{Path: path}
}

// windowsPresets lists the presets file of each Windows home that has presets.
// Presets still in ~/bam there are read in place: only bam.exe moves them,
// because an older bam.exe looks for them nowhere else.
func windowsPresets(glob func(string) ([]string, error)) []string {
	homes, _ := glob(WSLHomesGlob)
	var found []string
	for _, home := range homes {
		for _, p := range []string{DefaultPresetsPath(home), oldPresetsPath(home)} {
			if presetsExist(p) {
				found = append(found, p)
				break
			}
		}
	}
	return found
}

var presetsFileNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// PresetsDirFile is the file of the presets directory that preset add writes
// for name: --file's value, or the lowercased project key of the plan.
// A trailing .yaml or .yml is optional. Names with path separators, "..", a
// leading dot or other punctuation are usage errors.
func PresetsDirFile(presetsFile, name string) (string, error) {
	base := name
	if ext := strings.ToLower(filepath.Ext(base)); ext == ".yaml" || ext == ".yml" {
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if !presetsFileNameRe.MatchString(base) || strings.Contains(base, "..") {
		return "", errs.Usagef("invalid presets file name %q", name).
			WithWhy("it names a file in " + PresetsDir(presetsFile) + ": letters, digits, -, _ and ., with no path").
			WithTry("--file custom-presets")
	}
	if filepath.Ext(name) != "" && base != name {
		return filepath.Join(PresetsDir(presetsFile), name), nil
	}
	return filepath.Join(PresetsDir(presetsFile), base+".yaml"), nil
}

// ProjectPresetsName is the presets directory file name for a plan key: its
// project key, lowercased, so PROJ-DEPLOY goes to proj.yaml.
func ProjectPresetsName(planKey string) string {
	if i := strings.Index(planKey, "-"); i > 0 {
		planKey = planKey[:i]
	}
	return strings.ToLower(planKey)
}
