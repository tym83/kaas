# kaas-mcp

A local [MCP](https://modelcontextprotocol.io) server that gives your agent the
**kvaps** persona: a virtual infrastructure engineer modeled on the public
engineering style of kvaps, with his debugging method, safety ladder, runbooks
and a set of read-only cluster tools.

It runs on your machine over stdio, with your kubeconfig. Your model does the
reasoning; nothing leaves your machine except what your model provider sees in
the conversation.

## Install

```bash
go install github.com/tym83/kaas/mcp/cmd/kaas-mcp@latest
```

Requires Go 1.25+, `kubectl` in `PATH`, and `talosctl` for the Talos tool.

## Connect

### Claude Code

```bash
claude mcp add kaas -- kaas-mcp --context <ctx>
```

With a separate kubeconfig and Talos access:

```bash
claude mcp add kaas -- kaas-mcp --context prod --kubeconfig ~/.kube/prod \
  --talos-context prod --talosconfig ~/.talos/config
```

### Cursor

`~/.cursor/mcp.json` (or `.cursor/mcp.json` in a project):

```json
{
  "mcpServers": {
    "kaas": {
      "command": "kaas-mcp",
      "args": ["--context", "<ctx>"]
    }
  }
}
```

### Any other MCP client

Generic `mcp.json`:

```json
{
  "mcpServers": {
    "kaas": {
      "type": "stdio",
      "command": "kaas-mcp",
      "args": ["--context", "<ctx>", "--max-bytes", "65536"]
    }
  }
}
```

Then ask, for example: "kvaps, look at why pods in payments hang in
ContainerCreating", or pick the `kvaps_debug` prompt.

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `--context` | none | kubeconfig context every kubectl call is pinned to. If empty, every tool call must pass `context`. |
| `--kubeconfig` | kubectl default | kubeconfig path |
| `--talos-context` | none | talosconfig context for `node_diag`. If empty, every call must pass `talos_context`. |
| `--talosconfig` | talosctl default | talosconfig path |
| `--max-bytes` | `65536` | output cap per tool call; longer output is truncated with a note |
| `--timeout` | `30s` | timeout for every command |
| `--kubectl`, `--talosctl` | `kubectl`, `talosctl` | binaries to run |

## What it provides

**Prompts**

- `kvaps_debug(symptom)`: persona and method plus the symptom.
- `kvaps_postmortem(notes)`: turns incident notes into a blameless postmortem.
- `kvaps_review(diff_or_design)`: point-by-point review with a verdict.

**Resources**

- `kvaps://persona`: the full skill (`skill/kvaps/SKILL.md`).
- `kvaps://references/etcd`, `drbd-linstor`, `stretched-cluster`,
  `controllers`, `pki`, `postmortem-template`: runbooks.

**Tools** (all read-only)

| Tool | Runs |
|---|---|
| `k8s_get` | `kubectl get` (wide, yaml, json or name) |
| `k8s_describe` | `kubectl describe` |
| `k8s_logs` | `kubectl logs --tail=N` (never `--follow`) |
| `k8s_events` | `kubectl events` |
| `k8s_top` | `kubectl top pod\|node` |
| `k8s_api_resources` | `kubectl api-resources -o wide` |
| `node_diag` | `talosctl get members`, `service [id]`, `dmesg` (last lines), `etcd members`, `etcd status` |
| `etcd_status` | `kubectl exec` into an etcd pod: `etcdctl endpoint status --cluster`, `endpoint health --cluster`, `member list` (kubeadm layout by default; on Talos use `node_diag`) |
| `linstor_status` | `kubectl exec` into the LINSTOR controller: `linstor r l`, `v l`, `n l` |

## Security model

- **Read-only.** Every command passes a guard before it runs: kubectl verbs
  are limited to `get`, `describe`, `logs`, `events`, `top`, `api-resources`
  and `exec`; flags are allowlisted per verb and must be `--name=value`, so
  arguments cannot smuggle extra flags (`--raw`, `--as`, `--server`,
  `--token`, `-o jsonpath`, `--watch`, `--follow` are all refused).
- **Explicit context.** Every kubectl call carries `--context`, every talosctl
  call `--context` and `--nodes`. Nothing relies on the current context. A
  context pinned with `--context` cannot be switched per call.
- **No Secrets.** Any resource type containing `secret` or `token` is refused
  in every form (`secret`, `secrets`, `secret/x`, `pods,secrets`,
  `sealedsecrets`, `externalsecrets`, `tokenreviews`), for get, describe,
  events and logs.
- **No arbitrary exec.** `exec` can only run the fixed `etcdctl` and `linstor`
  read commands listed above, with validated flags. No shell is ever involved:
  commands are started with `os/exec` and an argv.
- **Bounded output.** Each result is capped at `--max-bytes`; logs and dmesg
  keep the tail, everything else the head.
- The server acts with your credentials. Give it a kubeconfig with a read-only
  role if you want the cluster to enforce the same rules.

## Development

```bash
make sync    # copy ../skill/kvaps into internal/persona/assets (embedded)
make check   # go build, go test, golangci-lint
```

Go embed cannot reach parent directories, so the module keeps a synced copy of
the skill; `TestAssetsInSync` fails when it drifts from `skill/kvaps`.
