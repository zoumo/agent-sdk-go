package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/recording"
)

func TestRawArtifactWriteFailureRetainsFailedEvidence(t *testing.T) {
	dir := t.TempDir()
	journal, err := openJournal(Options{Output: dir}, time.Now())
	require.NoError(t, err)
	// Close the recording descriptor to force a storage failure independently of
	// forwarding. A frame that cannot be recorded must never be forwarded as if
	// the capture were complete.
	require.NoError(t, journal.raw.Close())
	ordinal, err := journal.frame(recording.ClientToServer, []byte(`{"unknown":1e+09}`))
	require.Error(t, err)
	assert.EqualValues(t, 1, ordinal)
	assert.EqualValues(t, 0, journal.frames)
	report := recording.TransportReport{Version: 1, Reason: "transport-error", CleanupComplete: true}
	require.Error(t, journal.finish(&report, recording.NativeIdentity{}, err))
	var persisted recording.TransportReport
	data, err := os.ReadFile(filepath.Join(dir, "transport.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &persisted))
	assert.Equal(t, "failed", persisted.CaptureStatus)
	assert.Contains(t, persisted.Error, "c2s frame 1")
	var manifest recording.Manifest
	data, err = os.ReadFile(filepath.Join(dir, "manifest.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &manifest))
	assert.Equal(t, "failed", manifest.CaptureStatus)
	for name, hash := range manifest.Files {
		data, err = os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, hash, recording.Hash(data))
	}
}

func TestPortableAntigravityRewritesStderrAndUpdatesByteCount(t *testing.T) {
	dir := t.TempDir()
	localPath := `/Users/example/work "quoted"/project`
	replacement := `/replay/work "quoted"`
	journal, err := openJournal(Options{
		Output:              dir,
		PortableAntigravity: true,
		PathAliases:         map[string]string{localPath: replacement},
	}, time.Now())
	require.NoError(t, err)

	encodedLocal, err := json.Marshal(localPath)
	require.NoError(t, err)
	_, err = journal.frame(recording.ClientToServer, []byte(`{"cwd":`+string(encodedLocal)+`}`))
	require.NoError(t, err)
	r, w, err := os.Pipe()
	require.NoError(t, err)
	_, err = w.WriteString("path=" + localPath + "\njson=" + string(encodedLocal) + "\n")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, journal.copyStderr(r))
	require.NoError(t, r.Close())

	report := recording.TransportReport{Version: 1, Reason: "clean-exit", CleanupComplete: true}
	require.NoError(t, journal.finish(&report, recording.NativeIdentity{}, nil))

	rewrittenStderr, err := os.ReadFile(filepath.Join(dir, "stderr.raw"))
	require.NoError(t, err)
	encodedReplacement, err := json.Marshal(replacement)
	require.NoError(t, err)
	wantStderr := "path=" + replacement + "\njson=" + string(encodedReplacement) + "\n"
	assert.Equal(t, wantStderr, string(rewrittenStderr))
	assert.EqualValues(t, len(rewrittenStderr), report.StderrBytes)

	var persisted recording.TransportReport
	data, err := os.ReadFile(filepath.Join(dir, "transport.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &persisted))
	assert.EqualValues(t, len(rewrittenStderr), persisted.StderrBytes)

	rawLog, err := os.ReadFile(filepath.Join(dir, "raw.jsonl"))
	require.NoError(t, err)
	assert.True(t, json.Valid(rawLog), "rewritten raw.jsonl must remain valid JSON: %s", rawLog)
	assert.Contains(t, string(rawLog), `{"cwd":`+string(encodedReplacement)+`}`)

	var manifest recording.Manifest
	data, err = os.ReadFile(filepath.Join(dir, "manifest.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &manifest))
	assert.Equal(t, recording.Hash(rewrittenStderr), manifest.Files["stderr.raw"])
}
