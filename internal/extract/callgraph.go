package extract

import (
	"go/ast"
	"sort"
	"strings"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// callGraph records which functions call which, by bare function name.
//
// Name-only resolution is deliberately coarse: it can over-approximate when two
// packages export the same identifier. For reachability that is the safe
// direction — it may mark a call site reachable from one handler too many, but it
// will not hide a real path.
type callGraph struct {
	callers map[string]map[string]bool // callee -> set of callers
}

func buildCallGraph(repo *ParsedRepo) *callGraph {
	g := &callGraph{callers: map[string]map[string]bool{}}

	for _, f := range repo.Files {
		for _, decl := range f.Syntax.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			caller := fn.Name.Name
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if callee := calleeName(call.Fun); callee != "" {
					g.add(callee, caller)
				}
				return true
			})
		}
	}
	return g
}

func (g *callGraph) add(callee, caller string) {
	if g.callers[callee] == nil {
		g.callers[callee] = map[string]bool{}
	}
	g.callers[callee][caller] = true
}

func calleeName(fun ast.Expr) string {
	switch node := fun.(type) {
	case *ast.Ident:
		return node.Name
	case *ast.SelectorExpr:
		return node.Sel.Name
	}
	return ""
}

// reaching walks callers upward from fn and returns every handler symbol that
// transitively reaches it.
func (g *callGraph) reaching(fn string, handlers map[string]bool) []string {
	found := map[string]bool{}
	seen := map[string]bool{fn: true}
	queue := []string{fn}

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if handlers[current] {
			found[current] = true
		}
		for caller := range g.callers[current] {
			if seen[caller] {
				continue
			}
			seen[caller] = true
			queue = append(queue, caller)
		}
	}

	out := make([]string, 0, len(found))
	for name := range found {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// handlerSymbols reduces route handler references to bare function names so they
// can be matched against the call graph.
func handlerSymbols(routes []manifest.Route) map[string]bool {
	out := map[string]bool{}
	for _, r := range routes {
		if r.HandlerSymbol == "" || r.HandlerSymbol == "<inline>" {
			continue
		}
		parts := strings.Split(r.HandlerSymbol, ".")
		out[parts[len(parts)-1]] = true
	}
	return out
}
