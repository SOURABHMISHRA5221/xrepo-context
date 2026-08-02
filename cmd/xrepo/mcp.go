package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/delegate"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/index"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/replay"
)

// The MCP surface is deliberately narrow and additive. It is meant to sit
// alongside whatever per-repository code intelligence an agent already has, not
// to replace it: those tools answer questions inside one repository, while these
// answer only which repository owns what, and which side of a service boundary a
// fault is on.

const mcpProtocolVersion = "2024-11-05"

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	registry := fs.String("workspace", "workspace.yaml", "path to workspace.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}

	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	out := json.NewEncoder(os.Stdout)

	for in.Scan() {
		line := in.Bytes()
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		// Notifications carry no id and expect no response.
		if len(req.ID) == 0 {
			continue
		}
		if err := out.Encode(handle(idx, req)); err != nil {
			return err
		}
	}
	return in.Err()
}

func handle(idx *index.Index, req rpcRequest) rpcResponse {
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}

	switch req.Method {
	case "initialize":
		resp.Result = map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "xrepo-context", "version": "0.1.0"},
		}
	case "tools/list":
		resp.Result = map[string]any{"tools": toolDefinitions()}
	case "tools/call":
		result, err := callTool(idx, req.Params)
		if err != nil {
			resp.Result = toolError(err)
			return resp
		}
		resp.Result = result
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
	return resp
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name": "xrepo_route_owner",
			"description": "Given a route pattern, concrete path, or full URL, return which registered " +
				"repository serves it and which handler symbol implements it. Matches parameterized " +
				"routes, so /en/v1/catalog/featured resolves to /:tenant/v1/catalog/:catalog_id.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"route":  map[string]any{"type": "string", "description": "Route pattern, path, or URL."},
					"method": map[string]any{"type": "string", "description": "Optional HTTP method filter."},
				},
				"required": []string{"route"},
			},
		},
		{
			"name": "xrepo_repo_dependencies",
			"description": "List a repository's outbound HTTP calls on other registered repositories, " +
				"including calls whose URL is built at runtime from config values.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo": map[string]any{"type": "string", "description": "Registered repository name."},
				},
				"required": []string{"repo"},
			},
		},
		{
			"name": "xrepo_route_consumers",
			"description": "Given a route, list every registered repository that calls it, with the " +
				"call site and the entry points in the caller that reach it. Use before changing an " +
				"endpoint to see what depends on it. Accepts a registered pattern, a concrete path, " +
				"or a full URL. An empty result means no registered repo calls it — bounded by what " +
				"is registered, so an unlisted repo or a non-HTTP consumer will not appear.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"route":  map[string]any{"type": "string", "description": "Route pattern, path, or URL."},
					"method": map[string]any{"type": "string", "description": "Optional HTTP method filter."},
				},
				"required": []string{"route"},
			},
		},
		{
			"name": "xrepo_trace",
			"description": "Walk the cross-repo graph from a starting repository to find which other " +
				"repositories are involved in a failure. Refuses to re-enter a repository already in " +
				"the chain and caps hop depth. Returns the correlation ticket with the chain appended.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo":            map[string]any{"type": "string", "description": "Repository where the failure was observed."},
					"from_function":   map[string]any{"type": "string", "description": "Scope the first hop to one calling function."},
					"original_query":  map[string]any{"type": "string", "description": "The question being investigated."},
					"expected_result": map[string]any{"type": "string"},
					"actual_result":   map[string]any{"type": "string"},
					"max_depth":       map[string]any{"type": "integer", "description": "Hop depth cap (default 6)."},
				},
				"required": []string{"repo"},
			},
		},
		{
			"name": "xrepo_replay",
			"description": "Re-issue a downstream call with the exact parameters from a correlation " +
				"ticket and report whether the fault is local or downstream. HARD REFUSES any route " +
				"not explicitly tagged safe-to-replay for the exact payload being sent. No tag, no replay. " +
				"Verdicts are fault-is-downstream, fault-is-local, or fault-is-local-or-transient — the " +
				"last when the downstream replays correctly but the failure was not confirmed reproducible, " +
				"since one replay cannot rule out a downstream fault that has since recovered.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo":            map[string]any{"type": "string", "description": "Repository where the failure was observed."},
					"from_function":   map[string]any{"type": "string", "description": "Calling function to replay from."},
					"expected_result": map[string]any{"type": "string"},
					"actual_result":   map[string]any{"type": "string"},
					"compare_field":   map[string]any{"type": "string", "description": "Dot-path to the disputed field in the response."},
					"failure_confirmed_reproducible": map[string]any{
						"type":        "boolean",
						"description": "Set only if the failure has been observed to recur. When false (default), a downstream that replays correctly yields 'fault-is-local-or-transient' rather than blaming the caller, because one replay cannot rule out a downstream fault that has since recovered.",
					},
					"headers":        map[string]any{"type": "object", "description": "Headers to send, e.g. x-request-id."},
					"original_query": map[string]any{"type": "string"},
				},
				"required": []string{"repo", "compare_field"},
			},
		},
	}
}

type toolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func callTool(idx *index.Index, raw json.RawMessage) (any, error) {
	var call toolCall
	if err := json.Unmarshal(raw, &call); err != nil {
		return nil, fmt.Errorf("bad tool call: %w", err)
	}
	// The index is cheap to check and only rebuilds when manifests actually
	// changed, so an agent never reads a stale answer after a reindex.
	if _, err := idx.Refresh(); err != nil {
		return nil, err
	}

	switch call.Name {
	case "xrepo_route_owner":
		var a struct {
			Route  string `json:"route"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return nil, err
		}
		return toolResult(map[string]any{"route": a.Route, "owners": idx.OwnerOfRoute(a.Route, a.Method)})

	case "xrepo_repo_dependencies":
		var a struct {
			Repo string `json:"repo"`
		}
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return nil, err
		}
		return toolResult(map[string]any{"repo": a.Repo, "dependencies": idx.DependenciesOf(a.Repo)})

	case "xrepo_route_consumers":
		var a struct {
			Route  string `json:"route"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return nil, err
		}
		return toolResult(map[string]any{"route": a.Route, "consumers": idx.ConsumersOf(a.Route, a.Method)})

	case "xrepo_trace":
		var a traceArgs
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return nil, err
		}
		return toolResult(traceFrom(idx, a))

	case "xrepo_replay":
		var a replayArgs
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return nil, err
		}
		return replayFrom(idx, a)
	}
	return nil, fmt.Errorf("unknown tool %q", call.Name)
}

type traceArgs struct {
	Repo           string `json:"repo"`
	FromFunction   string `json:"from_function"`
	OriginalQuery  string `json:"original_query"`
	ExpectedResult string `json:"expected_result"`
	ActualResult   string `json:"actual_result"`
	MaxDepth       int    `json:"max_depth"`
}

func traceFrom(idx *index.Index, a traceArgs) delegate.Ticket {
	ticket := delegate.Ticket{
		OriginalQuery:  a.OriginalQuery,
		ExpectedResult: a.ExpectedResult,
		ActualResult:   a.ActualResult,
		Params:         map[string]string{},
	}
	return delegate.Trace(idx, ticket, a.Repo,
		delegate.Options{MaxDepth: a.MaxDepth, FromFunction: a.FromFunction})
}

type replayArgs struct {
	traceArgs
	CompareField string            `json:"compare_field"`
	Headers      map[string]string `json:"headers"`
	// Reproducible reports that the failure has been observed to recur. Without
	// it a healthy replay yields the hedged local-or-transient verdict.
	Reproducible bool `json:"failure_confirmed_reproducible"`
}

func replayFrom(idx *index.Index, a replayArgs) (any, error) {
	traced := traceFrom(idx, a.traceArgs)

	edge, ok := firstEdge(traced)
	if !ok {
		return toolResult(map[string]any{
			"ticket": traced,
			"replay": map[string]any{
				"verdict": replay.VerdictInconclusive,
				"reason":  "traversal found no cross-repo call to replay",
			},
		})
	}

	result, err := runReplayFor(idx, traced, edge, a)
	if err != nil {
		return nil, err
	}
	return toolResult(map[string]any{"ticket": traced, "replay": result})
}

func runReplayFor(idx *index.Index, ticket delegate.Ticket, edge manifest.ResolvedEdge, a replayArgs) (replay.Result, error) {
	target, ok := idx.Repo(edge.TargetRepo)
	if !ok {
		return replay.Result{}, fmt.Errorf("target repo %q is not registered", edge.TargetRepo)
	}
	body, err := bodyForEdge(idx, edge)
	if err != nil {
		return replay.Result{}, err
	}
	const replayTimeout = 10 * time.Second

	return replay.Run(context.Background(), &http.Client{Timeout: replayTimeout}, replay.Input{
		Ticket:                             ticket,
		Edge:                               edge,
		TargetRepo:                         target,
		Body:                               body,
		Headers:                            a.Headers,
		CompareField:                       a.CompareField,
		Timeout:                            replayTimeout,
		OriginalFailureConfirmedPersistent: a.Reproducible,
	})
}

// toolResult wraps a payload in MCP's content envelope.
func toolResult(v any) (any, error) {
	encoded, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(encoded)}},
	}, nil
}

func toolError(err error) map[string]any {
	return map[string]any{
		"isError": true,
		"content": []map[string]any{{"type": "text", "text": err.Error()}},
	}
}
