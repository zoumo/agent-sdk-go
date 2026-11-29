package replay_test

import (
	"fmt"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

var _ agenttestify.Fixture

func ExampleFixture_ExecutionReport() {
	fmt.Println("report := fixture.ExecutionReport(executionID)")
	// Output:
	// report := fixture.ExecutionReport(executionID)
}
