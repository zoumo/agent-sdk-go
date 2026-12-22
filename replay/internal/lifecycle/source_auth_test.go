package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func TestResolveSourceAddsOfficialAuthenticationOnlyToItsPlannedCase(t *testing.T) {
	selected, err := resolveSource(PrepareOptions{
		Agent:    "antigravity",
		Case:     "session.resume-with-context",
		Model:    "gemini-helium",
		AuthMode: corpus.AntigravityAuthOfficialLogin,
	})
	require.NoError(t, err)
	require.Equal(t, corpus.AntigravityAuthOfficialLogin, selected.plan["authMode"])
	require.Equal(t, "gemini-helium", selected.plan["model"])
	require.Equal(t, "ordinary-resume", selected.plan["driverProfile"])

	legacy, err := resolveSource(PrepareOptions{Agent: "antigravity", Case: "session.resume-with-context", Model: "gemini-helium"})
	require.NoError(t, err)
	require.NotContains(t, legacy.plan, "authMode")
}

func TestPrepareOfficialLoginSkipsCallerGeminiEnvironmentCapture(t *testing.T) {
	for _, testCase := range []struct {
		name, authMode string
		expected       bool
	}{
		{name: "official login", authMode: corpus.AntigravityAuthOfficialLogin, expected: false},
		{name: "legacy API key", expected: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("GEMINI_API_KEY", "synthetic-caller-gemini-key")
			t.Setenv("GOOGLE_GEMINI_BASE_URL", "http://synthetic.invalid")
			fixtureDir := filepath.Join(t.TempDir(), "fixture")
			fixture, err := Prepare(PrepareOptions{
				FixtureDir: fixtureDir,
				Agent:      "antigravity",
				Case:       "session.resume-with-context",
				Model:      "gemini-helium",
				AuthMode:   testCase.authMode,
			})
			require.NoError(t, err)
			_, statErr := os.Stat(filepath.Join(fixture.ResourceRoot, privateEnvironmentName))
			if testCase.expected {
				require.NoError(t, statErr)
				require.Contains(t, fixture.Routes["record"].RuntimeEnv, "GEMINI_API_KEY")
				require.Contains(t, fixture.Routes["record"].RuntimeEnv, "GOOGLE_GEMINI_BASE_URL")
			} else {
				require.ErrorIs(t, statErr, os.ErrNotExist)
				require.NotContains(t, fixture.Routes["record"].RuntimeEnv, "GEMINI_API_KEY")
				require.NotContains(t, fixture.Routes["record"].RuntimeEnv, "GOOGLE_GEMINI_BASE_URL")
				entries, err := os.ReadDir(fixture.Config)
				require.NoError(t, err)
				require.Empty(t, entries)
			}
		})
	}
}

func TestResolveSourceRejectsAuthenticationOutsideTheOfficialCase(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		options PrepareOptions
		err     string
	}{
		{
			name: "consumer plan",
			options: PrepareOptions{
				Agent: "antigravity", Model: "gemini-helium", AuthMode: corpus.AntigravityAuthOfficialLogin,
				Plan: "/fixture/plan.json",
			},
			err: "belongs to an official case recording",
		},
		{
			name: "other case",
			options: PrepareOptions{
				Agent: "antigravity", Case: "conversation.follow-up", Model: "gemini-helium",
				AuthMode: corpus.AntigravityAuthOfficialLogin,
			},
			err: "belongs only to Antigravity SDK-CASE-044",
		},
		{
			name: "other model",
			options: PrepareOptions{
				Agent: "antigravity", Case: "session.resume-with-context", Model: "group/free-worker",
				AuthMode: corpus.AntigravityAuthOfficialLogin,
			},
			err: "belongs only to Antigravity SDK-CASE-044",
		},
		{
			name: "unknown mode",
			options: PrepareOptions{
				Agent: "antigravity", Case: "session.resume-with-context", Model: "gemini-helium", AuthMode: "fixture",
			},
			err: "unsupported authentication mode",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := resolveSource(testCase.options)
			require.ErrorContains(t, err, testCase.err)
		})
	}
}
