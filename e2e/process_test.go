package e2e_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const stopTimeout = 20 * time.Second

type process struct {
	t       *testing.T
	name    string
	cmd     *exec.Cmd
	logPath string
	exited  chan struct{}
	err     error // set before exited is closed
	ended   bool  // the test ended the process, so its exit is expected
}

func startProcess(t *testing.T, name, binary string, env ...string) *process {
	t.Helper()

	dir := t.TempDir()
	p := &process{
		t:       t,
		name:    name,
		cmd:     exec.Command(binary),
		logPath: filepath.Join(dir, name+".log"),
		exited:  make(chan struct{}),
	}

	logFile, err := os.Create(p.logPath)
	require.NoError(t, err)
	defer func() { _ = logFile.Close() }()

	p.cmd.Dir = dir
	p.cmd.Env = append(os.Environ(), env...)
	p.cmd.Stdout = logFile
	p.cmd.Stderr = logFile
	require.NoError(t, p.cmd.Start(), "start %s", name)

	go func() {
		p.err = p.cmd.Wait()
		close(p.exited)
	}()

	t.Cleanup(p.finish)

	return p
}

// kill ends the process with SIGKILL and waits until it is gone.
func (p *process) kill() {
	p.t.Helper()

	p.requireRunning()
	p.ended = true
	require.NoError(p.t, p.cmd.Process.Kill(), "kill %s", p.name)
	<-p.exited
}

// stop asks the process to end with SIGTERM and requires a clean exit.
func (p *process) stop() {
	p.t.Helper()

	p.requireRunning()
	p.ended = true
	require.NoError(p.t, p.cmd.Process.Signal(syscall.SIGTERM), "stop %s", p.name)

	select {
	case <-p.exited:
		require.NoError(p.t, p.err, "%s exit", p.name)
	case <-time.After(stopTimeout):
		_ = p.cmd.Process.Kill()
		<-p.exited
		require.Fail(p.t, p.name+" did not stop", "after %s", stopTimeout)
	}
}

func (p *process) requireRunning() {
	p.t.Helper()

	select {
	case <-p.exited:
		require.Fail(p.t, p.name+" is not running", "%v", p.err)
	default:
	}
}

func (p *process) finish() {
	defer func() {
		log := p.log()
		assert.NotContains(p.t, log, "WARNING: DATA RACE", "%s has a data race", p.name)

		if p.t.Failed() {
			p.t.Logf("log of %s:\n%s", p.name, log)
		}
	}()

	switch {
	case p.ended:
	case p.t.Failed():
		// The gate may still hold a Step, so a clean stop could fail and hide the cause.
		_ = p.cmd.Process.Kill()
		<-p.exited
	default:
		p.stop()
	}
}

func (p *process) log() string {
	b, err := os.ReadFile(p.logPath)
	if err != nil {
		return err.Error()
	}

	return strings.TrimSpace(string(b))
}
