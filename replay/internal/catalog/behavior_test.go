package catalog

import (
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/data"
)

var behaviorTestProviders = []string{"codex", "claude", "pi", "antigravity"}

func TestBehaviorAdmissionRejectsInvalidRequirements(t *testing.T) {
	tests := []struct {
		name string
		edit func(*admissionManifest)
		want string
	}{
		{"duplicate provider", func(m *admissionManifest) {
			m.Requirements[0].Providers = append(m.Requirements[0].Providers, "codex")
		}, "duplicate item codex/"},
		{"unknown provider", func(m *admissionManifest) {
			m.Requirements[0].Providers[0] = "unknown"
		}, "unknown provider"},
		{"unknown case", func(m *admissionManifest) {
			m.Requirements[0].Items[0].Case = "conversation.unknown"
		}, "unknown execution conversation.unknown"},
		{"unknown variant", func(m *admissionManifest) {
			m.Requirements[0].Items[0].Variant = "unknown"
		}, "unknown execution conversation.follow-up[unknown]"},
		{"missing variant", func(m *admissionManifest) {
			for i, item := range m.Requirements[0].Items {
				if item.Variant == "streamable-http" {
					m.Requirements[0].Items[i].Variant = ""
				}
			}
		}, "unknown execution tools.call-external-mcp"},
		{"duplicate variant masks omitted variant", func(m *admissionManifest) {
			for i, item := range m.Requirements[0].Items {
				if item.Variant == "streamable-http" {
					m.Requirements[0].Items[i].Variant = "stdio"
				}
			}
		}, "duplicate item codex/tools.call-external-mcp[stdio]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := behaviorFiles(t)
			var manifest admissionManifest
			require.NoError(t, json.Unmarshal(files[AdmissionFile].Data, &manifest))
			tt.edit(&manifest)
			raw, err := json.Marshal(manifest)
			require.NoError(t, err)
			files[AdmissionFile].Data = raw
			_, err = ReadBehaviors(files, behaviorTestProviders, nil)
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestBehaviorCatalogRejectsInvalidReferences(t *testing.T) {
	tests := []struct {
		name string
		edit func(*BehaviorSnapshot)
		want string
	}{
		{"duplicate case", func(s *BehaviorSnapshot) {
			s.Cases = append(s.Cases, s.Cases[0])
		}, "duplicate behavior key"},
		{"duplicate variant", func(s *BehaviorSnapshot) {
			executions := &s.Cases[1].Executions
			*executions = append(*executions, (*executions)[0])
		}, "duplicate execution"},
		{"unknown goal", func(s *BehaviorSnapshot) {
			s.Cases[0].Goal = "unknown"
		}, "no valid goal"},
		{"unknown journey case", func(s *BehaviorSnapshot) {
			s.Journeys[0].Cases[0].Case = "history.unknown"
		}, "references unknown execution history.unknown"},
		{"unknown related case", func(s *BehaviorSnapshot) {
			s.Goals[0].Related[0] = "session.unknown"
		}, "invalid related behavior"},
		{"unknown source", func(s *BehaviorSnapshot) {
			s.Cases[0].Executions[0].MaterialID = "SDK-CASE-999"
		}, "unknown driver material"},
		{"lost source assertion", func(s *BehaviorSnapshot) {
			for i := range s.Cases {
				if s.Cases[i].Key == "config.replace-system-instruction-at-resume" {
					s.Cases[i].Executions[0].DriverChecks = nil
				}
			}
		}, "loses assertion \"resume-instruction\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := behaviorFiles(t)
			var snapshot BehaviorSnapshot
			require.NoError(t, json.Unmarshal(files["catalog.json"].Data, &snapshot))
			tt.edit(&snapshot)
			raw, err := json.Marshal(snapshot)
			require.NoError(t, err)
			files["catalog.json"].Data = raw
			_, err = ReadBehaviors(files, behaviorTestProviders, nil)
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestBehaviorMaterialFollowsCaseIdentityWhenGoalChanges(t *testing.T) {
	files := behaviorFiles(t)
	material := BehaviorMaterial{
		Provider: "codex", MaterialID: "SDK-CASE-001", Path: "codex/SDK-US-001/SDK-CASE-001/attempt",
		DescriptorSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		PlanSHA256:       "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ManifestSHA256:   "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		RecordingSHA256:  "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	}
	original, err := ReadBehaviors(files, behaviorTestProviders, []BehaviorMaterial{material})
	require.NoError(t, err)
	edited := original.Cases[0]
	require.Equal(t, "conversation.follow-up", edited.Key)
	edited.Goal = "tools"
	original.Cases[0] = edited
	raw, err := json.Marshal(original)
	require.NoError(t, err)
	files["catalog.json"].Data = raw
	moved, err := ReadBehaviors(files, behaviorTestProviders, []BehaviorMaterial{material})
	require.NoError(t, err)
	assert.Equal(t, "tools", moved.Cases[0].Goal)
	assert.Equal(t, edited.Key, moved.Cases[0].Key)
	assert.Equal(t, edited.Executions[0].Bindings["codex"].BaselineMaterial, moved.Cases[0].Executions[0].Bindings["codex"].BaselineMaterial)
	assert.Equal(t, original.Admission, moved.Admission)
	material.MaterialID = "SDK-CASE-999"
	_, err = ReadBehaviors(files, behaviorTestProviders, []BehaviorMaterial{material})
	require.ErrorContains(t, err, "invalid or duplicate baseline material")
}

func behaviorFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range []string{"catalog.json", "drivers.json", "bindings/codex.json", "bindings/claude.json", "bindings/pi.json", "bindings/antigravity.json", AdmissionFile} {
		raw, err := fs.ReadFile(data.Behavior(), name)
		require.NoError(t, err)
		files[name] = &fstest.MapFile{Data: raw}
	}
	// Keep malformed-policy tests independent of the release checklist.
	files[AdmissionFile].Data = []byte(`{
		"schemaVersion":1, "version":"1.0.0", "contractVersion":"1.0.0",
		"requirements":[{"providers":["codex"],"items":[
			{"case":"conversation.follow-up"},
			{"case":"tools.call-external-mcp","variant":"stdio"},
			{"case":"tools.call-external-mcp","variant":"streamable-http"}
		]}]
	}`)
	return files
}

func TestManifestAloneChangesAdmission(t *testing.T) {
	files := behaviorFiles(t)
	before, err := ReadBehaviors(files, behaviorTestProviders, nil)
	require.NoError(t, err)
	var manifest admissionManifest
	require.NoError(t, json.Unmarshal(files[AdmissionFile].Data, &manifest))
	removed := manifest.Requirements[0].Items[0]
	added := BehaviorRef{Case: "conversation.read-attachment", Variant: "pdf"}
	manifest.Requirements[0].Items[0] = added
	files[AdmissionFile].Data, err = json.Marshal(manifest)
	require.NoError(t, err)
	after, err := ReadBehaviors(files, behaviorTestProviders, nil)
	require.NoError(t, err)
	for _, ref := range []BehaviorRef{added, removed} {
		old, err := before.Resolve("codex", ref.Case, ref.Variant)
		require.NoError(t, err)
		current, err := after.Resolve("codex", ref.Case, ref.Variant)
		require.NoError(t, err)
		require.Equal(t, ref == added, current.Admission)
		require.NotEqual(t, old.Admission, current.Admission)
		require.NotEqual(t, old.AdmissionSHA256, current.AdmissionSHA256)
		require.True(t, current.MatchesRecordedBehavior(old.BehaviorIdentity))
	}
}

func TestExecutionFailureRequiresIndependentMaterial(t *testing.T) {
	snapshot, err := ReadBehaviors(data.Behavior(), behaviorTestProviders, nil)
	require.NoError(t, err)
	for _, provider := range behaviorTestProviders {
		t.Run(provider, func(t *testing.T) {
			interrupt, err := snapshot.Resolve(provider, "session.interrupt-after-progress", "")
			require.NoError(t, err)
			require.True(t, interrupt.Admission)
			require.Equal(t, "SDK-CASE-030", interrupt.Binding.MaterialID)
			require.Len(t, interrupt.Assertions, 2)
			require.Contains(t, interrupt.Assertions, "progress")
			require.Contains(t, interrupt.Assertions, "interrupt")

			failure, err := snapshot.Resolve(provider, "session.execution-failure", "")
			require.NoError(t, err)
			require.True(t, failure.Admission)
			require.Len(t, failure.Assertions, 1)
			require.Contains(t, failure.Assertions, "execution-failure")
			require.Equal(t, "SDK-CASE-065", failure.Binding.MaterialID)
			require.Nil(t, failure.Binding.BaselineMaterial)
			require.False(t, failure.MatchesRecordedBehavior(interrupt.BehaviorIdentity))
			plan, err := Load(data.Behavior(), Selection{Provider: provider, Case: failure.Binding.MaterialID})
			require.NoError(t, err)
			require.Equal(t, "execution-failure", plan["driverProfile"])
			if provider == "claude" || provider == "pi" {
				require.NoError(t, CheckLiveBinding(plan))
			} else {
				require.NotEmpty(t, failure.Binding.Reason)
				require.ErrorContains(t, CheckLiveBinding(plan), "planned: "+failure.Binding.Reason)
			}
		})
	}
}
