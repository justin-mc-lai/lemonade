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
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse adapter package: %v", err)
	}
	if len(pkgs) == 0 {
		t.Fatal("no adapter package parsed")
	}
	forbidden := []string{
		"database/sql", "modernc.org/sqlite", "internal/store", "internal/eventstore",
		"internal/runtime", "internal/command", "internal/approval", "internal/keystore",
		"internal/protocol", "internal/control", "internal/localapi",
	}
	for _, pkg := range pkgs {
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
