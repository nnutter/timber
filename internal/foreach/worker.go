// Package foreach runs and monitors a command in each worktree of a batch.
package foreach

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"unicode"
)

const WorkerCommand = "__foreach-run"

// RunWorker runs one job in a Rex terminal and reports its state to Rex.
func RunWorker(directory, socket string, arguments []string, input io.Reader, output, diagnostic io.Writer) (err error) {
	reportStatus(output, "working", "")
	defer func() {
		if err != nil {
			reportStatus(output, "error", err.Error())
			return
		}
		reportStatus(output, "done", "")
	}()

	command := exec.Command(arguments[0], arguments[1:]...)
	command.Dir = directory
	command.Stdin = input
	command.Stdout = output
	command.Stderr = diagnostic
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
		return fmt.Errorf("start %s: %w", arguments[0], err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		receiveSignals(listener, command.Process)
	}()
	err = command.Wait()
	_ = listener.Close()
	<-stopped
	return err
}

func receiveSignals(listener *net.UnixConn, child *os.Process) {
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
		// Rex starts the worker as the foreground process group leader. The
		// child shares that group so interactive agents retain their terminal.
		if syscall.Getpgrp() == os.Getpid() {
			_ = syscall.Kill(-os.Getpid(), sig)
		} else {
			_ = child.Signal(sig)
		}
	}
}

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

func reportStatus(output io.Writer, state, message string) {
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
	_, _ = fmt.Fprintf(output, "\x1b]7501;id=timber:state=%s:app=timber:msg=%s\x1b\\", state, encoded)
}
