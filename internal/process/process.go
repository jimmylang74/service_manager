package process

import (
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"sync"
	"time"

	"service-manager/internal/config"
	"service-manager/internal/logger"
)

// Status represents the state of a managed process.
type Status string

const (
	StatusStopped  Status = "stopped"
	StatusRunning  Status = "running"
	StatusStarting Status = "starting"
	StatusError    Status = "error"
)

// run represents a single launch of the managed process. Each start creates a
// new run with its own stop channel and completion signal, so a stopped run
// can never be confused with a later one.
type run struct {
	cmd      *exec.Cmd
	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

func newRun(cmd *exec.Cmd) *run {
	return &run{
		cmd:  cmd,
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
}

// requestStop asks the supervisor of this run to stop. Safe to call twice.
func (r *run) requestStop() {
	r.stopOnce.Do(func() { close(r.stop) })
}

// ManagedProcess wraps an os/exec.Cmd with restart logic and log capture.
type ManagedProcess struct {
	mu      sync.Mutex
	cfg     config.ServiceConfig
	run     *run
	status  Status
	writer  *logger.ServiceWriter
	retries int
	started time.Time
}

// New creates a new ManagedProcess.
func New(cfg config.ServiceConfig, logDir string) (*ManagedProcess, error) {
	w, err := logger.NewServiceWriter(logDir, cfg.Name)
	if err != nil {
		return nil, fmt.Errorf("create log writer for %s: %w", cfg.Name, err)
	}
	return &ManagedProcess{
		cfg:    cfg,
		status: StatusStopped,
		writer: w,
	}, nil
}

// Start launches the process and begins the supervisor loop.
func (mp *ManagedProcess) Start() error {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	if mp.status == StatusRunning {
		return fmt.Errorf("service %s already running", mp.cfg.Name)
	}
	return mp.startLocked()
}

func (mp *ManagedProcess) startLocked() error {
	mp.status = StatusStarting
	newCmd := func() (*exec.Cmd, error) {
		cmd := exec.Command(mp.cfg.Executable, mp.cfg.Arguments...)
		cmd.Dir = mp.cfg.WorkingDirectory
		cmd.Stdout = mp.writer
		cmd.Stderr = mp.writer
		return cmd, nil
	}
	logf := func(format string, args ...interface{}) {
		fmt.Fprintf(mp.writer, "[manager] "+format+"\n", args...)
	}
	cmd, err := startWithJob(newCmd, logf)
	if err != nil {
		mp.status = StatusError
		return fmt.Errorf("start %s: %w", mp.cfg.Name, err)
	}
	r := newRun(cmd)
	mp.run = r
	mp.status = StatusRunning
	mp.started = time.Now()
	mp.retries = 0
	go mp.supervise(r)
	return nil
}

// Stop terminates the process.
func (mp *ManagedProcess) Stop() error {
	fmt.Fprintf(mp.writer, "[manager] Stop() called for %s\n", mp.cfg.Name)
	
	// Temporarily disable restart policy to prevent supervise() from restarting
	// the process while we're stopping it.
	mp.mu.Lock()
	oldPolicy := mp.cfg.Restart.Policy
	mp.cfg.Restart.Policy = "no"
	fmt.Fprintf(mp.writer, "[manager] Stop(): disabled restart policy (was: %s)\n", oldPolicy)
	mp.mu.Unlock()

	defer func() {
		// Restore the original restart policy.
		mp.mu.Lock()
		mp.cfg.Restart.Policy = oldPolicy
		fmt.Fprintf(mp.writer, "[manager] Stop(): restored restart policy to %s\n", oldPolicy)
		mp.mu.Unlock()
	}()

	// A crashed process may be waiting to be restarted: keep stopping until no
	// run is left, so an always/on-failure policy cannot resurrect it.
	for {
		mp.mu.Lock()
		r := mp.run
		mp.mu.Unlock()
		if r == nil {
			fmt.Fprintf(mp.writer, "[manager] Stop(): no run to stop\n")
			return nil
		}
		fmt.Fprintf(mp.writer, "[manager] Stop(): requesting stop and killing process\n")
		r.requestStop()
		if r.cmd != nil && r.cmd.Process != nil {
			fmt.Fprintf(mp.writer, "[manager] Stop(): killing process %d\n", r.cmd.Process.Pid)
			// On Windows, use taskkill to kill the entire process tree
			// This is necessary for batch files and processes that spawn children
			if err := killProcessTree(r.cmd.Process.Pid); err != nil {
				fmt.Fprintf(mp.writer, "[manager] Stop(): taskkill failed, falling back to Kill(): %v\n", err)
				_ = r.cmd.Process.Kill()
			}
		}
		fmt.Fprintf(mp.writer, "[manager] Stop(): waiting for run to complete\n")
		<-r.done
		fmt.Fprintf(mp.writer, "[manager] Stop(): run completed\n")

		mp.mu.Lock()
		if mp.run == r {
			mp.run = nil
			mp.status = StatusStopped
			fmt.Fprintf(mp.writer, "[manager] Stop(): service stopped successfully\n")
			mp.mu.Unlock()
			return nil
		}
		fmt.Fprintf(mp.writer, "[manager] Stop(): run was replaced, looping\n")
		mp.mu.Unlock()
	}
}

// Restart stops then starts the process.
func (mp *ManagedProcess) Restart() error {
	if err := mp.Stop(); err != nil {
		return err
	}
	return mp.Start()
}

// UpdateConfig replaces the service configuration. It reports whether the
// launch parameters changed, in which case a running process must be restarted
// for the new configuration to take effect.
func (mp *ManagedProcess) UpdateConfig(cfg config.ServiceConfig) bool {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	changed := cfg.Executable != mp.cfg.Executable ||
		!slices.Equal(cfg.Arguments, mp.cfg.Arguments) ||
		cfg.WorkingDirectory != mp.cfg.WorkingDirectory ||
		!maps.Equal(cfg.Environment, mp.cfg.Environment)
	mp.cfg = cfg
	return changed
}

// Status returns current status.
func (mp *ManagedProcess) Status() Status {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	return mp.status
}

// Config returns the service config.
func (mp *ManagedProcess) Config() config.ServiceConfig {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	return mp.cfg
}

// StartTime returns when the process was last started.
func (mp *ManagedProcess) StartTime() time.Time {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	return mp.started
}

// Pid returns the process ID, or 0 if not running.
func (mp *ManagedProcess) Pid() int {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	if mp.run != nil && mp.run.cmd != nil && mp.run.cmd.Process != nil {
		return mp.run.cmd.Process.Pid
	}
	return 0
}

// supervise waits for one run of the process and restarts it according to the
// restart policy. Each new run is watched by its own supervise goroutine; this
// one returns as soon as it hands over to a fresh run.
func (mp *ManagedProcess) supervise(r *run) {
	defer close(r.done)

	err := r.cmd.Wait()

	mp.mu.Lock()
	if mp.run != r {
		// The run was stopped (or replaced) while we were waiting.
		mp.mu.Unlock()
		return
	}
	mp.status = StatusStopped
	policy := mp.cfg.Restart
	mp.mu.Unlock()

	if !shouldRestart(err, policy) {
		return
	}

	for {
		select {
		case <-r.stop:
			return
		default:
		}

		mp.mu.Lock()
		mp.retries++
		retries := mp.retries
		delay := time.Duration(policy.DelaySec) * time.Second
		mp.mu.Unlock()

		if policy.MaxRetries > 0 && retries > policy.MaxRetries {
			mp.mu.Lock()
			if mp.run == r {
				mp.status = StatusError
			}
			mp.mu.Unlock()
			return
		}

		select {
		case <-r.stop:
			return
		case <-time.After(delay):
		}

		mp.mu.Lock()
		if mp.run != r {
			mp.mu.Unlock()
			return
		}
		if err := mp.startLocked(); err != nil {
			mp.mu.Unlock()
			continue
		}
		mp.mu.Unlock()
		return
	}
}

func shouldRestart(err error, policy config.RestartPolicy) bool {
	if policy.Policy == "no" {
		return false
	}
	if err == nil && policy.Policy != "always" {
		return false
	}
	return true
}

// Close cleans up resources.
func (mp *ManagedProcess) Close() error {
	_ = mp.Stop()
	return mp.writer.Close()
}

func (mp *ManagedProcess) LogFilePath() string {
	return mp.writer.FilePath()
}

// LogTail returns the last n lines from the service log.
func (mp *ManagedProcess) LogTail(n int) ([]string, error) {
	// Read from the log file
	path := mp.writer.FilePath()
	return tailFile(path, n)
}

// LogStream returns an io.Reader that yields new log lines via a pipe.
func (mp *ManagedProcess) LogStream() (io.Reader, func()) {
	pr, pw := io.Pipe()
	go func() {
		buf := make([]byte, 4096)
		for {
			select {
			default:
				n, err := mp.writer.File().Read(buf)
				if n > 0 {
					pw.Write(buf[:n])
				}
				if err != nil {
					time.Sleep(500 * time.Millisecond)
				}
			}
		}
	}()
	return pr, func() { pr.Close() }
}
