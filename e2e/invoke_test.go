package e2e_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/sdks/go/pkg/runcoil"
)

func TestInvoke(t *testing.T) {
	t.Parallel()

	s := newStack(t)
	s.startWorker("worker-1")

	runID := s.invoke("three-steps", runcoil.IdempotencyKey("order-1"))
	s.requireSucceeded(runID, 10*time.Second, "one", "two", "three")

	for _, id := range []string{"one", "two", "three"} {
		require.Len(t, s.gate.workersOf(runID, id), 1, "executions of step %s", id)
	}

	require.Equal(t, runID, s.invoke("three-steps", runcoil.IdempotencyKey("order-1")))
	require.Equal(t, 1, queryOne[int](s, `SELECT count(*) FROM runs`))
}
