package extract

import (
	"bytes"
	"go/ast"
	"go/printer"
	"go/token"
	"strconv"
	"strings"
)

// renderExpr prints an AST expression back to its source form on a single line.
// This is what preserves a dependency's raw, unresolved URL expression verbatim.
func renderExpr(fset *token.FileSet, e ast.Expr) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, e); err != nil {
		return ""
	}
	return strings.Join(strings.Fields(buf.String()), " ")
}

// stringLit returns the value of a string literal expression, and whether it was one.
func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	v, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return v, true
}

// isSkippablePath reports whether a file should be excluded from extraction.
// Vendored and generated trees describe dependencies, not this repo's own surface.
func isSkippablePath(rel string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(rel, `\`, "/"), "/") {
		switch seg {
		case "vendor", "testdata", ".git", "node_modules", ".gitnexus":
			return true
		}
	}
	return strings.HasSuffix(rel, "_test.go")
}
