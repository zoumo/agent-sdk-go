package gates

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPiExtensionPinnedDigestMatchesSource(t *testing.T) {
	root := repoRoot(t)
	source, err := os.ReadFile(filepath.Join(root, "agent", "pi", "extensions", "session.ts"))
	require.NoError(t, err)
	sum := sha256.Sum256(source)
	wantSHA := hex.EncodeToString(sum[:])

	corpusFile := filepath.Join(root, "replay", "internal", "corpus", "pi_extension.go")
	consts := parseStringConstants(t, corpusFile)
	corpusSHA := consts["PiExtensionSHA256"]
	corpusRev := consts["PiExtensionRevision"]
	require.NotEmpty(t, corpusRev, "PiExtensionRevision must be defined in %s", corpusFile)
	require.Equal(t, wantSHA, corpusSHA, "agent/pi/extensions/session.ts digest must equal corpus.PiExtensionSHA256")

	driverPath := filepath.Join(root, "replay", "drivers", "pi", "javascript", "extension.mjs")
	driverText, err := os.ReadFile(driverPath)
	require.NoError(t, err)
	require.Equal(t, corpusSHA, extractMatch(t, driverText, `extensionSHA256:\s*'([0-9a-f]{64})'`, driverPath))
	require.Equal(t, corpusRev, extractMatch(t, driverText, `extensionRevision:\s*'([0-9a-f]{40})'`, driverPath))

	noticePath := filepath.Join(root, "replay", "drivers", "pi", "javascript", "NOTICE")
	noticeText, err := os.ReadFile(noticePath)
	require.NoError(t, err)
	require.Equal(t, corpusSHA, extractMatch(t, noticeText, `(?m)^SHA-256:\s*([0-9a-f]{64})$`, noticePath))
	require.Equal(t, corpusRev, extractMatch(t, noticeText, `(?m)^Source revision:\s*([0-9a-f]{40})$`, noticePath))
}

func parseStringConstants(t *testing.T, path string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	require.NoError(t, err)
	values := make(map[string]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for idx, name := range vs.Names {
				if idx >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[idx].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				unquoted, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				values[name.Name] = unquoted
			}
		}
	}
	return values
}

func extractMatch(t *testing.T, content []byte, pattern, path string) string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	match := re.FindSubmatch(content)
	require.Len(t, match, 2, "pattern %s not found in %s", pattern, path)
	return string(match[1])
}
