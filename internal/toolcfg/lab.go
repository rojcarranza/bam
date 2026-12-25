package toolcfg

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/rojcarranza/bam/internal/errs"
)

// LabPlans are the plans of a lab project, by the part of the key after the
// project's. Their outcomes are fixed: TREE triggers OK, FLAKY and SLOW, and
// OK triggers LEAF; FLAKY fails the first attempt of each build and passes
// when restarted; SLOW logs a line every two seconds for three minutes;
// nothing triggers ORPHAN; VARS prints its variables; FAIL always fails.
var LabPlans = []string{"TREE", "OK", "LEAF", "FLAKY", "SLOW", "ORPHAN", "VARS", "FAIL"}

// CheckLab returns an error unless project holds every enabled LabPlans plan
// and a build agent is online and enabled. The e2e suite and the recorder
// call it before their first trigger, so a missing lab fails at once instead
// of leaving builds in a queue. It can only read: get sends one GET.
func CheckLab(get func(path string) (body []byte, status int, err error), project string) error {
	var p struct {
		Plans struct {
			Plan []struct {
				Key     string `json:"key"`
				Enabled *bool  `json:"enabled"`
			} `json:"plan"`
		} `json:"plans"`
	}
	status, err := getInto(get, "/rest/api/latest/project/"+project+"?expand=plans.plan&max-result=100", &p)
	switch {
	case status == http.StatusNotFound:
		return errs.Bamboof("no project %s on this server", project).WithWhy("-lab takes the key of the project that holds the lab plans")
	case err != nil:
		return errs.Bamboof("could not read project %s", project).WithWhy(err.Error())
	}
	usable := map[string]bool{}
	for _, plan := range p.Plans.Plan {
		usable[plan.Key] = plan.Enabled == nil || *plan.Enabled
	}
	var missing []string
	for _, short := range LabPlans {
		if key := project + "-" + short; !usable[key] {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return errs.Bamboof("the lab is not complete: %s missing or disabled", strings.Join(missing, ", "))
	}

	var agents []struct {
		Online  bool `json:"active"`
		Enabled bool `json:"enabled"`
	}
	if _, err := getInto(get, "/rest/api/latest/agent", &agents); err != nil {
		return errs.Bamboof("could not read the agent list").WithWhy(err.Error()).WithTry("a token of an administrator")
	}
	for _, a := range agents {
		if a.Online && a.Enabled {
			return nil
		}
	}
	return errs.Bamboof("no build agent is online and enabled").WithWhy("the lab's builds would wait in the queue")
}

func getInto(get func(string) ([]byte, int, error), path string, v any) (int, error) {
	body, status, err := get(path)
	if err != nil {
		return status, err
	}
	if status != http.StatusOK {
		return status, fmt.Errorf("answer %d from the server", status)
	}
	return status, json.Unmarshal(body, v)
}
