package foreach

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nnutter/timber/internal/timber"
)

// Command builds a Rex client command in Timber's environment.
type Command func(context.Context, string, ...string) *exec.Cmd

type job struct {
	repo   string
	block  string
	socket string
	err    error
	done   bool
}

type rexRun struct {
	command Command
	session string
	jobs    []job
}

type rexWindow struct {
	Blocks []string `json:"block_ids"`
}

type rexSession struct {
	ID      string      `json:"session_id"`
	Windows []rexWindow `json:"initial_windows"`
}

func startRex(ctx context.Context, command Command, name string, members []timber.WorktreeRef, arguments []string) (rexRun, error) {
	executable, err := os.Executable()
	if err != nil {
		return rexRun{}, fmt.Errorf("find Timber executable: %w", err)
	}
	run := rexRun{command: command}
	for _, member := range members {
		if ctx.Err() != nil {
			break
		}
		item := job{repo: member.Repo, socket: filepath.Join(os.TempDir(), "timber-"+rand.Text(), "s")}
		// Let a launch already sent to Rex return its block ID so an OS signal
		// can reach a worker started just before the interruption.
		launchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		item.block, item.err = run.launch(launchCtx, name, member, executable, item.socket, arguments)
		cancel()
		item.done = item.err != nil
		run.jobs = append(run.jobs, item)
	}
	return run, nil
}

func (r rexRun) call(ctx context.Context, result any, operation string, args ...string) error {
	command := r.command(ctx, "rex", append([]string{operation}, args...)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	raw, err := command.Output()
	if err != nil {
		return fmt.Errorf("rex %s: %w %s", operation, err, strings.TrimSpace(stderr.String()))
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return fmt.Errorf("decode rex %s response: %w", operation, err)
	}
	return nil
}

func (r rexRun) forwardInterrupt(ctx context.Context, jobs []job, sig syscall.Signal) error {
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return errors.Join(context.Cause(ctx), r.signal(signalCtx, jobs, sig))
}

func (r rexRun) jobError(ctx context.Context, block string) string {
	var status struct {
		Records []struct {
			ID      string `json:"id"`
			State   string `json:"state"`
			Message string `json:"msg"`
		} `json:"records"`
	}
	if err := r.call(ctx, &status, "block", "call", "-s", r.session, "-b", block, "program_status", "--autostart=false"); err != nil {
		return ""
	}
	for _, record := range status.Records {
		if record.ID != "timber" {
			continue
		}
		if record.State == "error" {
			return record.Message
		}
	}
	return ""
}

func (r *rexRun) launch(ctx context.Context, name string, member timber.WorktreeRef, executable, socket string, arguments []string) (string, error) {
	opts := []string{"window", "new", "-s", r.session, "--focus=false"}
	first := r.session == ""
	if first {
		opts = []string{"new", "--window", member.Repo}
	}
	opts = append(opts, "--cwd", member.Path, "--keep-open", "--shell=none", "--json")
	label := member.Repo
	if first {
		label = "timber foreach " + name
	} else if strings.HasPrefix(label, "-") {
		label = "@" + label
	}
	opts = append(opts, label, "--", executable, WorkerCommand, member.Path, socket, "--")
	opts = append(opts, arguments...)
	if first {
		var session rexSession
		if err := r.call(ctx, &session, opts[0], opts[1:]...); err != nil {
			return "", err
		}
		r.session = session.ID
		if r.session == "" {
			return "", errors.New("missing session ID in Rex response")
		}
		if len(session.Windows) != 1 {
			return "", errors.New("missing initial window in Rex response")
		}
		return session.Windows[0].block()
	}
	var window rexWindow
	if err := r.call(ctx, &window, opts[0], opts[1:]...); err != nil {
		return "", err
	}
	return window.block()
}

func (r rexRun) refresh(ctx context.Context, jobs []job) []job {
	return updateJobs(jobs, func(item *job) {
		var status struct {
			LastExit *struct {
				Code  int    `json:"exit_code"`
				Error string `json:"error"`
			} `json:"last_exit"`
		}
		err := r.call(ctx, &status, "block", "call", "-s", r.session, "-b", item.block, "process", "--autostart=false")
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			item.done, item.err = true, err
		} else if status.LastExit != nil {
			item.done = true
			if status.LastExit.Code != 0 {
				detail := r.jobError(ctx, item.block)
				item.err = errors.New(cmp.Or(detail, status.LastExit.Error, fmt.Sprintf("exit status %d", status.LastExit.Code)))
			}
		}
	})
}

func (r rexRun) signal(ctx context.Context, jobs []job, sig syscall.Signal) error {
	results := updateJobs(jobs, func(item *job) {
		// The terminal can be returned before its worker binds the socket.
		retry := time.NewTicker(25 * time.Millisecond)
		defer retry.Stop()
		wait := time.NewTimer(750 * time.Millisecond)
		defer wait.Stop()
		for {
			err := sendSignal(ctx, item.socket, sig)
			if err == nil {
				return
			}
			select {
			case <-retry.C:
				continue
			case <-wait.C:
				item.err = err
			case <-ctx.Done():
				item.err = context.Cause(ctx)
			}
			return
		}
	})
	var failures []error
	for _, item := range results {
		if item.done {
			continue
		}
		if item.err != nil {
			failures = append(failures, fmt.Errorf("signal %s: %w", item.repo, item.err))
		}
	}
	return errors.Join(failures...)
}

func (w rexWindow) block() (string, error) {
	if len(w.Blocks) == 1 {
		if id := w.Blocks[0]; id != "" {
			return id, nil
		}
	}
	return "", errors.New("missing terminal block ID in Rex response")
}

func updateJobs(jobs []job, update func(*job)) []job {
	updated := append([]job(nil), jobs...)
	var workers sync.WaitGroup
	for i := range updated {
		if !updated[i].done {
			workers.Go(func() { update(&updated[i]) })
		}
	}
	workers.Wait()
	return updated
}
