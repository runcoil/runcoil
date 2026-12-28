package e2e_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type execution struct {
	Worker string `json:"worker"`
	RunID  string `json:"run_id"`
	StepID string `json:"step_id"`
}

// gate records every execution of a Step before the Step does anything, and holds the
// ones the test asks for.
type gate struct {
	url string

	mu         sync.Mutex
	executions []execution
	held       map[string]chan struct{} // by Step ID, closed by release
}

func newGate(t *testing.T) *gate {
	t.Helper()

	g := &gate{held: map[string]chan struct{}{}}
	server := httptest.NewServer(g)
	g.url = server.URL

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	return g
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var e execution
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	g.mu.Lock()
	g.executions = append(g.executions, e)
	held := g.held[e.StepID]
	g.mu.Unlock()

	if held == nil {
		return
	}

	select {
	case <-held:
	case <-r.Context().Done():
	}
}

// hold makes every later execution of the Step wait for release.
func (g *gate) hold(stepID string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.held[stepID] = make(chan struct{})
}

func (g *gate) release(stepID string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	close(g.held[stepID])
	delete(g.held, stepID)
}

// workersOf returns the worker of each execution of the Step, oldest first.
func (g *gate) workersOf(runID, stepID string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	var workers []string
	for _, e := range g.executions {
		if e.RunID == runID && e.StepID == stepID {
			workers = append(workers, e.Worker)
		}
	}

	return workers
}
