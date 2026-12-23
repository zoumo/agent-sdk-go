package tool

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type shortLogWriter struct {
	bytes.Buffer
}

func (writer *shortLogWriter) Write(data []byte) (int, error) {
	return writer.Buffer.Write(data[:min(len(data), 3)])
}

func TestCaptureCredentialRedactionAcrossChunksAndShortWrites(t *testing.T) {
	const proxy = "http://synthetic-user:log-secret@proxy.invalid:8181/?edge=a&port=b"
	const token = "synthetic-api-token-value"
	credentials := CaptureCredentialsFromEnviron([]string{"HTTPS_PROXY=" + proxy, "AUTH_TOKEN=" + token, "UNRELATED=stable"})
	encoded, err := json.Marshal(proxy)
	require.NoError(t, err)
	var log shortLogWriter
	writer, flush := credentials.RedactWriter(&log)
	input := "literal=" + proxy + "\nescaped=" + string(encoded) + "\nslash=" + strings.ReplaceAll(string(encoded), "/", `\/`) +
		"\ntoken=" + token + "\nkeep=stable\n"
	for offset := range len(input) {
		n, err := writer.Write([]byte(input[offset : offset+1]))
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	require.NoError(t, flush(false))
	require.Equal(t, "literal=[REDACTED]\nescaped=\"[REDACTED]\"\nslash=\"[REDACTED]\"\ntoken=[REDACTED]\nkeep=stable\n", log.String())
}

func TestCaptureCredentialsDiscardIncompleteMatch(t *testing.T) {
	const proxy = "http://synthetic.invalid/?edge=a&port=b"
	credentials := NewCaptureCredentials([]string{proxy})
	for _, suffix := range []string{"http://synthetic.invalid/?edge=a", `http:\/\/synthetic.invalid/?edge=a\u00`} {
		const clean = "ordinary output: "
		input := clean + suffix
		require.Equal(t, clean, string(credentials.TrimIncompleteMatch([]byte(input))))

		var log bytes.Buffer
		writer, flush := credentials.RedactWriter(&log)
		_, err := io.WriteString(writer, input)
		require.NoError(t, err)
		require.NoError(t, flush(true))
		require.Equal(t, clean, log.String())
	}
	require.Equal(t, "ordinary output", string(credentials.TrimIncompleteMatch([]byte("ordinary output"))))
}
