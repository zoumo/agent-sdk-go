package gates

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.yaml.in/yaml/v3"
	"golang.org/x/net/html"
)

func TestHarnessReferences(t *testing.T) {
	require.NoError(t, checkHarness(t.Context(), filepath.Join(repoRoot(t), "harness"), nil))
}

func checkHarness(ctx context.Context, dir string, gitEnv []string) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s must be the harness directory", root)
	}
	// Let Git apply the same nested ignore rules and exceptions as git status.
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "*.md")
	cmd.Env = gitEnv
	list, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("list harness Markdown in %s: %w", root, err)
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer files.Close()
	md := goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()
	for raw := range bytes.SplitSeq(list, []byte{0}) {
		name := string(raw)
		if name == "" || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
			continue
		}
		entry, err := files.Lstat(name)
		if errors.Is(err, os.ErrNotExist) { // Tracked file deleted from the worktree.
			continue
		}
		if err != nil {
			return err
		}
		if !entry.Mode().IsRegular() {
			continue
		}
		data, err := files.ReadFile(name)
		if err != nil {
			return err
		}
		if err := checkMarkdown(md, root, filepath.Join(root, name), data); err != nil {
			return err
		}
	}
	return nil
}

func checkMarkdown(md parser.Parser, root, source string, data []byte) error {
	body, sources := splitFrontmatter(data)
	for _, raw := range sources {
		if err := checkTarget(root, source, raw, raw); err != nil {
			return err
		}
	}

	// Goldmark preserves the source spelling of Markdown destinations.
	check := func(raw []byte) error {
		return checkTarget(root, source, string(raw), string(util.URLEscape(raw, true)))
	}
	ctx := parser.NewContext()
	doc := md.Parse(text.NewReader(body), parser.WithContext(ctx))
	for _, ref := range ctx.References() {
		if err := check(ref.Destination()); err != nil {
			return err
		}
	}
	return ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n := node.(type) {
			case *ast.Link:
				return ast.WalkContinue, check(n.Destination)
			case *ast.Image:
				return ast.WalkContinue, check(n.Destination)
			case *ast.AutoLink:
				return ast.WalkContinue, check(n.URL(body))
			case *ast.RawHTML:
				return ast.WalkContinue, checkHTML(root, source, n.Segments.Value(body))
			case *ast.HTMLBlock:
				raw := n.Lines().Value(body)
				if n.HasClosure() {
					raw = append(raw, n.ClosureLine.Value(body)...)
				}
				return ast.WalkContinue, checkHTML(root, source, raw)
			}
		}
		return ast.WalkContinue, nil
	})
}

func checkHTML(root, source string, raw []byte) error {
	tokens := html.NewTokenizer(bytes.NewReader(raw))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return nil
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := tokens.Token()
			for _, attr := range tag.Attr {
				if tag.Data == "a" && attr.Key == "href" || tag.Data == "img" && attr.Key == "src" {
					if err := checkTarget(root, source, attr.Val, attr.Val); err != nil {
						return err
					}
				}
			}
		}
	}
}

func splitFrontmatter(data []byte) ([]byte, []string) {
	body := strings.TrimPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\uFEFF")
	header, ok := strings.CutPrefix(body, "---\n")
	if !ok {
		return []byte(body), nil
	}
	header, rest, found := strings.Cut(header+"\n", "\n---\n")
	if !found {
		return []byte(body), nil
	}

	// Other fields and source shapes have no bearing on the directory boundary.
	var metadata struct {
		Sources any
	}
	_ = yaml.Unmarshal([]byte(header), &metadata)
	sources, list := metadata.Sources.([]any)
	if !list {
		sources = []any{metadata.Sources} // OKF also accepts a single source.
	}
	var refs []string
	for _, item := range sources {
		fields, _ := item.(map[string]any)
		if resource, ok := fields["resource"].(string); ok {
			refs = append(refs, resource)
		}
	}
	return []byte(rest), refs
}

func checkTarget(root, source, raw, destination string) error {
	target := localPath(root, destination)
	if target == "" {
		return nil
	}
	target = filepath.FromSlash(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(source), target)
	}
	if _, escapes := resolveTarget(root, target, make(map[string]bool)); escapes {
		return fmt.Errorf("%s: link %q resolves outside harness", source, raw)
	}
	return nil
}

func localPath(root, destination string) string {
	u, err := url.Parse(strings.TrimSpace(destination))
	if err != nil {
		return ""
	}
	if u.Scheme == "file" {
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return ""
		}
		if u.Opaque != "" { // file:relative/path
			target, _ := url.PathUnescape(u.Opaque)
			return target
		}
		return u.Path
	}
	if u.Scheme != "" || u.Host != "" {
		return ""
	}
	if strings.HasPrefix(u.Path, "/") {
		// OKF resolves a leading slash from the bundle root.
		return filepath.Join(root, filepath.FromSlash(u.Path))
	}
	return u.Path
}

// Resolve the existing symlinks in a path without requiring its target to exist.
func resolveTarget(root, target string, visiting map[string]bool) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(rel) {
		return target, true
	}
	current := root
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		link, err := os.Readlink(current)
		if err != nil {
			continue
		}
		if visiting[current] {
			return "", false // A cycle has no resolved target.
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(current), link)
		}
		visiting[current] = true
		resolved, escapes := resolveTarget(root, link, visiting)
		delete(visiting, current)
		if escapes || resolved == "" {
			return resolved, escapes
		}
		current = resolved
	}
	return current, false
}

func TestHarnessReferencesBoundaries(t *testing.T) {
	cases := []struct {
		name, source, markdown, outside string
	}{
		{"root link", "root.md", "[guide](../outside.md)", "../outside.md"},
		{"nested link", "a/b/page.md", "[guide](../../../outside.md#heading)", "../../../outside.md#heading"},
		{"image", "a/page.md", "![diagram](../../outside.svg)", "../../outside.svg"},
		{"reference", "a/page.md", "[guide][doc]\n\n[doc]: ../../guide.md", "../../guide.md"},
		{"unused definition", "a/page.md", "[doc]: ../../unused.md", "../../unused.md"},
		{"footnote", "root.md", "Design[^ref].\n\n[^ref]: See [guide](../outside.md).", "../outside.md"},
		{"image definition", "a/page.md", "![drawing][img]\n\n[img]: ../../photo.png", "../../photo.png"},
		{"code label", "root.md", "[`go build`](../build.md)", "../build.md"},
		{"encoded path", "root.md", "[guide](%2e%2e/a%20b.md)", "%2e%2e/a%20b.md"},
		{"inline HTML", "a/page.md", "See <a href='../../outside.md'>guide</a>.", "../../outside.md"},
		{"block HTML", "a/page.md", "<div>\n<img src=\"../../image.png\" />\n</div>", "../../image.png"},
		{"source", "a/page.md", "---\r\nsources:\r\n  - resource: ../../outside.md\r\n---\r\n", "../../outside.md"},
		{"single source", "a/page.md", "---\nsources: {resource: ../../outside.md}\n---", "../../outside.md"},
		{"mixed source shapes", "root.md", "---\nsources: [42, {}, {resource: ../outside.md}]\n---", "../outside.md"},
		{"bundle-root relative", "a/b/page.md", "[x](/other/page.md)", ""},
		{"bundle-root escape", "a/b/page.md", "[x](/../outside.md)", "/../outside.md"},
		{"absolute file URL", "root.md", "[x](file:///outside.md)", "file:///outside.md"},
		{"local file URL", "root.md", "[guide](file:../guide.md)", "file:../guide.md"},
		{"allowed links", "a/b/page.md", `---
sources:
  - resource: https://example.invalid/spec
  - resource: 项目负责人讨论记录
  - resource: ../../missing.md#unknown
  - resource: "#unknown"
  - resource: ["../../../../not-a-link"]
unrelated: ../../../not-a-source
---
[neighbor](sibling.md#unknown) [parent](../../missing.md) [fragment](#unknown)
[URL](https://example.invalid/a) [mail](mailto:dev@example.invalid) ![image](//example.invalid/image.png)
<a href="../guide.md">Guide</a>
`, ""},
		{"code examples", "root.md", "    [indent](../x)\n\n```md\n[ref]: ../y\n<a href='../html'>doc</a>\n```\n\n`![inline](../z)`", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := newHarness(t)
			source := filepath.Join(root, tc.source)
			require.NoError(t, os.MkdirAll(filepath.Dir(source), 0o755))
			require.NoError(t, os.WriteFile(source, []byte(tc.markdown), 0o600))
			err := checkHarness(t.Context(), root, fixtureGitEnv())
			if tc.outside == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, source)
			require.ErrorContains(t, err, tc.outside)
		})
	}
}

func TestHarnessReferencesOnlyMarkdown(t *testing.T) {
	root := newHarness(t)
	for _, ext := range []string{".tsp", ".html", ".svg", ".json", ".go", ".markdown"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "source"+ext), []byte("[example](../outside)"), 0o600))
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	require.NoError(t, os.WriteFile(outside, []byte("[guide](../outside)"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "alias.md")))
	require.NoError(t, checkHarness(t.Context(), root, fixtureGitEnv()))
}

func TestHarnessReferencesSymlinkTargets(t *testing.T) {
	root := newHarness(t)
	require.NoError(t, os.Mkdir(filepath.Join(root, "nested"), 0o755))
	require.NoError(t, os.Symlink("nested", filepath.Join(root, "inside")))
	require.ErrorContains(t, checkHarness(t.Context(), filepath.Join(root, "inside"), fixtureGitEnv()), "must be the harness directory")
	require.NoError(t, os.Symlink("../absent", filepath.Join(root, "outside")))
	source := filepath.Join(root, "page.md")
	require.NoError(t, os.WriteFile(source, []byte("[x](inside/missing.md)"), 0o600))
	require.NoError(t, checkHarness(t.Context(), root, fixtureGitEnv()))
	require.NoError(t, os.WriteFile(source, []byte("[x](outside/missing.md)"), 0o600))
	require.ErrorContains(t, checkHarness(t.Context(), root, fixtureGitEnv()), "outside/missing.md")
}

func fixtureGitEnv() []string {
	return append(os.Environ(), "GIT_TRACE2=0", "GIT_TRACE2_PERF=0", "GIT_TRACE2_EVENT=0")
}

func newHarness(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "git", "init", "-q", repo)
	cmd.Env = fixtureGitEnv()
	require.NoError(t, cmd.Run())
	root := filepath.Join(repo, "harness")
	require.NoError(t, os.Mkdir(root, 0o755))
	return root
}

func TestHarnessReferencesGitIgnores(t *testing.T) {
	root := newHarness(t)
	page := []byte("[guide](../outside.md)")
	require.NoError(t, os.WriteFile(filepath.Join(root, "tracked.md"), page, 0o600))
	cmd := exec.CommandContext(t.Context(), "git", "-C", root, "add", "--", "tracked.md")
	cmd.Env = fixtureGitEnv()
	require.NoError(t, cmd.Run())
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.md\nnode_modules/\n!keep.md\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "ignored.md"), page, 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "node_modules"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "node_modules", "keep.md"), []byte("[guide](../../outside.md)"), 0o600))
	require.ErrorContains(t, checkHarness(t.Context(), root, fixtureGitEnv()), "tracked.md")
	require.NoError(t, os.Remove(filepath.Join(root, "tracked.md")))
	require.NoError(t, checkHarness(t.Context(), root, fixtureGitEnv()))
	require.NoError(t, os.WriteFile(filepath.Join(root, "keep.md"), page, 0o600))
	require.ErrorContains(t, checkHarness(t.Context(), root, fixtureGitEnv()), "keep.md")
}
