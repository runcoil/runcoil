package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/sdks/go/pkg/runcoil"
)

const (
	app = "e2e"

	heartbeatInterval = time.Second
	// workerTTL stays above the SDK's longest wait between two reconnects, 5s.
	workerTTL = 8 * time.Second

	startTimeout      = 30 * time.Second
	pollInterval      = 50 * time.Millisecond
	invariantInterval = 200 * time.Millisecond
)

// stack is one server on a database of its own, with the gate its workers report to.
type stack struct {
	t      *testing.T
	db     *pgxpool.Pool
	gate   *gate
	client *runcoil.Client
	server *process

	serverEnv []string
	apiURL    string
	workerURL string
	apiKey    string
}

func newStack(t *testing.T) *stack {
	t.Helper()

	s := &stack{t: t, db: newDatabase(t), gate: newGate(t)}

	conn := s.db.Config().ConnConfig
	apiPort, dispatcherPort := freePort(t), freePort(t)
	s.apiURL = "http://localhost:" + apiPort
	s.workerURL = "http://localhost:" + dispatcherPort
	s.serverEnv = []string{
		"AUTO_MIGRATE=true",
		"LOG_LEVEL=debug",
		"POSTGRES_HOST=" + conn.Host,
		"POSTGRES_PORT=" + strconv.Itoa(int(conn.Port)),
		"POSTGRES_USER=" + conn.User,
		"POSTGRES_PASSWORD=" + conn.Password,
		"POSTGRES_DB=" + conn.Database,
		"API_PORT=" + apiPort,
		"DISPATCHER_PORT=" + dispatcherPort,
		"DISPATCHER_HEARTBEAT_INTERVAL=" + heartbeatInterval.String(),
		"DISPATCHER_WORKER_TTL=" + workerTTL.String(),
		"SCHEDULER_DEAD_WORKER_CHECK_INTERVAL=500ms",
		"BOOTSTRAP_ADMIN_USERNAME=admin",
		"BOOTSTRAP_ADMIN_PASSWORD=admin",
	}

	s.startServer()
	s.apiKey = s.createAPIKey()

	client, err := runcoil.NewClient(runcoil.URL(s.workerURL), runcoil.APIKey(s.apiKey))
	require.NoError(t, err)
	s.client = client

	s.watchInvariant()

	return s
}

func (s *stack) startServer() {
	s.t.Helper()

	s.server = startProcess(s.t, "server", serverBinary, s.serverEnv...)
	s.eventually(startTimeout, "the server is ready", func() bool {
		s.server.requireRunning()

		res, err := http.Get(s.apiURL + "/readyz")
		if err != nil {
			return false
		}
		_ = res.Body.Close()

		return res.StatusCode == http.StatusOK
	})
}

// startWorker starts a worker process and waits until the server holds its stream.
func (s *stack) startWorker(name string) *process {
	s.t.Helper()

	attached := s.attachedWorkers()
	w := startProcess(s.t, name, workerBinary,
		"RUNCOIL_URL="+s.workerURL,
		"RUNCOIL_API_KEY="+s.apiKey,
		"E2E_GATE_URL="+s.gate.url,
		"E2E_WORKER="+name,
	)
	s.eventually(startTimeout, name+" is attached", func() bool {
		w.requireRunning()
		return s.attachedWorkers() > attached
	})

	return w
}

func (s *stack) attachedWorkers() int {
	s.t.Helper()

	return queryOne[int](s, `SELECT count(*) FROM workers WHERE ended_at IS NULL AND stream_id IS NOT NULL`)
}

// createAPIKey signs in as the first admin and makes a key for the project default.
func (s *stack) createAPIKey() string {
	s.t.Helper()

	jar, err := cookiejar.New(nil)
	require.NoError(s.t, err)
	browser := &http.Client{Jar: jar, Timeout: startTimeout}

	s.post(browser, "/auth/login", map[string]string{"login": "admin", "password": "admin"}, nil)

	projectID := queryOne[uuid.UUID](s, `SELECT id FROM projects WHERE name = 'default'`)

	var created struct {
		Key string `json:"key"`
	}
	s.post(browser, "/projects/"+projectID.String()+"/api-keys", map[string]string{"name": "e2e"}, &created)
	require.NotEmpty(s.t, created.Key)

	return created.Key
}

func (s *stack) post(client *http.Client, path string, in, out any) {
	s.t.Helper()

	body, err := json.Marshal(in)
	require.NoError(s.t, err)

	res, err := client.Post(s.apiURL+"/api/v1"+path, "application/json", bytes.NewReader(body))
	require.NoError(s.t, err)
	defer func() { _ = res.Body.Close() }()

	answer, err := io.ReadAll(res.Body)
	require.NoError(s.t, err)
	require.Less(s.t, res.StatusCode, 300, "POST %s: %s", path, answer)

	if out != nil {
		require.NoError(s.t, json.Unmarshal(answer, out))
	}
}

func (s *stack) invoke(task string, opts ...runcoil.InvokeOption) string {
	s.t.Helper()

	runID, err := s.client.Invoke(s.t.Context(), app, task, nil, opts...)
	require.NoError(s.t, err)

	return runID
}

// waitExecutions waits until the Step has been executed n times, and returns the worker
// of each execution.
func (s *stack) waitExecutions(runID, stepID string, n int, timeout time.Duration) []string {
	s.t.Helper()

	s.eventually(timeout, fmt.Sprintf("step %s has %d executions", stepID, n), func() bool {
		return len(s.gate.workersOf(runID, stepID)) >= n
	})

	return s.gate.workersOf(runID, stepID)
}

func (s *stack) lostCount(runID string) int {
	s.t.Helper()

	return queryOne[int](s, `SELECT lost_count FROM run_leases WHERE run_id = $1`, runID)
}

// requireSucceeded waits until the Run ends and requires that it succeeded with exactly
// the outputs its Steps have stored, and that no table still holds it as unfinished work.
func (s *stack) requireSucceeded(runID string, timeout time.Duration, stepIDs ...string) {
	s.t.Helper()

	s.eventually(timeout, "the run ends", func() bool {
		return queryOne[bool](s, `SELECT ended_at IS NOT NULL FROM runs WHERE id = $1`, runID)
	})

	status := queryOne[string](s, `SELECT status || COALESCE(': ' || error_message, '') FROM runs WHERE id = $1`, runID)
	require.Equal(s.t, "succeeded", status)

	var got []string
	output := queryOne[[]byte](s, `SELECT output FROM runs WHERE id = $1`, runID)
	require.NoError(s.t, json.Unmarshal(output, &got))

	want := make([]string, 0, len(stepIDs))
	for _, id := range stepIDs {
		var token string
		stored := queryOne[[]byte](s, `SELECT output FROM steps WHERE run_id = $1 AND step_id = $2`, runID, id)
		require.NoError(s.t, json.Unmarshal(stored, &token))
		want = append(want, token)
	}

	require.Equal(s.t, want, got, "the run's output is not made of its stored steps")
	require.Empty(s.t, s.misplacedRuns())
}

func (s *stack) eventually(timeout time.Duration, what string, done func() bool) {
	s.t.Helper()

	deadline := time.Now().Add(timeout)
	for !done() {
		require.True(s.t, time.Now().Before(deadline), "waited %s until %s", timeout, what)
		time.Sleep(pollInterval)
	}
}

// watchInvariant checks where the Runs are for as long as the test runs. Each move of a
// Run is one transaction, so the check holds at any moment.
func (s *stack) watchInvariant() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)

		ticker := time.NewTicker(invariantInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}

			misplaced, err := s.queryMisplacedRuns(ctx)
			if errors.Is(err, context.Canceled) {
				return
			}

			if !assert.NoError(s.t, err) || !assert.Empty(s.t, misplaced, "runs in the wrong place") {
				return
			}
		}
	}()

	s.t.Cleanup(func() {
		cancel()
		<-done
	})
}

func (s *stack) misplacedRuns() []string {
	s.t.Helper()

	misplaced, err := s.queryMisplacedRuns(context.Background())
	require.NoError(s.t, err)

	return misplaced
}

// queryMisplacedRuns lists the Runs that break the rule of the engine: an unfinished Run
// is in exactly one of the four tables, an ended Run is in none.
func (s *stack) queryMisplacedRuns(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `
		WITH places AS (
		    SELECT run_id, count(*) AS n
		    FROM (SELECT run_id FROM run_queue
		          UNION ALL SELECT run_id FROM run_delayed
		          UNION ALL SELECT run_id FROM run_leases
		          UNION ALL SELECT run_id FROM run_waits) hot
		    GROUP BY run_id
		)
		SELECT format('%s is %s and in %s tables', r.id, r.status, COALESCE(p.n, 0))
		FROM runs r
		LEFT JOIN places p ON p.run_id = r.id
		WHERE (r.ended_at IS NULL AND COALESCE(p.n, 0) <> 1)
		   OR (r.ended_at IS NOT NULL AND p.n IS NOT NULL)
		   OR (r.ended_at IS NULL) <> (r.status IN ('queued', 'running'))
		UNION ALL
		SELECT format('%s does not exist and is in %s tables', p.run_id, p.n)
		FROM places p
		WHERE NOT EXISTS (SELECT 1 FROM runs r WHERE r.id = p.run_id)`)
	if err != nil {
		return nil, fmt.Errorf("query misplaced runs: %w", err)
	}

	misplaced, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("collect misplaced runs: %w", err)
	}

	return misplaced, nil
}

func queryOne[T any](s *stack, sql string, args ...any) T {
	s.t.Helper()

	rows, err := s.db.Query(context.Background(), sql, args...)
	require.NoError(s.t, err)

	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[T])
	require.NoError(s.t, err)

	return v
}

// newDatabase makes a database from DATABASE_URL. It is dropped when the test ends, and
// kept when the test failed.
func newDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()

	url := os.Getenv("DATABASE_URL")
	require.NotEmpty(t, url, "DATABASE_URL is not set; the end-to-end tests need a PostgreSQL to create their databases in")

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	require.NoError(t, err)

	name := "runcoil_e2e_" + strings.ReplaceAll(uuid.NewV7().String(), "-", "")
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)

	t.Cleanup(func() {
		defer func() { _ = admin.Close(ctx) }()

		if t.Failed() {
			t.Logf("database kept: %s", name)
			return
		}

		_, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		assert.NoError(t, err)
	})

	cfg, err := pgxpool.ParseConfig(url)
	require.NoError(t, err)
	cfg.ConnConfig.Database = name
	cfg.MaxConns = 4

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return pool
}

func freePort(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)

	return port
}
