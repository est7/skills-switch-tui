package cli

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStdoutSingleEmitterPurity enforces agent-cli-design R1:
// no non-test file in internal/cli may call fmt.Print*, builtin print/println,
// touch os.Stdout directly, or write to cmd.OutOrStdout() outside envelope.go.
func TestStdoutSingleEmitterPurity(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := gotoken.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				switch fn := node.Fun.(type) {
				case *ast.Ident:
					if fn.Name == "print" || fn.Name == "println" {
						t.Errorf("%s: forbidden builtin %s()", fset.Position(node.Pos()), fn.Name)
					}
				case *ast.SelectorExpr:
					if ident, ok := fn.X.(*ast.Ident); ok && ident.Name == "fmt" {
						if fn.Sel.Name == "Print" || fn.Sel.Name == "Printf" || fn.Sel.Name == "Println" {
							t.Errorf("%s: forbidden fmt.%s(); route output through emitSuccess/emitError/emitRaw", fset.Position(node.Pos()), fn.Sel.Name)
						}
					}
					// Only envelope.go may access OutOrStdout().
					if fn.Sel.Name == "OutOrStdout" && name != "envelope.go" {
						t.Errorf("%s: direct OutOrStdout() outside envelope.go", fset.Position(node.Pos()))
					}
				}
			case *ast.SelectorExpr:
				if ident, ok := node.X.(*ast.Ident); ok && ident.Name == "os" && (node.Sel.Name == "Stdout" || node.Sel.Name == "Stderr") {
					t.Errorf("%s: direct os.%s access inside internal/cli; use cmd/envelope streams", fset.Position(node.Pos()), node.Sel.Name)
				}
			}
			return true
		})
	}

	// Verify cmd/rig/main.go also never calls fmt.Print* or writes directly to os.Stdout.
	mainPath := filepath.Join("..", "..", "cmd", "rig", "main.go")
	mainFile, err := parser.ParseFile(fset, mainPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", mainPath, err)
	}
	ast.Inspect(mainFile, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "fmt" {
				if sel.Sel.Name == "Print" || sel.Sel.Name == "Printf" || sel.Sel.Name == "Println" || sel.Sel.Name == "Fprintln" || sel.Sel.Name == "Fprintf" {
					t.Errorf("%s: cmd/rig/main.go must delegate all output to cli.Execute", fset.Position(call.Pos()))
				}
			}
		}
		return true
	})
}
