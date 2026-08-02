package extract

import (
	"go/ast"
	"sort"
	"strings"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// requestConstructors maps an HTTP request builder to the argument positions of
// its method and URL. A position of -1 means the verb is implied by the name.
type requestConstructor struct {
	methodArg int
	urlArg    int
	implied   string
	bodyArg   int // -1 when the call carries no body
}

var requestConstructors = map[string]requestConstructor{
	"NewRequest":            {methodArg: 0, urlArg: 1, bodyArg: 2},
	"NewRequestWithContext": {methodArg: 1, urlArg: 2, bodyArg: 3},
	"Get":                   {methodArg: -1, urlArg: 0, implied: "GET", bodyArg: -1},
	"Head":                  {methodArg: -1, urlArg: 0, implied: "HEAD", bodyArg: -1},
	"Post":                  {methodArg: -1, urlArg: 0, implied: "POST", bodyArg: 2},
	"PostForm":              {methodArg: -1, urlArg: 0, implied: "POST", bodyArg: -1},
}

// Dependencies extracts every outbound HTTP call the repo makes.
//
// GitNexus records no FETCHES edges for these repos, so call sites are found by
// walking the AST for request constructors and reducing their URL argument.
func Dependencies(repo *ParsedRepo, routes []manifest.Route) []manifest.Dependency {
	st := newSymbolTable(repo)
	graph := buildCallGraph(repo)
	handlers := handlerSymbols(routes)

	var out []manifest.Dependency
	for _, f := range repo.Files {
		out = append(out, depsInFile(st, f)...)
	}

	// Reachability is resolved after collection so every dependency is scored
	// against the same call graph.
	for i := range out {
		entries := graph.reaching(out[i].ContainingFunction, handlers)
		out[i].EntryPoints = entries
		out[i].ReachableFromEntryPoint = len(entries) > 0
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].CallSite.File != out[j].CallSite.File {
			return out[i].CallSite.File < out[j].CallSite.File
		}
		return out[i].CallSite.Line < out[j].CallSite.Line
	})
	return out
}

func depsInFile(st *symbolTable, f *ParsedFile) []manifest.Dependency {
	var out []manifest.Dependency

	for _, decl := range f.Syntax.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		locals := topLevelAssignments(fn.Body)
		ctx := reduceCtx{file: f.RelPath, locals: locals}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			dep, ok := depFromCall(st, f, fn, call, ctx)
			if ok {
				out = append(out, dep)
			}
			return true
		})
	}
	return out
}

func depFromCall(st *symbolTable, f *ParsedFile, fn *ast.FuncDecl, call *ast.CallExpr, ctx reduceCtx) (manifest.Dependency, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return manifest.Dependency{}, false
	}
	spec, ok := requestConstructors[sel.Sel.Name]
	if !ok || len(call.Args) <= spec.urlArg {
		return manifest.Dependency{}, false
	}

	rawURL := st.reduceURL(call.Args[spec.urlArg], ctx)
	if rawURL == "" {
		return manifest.Dependency{}, false
	}
	// Get/Post/Head are ambiguous: a Redis client's Get(ctx, key) has the same
	// shape as http.Get(url). Requiring the argument to actually denote a URL
	// filters those out, which receiver naming alone does not — GetNewsRedisClient()
	// contains "client" and would otherwise pass.
	if spec.methodArg < 0 && !denotesURL(rawURL) {
		return manifest.Dependency{}, false
	}

	method := spec.implied
	if spec.methodArg >= 0 && len(call.Args) > spec.methodArg {
		method = methodName(call.Args[spec.methodArg], ctx, st)
	}

	var body map[string]any
	if spec.bodyArg >= 0 && len(call.Args) > spec.bodyArg {
		body = st.reduceBody(call.Args[spec.bodyArg], ctx)
	}

	pos := st.fset.Position(call.Lparen)
	return manifest.Dependency{
		CallSite:           manifest.CallSite{File: f.RelPath, Line: pos.Line},
		Method:             method,
		RawURLExpression:   rawURL,
		ContainingFunction: fn.Name.Name,
		RequestBody:        body,
	}, true
}

// denotesURL reports whether a reduced expression plausibly names an HTTP target:
// an absolute URL, a rooted path, or a reference to a configured service base.
func denotesURL(reduced string) bool {
	if strings.Contains(reduced, "://") {
		return true
	}
	if strings.Contains(reduced, "Url") || strings.Contains(reduced, "URL") {
		return true
	}
	return isQuoted(reduced) && strings.HasPrefix(unquote(reduced), "/")
}

// methodName resolves http.MethodPost, a string literal, or a local variable to a verb.
func methodName(e ast.Expr, ctx reduceCtx, st *symbolTable) string {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		if strings.HasPrefix(sel.Sel.Name, "Method") {
			return strings.ToUpper(strings.TrimPrefix(sel.Sel.Name, "Method"))
		}
	}
	if v, ok := stringLit(e); ok {
		return strings.ToUpper(v)
	}
	if reduced := st.reduceURL(e, ctx); isQuoted(reduced) {
		return strings.ToUpper(unquote(reduced))
	}
	return ""
}
