//go:build ignore

// Check exact test routes without building or starting the packages' tests.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

type testPackage struct {
	Dir          string
	Module       struct{ Dir string }
	TestGoFiles  []string
	XTestGoFiles []string
}

func main() {
	if err := checkSelection(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Test selection:", err)
		os.Exit(1)
	}
}

func checkSelection(args []string) error {
	list := []string{"list", "-p=1", "-json=Dir,Module,TestGoFiles,XTestGoFiles"}
	if len(args) == 0 || (args[0] != "normal" && args[0] != "race") {
		return errors.New("expected normal or race mode")
	}
	if args[0] == "race" {
		list = append(list, "-race")
	}
	args = args[1:]
	only := len(args) > 0 && args[0] == "--only"
	if only {
		args = args[1:]
	}
	packages, routes, err := parseRoutes(args)
	if err != nil {
		return err
	}
	goCommand := os.Getenv("GO")
	if goCommand == "" {
		goCommand = "go"
	}
	cmd := exec.Command(goCommand, append(list, packages...)...)
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("list test packages: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var pkg testPackage
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		dir, err := filepath.Rel(pkg.Module.Dir, pkg.Dir)
		if err != nil {
			return err
		}
		path := "./" + filepath.ToSlash(dir)
		registered, ok := routes[path]
		if !ok {
			return fmt.Errorf("go list returned an unregistered package: %s", path)
		}
		names, err := runnableTests(pkg)
		if err != nil {
			return err
		}
		for _, name := range registered {
			switch names[name] {
			case 0:
				return fmt.Errorf("%s: %s is not runnable in the selected test files", path, name)
			case 1:
				delete(names, name)
			default:
				return fmt.Errorf("%s: %s has multiple runnable declarations", path, name)
			}
		}
		if only && len(names) > 0 {
			return fmt.Errorf("%s: new tests belong in a layer's test directory", path)
		}
		if !only && len(names) == 0 {
			return fmt.Errorf("%s: no tests remain for the package's default layer", path)
		}
		delete(routes, path)
	}
	for _, path := range packages {
		if _, ok := routes[path]; ok {
			return fmt.Errorf("%s: missing from go list", path)
		}
	}
	return nil
}

func parseRoutes(args []string) ([]string, map[string][]string, error) {
	var packages []string
	routes := make(map[string][]string)
	var path string
	var seen map[string]bool
	for _, arg := range args {
		if strings.HasPrefix(arg, "./") {
			if _, ok := routes[arg]; ok {
				return nil, nil, fmt.Errorf("%s: duplicate package registration", arg)
			}
			path = arg
			packages = append(packages, path)
			routes[path] = nil
			seen = make(map[string]bool)
			continue
		}
		if path == "" || !token.IsIdentifier(arg) {
			return nil, nil, fmt.Errorf("expected a package or an exact test name, got %q", arg)
		}
		if seen[arg] {
			return nil, nil, fmt.Errorf("%s: duplicate registration for %s", path, arg)
		}
		seen[arg] = true
		routes[path] = append(routes[path], arg)
	}
	if len(packages) == 0 {
		return nil, nil, errors.New("expected at least one registered package")
	}
	for _, path := range packages {
		if len(routes[path]) == 0 {
			return nil, nil, fmt.Errorf("%s: empty test selection", path)
		}
	}
	return packages, routes, nil
}

func runnableTests(pkg testPackage) (map[string]int, error) {
	names := make(map[string]int)
	for _, name := range append(pkg.TestGoFiles, pkg.XTestGoFiles...) {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(pkg.Dir, name), nil,
			parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			name := fn.Name.Name
			if name != "TestMain" && (goTestName(name, "Test") || goTestName(name, "Fuzz")) {
				names[name]++
			}
		}
		for _, example := range doc.Examples(file) {
			if example.Output != "" || example.EmptyOutput {
				names["Example"+example.Name]++
			}
		}
	}
	return names, nil
}

func goTestName(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	first, _ := utf8.DecodeRuneInString(suffix)
	return ok && !unicode.IsLower(first)
}
