package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/sdks/go/pkg/runcoil"
	"github.com/runcoil/runcoil/sdks/go/pkg/step"
)

const drainTimeout = 5 * time.Second

type tasks struct {
	name    string
	gateURL string
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))

	client, err := runcoil.NewClient(runcoil.Logger(logger))
	if err != nil {
		return fmt.Errorf("new client: %w", err)
	}

	worker, err := runcoil.NewWorker(client, "e2e", runcoil.Slots(5))
	if err != nil {
		return fmt.Errorf("new worker: %w", err)
	}

	t := &tasks{name: os.Getenv("E2E_WORKER"), gateURL: os.Getenv("E2E_GATE_URL")}
	if err := worker.NewTask("three-steps", runcoil.HandlerFunc(t.threeSteps)); err != nil {
		return fmt.Errorf("new task: %w", err)
	}

	if err := worker.Start(ctx); err != nil {
		return fmt.Errorf("start worker: %w", err)
	}

	<-ctx.Done()

	drainCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()

	if err := worker.Shutdown(drainCtx); err != nil {
		return fmt.Errorf("shutdown worker: %w", err)
	}

	return nil
}

func (t *tasks) threeSteps(ctx context.Context, _ struct{}) ([]string, error) {
	var tokens []string
	for _, id := range []string{"one", "two", "three"} {
		token, err := step.Do(ctx, id, func(ctx context.Context) (string, error) {
			return t.pass(ctx, id)
		})
		if err != nil {
			return nil, fmt.Errorf("step %s: %w", id, err)
		}

		tokens = append(tokens, token)
	}

	return tokens, nil
}

// pass reports the execution of a Step to the gate, waits until the test lets it go on,
// and returns a token that no other execution has.
func (t *tasks) pass(ctx context.Context, stepID string) (string, error) {
	info, _ := runcoil.RunInfoFromContext(ctx)

	body, err := json.Marshal(map[string]string{"worker": t.name, "run_id": info.RunID, "step_id": stepID})
	if err != nil {
		return "", fmt.Errorf("encode execution: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.gateURL, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("new gate request: %w", err)
	}

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("call gate: %w", err)
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("gate answered %s", res.Status)
	}

	return uuid.NewV7().String(), nil
}
