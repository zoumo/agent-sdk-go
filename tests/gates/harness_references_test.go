package gates

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
	"go.yaml.in/yaml/v3"
	"golang.org/x/net/html"
)

func TestHarnessReferences(t *testing.T) {
	require.NoError(t, checkHarness(filepath.Join(repoRoot(t), "harness")))
}

func checkHarness(dir string) error {
	rootInfo, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !rootInfo.IsDir() {
		return fmt.Errorf("%s must be the harness directory", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if _, err := root.Stat(filepath.FromSlash(path)); err != nil {
				return fmt.Errorf("harness/%s: invalid harness symlink: %w", path, err)
			}
		}
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".md", ".markdown", ".tsp", ".html", ".htm", ".svg":
		default:
			return nil
		}
		data, err := fs.ReadFile(root.FS(), path)
		if err != nil {
			return err
		}
		var refs []string
		switch ext {
		case ".tsp":
			refs, err = typeSpecImports(data)
		case ".html", ".htm", ".svg":
			refs, err = htmlReferences(bytes.NewReader(data))
		default:
			refs, err = markdownReferences(data)
		}
		if err != nil {
			return fmt.Errorf("harness/%s: %w", path, err)
		}
		for _, ref := range refs {
			if err := checkHarnessTarget(root, path, ref); err != nil {
				return fmt.Errorf("harness/%s: reference %q: %w", path, ref, err)
			}
		}
		return nil
	})
}

func checkHarnessTarget(root *os.Root, source, ref string) error {
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return err
	}
	if u.IsAbs() || u.Host != "" || strings.HasPrefix(u.Path, "/") || strings.Contains(u.Path, `\`) {
		return errors.New("expected a relative reference inside harness")
	}
	if u.Path == "" { // Same document, possibly with a fragment.
		return nil
	}
	_, err = root.Stat(filepath.Join(filepath.Dir(source), filepath.FromSlash(u.Path)))
	return err
}

var harnessMarkdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	// Preserve raw HTML and URL attributes for inspection. The output is never executed.
	goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
)

func markdownReferences(data []byte) ([]string, error) {
	body := strings.TrimPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\uFEFF")
	var refs []string
	if after, ok := strings.CutPrefix(body, "---\n"); ok {
		header, rest, found := strings.Cut(after+"\n", "\n---\n")
		if !found {
			return nil, errors.New("unterminated YAML frontmatter")
		}
		var metadata struct {
			Sources []struct{ Resource string }
		}
		if err := yaml.Unmarshal([]byte(header), &metadata); err != nil {
			return nil, err
		}
		for _, source := range metadata.Sources {
			refs = append(refs, source.Resource)
		}
		body = rest
	}

	var rendered bytes.Buffer
	ctx := parser.NewContext()
	if err := harnessMarkdown.Convert([]byte(body), &rendered, parser.WithContext(ctx)); err != nil {
		return nil, err
	}
	// Also check declared reference destinations that have no use in the body.
	for _, ref := range ctx.References() {
		refs = append(refs, string(util.URLEscape(ref.Destination(), true)))
	}
	bodyRefs, err := htmlReferences(&rendered)
	return append(refs, bodyRefs...), err
}

func htmlReferences(r io.Reader) ([]string, error) {
	var refs []string
	tokens := html.NewTokenizer(r)
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			if !errors.Is(tokens.Err(), io.EOF) {
				return nil, tokens.Err()
			}
			return refs, nil
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := tokens.Token()
			for _, attr := range tag.Attr {
				switch attr.Key {
				case "href", "xlink:href", "src", "poster":
					refs = append(refs, attr.Val)
				case "data":
					if tag.Data == "object" {
						refs = append(refs, attr.Val)
					}
				case "srcset":
					refs = append(refs, imageCandidates(attr.Val)...)
				}
			}
		}
	}
}

// A srcset URL can contain a comma. Separators follow the URL token or its descriptors.
func imageCandidates(input string) []string {
	const whitespace = " \t\n\r\f"
	var urls []string
	for input = strings.TrimLeft(input, whitespace+","); input != ""; input = strings.TrimLeft(input, whitespace+",") {
		end := strings.IndexAny(input, whitespace)
		if end < 0 {
			end = len(input)
		}
		token := input[:end]
		urls = append(urls, strings.TrimRight(token, ","))
		input = input[end:]
		if !strings.HasSuffix(token, ",") {
			_, input, _ = strings.Cut(input, ",")
		}
	}
	return urls
}

// Tokenize comments and string literals as units so examples and descriptions
// cannot be mistaken for import declarations.
var tspToken = regexp.MustCompile(`(?s:/\*.*?\*/)|//[^\n]*|"""(?s:.*?)"""|"(?:\\.|[^"\\])*"|` + "`[^`]*`" + `|[\pL\pN_$]+|\S`)

func typeSpecImports(data []byte) ([]string, error) {
	var refs []string
	wantPath := false
	for _, token := range tspToken.FindAllString(string(data), -1) {
		if strings.HasPrefix(token, "//") || strings.HasPrefix(token, "/*") {
			continue
		}
		if wantPath {
			path, err := strconv.Unquote(token)
			if err != nil || !strings.HasPrefix(token, `"`) {
				return nil, fmt.Errorf("invalid TypeSpec import %s", token)
			}
			if !strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "../") {
				return nil, fmt.Errorf("TypeSpec import %q must resolve inside harness", path)
			}
			refs = append(refs, path)
		}
		wantPath = token == "import"
	}
	if wantPath {
		return nil, errors.New("missing TypeSpec import target")
	}
	return refs, nil
}

func TestHarnessReferencesExamples(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "harness")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "modules"), 0o755))
	for _, name := range []string{"outside.md", "harness/other page.md", "harness/schema.tsp", "harness/a,b.png"} {
		require.NoError(t, os.WriteFile(filepath.Join(parent, name), nil, 0o600))
	}
	for _, tc := range []struct {
		name string
		body string
		want string // Empty for a valid reference.
	}{
		{"internal relative and anchor", "[section](<../other page.md#section>) and [here](#here)", ""},
		{"internal reference definition", "[x][ref]\n\n[ref]: ../other%20page.md", ""},
		{"srcset URL with comma", "<img srcset='../a,b.png 2x'>", ""},
		{"inline code and fenced example", "`[x](../../outside.md)`\n\n~~~md\n![x](https://example.org/x)\n~~~", ""},
		{"HTML comment", "<!-- <a href='../../outside.md'>outside</a> -->", ""},
		{"Markdown link", "[x](../../outside.md#section)", "outside.md"},
		{"Markdown image", "![x](../../outside.md)", "outside.md"},
		{"reference definition", "[x]:\n  ../../outside.md", "outside.md"},
		{"angle autolink", "<https://example.org/doc>", "example.org"},
		{"GFM bare link", "Read https://example.org/file here.", "example.org"},
		{"root relative link", "[x](/docs/guide.md)", "/docs/guide.md"},
		{"encoded traversal", "[x](%2e%2e/%2e%2e/outside.md)", "outside.md"},
		{"network path", "<img src='//example.org/doc'>", "example.org"},
		{"raw HTML", "<a\n href='../../outside.md'>read</a>", "outside.md"},
		{"responsive image source", "<img srcset='../schema.tsp 1x, ../../outside.md 2x'>", "outside.md"},
		{"YAML source", "---\nsources: [{resource: ../../outside.md}]\n---\n# title", "outside.md"},
		{"internal YAML source", "---\nsources:\n  - resource: '../other page.md'\n---\n# title", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := filepath.Join(dir, "modules", "page.md")
			require.NoError(t, os.WriteFile(page, []byte(tc.body), 0o600))
			err := checkHarness(dir)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "harness/modules/page.md")
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestHarnessReferencesTypeSpec(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "values.tsp"), nil, 0o600))
	file := filepath.Join(dir, "main.tsp")
	valid := `// import "../outside.tsp";
		/* import "@provider/pkg"; */
		const sample = "import \"../outside.tsp\";";
		import /* types */ "./values.tsp";`
	require.NoError(t, os.WriteFile(file, []byte(valid), 0o600))
	require.NoError(t, checkHarness(dir))
	for _, path := range []string{"../outside.tsp", "@provider/pkg", "https://example.org/types.tsp"} {
		require.NoError(t, os.WriteFile(file, fmt.Appendf(nil, "import\n%q;", path), 0o600))
		require.ErrorContains(t, checkHarness(dir), path)
	}
}

func TestHarnessReferencesSymlink(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "harness")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "outside.md"), nil, 0o600))
	require.NoError(t, os.Symlink("../outside.md", filepath.Join(dir, "alias.md")))
	require.ErrorContains(t, checkHarness(dir), "harness/alias.md")
}

func TestHarnessReferencesEmbeddedDocuments(t *testing.T) {
	for _, tc := range []struct{ file, body string }{
		{"diagram.svg", `<svg><use xlink:href="../outside.svg#icon"/></svg>`},
		{"page.html", `<article><a href="../outside.md">Read</a></article>`},
	} {
		t.Run(tc.file, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.body), 0o600))
			require.ErrorContains(t, checkHarness(dir), "harness/"+tc.file)
		})
	}
}
