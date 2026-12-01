package replay

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityACPStrictDuplex(t *testing.T) {
	frames := []string{
		`>{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"acp-session","prompt":[]}}`,
		`<{"jsonrpc":"2.0","id":1,"method":"elicitation/create","params":{"message":"Choose"}}`,
		`>{"jsonrpc":"2.0","id":1,"result":{"action":"accept","content":{"q1":"2"}}}`,
		`<{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"acp-session"}}`,
		`>{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"acp-session"}}`,
		`<{"jsonrpc":"2.0","id":1,"result":{"stopReason":"cancelled"}}`, //nolint:misspell // ACP stop-reason spelling.
	}
	prompt := strings.Replace(frames[0][1:], `"id":1`, `"id":"live-request"`, 1)
	answer, cancel := frames[2][1:], frames[4][1:]
	input := strings.Join([]string{prompt, answer, cancel, ""}, "\n")
	output, consumed, err := exercise(t, "antigravity", frames, input, "")
	require.NoError(t, err)
	assert.True(t, consumed)
	assert.Equal(t, strings.Join([]string{
		frames[1][1:], frames[3][1:], strings.Replace(frames[5][1:], `"id":1`, `"id":"live-request"`, 1), "",
	}, "\n"), output)

	for _, test := range []struct {
		name      string
		input     string
		diagnosis string
	}{
		{"request out of order", cancel + "\n", "frame kind mismatch"},
		{"notification out of order", prompt + "\n" + cancel + "\n" + answer + "\n", "frame kind mismatch"},
		{"different parameters", strings.Replace(input, `"prompt":[]`, `"prompt":[null]`, 1), "client mismatch"},
		{"wrong reverse reply id", strings.Replace(input, answer, strings.Replace(answer, `"id":1`, `"id":2`, 1), 1), "client mismatch"},
		{"premature EOF", prompt + "\n", "early client EOF"},
		{"unconsumed cancel", prompt + "\n" + answer + "\n", "early client EOF"},
		{"unterminated NDJSON", strings.TrimSuffix(input, "\n"), "unterminated ACP frame"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, completed, err := exercise(t, "antigravity", frames, test.input, "")
			require.ErrorContains(t, err, test.diagnosis)
			assert.False(t, completed)
		})
	}
	_, consumed, err = exercise(t, "antigravity", frames[:2], prompt+"\n", "")
	require.ErrorContains(t, err, "unfinished protocol requests")
	assert.False(t, consumed)
}
