package swarm

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// The Engine logs every GET /swarm it answers with 503 at level=error. A node
// that /info already names as a worker, or as outside any swarm, must not be
// sent that request: one false daemon error per collection on every worker.
func TestFetchSwarm_SkipsSwarmCallWhenInfoSaysNotManager(t *testing.T) {
	cases := []struct {
		name  string
		info  map[string]any
		state clusterState
	}{
		{"worker", map[string]any{"LocalNodeState": "active", "ControlAvailable": false}, stateWorker},
		{"not in swarm", map[string]any{"LocalNodeState": "inactive", "ControlAvailable": false}, stateNotInSwarm},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var swarmCalls atomic.Int32
			inner := engine(t, map[string]any{
				"/swarm": errBody{http.StatusServiceUnavailable, "This node is not a swarm manager."},
				"/info":  map[string]any{"Swarm": c.info},
			})
			p := newTestProbe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/swarm") {
					swarmCalls.Add(1)
				}
				inner.ServeHTTP(w, r)
			}))
			_, state, err := p.fetchSwarm()
			if err != nil {
				t.Fatalf("fetchSwarm: %v", err)
			}
			if state != c.state {
				t.Errorf("state = %v, want %v", state, c.state)
			}
			if n := swarmCalls.Load(); n != 0 {
				t.Errorf("GET /swarm sent %d times; /info already said this node is not a manager", n)
			}
		})
	}
}

func TestFetchSwarm_ManagerStillReadsSwarm(t *testing.T) {
	p := newTestProbe(t, engine(t, map[string]any{
		"/swarm": map[string]any{"ID": "c1", "Spec": map[string]any{"Name": "prod"}},
		"/info":  map[string]any{"Swarm": map[string]any{"LocalNodeState": "active", "ControlAvailable": true}},
	}))
	info, state, err := p.fetchSwarm()
	if err != nil || state != stateManager || info.ID != "c1" {
		t.Fatalf("got %v %v %q, want manager with cluster c1", err, state, info.ID)
	}
}

// A locked or pending node is not settled: GET /swarm is still asked, as
// before /info was read first.
func TestNodeRole_UnsettledStatesFallBackToSwarm(t *testing.T) {
	for _, st := range []string{"locked", "pending", "error"} {
		p := newTestProbe(t, engine(t, map[string]any{
			"/info": map[string]any{"Swarm": map[string]any{"LocalNodeState": st, "ControlAvailable": true}},
		}))
		if _, ok := p.nodeRole(); ok {
			t.Errorf("state %s: nodeRole settled it; it must fall back to GET /swarm", st)
		}
	}
}
