// Command xrepo is the cross-repo context manager.
//
// It aggregates every registered repo's static manifests into one index and
// exposes the two lookups, the delegation traversal, and the replay tool. The
// index is refreshed from disk when manifests change; it is never consulted per
// live request.
package main

import (
	"fmt"
	"os"
)

const usage = `xrepo - cross-repo context manager

Usage:
  xrepo owner <route> [--method GET]        which registered repo serves a route
  xrepo deps <repo>                         a repo's outbound calls on other repos
  xrepo consumers <route> [--method POST]   which repos call a route (change impact)
  xrepo edges                               every resolved cross-repo edge
  xrepo trace <repo> [flags]                which other repos are involved
  xrepo diagnose <repo> [flags]             trace, then replay to isolate the fault
  xrepo refresh                             rebuild the index if manifests changed
  xrepo verify                              CI gate: fail if manifests are stale
  xrepo mcp                                 serve the tools over MCP on stdio

Global flags:
  --registry <path>   path to workspace.yaml (default: workspace.yaml)
  --json              emit machine-readable JSON

Run 'xrepo <command> --help' for command-specific flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	command, args := os.Args[1], os.Args[2:]

	var err error
	switch command {
	case "owner":
		err = cmdOwner(args)
	case "deps":
		err = cmdDeps(args)
	case "consumers":
		err = cmdConsumers(args)
	case "edges":
		err = cmdEdges(args)
	case "trace":
		err = cmdTrace(args)
	case "diagnose":
		err = cmdDiagnose(args)
	case "refresh":
		err = cmdRefresh(args)
	case "verify":
		err = cmdVerify(args)
	case "mcp":
		err = cmdMCP(args)
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "xrepo: unknown command %q\n\n%s", command, usage)
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "xrepo %s: %v\n", command, err)
		os.Exit(1)
	}
}
