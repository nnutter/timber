// Package foreach runs and monitors a command in each worktree of a batch.
package foreach

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"unicode"

	"github.com/nnutter/timber/internal/process"
)

const WorkerCommand = "__foreach-run"

// RunWorker runs one job in a Rex terminal and reports its state to Rex.
func RunWorker(directory, socket, statusID, resultPath string, arguments []string, input io.Reader, output, diagnostic io.Writer) error {
	if resultPath != "" {
		// Keep the worker alive while the terminal's foreground group receives
		// a signal. The child keeps its normal signal dispositions.
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
		defer signal.Stop(signals)
	}
	err := runJob(directory, socket, statusID, arguments, input, output, diagnostic)
	if resultPath == "" {
		reportWorkerOutcome(output, statusID, err)
		return err
	}
	if err != nil {
		_, _ = fmt.Fprintln(diagnostic, err)
	}
	if recordErr := recordResult(resultPath, err); recordErr != nil && !errors.Is(recordErr, os.ErrNotExist) {
		reportWorkerOutcome(output, statusID, err)
		return fmt.Errorf("record foreach command result: %w", recordErr)
	}
	reportWorkerOutcome(output, statusID, err)
	shell, err := exec.LookPath(os.Getenv("SHELL"))
	if err != nil {
		shell = "/bin/sh"
	}
	// Replace the terminal's group leader so the shell can manage jobs.
	return syscall.Exec(shell, []string{shell, "-i"}, os.Environ()) // #nosec G702 -- Execute the user's configured shell directly with a fixed argument.
}

func recordResult(path string, jobErr error) error {
	var message []byte
	if jobErr != nil {
		message = []byte(jobErr.Error())
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, message, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func runJob(directory, socket, statusID string, arguments []string, input io.Reader, output, diagnostic io.Writer) error {
	command := terminalCommand(directory, arguments, input, output, diagnostic)
	return runWorkerCommand(context.Background(), command, socket, func() { reportStatus(output, statusID, "working", "") })
}

func terminalCommand(directory string, arguments []string, input io.Reader, output, diagnostic io.Writer) *exec.Cmd {
	command := exec.Command(arguments[0], arguments[1:]...) // #nosec G702 -- Run the invoking user's command with its original arguments.
	command.Dir, command.Stdin, command.Stdout, command.Stderr = directory, input, output, diagnostic
	return command
}

func runWorkerCommand(ctx context.Context, command *exec.Cmd, socket string, started func()) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	if err := os.Mkdir(filepath.Dir(socket), 0o700); err != nil {
		return fmt.Errorf("create signal directory: %w", err)
	}
	defer func() { _ = os.Remove(filepath.Dir(socket)) }()
	listener, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		return fmt.Errorf("open signal socket: %w", err)
	}
	defer func() {
		_ = listener.Close()
		_ = os.Remove(socket)
	}()

	if err := command.Start(); err != nil {
		return fmt.Errorf("start %s: %w", command.Args[0], err)
	}
	stopShutdown := context.AfterFunc(ctx, func() {
		signalCommand(command, shutdownSignal(ctx))
		signalCommand(command, syscall.SIGCONT)
	})
	started()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		receiveSignals(listener, command)
	}()
	err = command.Wait()
	stopShutdown()
	_ = listener.Close()
	<-stopped
	return err
}

func receiveSignals(listener *net.UnixConn, command *exec.Cmd) {
	var data [16]byte
	for {
		n, err := listener.Read(data[:])
		if err != nil {
			return
		}
		number, err := strconv.Atoi(string(data[:n]))
		if err != nil {
			continue
		}
		sig := syscall.Signal(number)
		switch sig {
		case syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT:
		default:
			continue
		}
		signalCommand(command, sig)
	}
}

func signalCommand(command *exec.Cmd, sig syscall.Signal) {
	if command.Process == nil {
		return
	}
	// Rex starts the worker as the foreground process group leader. The
	// child shares that group so interactive agents retain their terminal.
	if command.SysProcAttr != nil && foregroundCommand(command) {
		_ = syscall.Kill(-command.Process.Pid, sig)
	} else if syscall.Getpgrp() == os.Getpid() {
		_ = syscall.Kill(-os.Getpid(), sig)
	} else {
		_ = command.Process.Signal(sig)
	}
}

func shutdownSignal(ctx context.Context) syscall.Signal {
	if sig, ok := process.InterruptSignal(ctx); ok {
		return sig
	}
	return syscall.SIGHUP
}

func foregroundCommand(command *exec.Cmd) bool { return command.SysProcAttr.Foreground }

func sendSignal(ctx context.Context, socket string, sig syscall.Signal) error {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unixgram", socket)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	_, err = conn.Write(strconv.AppendInt(nil, int64(sig), 10))
	return err
}

func reportWorkerOutcome(output io.Writer, statusID string, err error) {
	if err != nil {
		reportStatus(output, statusID, "error", err.Error())
		return
	}
	reportStatus(output, statusID, "done", "")
}

func reportStatus(output io.Writer, id, state, message string) {
	// Protocol text is one line and must not contain terminal control bytes.
	clean := make([]rune, 0, len(message))
	for _, char := range message {
		if !unicode.IsControl(char) {
			clean = append(clean, char)
		}
		if len(clean) == 150 {
			break
		}
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(string(clean)))
	_, _ = fmt.Fprintf(output, "\x1b]7501;id=%s:state=%s:app=timber:msg=%s\x1b\\", id, state, encoded)
}
