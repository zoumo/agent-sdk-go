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

func TestProxyEvidence(t *testing.T) {
	t.Run("short password", func(t *testing.T) {
		secrets := CaptureCredentialsFromEnviron([]string{"HTTP_PROXY=http://u:" + "id" + "@proxy.invalid"})
		require.False(t, secrets.Contains([]byte(`{"valid":true}`)))
		require.True(t, secrets.Contains([]byte("password=id")))
		var log bytes.Buffer
		writer, flush := secrets.RedactWriter(&log)
		_, err := io.WriteString(writer, "valid id")
		require.NoError(t, err)
		require.NoError(t, flush(false))
		require.Equal(t, "valid [REDACTED]", log.String())
	})
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		t.Run(name, func(t *testing.T) {
			secrets := CaptureCredentialsFromEnviron([]string{name + "=*"})
			require.False(t, secrets.Contains([]byte(`{"prompt":"2*3"}`)))
		})
	}
	const proxy = "http://u:synthetic%2fpass@proxy.invalid"
	for name, input := range map[string]string{
		"decoded": "synthetic/pass",
		"encoded": "synthetic%2fpass",
		"nested":  strings.ReplaceAll(proxy, "/", `\\\\/`),
	} {
		t.Run(name, func(t *testing.T) {
			secrets := CaptureCredentialsFromEnviron([]string{"https_proxy=" + proxy})
			var log bytes.Buffer
			writer, flush := secrets.RedactWriter(&log)
			tail := strings.Repeat(".", 1024)
			for _, b := range []byte(input + tail) {
				_, err := writer.Write([]byte{b})
				require.NoError(t, err)
			}
			require.True(t, strings.HasPrefix(log.String(), "[REDACTED]"))
			require.NoError(t, flush(false))
			require.Equal(t, "[REDACTED]"+tail, log.String())
			require.True(t, secrets.Contains([]byte(input)))
		})
	}
}

func TestNestedProxyBackslashes(t *testing.T) {
	for _, count := range []int{1, 2} {
		password := "abc" + strings.Repeat("%5C", count) + "def"
		secrets := CaptureCredentialsFromEnviron([]string{"HTTPS_PROXY=http://u:" + password + "@proxy.invalid"})
		plain := "abc" + strings.Repeat("\\", count) + "def"
		inner, err := json.Marshal(plain)
		require.NoError(t, err)
		outer, err := json.Marshal(string(inner))
		require.NoError(t, err)
		var log bytes.Buffer
		writer, flush := secrets.RedactWriter(&log)
		tail := strings.Repeat(".", 1024)
		for _, b := range []byte("abc\\xyz " + plain + " " + string(outer) + tail) {
			_, err := writer.Write([]byte{b})
			require.NoError(t, err)
		}
		const want = "abc\\xyz [REDACTED] \"\\\"[REDACTED]\\\"\""
		require.True(t, strings.HasPrefix(log.String(), want), "%.80s", log.String())
		require.NoError(t, flush(false))
		require.Equal(t, want+tail, log.String())
	}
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
