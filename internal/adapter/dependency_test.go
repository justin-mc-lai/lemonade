package adapter_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

func TestAdapterDependencyBoundary(t *testing.T) {
	fset := token.NewFileSet()
	dirs := []string{".", "../../adapters/codex", "../../adapters/claude", "../../adapters/opencode"}
	forbidden := []string{
		"database/sql", "modernc.org/sqlite", "internal/store", "internal/eventstore",
		"internal/runtime", "internal/command", "internal/approval", "internal/keystore",
		"internal/protocol", "internal/control", "internal/localapi",
	}
	allowedInternal := map[string]bool{
		"github.com/lemonade-app/lemonade/internal/adapter": true,
		"github.com/lemonade-app/lemonade/internal/domain":  true,
	}
	parsedAny := false
	for _, dir := range dirs {
		pkgs, err := parser.ParseDir(fset, dir, func(fi os.FileInfo) bool {
			return !strings.HasSuffix(fi.Name(), "_test.go")
		}, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", dir, err)
		}
		for _, pkg := range pkgs {
			parsedAny = true
			for name, file := range pkg.Files {
				for _, imp := range file.Imports {
					path := strings.Trim(imp.Path.Value, `"`)
					for _, bad := range forbidden {
						if path == bad || strings.HasPrefix(path, bad) {
							t.Errorf("%s imports forbidden package %q", name, path)
						}
					}
					if strings.Contains(path, "sqlite") {
						t.Errorf("%s imports sqlite package %q", name, path)
					}
					first := path
					if idx := strings.IndexByte(path, '/'); idx >= 0 {
						first = path[:idx]
					}
					if strings.Contains(first, ".") && !allowedInternal[path] {
						t.Errorf("%s imports non-allowlisted package %q", name, path)
					}
				}
				ast.Inspect(file, func(n ast.Node) bool {
					if sel, ok := n.(*ast.SelectorExpr); ok {
						if id, ok := sel.X.(*ast.Ident); ok && id.Name == "sql" {
							t.Errorf("%s references sql package", name)
						}
					}
					return true
				})
			}
		}
	}
	if !parsedAny {
		t.Fatal("no adapter package parsed")
	}
}
