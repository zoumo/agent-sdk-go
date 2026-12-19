package gates

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

func TestPiExtensionPinnedDigestMatchesFrozenSource(t *testing.T) {
	root := repoRoot(t)
	driverDir := filepath.Join(root, "replay", "drivers", "pi", "javascript")
	consts := parseStringConstants(t, filepath.Join(root, "replay", "internal", "corpus", "pi_extension.go"))
	driverPath := filepath.Join(driverDir, "extension.mjs")
	driverText, err := os.ReadFile(driverPath)
	require.NoError(t, err)
	noticePath := filepath.Join(driverDir, "NOTICE")
	noticeText, err := os.ReadFile(noticePath)
	require.NoError(t, err)
	manifest, err := os.ReadFile(filepath.Join(driverDir, "package.json"))
	require.NoError(t, err)
	var pkg struct {
		Files []string `json:"files"`
	}
	require.NoError(t, json.Unmarshal(manifest, &pkg))

	for _, pin := range []struct {
		version, revision, digest, filename, driverConst string
	}{
		{consts["PiVersion"], consts["PiExtensionRevision"], consts["PiExtensionSHA256"], "session.ts", "currentExtension"},
		{consts["pi160Version"], consts["pi160ExtensionRevision"], consts["pi160ExtensionSHA256"], "session-1.6.0.ts", "historicalExtension"},
	} {
		t.Run(pin.driverConst, func(t *testing.T) {
			require.NotEmpty(t, pin.version)
			require.NotEmpty(t, pin.revision)
			require.Contains(t, pkg.Files, "pi-extension/"+pin.filename)
			source, err := os.ReadFile(filepath.Join(driverDir, "pi-extension", pin.filename))
			require.NoError(t, err)
			sum := sha256.Sum256(source)
			require.Equal(t, pin.digest, hex.EncodeToString(sum[:]), pin.filename)

			driver := extractMatch(t, string(driverText), `const `+pin.driverConst+`\s*=\s*\{([^}]*)\}`, driverPath)
			require.Equal(t, pin.version, extractMatch(t, driver, `version:\s*'([^']+)'`, driverPath))
			require.Equal(t, pin.digest, extractMatch(t, driver, `extensionSHA256:\s*'([0-9a-f]{64})'`, driverPath))
			require.Equal(t, pin.revision, extractMatch(t, driver, `extensionRevision:\s*'([0-9a-f]{40})'`, driverPath))

			header := `(?m)^The Pi driver packages the frozen extension used by the Pi ` + regexp.QuoteMeta(pin.version) + ` recordings$`
			notice := extractMatch(t, string(noticeText), header+`((?:\n[^\n]+)+)`, noticePath)
			require.Equal(t, pin.digest, extractMatch(t, notice, `(?m)^SHA-256:\s*([0-9a-f]{64})$`, noticePath))
			require.Equal(t, pin.revision, extractMatch(t, notice, `(?m)^Source revision:\s*([0-9a-f]{40})$`, noticePath))
			require.Contains(t, notice, "/blob/"+pin.revision+"/agent/pi/extensions/session.ts")
		})
	}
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

func extractMatch(t *testing.T, content, pattern, path string) string {
	t.Helper()
	matches := regexp.MustCompile(pattern).FindAllStringSubmatch(content, -1)
	require.Len(t, matches, 1, "expected one match for %s in %s", pattern, path)
	return matches[0][1]
}
