package e2e_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

var (
	serverBinary string
	workerBinary string
)

func TestMain(m *testing.M) {
	code, err := runTests(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	os.Exit(code)
}

func runTests(m *testing.M) (int, error) {
	dir, err := os.MkdirTemp("", "runcoil-e2e-")
	if err != nil {
		return 0, fmt.Errorf("make binaries directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	serverBinary = filepath.Join(dir, "runcoil")
	if err := build("..", serverBinary, "./cmd/runcoil"); err != nil {
		return 0, err
	}

	workerBinary = filepath.Join(dir, "worker")
	if err := build(".", workerBinary, "./cmd/worker"); err != nil {
		return 0, err
	}

	return m.Run(), nil
}

func build(dir, output, pkg string) error {
	cmd := exec.Command("go", "build", "-race", "-o", output, pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build %s: %w\n%s", pkg, err, out)
	}

	return nil
}
