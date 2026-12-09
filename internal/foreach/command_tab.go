package foreach

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type tabCommand struct {
	Directory   string
	Signal      string
	Result      string
	Arguments   []string
	StatusID    string
	CheckPrompt bool
}

const shellInputMarker = ".shell-input"

type commandTab struct {
	directory  string
	input      *os.File
	output     io.Writer
	diagnostic io.Writer
	baseline   *term.State
	shell      *os.Process
	prompt     *shellPrompt
	agent      bool
	statusPath string
	mu         sync.Mutex
	workers    sync.WaitGroup
}

func (t *commandTab) accept(ctx context.Context, connection *net.UnixConn) {
	defer func() { _ = connection.Close() }()
	stopClose := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopClose()
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
	var command tabCommand
	if err := json.UnmarshalDecode(jsontext.NewDecoder(connection), &command); err != nil {
		return
	}
	reply := jsontext.NewEncoder(connection)
	if command.Directory != t.directory {
		_ = json.MarshalEncode(reply, "the command tab belongs to a different worktree")
		return
	}
	if !t.mu.TryLock() {
		_ = json.MarshalEncode(reply, "the tab is still running a batch command")
		return
	}
	defer t.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if command.CheckPrompt {
		t.checkPrompt(reply)
		return
	}
	restore, err := t.prepare()
	if err != nil {
		_ = json.MarshalEncode(reply, err.Error())
		return
	}
	if err := json.MarshalEncode(reply, ""); err != nil {
		_ = restore()
		return
	}
	t.runPrepared(ctx, command, restore)
}

func (t *commandTab) checkPrompt(reply *jsontext.Encoder) {
	if !t.inlinePrompt() {
		_ = json.MarshalEncode(reply, "the shell is busy or has an unfinished command line")
		return
	}
	_ = json.MarshalEncode(reply, "")
}

func (t *commandTab) close(listener *net.UnixListener) {
	_ = listener.Close()
	t.workers.Wait()
	if t.prompt != nil {
		t.prompt.close()
	}
}

func (t *commandTab) configureHerdr(key, directory string) error {
	if key == "" {
		return nil
	}
	t.statusPath = filepath.Join(directory, "status")
	if !strings.HasPrefix(key, desktopTerminalPrefix) {
		return nil
	}
	role := commandPaneLabel
	if t.agent {
		role = agentPaneLabel
	}
	if err := os.WriteFile(filepath.Join(directory, desktopRoleFile), []byte(role), 0o600); err != nil {
		return fmt.Errorf("record Herdr Desktop terminal role: %w", err)
	}
	return nil
}

func (t *commandTab) execute(ctx context.Context, command tabCommand) error {
	if len(command.Arguments) == 0 {
		return errors.New("missing command arguments")
	}
	child := t.foreground(command.Arguments)
	return runWorkerCommand(ctx, child, command.Signal, func() { t.report(command.StatusID, "working", "") })
}

func (t *commandTab) finish(command tabCommand, err error) {
	if recordErr := recordResult(command.Result, err); recordErr != nil && !errors.Is(recordErr, os.ErrNotExist) {
		_, _ = fmt.Fprintf(t.diagnostic, "record foreach command result: %v\n", recordErr)
	}
	if err != nil {
		t.report(command.StatusID, "error", err.Error())
	} else {
		t.report(command.StatusID, "done", "")
	}
}

func (t *commandTab) foreground(arguments []string) *exec.Cmd {
	child := terminalCommand(t.directory, arguments, t.input, t.output, t.diagnostic)
	child.SysProcAttr = new(syscall.SysProcAttr{Foreground: true, Ctty: int(t.input.Fd())})
	return child
}

func (t *commandTab) inlinePrompt() bool {
	if t.prompt == nil {
		return false
	}
	group, err := unix.IoctlGetInt(int(t.input.Fd()), unix.TIOCGPGRP)
	if err != nil {
		return false
	}
	if group != t.shell.Pid {
		return false
	}
	return t.prompt.query("q", time.Second)
}

func (t *commandTab) prepare() (func() error, error) {
	if t.agent {
		return func() error { return term.Restore(int(t.input.Fd()), t.baseline) }, nil
	}
	if t.shell == nil {
		return nil, errors.New("the interactive shell could not start")
	}
	return t.suspendShell()
}

func (t *commandTab) report(id, state, message string) {
	if t.statusPath == "" {
		reportStatus(t.output, id, state, message)
		return
	}
	if err := writeHerdrStatus(t.statusPath, id, state, message); err != nil {
		_, _ = fmt.Fprintf(t.diagnostic, "record foreach pane status: %v\n", err)
	}
}

func (t *commandTab) runPrepared(ctx context.Context, command tabCommand, restore func() error) {
	jobErr := t.execute(ctx, command)
	if ctx.Err() != nil {
		hangupProcessGroup(t.shell)
		return
	}
	if jobErr != nil {
		_, _ = fmt.Fprintln(t.diagnostic, jobErr)
	}
	if t.prompt != nil {
		_, _ = fmt.Fprint(t.output, "\r\n")
	}
	restoreErr := restore()
	if t.prompt != nil {
		_ = t.prompt.query("r", 2*time.Second)
	}
	t.finish(command, errors.Join(jobErr, restoreErr))
}

func (t *commandTab) serve(ctx context.Context, listener *net.UnixListener) {
	for {
		connection, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		t.workers.Go(func() { t.accept(ctx, connection) })
	}
}

func (t *commandTab) start(ctx context.Context, listener *net.UnixListener, first tabCommand) (*exec.Cmd, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.workers.Go(func() { t.serve(ctx, listener) })
	if t.agent {
		restore, err := t.prepare()
		if err != nil {
			return nil, err
		}
		t.runPrepared(ctx, first, restore)
		return nil, nil
	}
	shell, err := exec.LookPath(os.Getenv("SHELL"))
	if err != nil {
		shell = "/bin/sh"
	}
	child := t.foreground([]string{shell, "-i"})
	if filepath.Base(shell) == "zsh" {
		return t.startZsh(ctx, child, filepath.Dir(listener.Addr().String()), first)
	}
	return t.startShell(ctx, child, first)
}

func (t *commandTab) startShell(ctx context.Context, child *exec.Cmd, first tabCommand) (*exec.Cmd, error) {
	var jobErr error
	if len(first.Arguments) != 0 {
		jobErr = t.execute(ctx, first)
	}
	if ctx.Err() != nil {
		return nil, nil
	}
	if jobErr != nil {
		_, _ = fmt.Fprintln(t.diagnostic, jobErr)
	}
	if err := term.Restore(int(t.input.Fd()), t.baseline); err != nil {
		return nil, errors.Join(jobErr, err)
	}
	if err := child.Start(); err != nil {
		return nil, errors.Join(jobErr, fmt.Errorf("start interactive shell: %w", err))
	}
	t.shell = child.Process
	if len(first.Arguments) != 0 {
		t.finish(first, jobErr)
	}
	return child, nil
}

func (t *commandTab) startZsh(ctx context.Context, child *exec.Cmd, directory string, first tabCommand) (*exec.Cmd, error) {
	prompt, err := startPromptShell(child, directory, t.statusPath)
	if err != nil {
		return nil, err
	}
	t.shell = child.Process
	t.prompt = prompt
	stopHangup := context.AfterFunc(ctx, func() { hangupProcessGroup(child.Process) })
	defer stopHangup()
	if prompt.query("q", 5*time.Second) {
		if err := os.WriteFile(filepath.Join(directory, shellInputMarker), nil, 0o600); err != nil {
			_, _ = fmt.Fprintf(t.diagnostic, "advertise shell input: %v\n", err)
		}
	}
	if ctx.Err() != nil {
		return child, nil
	}
	if len(first.Arguments) == 0 {
		return child, nil
	}
	restore, err := t.prepare()
	if err != nil {
		t.finish(first, err)
	} else {
		t.runPrepared(ctx, first, restore)
	}
	return child, nil
}

func (t *commandTab) suspendShell() (func() error, error) {
	pid := t.shell.Pid
	fd := int(t.input.Fd())
	group, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	if err != nil {
		return nil, fmt.Errorf("check terminal foreground: %w", err)
	}
	if group != pid {
		return nil, errors.New("the tab is busy with an interactive command")
	}
	state, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}
	if err := syscall.Kill(-pid, syscall.SIGSTOP); err != nil {
		return nil, fmt.Errorf("pause the interactive shell: %w", err)
	}
	// Keep the shell and its line editor alive while the next job owns the TTY.
	restore := func() error {
		return errors.Join(
			unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, pid),
			term.Restore(fd, state),
			syscall.Kill(-pid, syscall.SIGCONT),
		)
	}
	if err := term.Restore(fd, t.baseline); err != nil {
		return nil, errors.Join(err, restore())
	}
	return restore, nil
}

// RunTab keeps a pane available for subsequent commands or agents.
func RunTab(ctx context.Context, directory, signalPath, resultPath, statusID, herdrTab string, agent bool, arguments []string, input io.Reader, output, diagnostic io.Writer) error {
	file, ok := input.(*os.File)
	if !ok {
		return errors.New("a command tab requires terminal input")
	}
	baseline, err := term.GetState(int(file.Fd()))
	if err != nil {
		return fmt.Errorf("read terminal settings: %w", err)
	}
	block, err := workerTabKey(herdrTab)
	if err != nil {
		return err
	}
	listener, err := listenCommandTab(commandTabSocket(block))
	if err != nil {
		return err
	}
	defer func() {
		_ = listener.Close()
		_ = os.RemoveAll(filepath.Dir(listener.Addr().String()))
	}()

	// The supervisor changes terminal settings from a background process group.
	signal.Ignore(syscall.SIGTTOU)
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	stopListener := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stopListener()
	tab := new(commandTab{directory: directory, input: file, output: output, diagnostic: diagnostic, baseline: baseline, agent: agent})
	if err := tab.configureHerdr(herdrTab, filepath.Dir(listener.Addr().String())); err != nil {
		return err
	}
	defer tab.close(listener)
	first := tabCommand{Directory: directory, Signal: signalPath, Result: resultPath, Arguments: arguments, StatusID: statusID}
	child, err := tab.start(ctx, listener, first)
	if err != nil {
		return err
	}
	return waitTab(ctx, child)
}

func hangupProcessGroup(proc *os.Process) {
	if proc == nil {
		return
	}
	_ = syscall.Kill(-proc.Pid, syscall.SIGHUP)
	_ = syscall.Kill(-proc.Pid, syscall.SIGCONT)
}

func waitTab(ctx context.Context, child *exec.Cmd) error {
	if child == nil {
		<-ctx.Done()
		return nil
	}
	stopShell := context.AfterFunc(ctx, func() { hangupProcessGroup(child.Process) })
	err := child.Wait()
	stopShell()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func workerTabKey(herdrTab string) (string, error) {
	if strings.HasPrefix(herdrTab, desktopTerminalPrefix) {
		address := os.Getenv("HC_TERMINAL_ID")
		if address == "" {
			return "", errors.New("missing Herdr Desktop terminal address")
		}
		return herdrTab + address, nil
	}
	block := cmp.Or(herdrTab, os.Getenv("REX_BLOCK"))
	if block == "" {
		return "", errors.New("missing foreach terminal ID")
	}
	return block, nil
}

func commandTabSocket(block string) string {
	digest := sha256.Sum256([]byte(block))
	// The Rex server can have a different TMPDIR from the invoking terminal.
	return filepath.Join("/tmp", fmt.Sprintf("timber-tab-%d-%x", os.Getuid(), digest[:10]), "s")
}

func listenCommandTab(path string) (*net.UnixListener, error) {
	directory := filepath.Dir(path)
	if err := os.Mkdir(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create command tab socket directory: %w", err)
	}
	listener, err := net.ListenUnix("unix", new(net.UnixAddr{Name: path, Net: "unix"}))
	if err != nil {
		_ = os.Remove(directory)
		return nil, fmt.Errorf("open command tab socket: %w", err)
	}
	return listener, nil
}

func sendTabCommand(ctx context.Context, block string, command tabCommand) (bool, error) {
	path := commandTabSocket(block)
	if err := checkTabSocketDirectory(filepath.Dir(path)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "unix", path)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = connection.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	}
	if err := json.MarshalEncode(jsontext.NewEncoder(connection), command); err != nil {
		return false, err
	}
	var message string
	if err := json.UnmarshalDecode(jsontext.NewDecoder(connection), &message); err != nil {
		return false, err
	}
	if message != "" {
		return false, errors.New(message)
	}
	return true, nil
}

func checkTabSocketDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("cannot identify the owner of the command tab socket directory")
	}
	if int(stat.Uid) != os.Getuid() {
		return errors.New("the command tab socket directory belongs to a different user")
	}
	if !info.IsDir() {
		return errors.New("the command tab socket path is outside a directory")
	}
	if info.Mode().Perm() != 0o700 {
		return errors.New("the command tab socket directory must be private")
	}
	return nil
}

const (
	localWaitInterval   = 50 * time.Millisecond
	processProbeInitial = 250 * time.Millisecond
	waitBackoffMax      = 500 * time.Millisecond
)

func nextWaitDelay(current, maximum time.Duration) time.Duration {
	if current <= 0 {
		return localWaitInterval
	}
	return min(current*2, maximum)
}

func waitDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return nil
	}
}

func waitForCommandTab(ctx context.Context, run batchRun, block string) error {
	path := commandTabSocket(run.tabKey(block))
	probeDelay := processProbeInitial
	nextProbe := time.Now().Add(probeDelay)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		if !time.Now().Before(nextProbe) {
			var process terminalProcess
			if err := run.process(ctx, block, &process); err != nil {
				return err
			}
			if process.LastExit != nil {
				return nil
			}
			probeDelay = nextWaitDelay(probeDelay, waitBackoffMax)
			nextProbe = time.Now().Add(probeDelay)
		}
		if err := waitDelay(ctx, localWaitInterval); err != nil {
			return err
		}
	}
}
