package apperror_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	. "gin-boilerplate/internal/apperror"
)

func declaredCodes(t *testing.T) []Code {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "../apperror.go", nil, 0)
	if err != nil {
		t.Fatalf("parse ../apperror.go: %v", err)
	}

	var codes []Code
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		ident, ok := spec.Type.(*ast.Ident)
		if !ok || ident.Name != "Code" {
			return true
		}
		for _, v := range spec.Values {
			lit, ok := v.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			codes = append(codes, Code(lit.Value[1:len(lit.Value)-1]))
		}

		return true
	})

	if len(codes) == 0 {
		t.Fatal("no Code constants found: the declarations moved and this guard stopped guarding")
	}

	return codes
}

func TestEveryCodeHasAStatus(t *testing.T) {
	for _, code := range declaredCodes(t) {
		status, ok := HTTPStatus[code]
		if !ok {
			t.Errorf("%s has no entry in HTTPStatus, so it answers 500 and response.Error "+
				"logs it as a server failure", code)

			continue
		}
		if status < 100 || status > 599 {
			t.Errorf("%s maps to %d, which is not an HTTP status", code, status)
		}
	}
}

func TestHTTPStatusHasNoOrphanEntry(t *testing.T) {
	declared := declaredCodes(t)

	for code := range HTTPStatus {
		found := false
		for _, d := range declared {
			if d == code {
				found = true

				break
			}
		}
		if !found {
			t.Errorf("HTTPStatus maps %s, which no constant declares", code)
		}
	}
}
