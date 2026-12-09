package tool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

const progressWriterArg = "--internal-progress-writer"

// NotifyProgress joins an isolated writer so cancellation can interrupt a
// blocking write without changing the inherited descriptor's file status.
func NotifyProgress(ctx context.Context, notification *os.File) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, executable, progressWriterArg)
	cmd.ExtraFiles = []*os.File{notification}
	parent, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer parent.Close()
	_, err = cmd.Output()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) != 0 {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(exitErr.Stderr))
	}
	return err
}

// RunProgressWriter checks for the helper invocation before process startup.
// The helper exits directly so a blocked write cannot survive its parent.
func RunProgressWriter() {
	if len(os.Args) != 2 || os.Args[1] != progressWriterArg {
		return
	}
	go func() {
		// Only the parent holds this pipe's write end. A read that returns
		// means the parent has gone away or closed the pipe.
		var b [1]byte
		_, _ = os.Stdin.Read(b[:])
		os.Exit(1)
	}()
	stream := os.NewFile(3, "consumption-notification")
	if _, err := stream.Write([]byte{'1'}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
