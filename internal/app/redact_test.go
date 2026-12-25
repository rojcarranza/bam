package app

import (
	"strings"
	"testing"

	"github.com/rojcarranza/bam/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wordsUpTo is every text of a and é from one to n letters long. é is two
// bytes, so a mask that counts letters instead of bytes shows.
func wordsUpTo(n int) []string {
	var out []string
	last := []string{""}
	for range n {
		var next []string
		for _, w := range last {
			next = append(next, w+"a", w+"é")
		}
		out, last = append(out, next...), next
	}
	return out
}

// The rule (issue #59, "secret rules apply to every excerpt"): no character of
// any occurrence of a secret bam knows is shown, and nothing else is hidden.
// Checked for every text up to 7 letters and every two secrets up to 3 letters
// of a two-letter alphabet, which holds every way two secrets can overlap,
// nest, touch or repeat at that size.
func TestRedactorHidesEverySecretAndNothingElse(t *testing.T) {
	secrets := wordsUpTo(3)
	for _, v := range secrets {
		for _, w := range secrets {
			r := redactor{}
			r.add(v)
			r.add(w)
			for _, text := range wordsUpTo(7) {
				got := r.text(text)
				var shown strings.Builder
				for i := range len(text) {
					if !inside(text, i, v) && !inside(text, i, w) {
						shown.WriteByte(text[i])
					}
				}
				if strings.Contains(got, v) || strings.Contains(got, w) || strings.ReplaceAll(got, "********", "") != shown.String() {
					t.Fatalf("secrets %q and %q in %q gave %q; only %q may show", v, w, text, got, shown.String())
				}
			}
		}
	}
}

// inside reports whether byte i of text belongs to an occurrence of v.
func inside(text string, i int, v string) bool {
	for from := range len(text) {
		if strings.HasPrefix(text[from:], v) && from <= i && i < from+len(v) {
			return true
		}
	}
	return false
}

// Issue #59: a secret does not always stand in a log the way it stands in the
// environment. A key file spans lines, and Ansible prints its errors as JSON.
func TestRedactorHidesTheFormsASecretTakesInALog(t *testing.T) {
	s := newService(t, fakeBamboo())
	s.Config().Project.Targets["deploy"] = config.Target{Plan: "PROJ-BUILD", Defaults: config.StringMap{
		"deploy_key": "${DEPLOY_KEY}", "vault_pin": "${VAULT_PIN}", "unset": "${NOT_SET}",
	}}
	s.Getenv = func(name string) string {
		return map[string]string{
			"DEPLOY_KEY": "-----BEGIN KEY-----\nb3BlbnNzaC1r\n}\n-----END KEY-----\n",
			"VAULT_PIN":  `s"3\cr`,
		}[name]
	}
	r := s.redactor()
	for in, want := range map[string]string{
		"b3BlbnNzaC1r": "********",
		`fatal: [web-01]: FAILED! => {"msg": "pin s\"3\\cr refused"}`: `fatal: [web-01]: FAILED! => {"msg": "pin ******** refused"}`,
		`pin s"3\cr refused`: "pin ******** refused",
		"resource {}":        "resource {}",
	} {
		assert.Equal(t, want, r.text(in), in)
	}
}

// Issue #59: the secret rules cover a value written in the configuration under
// a secret name, also where the log does not repeat the name.
func TestRedactorHidesAValueWrittenUnderASecretName(t *testing.T) {
	s := newService(t, fakeBamboo())
	s.Config().Project.Targets["deploy"] = config.Target{Plan: "PROJ-BUILD", Defaults: config.StringMap{
		"db_password": "hunter2", "region": "eu-west-1",
	}}
	assert.Equal(t, "mysql -uapp -p******** --region eu-west-1", s.redactor().text("mysql -uapp -phunter2 --region eu-west-1"))
}

// Service.Config is nil with no source; a secret-looking name still hides its value.
func TestRedactorWithoutConfiguration(t *testing.T) {
	s := newService(t, fakeBamboo())
	s.Cfg = nil
	require.Equal(t, "Error: password=******** refused", s.redactor().text("Error: password=x refused"))
}
