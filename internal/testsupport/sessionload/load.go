//go:build darwin || linux

// Package sessionload serves synthetic stdio peers for the offline Session matrix.
package sessionload

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type Plan struct {
	Provider, Dir                       string
	Sessions, Input, Output, Warm, Hold int
}

func (p Plan) Count(rate int) int { return rate * (p.Warm + p.Hold) }
func (p Plan) Native() bool       { return p.Provider == "codex" || p.Provider == "claude" }
func (p Plan) Slot(epoch int64, i, rate int) int64 {
	offset := int64(i) * 1e9
	if p.Native() {
		offset += 5e8
	}
	return epoch + offset/int64(rate)
}

func (p Plan) ID(n int) string {
	if p.Provider == "claude" {
		return fmt.Sprintf("10000000-0000-4000-8000-%012d", n)
	}
	return p.Provider + "-" + strconv.Itoa(n)
}

func (p Plan) Item(n, i int) string {
	switch p.Provider {
	case "codex":
		return fmt.Sprintf("fact-%d-%02d", n, i+1)
	case "claude":
		return fmt.Sprintf("sdk-perf-%d-%d-call", n, i+1)
	default:
		return strconv.Itoa(i)
	}
}

// Tick uses one monotonic clock across both ends of every pipe.
func Tick() int64 {
	var ts unix.Timespec
	demand(unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts))
	return ts.Nano()
}

func Wait(due int64) {
	if delay := due - Tick(); delay > 0 {
		time.Sleep(time.Duration(delay))
	}
}

func demand(err error) {
	if err != nil {
		panic(err)
	}
}

func (p Plan) Body(n int, kind string, i int, stamp int64) string {
	size := 8192
	switch kind {
	case "i":
		size = 4096
	case "p":
		size = 2048
	}
	if p.Native() {
		if kind == "i" {
			return loadText(20261209, n, i+2, "input", size)
		}
		return loadText(20261209, n, i+1, "fact", size)
	}
	prefix := fmt.Sprintf("%s,%s,%d,%d,", p.ID(n), kind, i, stamp)
	return prefix + strings.Repeat(string(byte('a'+i%26)), size-len(prefix))
}

func (p Plan) Verify(text string, n int, kind string, i int) (int64, error) {
	var stamp int64
	if !p.Native() {
		fields := strings.SplitN(text, ",", 5)
		if len(fields) != 5 {
			return 0, errors.New("body header")
		}
		if fields[0] != p.ID(n) {
			return 0, errors.New("foreign session")
		}
		if fields[1] != kind || fields[2] != strconv.Itoa(i) {
			return 0, errors.New("order")
		}
		var err error
		stamp, err = strconv.ParseInt(fields[3], 10, 64)
		if err != nil || kind != "f" && stamp != 0 {
			return 0, errors.New("body timestamp")
		}
	}
	expected := p.Body(n, kind, i, stamp)
	if p.Native() {
		if sha256.Sum256([]byte(text)) != sha256.Sum256([]byte(expected)) {
			return 0, errors.New("digest or order mismatch")
		}
	} else if text != expected {
		return 0, errors.New("body mismatch")
	}
	return stamp, nil
}

type Input struct {
	At         int64
	Submission string
}
type (
	Fact    struct{ Generated, Write int64 }
	Journal struct {
		Inputs []Input
		Facts  []Fact
	}
)

func (p Plan) Path(n int) string { return filepath.Join(p.Dir, p.ID(n)+".peer") }
func (p Plan) Env(n int) string {
	b, err := json.Marshal(Peer{Plan: p, N: n})
	demand(err)
	return string(b)
}

func loadText(seed uint64, session, sequence int, kind string, size int) string {
	prefix := fmt.Sprintf("seed=%d session=%d %s=%d 正文\n\"ok\"\n", seed, session, kind, sequence)
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	rng := rand.New(rand.NewPCG(seed, uint64(session)<<32|uint64(sequence)))
	// A seeded short block repeated to the byte budget keeps the driver/peer
	// generator from dominating large-frame smoke samples.
	var block [128]byte
	for i := range block {
		block[i] = alphabet[rng.IntN(len(alphabet))]
	}
	var b strings.Builder
	b.Grow(size)
	b.WriteString(prefix)
	for b.Len() < size {
		b.Write(block[:min(len(block), size-b.Len())])
	}
	return b.String()
}
