package lifecycle_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	. "github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestBuiltinMaterialPreservesOfficialCaptureOrigin(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		for _, caseID := range []string{"conversation.follow-up", "conversation.inject-context-while-idle", "conversation.inject-context-during-execution"} {
			t.Run(provider+"/"+caseID, func(t *testing.T) {
				selection, err := ResolveBehavior(provider, caseID, "")
				require.NoError(t, err)
				selected, _, err := builtin.Select(provider, selection.Binding.MaterialID)
				require.NoError(t, err)
				root, err := builtin.Extract(selected)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
				core, _, err := corpus.RecordingRoot(root)
				require.NoError(t, err)
				var sealed corpus.OfficialOrigin
				require.NoError(t, tool.ReadJSON(filepath.Join(core, "official-origin.json"), &sealed))

				fixtureDir := filepath.Join(t.TempDir(), "fixture")
				fixture, err := Prepare(PrepareOptions{FixtureDir: fixtureDir, Agent: provider, Case: caseID})
				require.NoError(t, err)
				material, present, err := CurrentArtifact(fixtureDir, fixture)
				require.NoError(t, err)
				require.True(t, present)
				require.Equal(t, &sealed, material.OfficialOrigin)
				require.NoError(t, corpus.ValidateOfficialCapture(*material))
				inventory, err := corpus.Inventory(material.Path, false)
				require.NoError(t, err)
				if caseID != "conversation.follow-up" {
					require.NotContains(t, inventory, "result.json")
					require.NotContains(t, inventory, "summary.json")
				}
				require.NoError(t, corpus.ValidateVerificationSource(*material, inventory))
				altered := *material
				altered.Connections = []string{"other"}
				err = corpus.ValidateOfficialCapture(altered)
				require.ErrorContains(t, err, "sealed official capture origin differs")
			})
		}
	}
}
