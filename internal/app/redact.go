package app

import (
	"context"
	"slices"
	"strings"

	"github.com/rojcarranza/bam/internal/config"
	"github.com/rojcarranza/bam/internal/provider"
)

// minSecretLine is the shortest line of a many-line secret, such as a key
// file, that is hidden on its own. Hiding a shorter one would blank every "}"
// of a log.
const minSecretLine = 4

var jsonEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\t", `\t`)

// redactor hides secrets in text a build wrote, such as a log line or a test
// message. It knows the values the configuration holds or reads from the
// environment, so it also finds one that no secret-looking name precedes.
type redactor struct {
	names  map[string]bool // variables read from the environment
	values []string
}

func (s *Service) redactor() redactor {
	r := redactor{names: map[string]bool{}}
	cfg := s.Config()
	if cfg == nil {
		return r
	}
	cfg.EachVariable(func(name, value string) {
		if env, ok := config.EnvRef(value); ok {
			r.names[name] = true
			r.add(s.Getenv(env))
		} else if config.IsMaskedName(name) {
			r.add(value)
		}
	})
	return r
}

// add makes value a secret, in each form a log line can hold it: a log
// splits a value at its line ends, and a tool that prints JSON escapes it.
func (r *redactor) add(value string) {
	lines := strings.Split(value, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.Trim(line, "*") == "" || len(lines) > 1 && len(line) < minSecretLine {
			continue
		}
		r.values = append(r.values, line)
		if escaped := jsonEscaper.Replace(line); escaped != line {
			r.values = append(r.values, escaped)
		}
	}
}

// text is s with every secret replaced by MaskedDisplay. The known values go
// first: MaskSecretText stops at a quote or a comma, and would leave the rest
// of a value that holds one.
func (r redactor) text(s string) string {
	hidden := make([]bool, len(s))
	found := false
	for _, v := range r.values {
		for from := 0; ; from++ { // one step at a time: occurrences can overlap
			i := strings.Index(s[from:], v)
			if i < 0 {
				break
			}
			from += i
			found = true
			for k := range len(v) {
				hidden[from+k] = true
			}
		}
	}
	if found {
		var b strings.Builder
		for i := range len(s) {
			if !hidden[i] {
				b.WriteByte(s[i])
			} else if i == 0 || !hidden[i-1] {
				b.WriteString(MaskedDisplay)
			}
		}
		s = b.String()
	}
	return MaskSecretText(s)
}

// secret reports whether the variable name, holding value, is secret.
func (r redactor) secret(name, value string) bool {
	return IsSecretName(name) || r.names[name] || r.text(value) != value
}

func (r redactor) block(e ErrorBlock) ErrorBlock {
	e.Text = r.text(e.Text)
	e.Context = slices.Clone(e.Context)
	for i, l := range e.Context {
		e.Context[i] = r.text(l)
	}
	return e
}

// getBuild reads a build with the secrets in its test messages hidden. Every
// read whose failed tests can be printed goes through it, never P.GetBuild: the
// views only know a secret by the name before it.
func (s *Service) getBuild(ctx context.Context, key string) (provider.Build, error) {
	b, err := s.P.GetBuild(ctx, key)
	if len(b.FailedTestDetails) > 0 {
		b = s.redactor().build(b)
	}
	return b, err
}

// build is b with the secrets in its test messages hidden.
func (r redactor) build(b provider.Build) provider.Build {
	b.FailedTestDetails = slices.Clone(b.FailedTestDetails)
	for i, t := range b.FailedTestDetails {
		b.FailedTestDetails[i].Message = r.text(t.Message)
	}
	return b
}
