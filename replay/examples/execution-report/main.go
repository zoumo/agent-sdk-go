// Read the report for an existing mock execution in a prepared Replay fixture.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/zoumo/agent-sdk-go/replay"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: execution-report FIXTURE_DIR EXECUTION_ID")
	}
	fixture, err := replay.Open(args[0])
	if err != nil {
		return err
	}
	report, err := fixture.ExecutionReport(args[1])
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "execution=%s status=%s complete=%t\n", report.ExecutionID, report.Status, report.Complete)
	for _, connection := range report.Connections {
		fmt.Fprintf(out, "connection=%s status=%s consumed=%t\n", connection.ID, connection.Status, connection.FullConsumption)
	}
	return nil
}
