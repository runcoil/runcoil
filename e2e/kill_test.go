package e2e_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKillWorkerInsideStep(t *testing.T) {
	t.Parallel()

	s := newStack(t)
	workers := map[string]*process{
		"worker-1": s.startWorker("worker-1"),
		"worker-2": s.startWorker("worker-2"),
	}

	s.gate.hold("two")
	runID := s.invoke("three-steps")

	first := s.waitExecutions(runID, "two", 1, 10*time.Second)[0]
	workers[first].kill()

	executions := s.waitExecutions(runID, "two", 2, workerTTL+10*time.Second)
	require.NotEqual(t, first, executions[1], "the dead worker's run went to the other worker")
	require.Equal(t, 1, s.lostCount(runID))

	s.gate.release("two")
	s.requireSucceeded(runID, 10*time.Second, "one", "two", "three")

	require.Len(t, s.gate.workersOf(runID, "one"), 1, "executions of the step stored before the kill")
	require.Len(t, s.gate.workersOf(runID, "two"), 2, "executions of the step the kill interrupted")
	require.Len(t, s.gate.workersOf(runID, "three"), 1, "executions of the step after the kill")
}
