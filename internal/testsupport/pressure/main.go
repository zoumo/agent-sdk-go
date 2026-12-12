package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	ag "github.com/zoumo/agent-sdk-go/agent/antigravity"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	pi "github.com/zoumo/agent-sdk-go/agent/pi"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

type obj = map[string]any

func demand(err error) {
	if err != nil {
		panic(err)
	}
}

func body(session, kind string, seq, size int, stamp int64) string {
	prefix := fmt.Sprintf("%s,%s,%d,%d,", session, kind, seq, stamp)
	return prefix + strings.Repeat(string(byte('a'+seq%26)), size-len(prefix))
}

func parseBody(text, id, kind string, i, size int) (int64, error) {
	v := strings.SplitN(text, ",", 5)
	if len(v) != 5 {
		return 0, errors.New("body header")
	}
	n, e := strconv.ParseInt(v[3], 10, 64)
	if e != nil || text != body(id, kind, i, size, n) {
		return 0, fmt.Errorf("%s %d body or order mismatch", kind, i)
	}
	return n, nil
}

func waitNS(ns int64) {
	if dur := time.Until(time.Unix(0, ns)); dur > 0 {
		time.Sleep(dur)
	}
}
func num(key string) int { n, e := strconv.Atoi(os.Getenv(key)); demand(e); return n }

type data struct {
	Session                                                                     string
	Received, Previews, Facts, Messages, Bad, InputsOnTime, FactsOnTime         int
	First                                                                       string
	ReceiptP99MS, ScheduleToPeerP99MS, CompleteOutputP99MS, OutputScheduleP99MS float64
	ScheduleToSubmitP99MS, SubmitToPeerP99MS                                    float64
	EOF                                                                         bool
	FactBacklogAtSecond                                                         []int
}

func score(v []int64) float64 {
	if len(v) == 0 {
		return -1
	}
	slices.Sort(v)
	return float64(v[(99*len(v)+99)/100-1]) / 1e6
}

func errorChain(err error) string {
	var messages []string
	for err != nil {
		messages = append(messages, fmt.Sprintf("%T %v", err, err))
		err = errors.Unwrap(err)
	}
	return strings.Join(messages, " -> ")
}

func peer() {
	id := os.Getenv("LOAD_ID")
	provider := os.Getenv("LOAD_PROVIDER")
	ir, fr, warm, hold := num("LOAD_IR"), num("LOAD_FR"), num("LOAD_WARM"), num("LOAD_HOLD")
	enc := json.NewEncoder(os.Stdout)
	var mu sync.Mutex
	send := func(x obj) { mu.Lock(); defer mu.Unlock(); demand(enc.Encode(x)) }
	state := data{Session: id}
	var inLag, submitLag []int64
	var active bool
	done := make(chan struct{})
	var epoch int64
	var factLag []int64
	startOutput := func() {
		go func() {
			defer close(done)
			for i := range (warm + hold) * fr {
				due := epoch + int64(i)*1e9/int64(fr)
				waitNS(due)
				update := func(o obj) {
					send(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": id, "update": o}})
				}
				if provider == "pi" {
					send(obj{"type": "message_start", "message": obj{"role": "assistant", "content": []any{}}})
				}
				for k := range 4 {
					txt := body(id, "p", i*4+k, 2048, 0)
					if provider == "pi" {
						send(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": txt, "contentIndex": 0}})
					} else {
						update(obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": txt}})
					}
				}
				now := time.Now().UnixNano()
				if i >= warm*fr {
					factLag = append(factLag, now-due)
				}
				txt := body(id, "f", i, 8192, now)
				if provider == "pi" {
					send(obj{"type": "tool_execution_end", "toolName": "read", "toolCallId": strconv.Itoa(i), "result": obj{"content": []obj{{"type": "text", "text": txt}}}})
				} else {
					update(obj{"sessionUpdate": "tool_call", "toolCallId": strconv.Itoa(i), "title": "read", "kind": "read", "status": "completed", "content": []obj{{"type": "content", "content": obj{"type": "text", "text": txt}}}})
				}
			}
		}()
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var req struct {
			ID                    json.RawMessage
			Type, Method, Message string
			Params                struct{ Prompt []struct{ Text string } }
		}
		demand(json.Unmarshal(scan.Bytes(), &req))
		method := req.Type
		if provider != "pi" {
			method = req.Method
		}
		reply := func(x any) {
			if provider == "pi" {
				send(obj{"type": "response", "command": method, "id": req.ID, "success": true, "data": x})
			} else {
				send(obj{"jsonrpc": "2.0", "id": req.ID, "result": x})
			}
		}
		switch method {
		case "initialize":
			reply(obj{"protocolVersion": 1, "agentCapabilities": obj{}})
		case "session/new":
			reply(obj{"sessionId": id})
		case "session/set_mode":
			reply(obj{})
		case "get_state":
			reply(obj{"sessionId": id, "thinkingLevel": "off", "isStreaming": active})
		case "get_session_stats":
			reply(obj{})
		case "prompt", "session/prompt":
			text := req.Message
			if len(req.Params.Prompt) > 0 {
				text = req.Params.Prompt[0].Text
			}
			first := !active
			if first {
				var e error
				epoch, e = strconv.ParseInt(text, 10, 64)
				demand(e)
				active = true
			} else {
				i := state.Received
				stamp, e := parseBody(text, id, "i", i, 4096)
				demand(e)
				now := time.Now().UnixNano()
				if i >= warm*ir {
					inLag = append(inLag, now-epoch-int64(i)*1e9/int64(ir))
					submitLag = append(submitLag, now-stamp)
					if now < epoch+int64(warm+hold)*1e9 {
						state.InputsOnTime++
					}
				}
				state.Received++
			}
			if provider == "pi" {
				disp := "queued"
				if first {
					disp = "started"
				}
				reply(obj{"disposition": disp})
				if first {
					send(obj{"type": "agent_start"})
				}
			} else {
				reply(obj{"stopReason": "end_turn"})
			}
			if first {
				startOutput()
			}
			if state.Received == (warm+hold)*ir {
				go func() {
					<-done
					summary := obj{"received": (warm + hold) * ir, "onTime": state.InputsOnTime, "scheduleP99": score(inLag), "submitP99": score(submitLag), "outputScheduleP99": score(factLag)}
					b, e := json.Marshal(summary)
					demand(e)
					p := filepath.Join(os.Getenv("LOAD_DIR"), id+".peer")
					demand(os.WriteFile(p+".tmp", b, 0o600))
					demand(os.Rename(p+".tmp", p))
				}()
			}
		default:
			reply(obj{})
		}
	}
}

func run(provider, dir, report string, ir, fr, warm, hold int, inputP99, outputP99 float64) (result error) {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var c agent.Core
	switch provider {
	case "codex":
		c = agentcodex.New(agentcodex.Config{
			Launch: &agentcodex.LaunchOptions{Executable: exe, Dir: dir, Env: processenv.Complete([]string{"PRESSURE_NATIVE=codex", "HOME=" + dir, "LOAD_DIR=" + dir, "LOAD_IR=" + strconv.Itoa(ir), "LOAD_FR=" + strconv.Itoa(fr), "LOAD_WARM=" + strconv.Itoa(warm), "LOAD_HOLD=" + strconv.Itoa(hold)})},
		})
	case "claude":
		c = agentclaude.New(agentclaude.Config{
			Launch:                 &agentclaude.LaunchOptions{Executable: exe, Env: processenv.Complete([]string{"PRESSURE_NATIVE=claude", "HOME=" + dir})},
			DisableContextSampling: true,
			Initialize:             &claudetypes.InitializeOptions{ForwardSubagentText: new(false)},
		})
	case "pi":
		c = pi.New(pi.Config{Launch: &pi.LaunchOptions{Executable: exe}})
	default:
		c = ag.New(ag.Config{Launch: &ag.LaunchOptions{Executable: exe}})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(warm+hold+30)*time.Second)
	defer cancel()
	_, e := c.Start(ctx)
	if e != nil {
		return e
	}
	defer func() {
		cleanup, cancelCleanup := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelCleanup()
		result = errors.Join(result, c.Stop(cleanup))
	}()
	var sessions []agent.Session
	var streams []agent.EventStream
	for j := 1; j <= 2; j++ {
		id := fmt.Sprintf("%s-%d", provider, j)
		if provider == "claude" {
			id = fmt.Sprintf("10000000-0000-4000-8000-%012d", j)
		}
		cwd := filepath.Join(dir, id)
		demand(os.MkdirAll(cwd, 0o700))
		options := agent.OpenOptions{Cwd: cwd, ProcessEnv: map[string]string{"LOAD_ID": id, "LOAD_PROVIDER": provider, "LOAD_IR": strconv.Itoa(ir), "LOAD_FR": strconv.Itoa(fr), "LOAD_WARM": strconv.Itoa(warm), "LOAD_HOLD": strconv.Itoa(hold), "LOAD_DIR": dir, "PI_CODING_AGENT_SESSION_DIR": cwd}}
		if provider == "codex" {
			options.ProcessEnv = nil
		}
		s, e := c.Open(ctx, options)
		if e != nil {
			var sdkErr *agent.Error
			if errors.As(e, &sdkErr) {
				return fmt.Errorf("%s open (%s): %s", provider, sdkErr.Reason, errorChain(e))
			}
			return e
		}
		sessions = append(sessions, s)
		stream, e := s.Events()
		if e != nil {
			return e
		}
		streams = append(streams, stream)
	}
	out := make([]data, 2)
	var workers sync.WaitGroup
	epoch := time.Now().Add(400 * time.Millisecond).UnixNano()
	for j, s := range sessions {
		workers.Go(func() {
			r := &out[j]
			id := s.ID()
			r.Session = id
			stream := streams[j]
			var lag, receipt, scheduleToSubmit []int64
			done := make(chan struct{})
			readDone := make(chan struct{})
			go func() {
				defer close(readDone)
				for {
					ev, e := stream.Next(ctx)
					if e != nil {
						r.EOF = errors.Is(e, io.EOF)
						if !r.EOF {
							fmt.Fprintln(os.Stderr, id, "reader", r.Facts, r.Previews, errorChain(e))
						}
						return
					}
					if ev.SessionID != id {
						r.Bad++
					}
					var text string
					isFact := false
					var content []agent.ContentBlock
					switch v := ev.Payload.(type) {
					case agent.MessageChunk:
						content = v.Content
					case agent.AgentMessage:
						r.Messages++
						continue
					case agent.ToolResultPayload:
						if v.Status != "completed" {
							r.Bad++
						}
						if provider == "codex" && v.RawOutput != nil {
							if rawText, ok := (*v.RawOutput).(string); ok {
								content = []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: rawText}}}
							}
						} else if provider == "pi" && v.RawOutput != nil {
							raw, marshalErr := json.Marshal(*v.RawOutput)
							demand(marshalErr)
							var data struct{ Content []agent.ContentBlock }
							demand(json.Unmarshal(raw, &data))
							content = data.Content
						} else {
							content = v.Content
						}
						isFact = true
					case agent.SessionErrorPayload:
						r.Bad++
						r.First = v.Reason
						continue
					default:
						continue
					}
					if len(content) != 1 || content[0].Text == nil {
						r.Bad++
						continue
					}
					text = content[0].Text.Text
					now := time.Now().UnixNano()
					if isFact {
						for tick := warm + len(r.FactBacklogAtSecond) + 1; tick <= warm+hold && now >= epoch+int64(tick)*1e9; tick++ {
							r.FactBacklogAtSecond = append(r.FactBacklogAtSecond, max(0, tick*fr-r.Facts))
						}
						if r.Previews != (r.Facts+1)*4 {
							r.Bad++
							r.First = "fact/preview order"
						}
						n, e := parseBody(text, id, "f", r.Facts, 8192)
						if e != nil {
							r.Bad++
							r.First = e.Error()
						}
						if r.Facts >= warm*fr {
							lag = append(lag, now-n)
							if now < epoch+int64(warm+hold)*1e9 {
								r.FactsOnTime++
							}
						}
						r.Facts++
						if r.Facts == (warm+hold)*fr {
							close(done)
						}
					} else {
						_, e := parseBody(text, id, "p", r.Previews, 2048)
						if e != nil {
							r.Bad++
							r.First = e.Error()
						}
						r.Previews++
					}
				}
			}()
			submit := func(txt string) error {
				rec, e := s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: txt}}}})
				if e != nil {
					return e
				}
				if rec.Acceptance.Sent == nil || !*rec.Acceptance.Sent || rec.Result == agent.InputNotApplied || ((provider == "codex" || provider == "claude") && rec.Submission == "") {
					return fmt.Errorf("receipt %s", rec.Result)
				}
				return nil
			}
			sendErr := submit(strconv.FormatInt(epoch, 10))
			for i := 0; sendErr == nil && i < (warm+hold)*ir; i++ {
				due := epoch + int64(i)*1e9/int64(ir)
				waitNS(due)
				before := time.Now()
				sendErr = submit(body(id, "i", i, 4096, before.UnixNano()))
				if i >= warm*ir {
					scheduleToSubmit = append(scheduleToSubmit, before.UnixNano()-due)
					receipt = append(receipt, time.Since(before).Nanoseconds())
				}
			}
			if sendErr == nil {
				select {
				case <-done:
				case <-time.After(3 * time.Second):
				}
			}
			journal := filepath.Join(dir, id+".peer")
			var b []byte
			for attempt := 0; attempt < 50 && sendErr == nil; attempt++ {
				b, _ = os.ReadFile(journal)
				if len(b) > 0 {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			closeErr := s.Close(ctx)
			<-readDone
			if closeErr != nil {
				r.Bad++
				r.First = errorChain(closeErr)
			}
			if sendErr != nil {
				r.Bad++
				r.First = errorChain(sendErr)
				fmt.Fprintln(os.Stderr, id, "submit", r.First)
			}
			var peer struct {
				Received, OnTime                          int
				ScheduleP99, SubmitP99, OutputScheduleP99 float64
			}
			// A missing measurement must remain distinguishable from zero lag.
			peer.Received, peer.OnTime = -1, -1
			peer.ScheduleP99, peer.SubmitP99, peer.OutputScheduleP99 = -1, -1, -1
			if json.Unmarshal(b, &peer) != nil {
				r.Bad++
				if r.First == "" {
					r.First = "peer evidence absent"
				}
			}
			r.Received = peer.Received
			r.InputsOnTime = peer.OnTime
			r.ScheduleToPeerP99MS = peer.ScheduleP99
			r.ScheduleToSubmitP99MS = score(scheduleToSubmit)
			r.SubmitToPeerP99MS = peer.SubmitP99
			r.OutputScheduleP99MS = peer.OutputScheduleP99
			r.CompleteOutputP99MS = score(lag)
			r.ReceiptP99MS = score(receipt)
			for tick := warm + len(r.FactBacklogAtSecond) + 1; tick <= warm+hold; tick++ {
				r.FactBacklogAtSecond = append(r.FactBacklogAtSecond, max(0, tick*fr-r.Facts))
			}
		})
	}
	workers.Wait()
	file, err := os.Create(report)
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(file).Encode(out)
	if err := errors.Join(encodeErr, file.Close()); err != nil {
		return err
	}
	for _, r := range out {
		if len(r.FactBacklogAtSecond) != hold || backlogGrowth(r.FactBacklogAtSecond) > math.Max(2, 0.005*float64(fr*hold)) || r.ReceiptP99MS < 0 || r.ScheduleToPeerP99MS < 0 || r.CompleteOutputP99MS < 0 || !r.EOF || r.Bad > 0 || r.Received != (warm+hold)*ir || r.Facts != (warm+hold)*fr || r.Previews != r.Facts*4 || r.InputsOnTime*100 < 98*ir*hold || r.FactsOnTime*100 < 98*fr*hold || r.ReceiptP99MS >= inputP99 || r.ScheduleToPeerP99MS >= inputP99 || r.CompleteOutputP99MS >= outputP99 {
			return fmt.Errorf("%s did not satisfy the fixed load, latency or integrity gates", r.Session)
		}
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("2.1.341 (Claude Code)")
		return
	}

	if mode := os.Getenv("PRESSURE_NATIVE"); mode != "" {
		demand(nativePeer(mode))
		return
	}
	if os.Getenv("LOAD_ID") != "" {
		peer()
		return
	}
	provider := flag.String("provider", "", "adapter name")
	input := flag.Int("input", 0, "scheduled inputs per Session per second")
	output := flag.Int("output", 0, "scheduled complete outputs per Session per second")
	warmup := flag.Int("warmup", 10, "warmup seconds")
	hold := flag.Int("hold", 120, "steady seconds")
	inputP99 := flag.Int("input-p99-ms", 5, "strict input receipt and schedule-to-peer p99 limit")
	outputP99 := flag.Int("output-p99-ms", 10, "strict complete output p99 limit")
	report := flag.String("report", "", "per-Session JSON report path")
	flag.Parse()
	if (*provider != "antigravity" && *provider != "pi" && *provider != "codex" && *provider != "claude") || *input <= 0 || *output <= 0 || *hold < 1 || *warmup < 0 || *inputP99 <= 0 || *outputP99 <= 0 || *report == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := execute(*provider, *report, *input, *output, *warmup, *hold, float64(*inputP99), float64(*outputP99)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func execute(provider, report string, input, output, warmup, hold int, inputP99, outputP99 float64) error {
	dir, err := os.MkdirTemp("", "sdk-pressure-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	return run(provider, dir, report, input, output, warmup, hold, inputP99, outputP99)
}

func backlogGrowth(points []int) float64 {
	quarter := max(1, len(points)/4)
	median := func(values []int) float64 {
		copyOfValues := append([]int(nil), values...)
		sort.Ints(copyOfValues)
		n := len(values)
		return float64(copyOfValues[(n-1)/2]+copyOfValues[n/2]) / 2
	}
	return median(points[len(points)-quarter:]) - median(points[:quarter])
}
