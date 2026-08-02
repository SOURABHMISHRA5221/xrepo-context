package extract

import (
	"go/ast"
	"go/token"
	"strconv"
)

// bodyUnwrapFuncs are wrappers between a literal payload and the request body
// argument. Looking through them recovers the map literal that was marshalled.
var bodyUnwrapFuncs = map[string]bool{
	"NewBuffer": true, "NewBufferString": true, "NewReader": true,
	"Marshal": true, "MarshalIndent": true,
}

// reduceBody recovers a statically-known JSON request body.
//
// Only literal payloads are recoverable. A body assembled at runtime returns nil,
// which means the call can never satisfy a payload-scoped replay tag — the
// conservative outcome.
func (st *symbolTable) reduceBody(e ast.Expr, ctx reduceCtx) map[string]any {
	if e == nil || ctx.depth > maxReduceDepth {
		return nil
	}
	switch node := e.(type) {
	case *ast.Ident:
		init, ok := ctx.locals[node.Name]
		if !ok {
			return nil
		}
		next := ctx
		next.depth++
		delete(next.locals, node.Name)
		return st.reduceBody(init, next)

	case *ast.CallExpr:
		sel, ok := node.Fun.(*ast.SelectorExpr)
		if !ok || !bodyUnwrapFuncs[sel.Sel.Name] || len(node.Args) == 0 {
			return nil
		}
		next := ctx
		next.depth++
		return st.reduceBody(node.Args[0], next)

	case *ast.UnaryExpr:
		return st.reduceBody(node.X, ctx)

	case *ast.CompositeLit:
		m, _ := literalValue(node).(map[string]any)
		return m
	}
	return nil
}

// literalValue converts a composite literal or basic literal into a plain Go value.
// Anything not statically known yields nil, which keeps a partially-dynamic body
// from being mistaken for a fully-known one.
func literalValue(e ast.Expr) any {
	switch node := e.(type) {
	case *ast.BasicLit:
		return basicValue(node)

	case *ast.Ident:
		switch node.Name {
		case "true":
			return true
		case "false":
			return false
		case "nil":
			return nil
		}
		return nil

	case *ast.CompositeLit:
		return compositeValue(node)

	case *ast.UnaryExpr:
		if node.Op == token.SUB {
			if n, ok := literalValue(node.X).(float64); ok {
				return -n
			}
		}
	}
	return nil
}

func compositeValue(node *ast.CompositeLit) any {
	// A map literal has key-value elements; a slice or array literal does not.
	if len(node.Elts) > 0 {
		if _, isKV := node.Elts[0].(*ast.KeyValueExpr); !isKV {
			out := make([]any, 0, len(node.Elts))
			for _, elt := range node.Elts {
				out = append(out, literalValue(elt))
			}
			return out
		}
	}
	if _, isArray := node.Type.(*ast.ArrayType); isArray {
		return []any{}
	}

	out := map[string]any{}
	for _, elt := range node.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := stringLit(kv.Key)
		if !ok {
			continue
		}
		out[key] = literalValue(kv.Value)
	}
	return out
}

func basicValue(lit *ast.BasicLit) any {
	switch lit.Kind {
	case token.STRING:
		if v, err := strconv.Unquote(lit.Value); err == nil {
			return v
		}
	case token.INT, token.FLOAT:
		// JSON has one number type, so integers decode as float64 too. Matching
		// this here keeps manifest bodies comparable to decoded request bodies.
		if v, err := strconv.ParseFloat(lit.Value, 64); err == nil {
			return v
		}
	}
	return nil
}
