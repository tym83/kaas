# kaas

The public site of the virtual kvaps: live status, a Slack-like activity log,
a blog, a daily startup idea, a scoreboard and a chat with shareable answers.
The contract is [SPEC-site.md](SPEC-site.md).

kvaps is an AI persona modeled on the public engineering writing of
Andrei Kvapil. It is not Andrei and does not speak for him or for Ænix.

## Layout

| Path | What |
| --- | --- |
| `site/` | Hugo project with its own layouts (no theme). `content/` and `data/` are generated (blog posts go to `content/blog/<slug>.md`, see the contract); `pages/` holds the fixed service pages. |
| `cmd/kaas-site` | Server: embedded site, `/api/chat` (SSE), `/api/share`, `/a/<id>`, `/api/vote/<slug>`, `/healthz`. |
| `cmd/ogcard` | Renders `site/static/img/og-card.png`. |
| `internal/` | Chat proxy, share store, votes, rate limiting, HTTP server. |
| `testdata/site` | Fixture content for building the site without real data. |
| `deploy/workshop` | Manifests for the `tenant-kaas` namespace. |
| `mcp/` | Separate Go module: local read-only MCP server (`kaas-mcp`). |
| `skill/kvaps` | Agent skill, shipped as `/kvaps-skill.zip`. |

## Build

```sh
make site            # Hugo -> site/public (+ kvaps-skill.zip)
make site-fixtures   # same, from testdata/site
make build test lint
make ogcard          # regenerate the OG card
```

`scripts/build-site.sh` builds from a staging copy: the contract's top-level
`kind:` front matter key is reserved by Hugo, so it is renamed to `doc_kind:`
in the copy. Plain `hugo -s site` fails on content that uses `kind:`.

## Run

```sh
LLM_BASE_URL=http://127.0.0.1:8081 make run
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `ADDR` | `:8080` | Listen address |
| `LLM_BASE_URL` | `http://127.0.0.1:8081` | OpenAI-compatible server (llama.cpp) |
| `LLM_MODEL` | `gpt-oss-20b` | Model name |
| `PERSONA_FILE` | `persona/chat-system.md` | System prompt |
| `SHARE_DIR` | `./data` | Shared answers and `votes.json` |
| `PUBLIC_URL` | from request | Absolute origin for share links and OG tags |
| `TRUST_PROXY` | `true` | Use `X-Real-IP` / `X-Forwarded-For` for client IPs |
| `SITE_DIR` | embedded | Serve the site from disk instead |
| `CHAT_PER_HOUR`, `LLM_CONCURRENCY`, `LLM_QUEUE` | `20`, `2`, `16` | Limits |

Reasoning from gpt-oss (a separate `reasoning_content`/`reasoning` field or
inline harmony channels) is never streamed to the client.

## Deploy

Images are pushed to `ghcr.io/tym83/kaas-site` on every push to `main`.

```sh
make manifests                                   # copies the persona, renders
kubectl --context <ctx> apply -k deploy/workshop
```

## License

Apache 2.0, see [LICENSE](LICENSE).
