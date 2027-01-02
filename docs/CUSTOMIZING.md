# Customizing

Most changes need no code. This guide covers domains, action targets, custom sources and checks, and the web UI. For providers, storage, and limits, see [Configuration](configuration.md).

## Change a domain

Copy a folder under `examples/`, edit its files, then test and load it:

```bash
./agent-factory domain test path/to/my-domain
./agent-factory load-domain path/to/my-domain
```

To build on another domain without copying it, set `extends: ../base-domain` and inspect the result with `agent-factory domain resolve path/to/my-domain`. [Domain authoring](DOMAIN_AUTHORING.md) covers every field.

Keep domain knowledge in the folder. The engine contains no names from any field of work, and CI enforces that.

## Connect an action target

Approved changes reach a real system only through a registered target. Configure one with a flag or a file:

```bash
AGENT_FACTORY_EGRESS_ALLOWLIST=127.0.0.1 ./agent-factory serve --http-target warehouse=http://127.0.0.1:9090/apply
./agent-factory serve --targets-config .agent-factory/targets.yaml
```

`targets.yaml`:

```yaml
targets:
  - name: warehouse
    kind: http
    url: http://127.0.0.1:9090/apply
    state_url: http://127.0.0.1:9090/state
    lookup_url: http://127.0.0.1:9090/lookup
  - name: mcp-apply
    kind: mcp
    transport: http
    url: http://127.0.0.1:9091/mcp
    tool: apply_change
```

Environment: `AGENT_FACTORY_TARGETS_CONFIG`, `AGENT_FACTORY_HTTP_TARGET=name=url`, `AGENT_FACTORY_HTTP_TARGET_URL`. Operator-loaded domain folders may declare `action_targets`. The HTTP API refuses `action_targets` so a caller cannot point the process at an arbitrary URL.

HTTP targets use the egress policy. A public webhook with an `http://` address is refused unless its host is on the allowlist. A loopback or private webhook needs its host in `AGENT_FACTORY_EGRESS_ALLOWLIST`. HTTP targets refuse a redirect to another origin. Configure `readback_url` or `state_url` (or an MCP `state_tool`) if delivery verification should read the remote system. Without that endpoint, verification stays `still_waiting` with note `readback unconfigured`.

Custom Go binaries import `github.com/idristarwala/agent-factory/pkg/factory`, `pkg/target`, and `pkg/source`, then call `RegisterTarget` and `RegisterSource`.

If execute runs with no target registered, the engine refuses and leaves the approval unused so the send can be retried after a target is configured.

## Add sources and checks

MCP action targets follow the outbound network policy. To reach a private address such as the one above, list its host in `AGENT_FACTORY_EGRESS_ALLOWLIST`. The target's tools are approved on first connection, and so is a tool you add to the target's configuration later. If a tool's description or input schema changes later, changes are refused until you review it with `agent-factory mcp tools --target NAME` and run `agent-factory mcp approve`.

A domain can declare HTTP, GraphQL, SQL, and MCP sources, and exact checks, without code. See [Domain authoring](DOMAIN_AUTHORING.md#observe-registered-sources-and-inline-evidence).

For anything else, build your own binary on the public Go packages:

| Package | Use |
| --- | --- |
| `pkg/factory` | Open a factory and register extensions |
| `pkg/source` | Supply evidence through `RegisterSource` |
| `pkg/target` | Deliver approved changes through `RegisterTarget` |

Shared checks and read-only HTTP tools can also be packaged as [add-ons](DOMAIN_AUTHORING.md#add-ons) and pinned to a domain.

A check that is skipped or fails to run is recorded as `could_not_tell`. It never counts as passed.

## Change the web UI

The UI is a React and TypeScript app in `web/`. It uses only the public HTTP API, and all permission checks happen on the server. `web/src/App.tsx` chooses the route. Shared state lives in `web/src/hooks/`, and screens live in `web/src/views/` and the existing page components. After editing `web/src`, rebuild it and the binary:

```bash
make build
```

`make build` copies the production bundle into `internal/webui/dist`. Git keeps only `placeholder.html` there, so hashed bundles never land in a commit and a UI build does not dirty the placeholder. CI fails if a hashed bundle is tracked, and the binary smoke test checks that the served UI matches the current `web/` build. A plain `go build` works without Node; `serve` then asks you to run `make build` or download a release binary.
