# xrepo-context

**A cross-repository context layer for polyrepo backends.** It answers the two
questions a multi-repo workspace keeps running into:

- *Which repository serves this API?*
- *If I change this endpoint, who is affected?*

It answers them for endpoints that are **assembled at runtime from configuration**
— the case that defeats scanners which look for endpoint-shaped string literals.

Built as a working prototype exploring one narrow case raised in
[GitNexus #2193](https://github.com/abhigyanpatwari/GitNexus/issues/2193)
(multi-repository workspace support). It is a standalone tool, not a GitNexus
patch. See [Relationship to GitNexus](#relationship-to-gitnexus).

---

## The problem it exists for

Most cross-repo linkers match a caller's URL against a provider's registered
route by comparing strings. That works when the caller writes the endpoint out.
It fails on the shape most production Go services actually use:

```go
// consumer
const catalogFeaturedPath = "en/v1/catalog/featured"

func catalogFeaturedURL() string {
	base := strings.TrimSpace(config.Config.CatalogServiceURL)
	if base == "" {
		base = "https://catalog.example.com/"
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return base + catalogFeaturedPath
}
```

```go
// provider, in a different repository
e.POST("/:tenant/v1/catalog/:catalog_id", routes.CatalogDetails)
```

Three things have to happen before these can be linked, and each is a separate
problem:

1. **The URL is never spelled out.** It is a config value plus a constant, joined
   through a helper, with a fallback branch and a trailing-slash fixup in between.
2. **The config value only exists at runtime.** `CatalogServiceURL` resolves to an
   internal address that appears in a TOML file and a Kubernetes Service, not in
   the Go source.
3. **Both variable segments are parameterized.** `en` binds to `:tenant` and
   `featured` binds to `:catalog_id`. The concrete path never string-equals the
   registered pattern, so literal comparison finds nothing even after resolution.

`xrepo-context` resolves all three and reports the edge with its evidence:

```
$ xrepo consumers "/:tenant/v1/catalog/:catalog_id" --method POST
orders-service model/featured.go:62 (fetchFeaturedFromCatalogAPI)
    -> catalog-service POST /:tenant/v1/catalog/:catalog_id [config-resolved]
    reached from: ListOrders, ListOrdersV2
```

The `reached from` line is the point: the answer is *these endpoints break*, not
*this repo is involved*.

---

## Quick start

```bash
git clone https://github.com/SOURABHMISHRA5221/xrepo-context
cd xrepo-context

go test ./...        # 85%+ statement coverage on internal/
./demo/run.sh        # end-to-end against a local stub
```

The repository ships two **runnable sample services** under `example/`. They are
real Go source, parsed by the same extractor you would point at your own code —
not fixtures. Every command below works out of the box against them.

```bash
# 1. Extract routes and outbound calls from each service
go run ./cmd/extract -name orders-service  -root ./example/orders-service  -out workspace/orders-service
go run ./cmd/extract -name catalog-service -root ./example/catalog-service -out workspace/catalog-service

# 2. Derive config maps from each service's TOML + Kubernetes manifests
go run ./cmd/syncconfig

# 3. Resolve cross-repo edges
go run ./cmd/resolve
```

```
resolved 2 cross-repo edges
  orders-service model/featured.go:62 (fetchFeaturedFromCatalogAPI)
      -> catalog-service POST /:tenant/v1/catalog/:catalog_id [config-resolved]
  catalog-service model/sync.go:31 (SyncSeenItems)
      -> orders-service POST /:tenant/v2/orders/ack [config-resolved]
```

---

## The workspace file

One file defines the system. Every path resolves relative to it, so a workspace
is portable across checkouts and CI.

```yaml
repos:
  - name: orders-service
    path: ./example/orders-service
    manifests: workspace/orders-service
    config_file: config/production.toml            # where it sends traffic
    k8s_manifests: ./example/deploy/orders-service # where it answers
    namespace: production

  - name: catalog-service
    path: ./example/catalog-service
    manifests: workspace/catalog-service
    config_file: config/production.toml
    k8s_manifests: ./example/deploy/catalog-service
    namespace: production
```

---

## Commands

| Command | Answers |
|---|---|
| `xrepo owner <route\|url>` | which repository serves this |
| `xrepo consumers <route\|url>` | who calls it, and through which entry points |
| `xrepo deps <repo>` | what this repository calls |
| `xrepo edges` | every resolved cross-repo edge |
| `xrepo trace <repo>` | which other repositories a failure spans |
| `xrepo diagnose <repo>` | trace, then replay to isolate the fault |
| `xrepo verify` | CI gate: fail if manifests drift from source |
| `xrepo mcp` | serve the lookups over MCP |

`owner` and `consumers` accept a registered pattern, a concrete path, or a full
URL. Someone editing a handler knows the pattern; someone reading a log line knows
the path. Both resolve through the same parameter-aware matcher.

---

## How the config bridge works

Two inputs, both already maintained elsewhere, so nothing is retyped by hand:

```
values     <- the service's own config TOML (top-level keys ending in "url", any case)
base_urls  <- the service's Kubernetes Service manifests, as in-cluster DNS
```

`cmd/syncconfig` regenerates the config map from those. `extra_base_urls` is the
one hand-maintained field, and it earns its place: a service is often reached at
an address no manifest declares — an internal load-balancer IP, a public hostname,
a legacy alias. In the sample workspace, `orders-service` is configured with
`http://10.0.0.10/` while Kubernetes only knows
`catalog-service-production.production.svc.cluster.local:8080`. Drop the alias and
the edge silently stops resolving.

Matching is parameter-aware and reports its bindings, so a match is auditable
rather than asserted:

```json
{
  "source_repo": "orders-service",
  "source_call_site": { "file": "model/featured.go", "line": 62 },
  "target_repo": "catalog-service",
  "target_route": "/:tenant/v1/catalog/:catalog_id",
  "normalized_url": "http://10.0.0.10/en/v1/catalog/featured",
  "confidence": "config-resolved",
  "param_bindings": { ":tenant": "en", ":catalog_id": "featured" }
}
```

Where two repositories claim the same address, the edge is marked `ambiguous`
with the alternatives named, rather than emitting one edge per claimant — that
would present a coin flip as two facts.

---

## Fault isolation, and why it fails closed

`xrepo diagnose` traverses to the owning service, then re-issues the call and
compares. Three things constrain it.

**Replay is authorized per payload, not per route.** A route can be side-effect
free for one body and mutating for another. The sample `CatalogDetails` handler
spawns a write only when `include_archived` is true with a non-empty `seen_ids`,
and refreshes a cache on *every* request including GET. A route-level tag would
authorize both. The tag therefore pins the exact body:

```json
"safe_to_replay": {
  "required_body": { "include_archived": false, "seen_ids": [] },
  "acknowledged_side_effects": [
    "model.RefreshCatalogCache runs on EVERY request, GET included. Tolerated: it
     rewrites a cache entry derived from the same read, so a replay converges to
     the state a real call would have left."
  ],
  "justification": "SyncSeenItems is unreachable for this payload. The tag does
    NOT cover the route in general."
}
```

Replay is refused when there is no tag, no justification, no declared side
effects, a method mismatch, or **any** difference in the body. Refusal happens
before a request is constructed — tests assert nothing reaches the network.

**A clean replay does not exonerate the caller.** One successful replay shows the
downstream is healthy *now*. That fits a caller-side bug and a since-recovered
downstream fault equally well, and those call for opposite actions. The default
verdict is therefore `fault-is-local-or-transient`, with next steps. Passing
`--reproducible` — a claim the tool trusts but cannot verify — unlocks the
definitive `fault-is-local`.

**Cycles terminate on structure, not timeout.** Services that call each other are
normal; the sample workspace contains a real cycle. The traversal keeps a
visited-set and refuses re-entry. Where a repository has more than one outbound
dependency, the branches not taken are recorded in the hop's `unexplored`, so a
partial answer does not read as a complete one.

---

## MCP integration

```json
{
  "mcpServers": {
    "xrepo-context": {
      "command": "/path/to/xrepo",
      "args": ["mcp", "--workspace", "/path/to/workspace.yaml"]
    }
  }
}
```

Five tools: `xrepo_route_owner`, `xrepo_route_consumers`,
`xrepo_repo_dependencies`, `xrepo_trace`, `xrepo_replay`.

This is designed to sit **alongside** per-repository code intelligence, not
replace it. Deep questions inside one repository are someone else's job; these
tools answer only which repository owns what, and which side of a boundary a
fault is on.

---

## Keeping it honest

Static manifests are only as good as their last refresh, so drift fails the build:

```bash
go run ./cmd/syncconfig -check                    # config maps match their sources
go run ./cmd/xrepo verify --require-edges 2       # manifests match the source tree
```

`verify` also fails on a **safe-to-replay tag whose route no longer exists** —
that is a live replay authorization for an endpoint nobody re-reviewed, which is
worse than merely stale. `.github/workflows/ci.yml` runs both.

---

## Scope and limits

Stated plainly, because a cross-repo tool that overstates its coverage is worse
than none.

- **Go + Echo only.** The extractor is one framework in one language. The
  resolver, index, traversal, and replay layers are framework-agnostic; adding a
  language means writing a new extractor against the same manifest schema.
- **HTTP only.** No gRPC, queues, topics, or database-level edges.
- **Bounded by the workspace.** An empty `consumers` result means *no registered
  repository calls this* — not *nothing calls this*. Unlisted services, mobile
  clients, and non-HTTP consumers are invisible. The MCP tool descriptions say so,
  to keep an agent from reading silence as safety.
- **Only statically-known request bodies are recovered.** A body assembled at
  runtime yields `null` and can never satisfy a payload-scoped tag — correct, but
  it means write-shaped calls are generally not replayable. In the sample
  workspace 1 of 2 edges is replayable, and a test pins that ratio.
- **`extra_base_urls` is hand-maintained.** It is the one input with no
  machine-readable source, and `verify` cannot catch a stale entry.
- **Call-graph reachability resolves by bare function name**, so two packages
  exporting the same identifier over-approximate. That is the safe direction: it
  may over-report entry points, never hide a real path.
- **`--reproducible` is an unverified claim.** The tool trusts the caller rather
  than re-observing the original failure.
- **The demo's replay is circular in isolation.** `demo/run.sh` points at a stub
  whose response is fixed by a flag. The evidence is the *discrimination* across
  runs — identical caller, payload, and tooling, different verdict — not any one
  verdict.

---

## Relationship to GitNexus

This does not use, extend, or depend on GitNexus.

GitNexus already ships a **Groups** feature that covers much of what
[#2193](https://github.com/abhigyanpatwari/GitNexus/issues/2193) asks for:
cross-repo querying and impact, HTTP route links, package and shared-library
dependency detection, gRPC/Thrift/topic detection, manual links via group config,
and MCP access to grouped repositories. This project is not an alternative to
that, and does not implement most of it — no package dependencies, no gRPC,
topics, repository classification, or deployment-routing edges.

It exists because of one narrow case that sits underneath all of it. Running
group mode on a two-service **Go/Echo** pair and reading `contracts.json`
directly, its contract extractor produced 5 HTTP provider contracts against the
152 routes those services register, and **zero HTTP consumer contracts**, so
`crossLinks` was 0. Not a matching failure — neither end of the link was
extracted. That is one stack and one pair, so read it as a gap for Go/Echo rather
than a general recall figure.

Underneath that is a problem no amount of manifest scanning solves. Extracting
service signals from Kubernetes, Helm, or Terraform tells you *where a service
lives*. Linking a caller to it needs two further steps when the caller looks like
this:

1. **Substitute the config value into the caller's expression.** The URL exists
   nowhere as a literal — it is a config field joined to a constant through a
   helper, with a fallback branch in between.
2. **Match parameter-aware.** The resulting concrete path
   (`/en/v1/catalog/featured`) never string-equals the pattern that serves it
   (`/:tenant/v1/catalog/:catalog_id`), because both variable segments are route
   parameters.

Perfect infra-signal extraction still leaves that link unmade. Those two steps are
what this repository implements, and the sample workspace exists so the case can
be reproduced in a minute.

---

## Layout

```
cmd/extract      routes.json + dependencies.json from Go source
cmd/syncconfig   config-map.yaml from each service's TOML + k8s Services
cmd/resolve      config substitution and parameter-aware route matching
cmd/xrepo        lookups, traversal, replay, verify, MCP server

internal/extract    Echo route + outbound HTTP call extraction (go/ast)
internal/configsync config derivation from TOML and Kubernetes manifests
internal/resolve    config substitution, path matching, ambiguity handling
internal/index      combined static index and the lookups
internal/delegate   correlation ticket and cycle-safe traversal
internal/replay     fail-closed replay-based fault isolation

example/         two runnable sample services + their k8s manifests
workspace/       generated manifests for the sample services
demo/            end-to-end demo against a local stub
```

## License

MIT. See [LICENSE](LICENSE).
