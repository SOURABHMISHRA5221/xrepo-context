package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/delegate"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/index"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/replay"
)

// headerFlag collects repeatable --header k=v flags.
type headerFlag map[string]string

func (h headerFlag) String() string { return fmt.Sprintf("%v", map[string]string(h)) }

func (h headerFlag) Set(v string) error {
	key, value, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("expected key=value, got %q", v)
	}
	h[strings.TrimSpace(key)] = strings.TrimSpace(value)
	return nil
}

// commonFlags wires the flags every subcommand shares.
func commonFlags(fs *flag.FlagSet) (registry *string, asJSON *bool) {
	registry = fs.String("workspace", "workspace.yaml", "path to workspace.yaml")
	asJSON = fs.Bool("json", false, "emit JSON")
	return
}

// parseFlags parses flags that appear before, after, or between positional
// arguments. Go's flag package stops at the first positional, which would
// silently ignore `xrepo owner <route> --method POST` — the natural way to type it.
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func openIndex(path string) (*index.Index, error) { return index.New(path) }

func emitJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// cmdOwner implements lookup (a): route pattern -> owning repo.
func cmdOwner(args []string) error {
	fs := flag.NewFlagSet("owner", flag.ExitOnError)
	registry, asJSON := commonFlags(fs)
	method := fs.String("method", "", "HTTP method to narrow the match")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 {
		return errors.New("usage: xrepo owner <route|url> [--method GET]")
	}

	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}
	owners := idx.OwnerOfRoute(pos[0], *method)

	if *asJSON {
		return emitJSON(map[string]any{"route": pos[0], "owners": owners})
	}
	if len(owners) == 0 {
		fmt.Printf("no registered repo serves %s\n", pos[0])
		return nil
	}
	for _, o := range owners {
		fmt.Printf("%s  %s %s  -> %s (%s:%d)\n", o.Repo, o.Method, o.Route, o.Handler, o.File, o.Line)
	}
	return nil
}

// cmdDeps implements lookup (b): repo -> its outbound cross-repo dependencies.
func cmdDeps(args []string) error {
	fs := flag.NewFlagSet("deps", flag.ExitOnError)
	registry, asJSON := commonFlags(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 {
		return errors.New("usage: xrepo deps <repo>")
	}

	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}
	deps := idx.DependenciesOf(pos[0])

	if *asJSON {
		return emitJSON(map[string]any{"repo": pos[0], "dependencies": deps})
	}
	if len(deps) == 0 {
		fmt.Printf("%s has no resolved dependencies on other registered repos\n", pos[0])
		return nil
	}
	for _, d := range deps {
		fmt.Printf("%s:%d %s\n    -> %s %s %s (%s) [%s]\n",
			d.SourceCallSite.File, d.SourceCallSite.Line, d.SourceFunction,
			d.TargetRepo, d.TargetMethod, d.TargetRoute, d.TargetHandler, d.Confidence)
	}
	return nil
}

// cmdConsumers is the reverse of owner: given a route, who calls it.
func cmdConsumers(args []string) error {
	fs := flag.NewFlagSet("consumers", flag.ExitOnError)
	registry, asJSON := commonFlags(fs)
	method := fs.String("method", "", "HTTP method to narrow the match")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 {
		return errors.New("usage: xrepo consumers <route|url> [--method POST]")
	}

	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}
	consumers := idx.ConsumersOf(pos[0], *method)

	if *asJSON {
		return emitJSON(map[string]any{"route": pos[0], "consumers": consumers})
	}
	if len(consumers) == 0 {
		fmt.Printf("no registered repo calls %s\n", pos[0])
		return nil
	}
	for _, c := range consumers {
		fmt.Printf("%s %s:%d (%s)\n    -> %s %s %s [%s]\n",
			c.Repo, c.CallSite.File, c.CallSite.Line, c.Function,
			c.TargetRepo, c.TargetMethod, c.TargetRoute, c.Confidence)
		if len(c.EntryPoints) > 0 {
			fmt.Printf("    reached from: %s\n", strings.Join(c.EntryPoints, ", "))
		}
	}
	return nil
}

func cmdEdges(args []string) error {
	fs := flag.NewFlagSet("edges", flag.ExitOnError)
	registry, asJSON := commonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}
	edges := idx.Edges()
	if *asJSON {
		return emitJSON(map[string]any{"edges": edges})
	}
	for _, e := range edges {
		fmt.Printf("%s %s:%d (%s)\n    -> %s %s %s [%s] %v\n",
			e.SourceRepo, e.SourceCallSite.File, e.SourceCallSite.Line, e.SourceFunction,
			e.TargetRepo, e.TargetMethod, e.TargetRoute, e.Confidence, e.ParamBindings)
	}
	return nil
}

// ticketFlags wires the correlation ticket fields shared by trace and diagnose.
func ticketFlags(fs *flag.FlagSet) (query, expected, actual *string, maxDepth *int, fromFn *string) {
	query = fs.String("query", "", "the original question being investigated")
	expected = fs.String("expected", "", "the expected result")
	actual = fs.String("actual", "", "the result actually observed")
	maxDepth = fs.Int("max-depth", delegate.DefaultMaxDepth, "hop depth cap")
	fromFn = fs.String("from-function", "", "scope the first hop to one calling function")
	return
}

func cmdTrace(args []string) error {
	fs := flag.NewFlagSet("trace", flag.ExitOnError)
	registry, asJSON := commonFlags(fs)
	query, expected, actual, maxDepth, fromFn := ticketFlags(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 {
		return errors.New("usage: xrepo trace <repo> [--from-function F] [--query Q]")
	}

	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}

	ticket := delegate.Ticket{
		OriginalQuery:  *query,
		ExpectedResult: *expected,
		ActualResult:   *actual,
		Params:         map[string]string{},
	}
	result := delegate.Trace(idx, ticket, pos[0],
		delegate.Options{MaxDepth: *maxDepth, FromFunction: *fromFn})

	if *asJSON {
		return emitJSON(result)
	}
	printChain(result)
	return nil
}

func printChain(t delegate.Ticket) {
	if t.OriginalQuery != "" {
		fmt.Printf("query: %s\n", t.OriginalQuery)
	}
	for _, hop := range t.ChainSoFar {
		fmt.Printf("  [%d] %s\n      %s\n", hop.Depth, hop.Repo, hop.Note)
	}
	fmt.Printf("outcome: %s\n", t.Outcome)
}

// cmdDiagnose runs the traversal and then replays the first cross-repo call, which
// is the end-to-end path from "why is this response wrong" to a fault verdict.
func cmdDiagnose(args []string) error {
	fs := flag.NewFlagSet("diagnose", flag.ExitOnError)
	registry, asJSON := commonFlags(fs)
	query, expected, actual, maxDepth, fromFn := ticketFlags(fs)
	compareField := fs.String("compare-field", "", "dot-path to the disputed field in the downstream response")
	timeout := fs.Duration("timeout", 10*time.Second, "replay request timeout")
	noReplay := fs.Bool("no-replay", false, "trace only; do not issue any downstream request")
	reproducible := fs.Bool("reproducible", false,
		"the original failure has been confirmed to reproduce; without this a healthy replay is reported as local-or-transient rather than a definitive local fault")
	headers := headerFlag{}
	fs.Var(headers, "header", "header to send on the replay, repeatable (k=v)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 {
		return errors.New("usage: xrepo diagnose <repo> --from-function F --expected E --actual A --compare-field FIELD")
	}

	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}

	ticket := delegate.Ticket{
		OriginalQuery:  *query,
		ExpectedResult: *expected,
		ActualResult:   *actual,
		Params:         map[string]string(headers),
	}
	traced := delegate.Trace(idx, ticket, pos[0],
		delegate.Options{MaxDepth: *maxDepth, FromFunction: *fromFn})

	edge, ok := firstEdge(traced)
	if !ok {
		if *asJSON {
			return emitJSON(map[string]any{"ticket": traced, "replay": nil,
				"reason": "traversal found no cross-repo call to replay"})
		}
		printChain(traced)
		fmt.Println("no cross-repo call to replay")
		return nil
	}

	if *noReplay {
		if *asJSON {
			return emitJSON(map[string]any{"ticket": traced, "replay": nil, "reason": "--no-replay"})
		}
		printChain(traced)
		fmt.Println("replay skipped (--no-replay)")
		return nil
	}

	result, err := runReplay(idx, traced, edge, headers, *compareField, *timeout, *reproducible)
	if err != nil {
		return err
	}

	if *asJSON {
		return emitJSON(map[string]any{"ticket": traced, "replay": result})
	}
	printChain(traced)
	fmt.Printf("\nreplay: %s\n  %s\n", result.Verdict, result.Reason)
	if len(result.NextSteps) > 0 {
		fmt.Println("  next steps:")
		for _, s := range result.NextSteps {
			fmt.Printf("    - %s\n", s)
		}
	}
	if len(result.AcknowledgedSideEffects) > 0 {
		fmt.Println("  acknowledged side effects:")
		for _, s := range result.AcknowledgedSideEffects {
			fmt.Printf("    - %s\n", s)
		}
	}
	return nil
}

func runReplay(idx *index.Index, ticket delegate.Ticket, edge manifest.ResolvedEdge,
	headers map[string]string, compareField string, timeout time.Duration, reproducible bool) (replay.Result, error) {

	target, ok := idx.Repo(edge.TargetRepo)
	if !ok {
		return replay.Result{}, fmt.Errorf("target repo %q is not registered", edge.TargetRepo)
	}
	body, err := bodyForEdge(idx, edge)
	if err != nil {
		return replay.Result{}, err
	}

	return replay.Run(context.Background(), &http.Client{Timeout: timeout}, replay.Input{
		Ticket:                             ticket,
		Edge:                               edge,
		TargetRepo:                         target,
		Body:                               body,
		Headers:                            headers,
		CompareField:                       compareField,
		Timeout:                            timeout,
		OriginalFailureConfirmedPersistent: reproducible,
	})
}

// bodyForEdge recovers the exact payload the original call site sends, from the
// source repo's dependency manifest. The replay must send the same body the code
// does, both to reproduce the response and to satisfy the payload-scoped tag.
func bodyForEdge(idx *index.Index, edge manifest.ResolvedEdge) (map[string]any, error) {
	source, ok := idx.Repo(edge.SourceRepo)
	if !ok {
		return nil, fmt.Errorf("source repo %q is not registered", edge.SourceRepo)
	}
	for _, dep := range source.DependsOn {
		if dep.CallSite == edge.SourceCallSite {
			return dep.RequestBody, nil
		}
	}
	return nil, nil
}

func firstEdge(t delegate.Ticket) (manifest.ResolvedEdge, bool) {
	for _, hop := range t.ChainSoFar {
		if hop.Via != nil {
			return *hop.Via, true
		}
	}
	return manifest.ResolvedEdge{}, false
}

func cmdRefresh(args []string) error {
	fs := flag.NewFlagSet("refresh", flag.ExitOnError)
	registry, asJSON := commonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	idx, err := openIndex(*registry)
	if err != nil {
		return err
	}
	changed, err := idx.Refresh()
	if err != nil {
		return err
	}
	summary := map[string]any{
		"rebuilt": changed,
		"repos":   len(idx.Repos()),
		"edges":   len(idx.Edges()),
	}
	if *asJSON {
		return emitJSON(summary)
	}
	fmt.Printf("index: %d repos, %d cross-repo edges (rebuilt on this call: %v)\n",
		summary["repos"], summary["edges"], changed)
	return nil
}
