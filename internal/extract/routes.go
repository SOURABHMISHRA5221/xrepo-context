package extract

import (
	"go/ast"
	"go/token"
	"sort"
	"strings"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// httpVerbs are the Echo registration methods that declare a route.
var httpVerbs = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "DELETE": true,
	"PATCH": true, "HEAD": true, "OPTIONS": true, "Any": true,
}

// Routes extracts every HTTP route the parsed repo registers.
//
// GitNexus produces no Route nodes for these Echo/Go services (confirmed: zero
// Route nodes and zero HANDLES_ROUTE edges on both indexed repos), so this walks
// the AST directly rather than reading the graph.
func Routes(pkgs *ParsedRepo) []manifest.Route {
	var out []manifest.Route
	for _, f := range pkgs.Files {
		out = append(out, routesInFile(pkgs.Fset, f)...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out
}

// routesInFile scans one file, resolving Echo group prefixes as it goes.
func routesInFile(fset *token.FileSet, f *ParsedFile) []manifest.Route {
	var out []manifest.Route

	for _, decl := range f.Syntax.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		// Group prefixes are function-scoped: orders-service reuses the variable
		// name "group" for two different prefixes in the same file (main.go:336
		// and main.go:342), so a file-level map would cross-contaminate them.
		prefixes := map[string]string{}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				recordGroupPrefix(node, prefixes)
			case *ast.CallExpr:
				if r, ok := routeFromCall(fset, f, node, prefixes); ok {
					out = append(out, r)
				}
			}
			return true
		})
	}
	return out
}

// recordGroupPrefix captures `g := e.Group("/prefix")`, including nesting where
// the receiver is itself a previously-recorded group.
func recordGroupPrefix(assign *ast.AssignStmt, prefixes map[string]string) {
	if len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return
	}
	lhs, ok := assign.Lhs[0].(*ast.Ident)
	if !ok {
		return
	}
	call, ok := assign.Rhs[0].(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Group" {
		return
	}
	prefix, ok := stringLit(call.Args[0])
	if !ok {
		return
	}
	if recv, ok := sel.X.(*ast.Ident); ok {
		if parent, found := prefixes[recv.Name]; found {
			prefix = joinPath(parent, prefix)
		}
	}
	prefixes[lhs.Name] = prefix
}

// routeFromCall recognises `<recv>.VERB("/path", handler)`.
func routeFromCall(fset *token.FileSet, f *ParsedFile, call *ast.CallExpr, prefixes map[string]string) (manifest.Route, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !httpVerbs[sel.Sel.Name] || len(call.Args) < 2 {
		return manifest.Route{}, false
	}
	pattern, ok := stringLit(call.Args[0])
	if !ok {
		return manifest.Route{}, false
	}
	if recv, ok := sel.X.(*ast.Ident); ok {
		if prefix, found := prefixes[recv.Name]; found {
			pattern = joinPath(prefix, pattern)
		}
	}

	handler := renderExpr(fset, call.Args[1])
	if _, isLit := call.Args[1].(*ast.FuncLit); isLit {
		handler = "<inline>"
	}

	pos := fset.Position(call.Lparen)
	return manifest.Route{
		Method:        strings.ToUpper(sel.Sel.Name),
		Pattern:       pattern,
		HandlerSymbol: handler,
		File:          f.RelPath,
		Line:          pos.Line,
	}, true
}

// joinPath concatenates two URL path fragments with exactly one separator.
func joinPath(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return strings.TrimSuffix(a, "/") + "/" + strings.TrimPrefix(b, "/")
}
