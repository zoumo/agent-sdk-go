package tool

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var recordingProxyEnvironmentNames = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"http_proxy", "https_proxy", "all_proxy", "no_proxy",
}

func RecordingProxyEnvironmentNames() []string {
	return slices.Clone(recordingProxyEnvironmentNames)
}

func IsRecordingProxyEnvironmentName(name string) bool {
	return slices.Contains(recordingProxyEnvironmentNames, name)
}

func CaptureEnvironmentCredentials(env map[string]string) []string {
	var values []string
	for name, value := range env {
		if value == "" {
			continue
		}
		if IsRecordingProxyEnvironmentName(name) {
			if strings.EqualFold(name, "NO_PROXY") && strings.TrimSpace(value) == "*" {
				continue
			}
			values = append(values, value)
			if raw := proxyPassword(value); raw != "" {
				values = append(values, raw)
				if decoded, err := url.PathUnescape(raw); err == nil && decoded != raw {
					values = append(values, decoded)
				}
			}
		} else if strings.Contains(name, "TOKEN") || strings.Contains(name, "KEY") {
			values = append(values, value)
		}
	}
	return values
}

func proxyPassword(value string) string {
	if _, rest, ok := strings.Cut(value, "://"); ok {
		value = rest
	}
	if end := strings.IndexAny(value, "/?#"); end >= 0 {
		value = value[:end]
	}
	if at := strings.LastIndexByte(value, '@'); at >= 0 {
		_, password, _ := strings.Cut(value[:at], ":")
		return password
	}
	return ""
}

func CaptureCredentialsFromEnviron(environ []string) CaptureCredentials {
	env := make(map[string]string, len(environ))
	for _, entry := range environ {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	return NewCaptureCredentials(CaptureEnvironmentCredentials(env))
}

type CaptureCredentials struct {
	patterns   map[byte][]string
	shortProxy map[string]bool
	maxWire    int
}

// Four outer JSON strings can double an escape's leading backslash four times.
const maxEscapeSlashes = 1 << 4

func NewCaptureCredentials(values []string) CaptureCredentials {
	secrets := CaptureCredentials{patterns: make(map[byte][]string), shortProxy: make(map[string]bool)}
	for _, value := range values {
		if value == "" {
			continue
		}
		// Short passwords often occur inside protocol words. Match them as tokens.
		if raw := proxyPassword(value); raw != "" {
			decoded, _ := url.PathUnescape(raw)
			for _, password := range []string{raw, decoded} {
				if len(password) > 0 && len(password) < 4 {
					secrets.shortProxy[password] = true
				}
			}
		}
		patterns := secrets.patterns[value[0]]
		if !slices.Contains(patterns, value) {
			secrets.patterns[value[0]] = append(patterns, value)
			secrets.maxWire = max(secrets.maxWire, (maxEscapeSlashes+5)*len(value))
		}
	}
	return secrets
}

func (secrets CaptureCredentials) Empty() bool {
	return secrets.maxWire == 0
}

func (secrets CaptureCredentials) Contains(data []byte) bool {
	return secrets.contains(data, 0)
}

func (secrets CaptureCredentials) contains(data []byte, depth int) bool {
	for _, patterns := range secrets.patterns {
		for _, pattern := range patterns {
			if !secrets.shortProxy[pattern] && bytes.Contains(data, []byte(pattern)) {
				return true
			}
		}
	}
	escapedData := bytes.ContainsRune(data, '\\')
	if secrets.Empty() || (!escapedData && len(secrets.shortProxy) == 0) {
		return false
	}
	for offset := range data {
		if matched, _ := secrets.match(data, offset, 0); matched != 0 {
			return true
		}
	}
	if !escapedData || depth >= 4 {
		return false
	}
	for {
		start := bytes.IndexByte(data, '"')
		if start < 0 {
			return false
		}
		data = data[start:]
		end, escaped := jsonStringEnd(data)
		if end < 0 {
			return false
		}
		if escaped {
			var decoded string
			if err := json.Unmarshal(data[:end+1], &decoded); err == nil && secrets.contains([]byte(decoded), depth+1) {
				return true
			}
		}
		data = data[end+1:]
	}
}

func (secrets CaptureCredentials) TrimIncompleteMatch(data []byte) []byte {
	for offset := max(0, len(data)-secrets.maxWire+1); offset < len(data); offset++ {
		if _, incomplete := secrets.match(data, offset, 0); incomplete {
			return data[:offset]
		}
	}
	return data
}

func wordByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func (secrets CaptureCredentials) match(buffer []byte, offset int, previous byte) (size int, incomplete bool) {
	if offset > 0 {
		previous = buffer[offset-1]
	}
	data := buffer[offset:]
	for _, pattern := range secrets.patterns[data[0]] {
		if secrets.shortProxy[pattern] {
			continue
		}
		if bytes.HasPrefix(data, []byte(pattern)) {
			size = max(size, len(pattern))
		} else if bytes.HasPrefix([]byte(pattern), data) {
			incomplete = true
		}
	}
	first := data[0]
	if first == '\\' {
		decoded, width, partial := jsonEscape(data)
		if width == 0 {
			return size, incomplete || partial
		}
		var encoded [utf8.UTFMax]byte
		utf8.EncodeRune(encoded[:], decoded)
		first = encoded[0]
	}
	for _, pattern := range secrets.patterns[first] {
		matched, partial := jsonEncodedPrefix(data, pattern)
		if secrets.shortProxy[pattern] && (wordByte(previous) || matched < len(data) && wordByte(data[matched])) {
			continue
		}
		size = max(size, matched)
		incomplete = incomplete || partial
	}
	return size, incomplete
}

func jsonEncodedPrefix(data []byte, pattern string) (size int, incomplete bool) {
	size, incomplete = jsonPrefixAtWidth(data, pattern, 2)
	if !strings.Contains(pattern, "\\") || !bytes.Contains(data, []byte("\\\\")) {
		return size, incomplete
	}
	// Each JSON layer doubles every literal backslash, including adjacent ones.
	for width := 4; width <= maxEscapeSlashes; width *= 2 {
		n, partial := jsonPrefixAtWidth(data, pattern, width)
		size = max(size, n)
		incomplete = incomplete || partial
	}
	return size, incomplete
}

func jsonPrefixAtWidth(data []byte, pattern string, slashWidth int) (size int, incomplete bool) {
	offset, matched := 0, 0
	for offset < len(data) && matched < len(pattern) {
		if data[offset] != '\\' {
			if data[offset] != pattern[matched] {
				return 0, false
			}
			offset++
			matched++
			continue
		}
		if pattern[matched] == '\\' && slashWidth > 2 {
			for range slashWidth {
				if offset == len(data) {
					return 0, true
				}
				if data[offset] != '\\' {
					return 0, false
				}
				offset++
			}
			matched++
			continue
		}
		if pattern[matched] != '\\' {
			start := offset
			for offset < len(data) && data[offset] == '\\' && offset-start < maxEscapeSlashes {
				offset++
			}
			if offset == len(data) {
				return 0, true
			}
			offset--
		}
		decoded, width, partial := jsonEscape(data[offset:])
		if width == 0 {
			return 0, partial
		}
		var encoded [utf8.UTFMax]byte
		count := utf8.EncodeRune(encoded[:], decoded)
		if !strings.HasPrefix(pattern[matched:], string(encoded[:count])) {
			return 0, false
		}
		offset += width
		matched += count
	}
	if matched != len(pattern) {
		return 0, true
	}
	return offset, false
}

func jsonEscape(data []byte) (decoded rune, width int, incomplete bool) {
	if len(data) < 2 {
		return 0, 0, true
	}
	switch data[1] {
	case '"', '\\', '/':
		return rune(data[1]), 2, false
	case 'b':
		return '\b', 2, false
	case 'f':
		return '\f', 2, false
	case 'n':
		return '\n', 2, false
	case 'r':
		return '\r', 2, false
	case 't':
		return '\t', 2, false
	case 'u':
		return jsonUnicodeEscape(data)
	default:
		return 0, 0, false
	}
}

func jsonUnicodeEscape(data []byte) (decoded rune, width int, incomplete bool) {
	if len(data) < 6 {
		return 0, 0, true
	}
	value, err := strconv.ParseUint(string(data[2:6]), 16, 16)
	if err != nil {
		return 0, 0, false
	}
	if decoded := rune(value); !utf16.IsSurrogate(decoded) {
		return decoded, 6, false
	}
	if len(data) < 8 {
		return 0, 0, len(data) == 6 || data[6] == '\\'
	}
	if data[6] != '\\' || data[7] != 'u' {
		return 0, 0, false
	}
	if len(data) < 12 {
		return 0, 0, true
	}
	second, err := strconv.ParseUint(string(data[8:12]), 16, 16)
	if err != nil {
		return 0, 0, false
	}
	if decoded := utf16.DecodeRune(rune(value), rune(second)); decoded != utf8.RuneError {
		return decoded, 12, false
	}
	return 0, 0, false
}

func jsonStringEnd(data []byte) (int, bool) {
	escaped := false
	for index := 1; index < len(data); index++ {
		switch data[index] {
		case '\\':
			escaped = true
			index++
		case '"':
			return index, escaped
		}
	}
	return -1, escaped
}

func (secrets CaptureCredentials) RedactWriter(destination io.Writer) (io.Writer, func(truncated bool) error) {
	if secrets.Empty() {
		return destination, func(bool) error { return nil }
	}
	writer := &credentialRedactor{secrets: secrets, destination: destination}
	return writer, func(truncated bool) error {
		tail := writer.pending
		if truncated {
			tail = secrets.TrimIncompleteMatch(tail)
		}
		return writer.flush(len(tail))
	}
}

type credentialRedactor struct {
	secrets     CaptureCredentials
	destination io.Writer
	pending     []byte
	previous    byte
}

func (writer *credentialRedactor) Write(data []byte) (int, error) {
	writer.pending = append(writer.pending, data...)
	return len(data), writer.flush(len(writer.pending) - writer.secrets.maxWire + 1)
}

func (writer *credentialRedactor) flush(end int) error {
	if end <= 0 {
		return nil
	}
	var clean []byte
	offset, start := 0, 0
	for offset < end {
		matched, _ := writer.secrets.match(writer.pending, offset, writer.previous)
		if matched == 0 {
			offset++
			continue
		}
		clean = append(clean, writer.pending[start:offset]...)
		clean = append(clean, "[REDACTED]"...)
		offset += matched
		start = offset
	}
	clean = append(clean, writer.pending[start:offset]...)
	writer.previous = writer.pending[offset-1]
	writer.pending = append(writer.pending[:0], writer.pending[offset:]...)
	for len(clean) != 0 {
		written, err := writer.destination.Write(clean)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		clean = clean[written:]
	}
	return nil
}
