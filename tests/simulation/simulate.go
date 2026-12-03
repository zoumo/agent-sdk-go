// SDK-owned offline simulation. The external tool owns protocol/material work.
package simulate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/zoumo/agent-sdk-go/replay"
)

func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func writeJSON(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	return os.WriteFile(path, append(b, 10), 0o600)
}

func readJSON(path string, v any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}

type options struct {
	Recording, Provider, Case, Variant, Output, Driver string
	Jobs                                               int
	Timeout                                            time.Duration
	Gate                                               bool
	SDK                                                sdkBuildIdentity
}

func execute(ctx context.Context, o options) error {
	if !filepath.IsAbs(o.Output) || !filepath.IsAbs(o.Driver) || o.Jobs < 1 || o.Timeout <= 0 {
		return errors.New("absolute --output/--driver, positive --jobs/--timeout required")
	}
	if err := os.Mkdir(o.Output, 0o700); err != nil {
		return err
	}
	tool, err := discoverTool()
	if err != nil {
		return err
	}
	snapshot, err := replay.BehaviorCatalog()
	if err != nil {
		return err
	}
	o.SDK = sdkIdentity(o.Driver)
	if o.Gate {
		return gate(ctx, tool, o, snapshot)
	}
	scope := scopeSingleCase
	var source sourceSelection
	if o.Recording != "" {
		if !filepath.IsAbs(o.Recording) {
			return errors.New("--recording must be absolute")
		}
		if o.Variant != "" {
			return errors.New("a case variant cannot qualify a recording path")
		}
		scope = scopeExternalRecording
		source = sourceSelection{Recording: o.Recording}
	} else {
		selected, err := snapshot.Resolve(o.Provider, o.Case, o.Variant)
		if err != nil {
			return err
		}
		source = sourceSelection{Provider: selected.Provider, Case: selected.LegacyCase, Behavior: &selected}
	}
	return simulate(ctx, tool, o, source, newReportContract(snapshot, tool.ModuleRevision, scope))
}
