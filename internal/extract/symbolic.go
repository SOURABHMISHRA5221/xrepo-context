package extract

import (
	"go/ast"
	"go/token"
	"strings"
)

// symbolTable indexes the package-level declarations a URL expression can reference.
type symbolTable struct {
	fset *token.FileSet
	// consts maps a const identifier to its string value, keyed "file\x00name" for
	// same-file lookups and bare "name" as a repo-wide fallback.
	consts map[string]string
	funcs  map[string]*funcEntry
}

type funcEntry struct {
	decl *ast.FuncDecl
	file *ParsedFile
}

func newSymbolTable(repo *ParsedRepo) *symbolTable {
	st := &symbolTable{
		fset:   repo.Fset,
		consts: map[string]string{},
		funcs:  map[string]*funcEntry{},
	}
	for _, f := range repo.Files {
		for _, decl := range f.Syntax.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				st.indexConsts(f, d)
			case *ast.FuncDecl:
				if d.Recv == nil && d.Body != nil {
					if _, exists := st.funcs[d.Name.Name]; !exists {
						st.funcs[d.Name.Name] = &funcEntry{decl: d, file: f}
					}
				}
			}
		}
	}
	return st
}

func (st *symbolTable) indexConsts(f *ParsedFile, d *ast.GenDecl) {
	if d.Tok != token.CONST && d.Tok != token.VAR {
		return
	}
	for _, spec := range d.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, name := range vs.Names {
			if i >= len(vs.Values) {
				continue
			}
			if lit, ok := stringLit(vs.Values[i]); ok {
				st.consts[f.RelPath+"\x00"+name.Name] = lit
				if _, exists := st.consts[name.Name]; !exists {
					st.consts[name.Name] = lit
				}
			}
		}
	}
}

func (st *symbolTable) constValue(file, name string) (string, bool) {
	if v, ok := st.consts[file+"\x00"+name]; ok {
		return v, true
	}
	v, ok := st.consts[name]
	return v, ok
}

// urlPassthroughFuncs are string helpers that do not change which host/path an
// expression denotes, so the reducer looks straight through them.
var urlPassthroughFuncs = map[string]bool{
	"TrimSpace": true, "TrimSuffix": true, "TrimPrefix": true,
	"TrimRight": true, "TrimLeft": true, "ToLower": true, "Clone": true,
}

// reduceCtx carries the local scope a reduction happens in.
type reduceCtx struct {
	file string
	// locals maps a variable to the expression it was first assigned at the top
	// level of the enclosing function. Only top-level assignments are recorded:
	// reassignments nested inside if-blocks are fallback paths (e.g. the empty-config
	// default in catalogFeaturedURL), not the expression we want to report.
	locals map[string]ast.Expr
	depth  int
}

const maxReduceDepth = 8

// reduceURL turns a URL expression into its raw, config-referencing source form.
//
// It deliberately stops at config selectors such as config.Config.CatalogServiceURL
// rather than guessing their value: substituting those belongs to the resolver,
// driven by
// a hand-maintained config-map, so the manifest stays a pure record of the code.
func (st *symbolTable) reduceURL(e ast.Expr, ctx reduceCtx) string {
	if e == nil || ctx.depth > maxReduceDepth {
		return ""
	}
	switch node := e.(type) {
	case *ast.BasicLit:
		if v, ok := stringLit(node); ok {
			return quote(v)
		}
		return node.Value

	case *ast.Ident:
		if v, ok := st.constValue(ctx.file, node.Name); ok {
			return quote(v)
		}
		if init, ok := ctx.locals[node.Name]; ok {
			next := ctx
			next.depth++
			delete(next.locals, node.Name) // guard against self-referential assignment
			return st.reduceURL(init, next)
		}
		return node.Name

	case *ast.BinaryExpr:
		if node.Op != token.ADD {
			return renderExpr(st.fset, node)
		}
		next := ctx
		next.depth++
		return joinConcat(st.reduceURL(node.X, next), st.reduceURL(node.Y, next))

	case *ast.ParenExpr:
		return st.reduceURL(node.X, ctx)

	case *ast.CallExpr:
		return st.reduceCall(node, ctx)
	}
	return renderExpr(st.fset, e)
}

func (st *symbolTable) reduceCall(call *ast.CallExpr, ctx reduceCtx) string {
	next := ctx
	next.depth++

	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		// strings.TrimSpace(x) and friends: unwrap to the inner expression.
		if urlPassthroughFuncs[fn.Sel.Name] && len(call.Args) > 0 {
			return st.reduceURL(call.Args[0], next)
		}
		if fn.Sel.Name == "Sprintf" && len(call.Args) > 0 {
			return st.reduceSprintf(call, next)
		}
	case *ast.Ident:
		// A local helper such as catalogFeaturedURL(): reduce its returned expression.
		if entry, ok := st.funcs[fn.Name]; ok {
			if ret := lastStringReturn(entry.decl); ret != nil {
				inner := reduceCtx{
					file:   entry.file.RelPath,
					locals: topLevelAssignments(entry.decl.Body),
					depth:  next.depth,
				}
				return st.reduceURL(ret, inner)
			}
		}
	}
	return renderExpr(st.fset, call)
}

// reduceSprintf expands a literal format string, substituting reduced arguments
// for each verb so the result is still a comparable path.
func (st *symbolTable) reduceSprintf(call *ast.CallExpr, ctx reduceCtx) string {
	format, ok := stringLit(call.Args[0])
	if !ok {
		return renderExpr(st.fset, call)
	}
	args := call.Args[1:]
	var out strings.Builder
	argIdx := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 >= len(format) {
			out.WriteByte(format[i])
			continue
		}
		verb := format[i+1]
		if verb == '%' {
			out.WriteByte('%')
			i++
			continue
		}
		if argIdx < len(args) {
			out.WriteString(unquote(st.reduceURL(args[argIdx], ctx)))
			argIdx++
		}
		i++
	}
	return quote(out.String())
}

// lastStringReturn finds the final return statement's single expression.
func lastStringReturn(fn *ast.FuncDecl) ast.Expr {
	var found ast.Expr
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if ret, ok := n.(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
			found = ret.Results[0]
		}
		return true
	})
	return found
}

// topLevelAssignments records the first assignment of each variable directly in a
// function body, skipping anything nested in a conditional or loop.
func topLevelAssignments(body *ast.BlockStmt) map[string]ast.Expr {
	out := map[string]ast.Expr{}
	if body == nil {
		return out
	}
	for _, stmt := range body.List {
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok {
			continue
		}
		switch {
		case len(assign.Lhs) == len(assign.Rhs):
			for i, lhs := range assign.Lhs {
				record(out, lhs, assign.Rhs[i])
			}
		case len(assign.Rhs) == 1 && len(assign.Lhs) > 1:
			// Multi-return form such as `jsonData, err := json.Marshal(payload)`.
			// The first result carries the value; the rest are errors.
			record(out, assign.Lhs[0], assign.Rhs[0])
		}
	}
	return out
}

func record(out map[string]ast.Expr, lhs ast.Expr, rhs ast.Expr) {
	ident, ok := lhs.(*ast.Ident)
	if !ok || ident.Name == "_" {
		return
	}
	if _, exists := out[ident.Name]; !exists {
		out[ident.Name] = rhs
	}
}

// joinConcat merges two reduced fragments, collapsing adjacent string literals so
// "a" + "b" reads as "ab" rather than as a concatenation.
func joinConcat(left, right string) string {
	switch {
	case left == "":
		return right
	case right == "":
		return left
	}
	if isQuoted(left) && isQuoted(right) {
		return quote(unquote(left) + unquote(right))
	}
	return left + " + " + right
}

func quote(s string) string  { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }
func isQuoted(s string) bool { return len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' }
func unquote(s string) string {
	if !isQuoted(s) {
		return s
	}
	return strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
}
