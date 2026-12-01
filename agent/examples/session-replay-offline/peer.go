package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

// The admission metric fires after the SDK accepts the early live event.
type observationMeter struct {
	noop.MeterProvider
	observed chan struct{}
}

func (m observationMeter) Meter(string, ...metric.MeterOption) metric.Meter {
	return observedMeter{counter: &observedCounter{observed: m.observed}}
}

type observedMeter struct {
	noop.Meter
	counter *observedCounter
}

func (m observedMeter) Int64Counter(name string, options ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	if name == "agent.sdk.event.published" {
		return m.counter, nil
	}
	return m.Meter.Int64Counter(name, options...)
}

type observedCounter struct {
	noop.Int64Counter
	once     sync.Once
	observed chan struct{}
}

func (c *observedCounter) Add(_ context.Context, _ int64, options ...metric.AddOption) {
	cfg := metric.NewAddConfig(options)
	attrs := cfg.Attributes()
	if event, ok := attrs.Value("event.type"); ok && event.AsString() == string(agent.EventAgentMessageChunk) {
		c.once.Do(func() { close(c.observed) })
	}
}

func releaseHistory(ctx context.Context, core *agentcodex.Core, observed <-chan struct{}) error {
	select {
	case <-observed:
	case <-ctx.Done():
		return fmt.Errorf("waiting for early live admission: %w", ctx.Err())
	}
	client, err := core.NativeClient()
	if err != nil {
		return err
	}
	// The peer uses this read-only request as the release signal.
	_, err = client.ListThreads(ctx, types.ThreadListParams{})
	return err
}

func servePeer(mode string) error {
	const thread = `{"id":"saved","sessionId":"synthetic","cliVersion":"0.162.1","createdAt":1,"updatedAt":1,"cwd":"/synthetic","ephemeral":false,"modelProvider":"synthetic","preview":"","projectId":null,"source":"appServer","status":{"type":"idle"},"historyMode":"paginated","turns":[]}`
	const retained = `{"turnId":"stored","item":{"id":"retained","type":"agentMessage","text":"retained reply"}}`
	const boundary = `{"turnId":"stored","item":{"id":"end","type":"agentMessage","text":"last retained reply"}}`
	const metadata = `{"thread":` + thread + `}`
	cursor := `"end"`
	if mode == "empty" {
		cursor = "null"
	}
	var pending string
	var reads int
	respond := func(id json.RawMessage, result string) error {
		_, err := fmt.Fprintf(os.Stdout, `{"id":%s,"result":%s}`+"\n", id, result)
		return err
	}
	live := func(turn, item string) error {
		_, err := fmt.Fprintf(os.Stdout, `{"method":"item/agentMessage/delta","params":{"threadId":"saved","turnId":%q,"itemId":%q,"delta":"live reply"}}`+"\n", turn, item)
		return err
	}
	hold := func(id json.RawMessage, result string) error {
		pending = fmt.Sprintf(`{"id":%s,"result":%s}`, id, result)
		return live("continued", "early")
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var message struct {
			ID     json.RawMessage
			Method string
			Params struct{ SortDirection string }
		}
		if err := json.Unmarshal(scan.Bytes(), &message); err != nil {
			return err
		}
		var result string
		switch message.Method {
		case "initialize":
			result = `{"userAgent":"synthetic/only","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = `{"config":{"features":null},"origins":{}}`
		case "thread/resume":
			result = `{"itemsBackwardsCursor":` + cursor + `,"thread":` + thread + `,"approvalPolicy":"never","approvalsReviewer":"user","cwd":"/synthetic","model":"synthetic","modelProvider":"synthetic","sandbox":{"type":"dangerFullAccess"}}`
		case "thread/read":
			reads++
			result = metadata
			if mode == "empty" && reads == 3 {
				if err := hold(message.ID, result); err != nil {
					return err
				}
				continue
			}
		case "thread/items/list":
			if message.Params.SortDirection == "desc" {
				anchor := retained
				if mode == "failed" {
					anchor = boundary
				}
				if err := hold(message.ID, `{"data":[`+anchor+`],"nextCursor":null}`); err != nil {
					return err
				}
				continue
			}
			result = `{"data":[` + retained + `],"nextCursor":null}`
		case "thread/list":
			if pending == "" {
				return errors.New("fixture received release without a pending history request")
			}
			if _, err := fmt.Fprintln(os.Stdout, pending); err != nil {
				return err
			}
			pending = ""
			result = `{"data":[],"nextCursor":null}`
		case "turn/start":
			result = `{"turn":{"id":"continued","items":[],"status":"inProgress"}}`
		case "thread/unsubscribe":
			result = `{"status":"unsubscribed"}`
		default:
			return fmt.Errorf("unexpected peer request %q", message.Method)
		}
		if err := respond(message.ID, result); err != nil {
			return err
		}
		if message.Method == "thread/resume" && mode == "ordinary" {
			if err := live("continued", "early"); err != nil {
				return err
			}
		}
		if message.Method == "turn/start" {
			if err := live("continued", "after-input"); err != nil {
				return err
			}
		}
	}
	return scan.Err()
}
