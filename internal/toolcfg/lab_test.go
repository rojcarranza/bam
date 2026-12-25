package toolcfg

import (
	"errors"
	"fmt"
	"math/bits"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// labServer answers the two GETs CheckLab makes for a lab project LAB.
// plans is the JSON of its plan list and agents that of the agent list; an
// empty one answers 404.
func labServer(plans, agents string) func(path string) ([]byte, int, error) {
	return func(path string) ([]byte, int, error) {
		body := ""
		switch {
		case strings.HasPrefix(path, "/rest/api/latest/project/LAB?"):
			body = plans
		case path == "/rest/api/latest/agent":
			body = agents
		}
		if body == "" {
			return []byte(`{"message":"not found"}`), http.StatusNotFound, nil
		}
		return []byte(body), http.StatusOK, nil
	}
}

func planList(keys ...string) string {
	plans := make([]string, 0, len(keys))
	for _, k := range keys {
		plans = append(plans, fmt.Sprintf(`{"key":"LAB-%s","enabled":true}`, k))
	}
	return fmt.Sprintf(`{"key":"LAB","plans":{"size":%d,"plan":[%s]}}`, len(keys), strings.Join(plans, ","))
}

const onlineAgent = `[{"id":1,"name":"linux-1","active":true,"enabled":true,"busy":false}]`

// Intent (issue #67): TestLab and record -lab stop before triggering anything
// when the lab is missing or no agent is online. Every subset of the lab's
// plans is tried against every online/enabled state of up to two agents.
func TestCheckLabPassesOnlyWithEveryPlanAndAnOnlineAgent(t *testing.T) {
	want := []string{"TREE", "OK", "LEAF", "FLAKY", "SLOW", "ORPHAN", "VARS", "FAIL"}
	type agent struct{ online, enabled bool }
	states := []agent{{false, false}, {false, true}, {true, false}, {true, true}}
	fleets := [][]agent{{}}
	for _, a := range states {
		fleets = append(fleets, []agent{a})
		for _, b := range states {
			fleets = append(fleets, []agent{a, b})
		}
	}
	cases := 0
	for set := range 1 << len(want) {
		var have, missing []string
		for i, k := range want {
			if set&(1<<i) != 0 {
				have = append(have, k)
			} else {
				missing = append(missing, k)
			}
		}
		for _, fleet := range fleets {
			cases++
			ready := false
			var rows []string
			for i, a := range fleet {
				ready = ready || a.online && a.enabled
				rows = append(rows, fmt.Sprintf(`{"id":%d,"name":"linux-%d","active":%t,"enabled":%t}`, i, i, a.online, a.enabled))
			}
			err := CheckLab(labServer(planList(have...), "["+strings.Join(rows, ",")+"]"), "LAB")
			name := fmt.Sprintf("plans %v, agents %v", have, fleet)
			if bits.OnesCount(uint(set)) == len(want) && ready {
				require.NoError(t, err, name)
				continue
			}
			require.Error(t, err, name)
			for _, k := range missing {
				require.Contains(t, err.Error(), "LAB-"+k, name)
			}
			if len(missing) == 0 {
				require.Contains(t, err.Error(), "no build agent", name)
			}
		}
	}
	require.Equal(t, 256*21, cases)
}

func TestCheckLabSaysWhatIsWrong(t *testing.T) {
	all := planList("TREE", "OK", "LEAF", "FLAKY", "SLOW", "ORPHAN", "VARS", "FAIL")
	for name, tc := range map[string]struct {
		get  func(string) ([]byte, int, error)
		want string
	}{
		"no such project":    {labServer("", onlineAgent), "no project LAB"},
		"a disabled plan":    {labServer(strings.Replace(all, `"LAB-SLOW","enabled":true`, `"LAB-SLOW","enabled":false`, 1), onlineAgent), "LAB-SLOW"},
		"unreadable agents":  {labServer(all, ""), "agent list"},
		"not JSON":           {labServer("<html>", onlineAgent), "project LAB"},
		"server unreachable": {func(string) ([]byte, int, error) { return nil, 0, errors.New("connection refused") }, "connection refused"},
	} {
		t.Run(name, func(t *testing.T) {
			err := CheckLab(tc.get, "LAB")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
