//go:build darwin || linux

package perf_test

import (
	"math"
	"slices"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	load "github.com/zoumo/agent-sdk-go/internal/testsupport/sessionload"
)

type call struct {
	Start, End int64
	Submission string
}
type (
	read   struct{ Published, Next, Observed, Verified, Stamp int64 }
	record struct {
		ID            string
		Calls         []call
		Reads         []read
		Previews      int
		EOF           bool
		Pending, Peak int
		Errors        []string
	}
)

type direction struct {
	Planned, OnTime, Final int
	Backlog                []int
	Growth                 float64
}
type result struct {
	ID                        string
	Input, Output             direction
	P99MS, LegacyP99MS        map[string]float64
	LegacyInput, LegacyOutput int
	Failures                  []string
	EOF                       bool
	Previews, Pending, Peak   int
}

func (r *result) fail(reason string) {
	if !slices.Contains(r.Failures, reason) {
		r.Failures = append(r.Failures, reason)
	}
}

func median6(v []int) float64 {
	w := slices.Clone(v)
	slices.Sort(w)
	return float64(w[2]+w[3]) / 2
}

func (r *result) direction(p load.Plan, epoch int64, rate int, name string, end []int64) direction {
	d := direction{Planned: rate * p.Hold, Final: len(end)}
	if !slices.IsSorted(end) {
		r.fail("clock")
	}
	if len(end) != p.Count(rate) {
		r.fail(name + "_missing")
	}
	for sec := 1; sec <= p.Hold; sec++ {
		cutoff := epoch + int64(p.Warm+sec)*1e9
		complete := sort.Search(len(end), func(i int) bool { return end[i] >= cutoff })
		d.Backlog = append(d.Backlog, (p.Warm+sec)*rate-complete)
		d.OnTime = max(0, complete-rate*p.Warm)
	}
	d.Growth = median6(d.Backlog[p.Hold-6:]) - median6(d.Backlog[:6])
	if d.Growth > math.Max(2, 0.005*float64(d.Planned)) {
		r.fail(name + "_growth")
	}
	if d.OnTime*100 < 98*d.Planned {
		r.fail(name + "_rate")
	}
	return d
}

func p99(v []int64) float64 {
	slices.Sort(v)
	return float64(v[(len(v)*99+99)/100-1]) / 1e6
}

func measure(p load.Plan, epoch int64, x record, j load.Journal) result {
	r := result{ID: x.ID, EOF: x.EOF, Previews: x.Previews, Pending: x.Pending, Peak: x.Peak, Failures: x.Errors, P99MS: map[string]float64{}, LegacyP99MS: map[string]float64{}}
	if !x.EOF {
		r.fail("early_exit")
	}
	if x.Pending != 0 {
		r.fail("pending")
	}
	if x.Previews != 4*p.Count(p.Output) {
		r.fail("preview_missing")
	}
	if len(x.Calls) != p.Count(p.Input) {
		r.fail("underdrive")
	}
	if len(j.Inputs) != p.Count(p.Input) {
		r.fail("peer_inputs")
	}
	if len(x.Reads) != p.Count(p.Output) {
		r.fail("result_count")
	}
	if len(j.Facts) != p.Count(p.Output) {
		r.fail("peer_underdrive")
	}
	steady := epoch + int64(p.Warm)*1e9
	cutoff := steady + int64(p.Hold)*1e9
	samples, legacy := map[string][]int64{}, map[string][]int64{}
	add := func(key string, start, end, due int64) {
		if start <= 0 || end < start {
			r.fail("clock")
			return
		}
		if due >= steady {
			samples[key] = append(samples[key], end-start)
		}
		if p.Native() && end >= steady && end < cutoff || !p.Native() && due >= steady {
			legacy[key] = append(legacy[key], end-start)
		}
	}
	var inputs, facts []int64
	var prev, previousWrite int64
	for i := range min(len(x.Calls), len(j.Inputs)) {
		c, in := x.Calls[i], j.Inputs[i]
		due := p.Slot(epoch, i, p.Input)
		if c.Start < prev || in.At < c.Start || p.Provider == "codex" && in.At > c.End {
			r.fail("clock")
		}
		prev = c.End
		if p.Native() && c.Submission != in.Submission {
			r.fail("submission")
		}
		add("submit", due, c.Start, due)
		add("receipt", c.Start, c.End, due)
		add("peer", due, in.At, due)
		inputs = append(inputs, in.At)
		if max(c.End, in.At) > cutoff+3e9 {
			r.fail("drain")
		}
	}
	prev = 0
	for i := range min(len(x.Reads), len(j.Facts)) {
		v, f := x.Reads[i], j.Facts[i]
		due := p.Slot(epoch, i, p.Output)
		if f.Generated < previousWrite || v.Next < prev || f.Write < f.Generated || v.Next < f.Write || v.Published < f.Write || v.Observed < v.Next || v.Verified < v.Observed {
			r.fail("clock")
		}
		previousWrite = f.Write
		prev = v.Verified
		start := f.Write
		if !p.Native() {
			start = f.Generated
			if v.Stamp != start {
				r.fail("stamp")
			}
		}
		add("generation", due, f.Generated, due)
		add("delivery", start, v.Observed, due)
		add("publication", v.Published, v.Next, due)
		add("validation", v.Next, v.Verified, due)
		facts = append(facts, v.Verified)
		if v.Verified > cutoff+3e9 {
			r.fail("drain")
		}
	}
	r.LegacyInput = len(legacy["peer"])
	r.LegacyOutput = len(legacy["delivery"])
	if !p.Native() {
		r.LegacyInput = 0
		r.LegacyOutput = 0
		for _, t := range inputs[min(len(inputs), p.Warm*p.Input):] {
			if t < cutoff {
				r.LegacyInput++
			}
		}
		for _, v := range x.Reads[min(len(x.Reads), p.Warm*p.Output):] {
			if v.Observed < cutoff {
				r.LegacyOutput++
			}
		}
	}
	r.Input = r.direction(p, epoch, p.Input, "input", inputs)
	r.Output = r.direction(p, epoch, p.Output, "output", facts)
	for k, v := range legacy {
		r.LegacyP99MS[k] = p99(v)
	}
	for k, v := range samples {
		r.P99MS[k] = p99(v)
	}
	for key, limit := range map[string]float64{"receipt": 5, "peer": 5, "delivery": 10} {
		want := r.Input.Planned
		if key == "delivery" {
			want = r.Output.Planned
		}
		if len(samples[key]) != want {
			r.fail(key + "_samples")
		} else if r.P99MS[key] >= limit {
			r.fail(key + "_p99")
		}
	}
	return r
}

func TestVerdict(t *testing.T) {
	p := load.Plan{Provider: "codex", Input: 100, Output: 100, Warm: 1, Hold: 12}
	const epoch = 1e9
	sample := func() (record, load.Journal) {
		x := record{EOF: true, Previews: 4 * p.Count(p.Output)}
		var j load.Journal
		for i := range p.Count(p.Input) {
			at := p.Slot(epoch, i, p.Input)
			x.Calls = append(x.Calls, call{Start: at, End: at + 3})
			j.Inputs = append(j.Inputs, load.Input{At: at + 2})
			x.Reads = append(x.Reads, read{at + 2, at + 3, at + 3, at + 4, 0})
			j.Facts = append(j.Facts, load.Fact{Generated: at, Write: at + 1})
		}
		return x, j
	}
	x, j := sample()
	require.Empty(t, measure(p, epoch, x, j).Failures)
	for _, key := range []string{"output_missing", "clock", "early_exit", "underdrive", "peer_underdrive", "submission", "delivery_p99", "input_rate"} {
		t.Run(key, func(t *testing.T) {
			x, j := sample()
			switch key {
			case "output_missing":
				x.Reads = x.Reads[:len(x.Reads)-1]
			case "clock":
				j.Inputs[2].At = 1
			case "early_exit":
				x.EOF = false
			case "underdrive":
				x.Calls = nil
			case "peer_underdrive":
				j.Facts = nil
			case "submission":
				j.Inputs[1].Submission = "other"
			case "input_rate":
				for i := range 25 {
					j.Inputs[len(j.Inputs)-1-i].At = 14e9
				}
			case "delivery_p99":
				for i := len(x.Reads) - 18; i < len(x.Reads); i++ {
					v := &x.Reads[i]
					v.Next += 200e6
					v.Observed += 200e6
					v.Verified += 200e6
				}
			}
			r := measure(p, epoch, x, j)
			require.Contains(t, r.Failures, key)
			if key == "delivery_p99" {
				require.Equal(t, 1182, r.Output.OnTime)
				require.Less(t, r.LegacyP99MS["delivery"], 10.0)
				require.Equal(t, []string{key}, r.Failures)
			}
		})
	}
}
