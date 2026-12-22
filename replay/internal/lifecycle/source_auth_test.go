package lifecycle

import (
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
