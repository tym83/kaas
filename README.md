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
| `cmd/kaas-site` | Server: embedded site (or the in-pod rebuild, see below), `/api/chat` (SSE), `/api/share`, `/a/<id>`, `/api/vote/<slug>`, `/healthz`. |
| `cmd/kaas-agent` | The virtual kvaps: a long-running loop that writes log entries, startup ideas, reports and blog posts into the site overlay. |
| `cmd/ogcard` | Renders `site/static/img/og-card.png`. |
| `internal/` | Chat proxy, share store, votes, rate limiting, HTTP server; `agent` (mood, scheduler, routines, gates, GitHub poller), `overlay` (activity merge), `sitebuild` (in-pod Hugo rebuild). |
| `internal/agent/topics/topics.json` | Curated blog topics: facts the post may rely on and the only sources it may cite. |
| `testdata/site` | Fixture content for building the site without real data. |
| `deploy/workshop` | Manifests for the `tenant-kaas` namespace. |
| `charts/kaas` | Helm chart: the site, the agent, optional Llama Guard and bundled gpt-oss-20b. |
| `cozystack/` | Cozystack app catalog: the `Kvaps` kind for the tenant dashboard. |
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
| `GUARD_BASE_URL` | empty | Llama Guard 3 on llama.cpp; empty = deterministic filter only |
| `SHARE_DIR` | `./data` | Recorded and shared answers, `votes.json` |
| `PUBLIC_URL` | from request | Absolute origin for share links and OG tags |
| `TRUST_PROXY` | `true` | Use `X-Real-IP` / `X-Forwarded-For` for client IPs |
| `SITE_DIR` | embedded | Serve the site from disk instead |
| `SITE_SRC` | unset | Site sources (`hugo.yaml`, layouts, base content and data). When set, the site is rebuilt in the process: once at startup and 30 s after the overlay stops changing |
| `SITE_OVERLAY` | `./data/overlay` | The agent's overlay (`content/`, `data/activity.json`, `data/status.json`, `data/agent-state.json`) |
| `SITE_BUILD_DIR` | `$TMPDIR/kaas-site` | Staging and output of rebuilds (an `emptyDir` in the pod) |
| `HUGO_BIN` | `hugo` | Hugo binary for rebuilds |
| `AGENT_STATE_FILE` | `$SITE_OVERLAY/data/agent-state.json` | The agent's mood and open items, served as `GET /api/agent-state` |
| `CHAT_PER_HOUR`, `LLM_CONCURRENCY`, `LLM_QUEUE` | `20`, `2`, `16` | Limits |
| `CHAT_DAILY_BUDGET` | `3000` | Global chat requests per UTC day |

`kaas-site build` (with the same variables) builds the sources plus the
overlay once and prints the output directory, for local previews.

## The agent

`kaas-agent` runs next to `kaas-site` in the same pod and shares `/data`.
It never posts outside the site: no Slack, Telegram or GitHub writes.

- **Mood.** `curiosity / focus / confusion / zeal` drift as a bounded random
  walk with mean reversion and get nudged by events (a third business-impact
  question raises confusion, an aeman increment with a new order lowers it,
  an article lifts zeal).
- **Forks.** `kvaps-lab/cozystack-drift` and `kvaps-lab/aeman-drift` are his
  own, fully independent forks: he merges to main and ships releases himself,
  needs nobody's approval and proposes nothing upstream. The prompts say so.
- **Scheduler.** Every 20–90 random minutes it picks a routine from a
  mood-weighted distribution: `#general` chatter, a business-impact question
  about a real recent commit, `#aeman` «запутался в приоритетах…» (high
  confusion), a blog post (at most every 3 days, so about twice a week; off
  unless `AGENT_BLOG=on`, the CPU model makes factual slips in deep dives).
  Anchors with deterministic jitter, Europe/Prague: startup idea ~09:00±20m,
  daily report ~10:00±15m, weekly report Saturday ~19:00±40m, fork
  direction posts Sunday ~18:00±60m. An anchor whose time in the current
  period (today, or this ISO week for weekly ones) has passed runs as soon
  as the agent is up, so a restart after 10:00 still writes today's report;
  one marked done whose page is missing runs once more. Earlier days are
  never backfilled.
- **Fork direction.** Weekly and 1–3 hours after a new release of a fork,
  he reads the fork's `DIRECTION.md`, the tail of `EVOLUTION.md` and the
  latest release notes (raw.githubusercontent.com and the API, conditional
  requests) and writes «Куда я веду форк Cozystack / aeman» to
  `content/blog/<date>-fork-direction-<repo>.md` (+ `.en.md`,
  `doc_kind: direction`): an `#articles` entry with milestone `article` and a
  `#general` entry linking it. Only the writer model writes it; without one,
  without `DIRECTION.md`, or with nothing new since the last post it skips.
- **Priority confusion loop.** When confusion crosses 0.6 upwards an episode
  starts (`confused_since`) and he posts «Запутался в приоритетах… Пойду
  доработаю aeman.» right away, once per episode; it ends below 0.4. A new
  aeman-fork commit about priorities (subject or the newest part of
  `EVOLUTION.md`), or a new or changed `PRIORITIES.md`, is posted to `#aeman`
  as «Доработал aeman: <increment>. Теперь порядок такой: 1) … 2) … 3) …»
  (the first three items of `PRIORITIES.md`), resolves the open «запутался»
  entries and lowers confusion; `PRIORITIES.md` lines that are his own
  chatter («запутался…», «…бизнес-импакт?») are left out of the order.
  Mood, open items (real work only: in-progress `#github`, `#lab`,
  `#incidents`, `#articles` or fork/rewrite entries of the last 72 h, plus
  «Продолжить: <subject>» for the latest commit of every watched repo active
  in the last 48 h; never `#general`, `#aeman`, `#ideas` or business-impact
  questions; deduplicated, at most 8, newest first) and `confused_since`
  are written to
  `data/agent-state.json` in the overlay (on change only; it does not trigger
  site rebuilds) and served by `kaas-site` as `GET /api/agent-state`, which
  drift-evolver reads.
- **GitHub.** Every 10 minutes it polls `GITHUB_REPOS` through the public REST
  API with conditional requests (ETag), without a token. New commits (bursts
  within 30 minutes are one entry), opened and merged PRs and releases become
  `#github` entries with a model-written one-line «why». Only drift-evolver's
  own commits count as kvaps' work: author and committer are the drift
  identity (`DRIFT_EMAIL`) and the message has its `Assisted-by:` trailer;
  PRs and releases only from `DRIFT_LOGIN`. Mirrored upstream history by real
  people and bot activity (dependabot) are never reported. The first poll of a repo only reports the last
  `-lookback` (3 h). With `GITHUB_ORG` the repository list is the org's
  public repositories (refreshed hourly) and each poll is one conditional
  request to `/orgs/<org>/events`; only repositories with new pushes, PRs or
  releases are then polled, and only for the lists those events need, which
  keeps the agent well under the 60 requests/hour anonymous limit. A new
  repository gets one full poll; when the org feed fails, every repository is
  polled. A repository that moved into the org keeps what was already
  reported under its old name.
- **Output.** Everything is written in Russian and English: entries with
  `what` / `what_en`, pages as `<name>.md` + `<name>.en.md` with
  `generated: true` in the front matter, `data/status.json` after every
  action. Every entry carries the seed of the action; the state (mood, RNG,
  GitHub ETags and recent events) lives in `/data/agent/state.json`.
- **Gates.** Model output is stripped of reasoning and harmony tokens and
  rejected for emoji, markdown tables or structure in log lines, Cyrillic in
  English fields, Latin-only Russian fields, length bounds, claims of being
  Andrei, mentions of customers, prices and `BANNED_TERMS` (comma-separated,
  supplied by the operator); ideas also may not carry invented figures
  (percentages, «в N раз», "10x"), plus the chat's deterministic output filter
  (`internal/guard`: impersonation, profanity, contacts). Two retries, then the action is skipped and
  logged. Blog sources come only from the topic list; links the model writes
  are removed.
- **Model etiquette.** One request at a time, and none while llama.cpp
  reports a busy slot (`/slots`): it backs off from 20 s to 2 min, up to
  15 min, so the public chat always goes first.

| Variable | Default | Meaning |
| --- | --- | --- |
| `LLM_BASE_URL`, `LLM_MODEL` | `http://127.0.0.1:8081`, `gpt-oss-20b` | Model |
| `GITHUB_ORG` | unset | Watch every public repository of this org (`kvaps-lab`): `*-drift` repos are the forks (`#github`, category `fork`/`aeman`), the rest are rewrite projects (`#github`, category `rewrite`). Replaces `GITHUB_REPOS` |
| `GITHUB_REPOS` | `kvaps-lab/cozystack-drift,kvaps-lab/aeman-drift` | Watched repositories when `GITHUB_ORG` is unset |
| `DATA_DIR` | `./data` | Overlay in `overlay/`, state in `agent/state.json` |
| `SITE_SRC` | `site` | Base sources, read for idea dedup and existing pages |
| `TZ` | `Europe/Prague` | Time zone of the anchors |
| `BANNED_TERMS` | empty | Extra terms the gates reject |
| `AGENT_BLOG` | `off` | `on` enables short deep-dive posts (needs a writer model) |
| `WRITER_MODE` | `api` | `kimi-cli`: long texts (ideas, reports, posts) are written by the Kimi Code CLI (see below); short log lines stay on the local model |
| `KIMI_CODE_HOME`, `KIMI_TIMEOUT` | `/data/kimi`, `10m` | `kimi-cli` mode: CLI binary (`bin/kimi`), login and sessions; timeout of one call |
| `WRITER_BASE_URL`, `WRITER_MODEL`, `WRITER_API_KEY` | unset | `api` mode: optional remote OpenAI-compatible model for long texts, e.g. Kimi Code `https://api.kimi.com/coding/v1`, `kimi-for-coding` (not used in the workshop deployment) |
| `DRIFT_EMAIL`, `DRIFT_LOGIN` | drift-evolver's identity (`tym83`) | Whose commits, PRs and releases are kvaps' work |

### Kimi Code CLI writer

With `WRITER_MODE=kimi-cli` the agent runs the official
[Kimi Code CLI](https://moonshotai.github.io/kimi-code/) logged in to the
owner's Kimi account, the same way drift-evolver does; no API key is
involved. Each long text is one `kimi --agent-file <file> -p "<prompt>"`
call: a fresh empty work directory, an agent file whose body is the voice
brief and which allows no tools (`tools: []`), a clean environment
(`HOME`, `PATH`, `KIMI_CODE_HOME` and locale only), one call at a time,
`KIMI_TIMEOUT` per call. The answer is the CLI's stdout without the resume
hint and the leading `• `.

The container (`ghcr.io/tym83/kaas-agent`, Debian slim, uid 65532) installs
the CLI at start into `/data/kimi/bin` if it is missing (`kimi-install`: the
official installer, which checks the binary's SHA-256 from the release
manifest). The login is done once and lives on the volume:

```sh
kubectl --context <ctx> -n tenant-kaas exec -it deploy/kaas-site -c kaas-agent -- kimi-login
```

It is a device-code login: open the printed URL in a browser and confirm
the code. Until then the agent logs `kimi CLI is not logged in` every 10
minutes, ideas and reports are written by the local model and the blog
waits. When the CLI reports `reason: failed` (the plan's quota is
exhausted) every writer routine is skipped for 30 minutes, doubling up to
4 hours while it repeats; one answer resets the backoff.

Dry run of every routine into a temporary overlay, against a port-forwarded
model, with a fake clock so the last day of the forks has activity:

```sh
kubectl --context <ctx> -n tenant-kaas port-forward svc/llm-gptoss 28473:8080 &
LLM_BASE_URL=http://127.0.0.1:28473 go run ./cmd/kaas-agent -once all \
  -overlay /tmp/ov -state /tmp/ov/state.json -lookback 48h \
  -now 2026-11-27T19:00:00+01:00 -force
SITE_SRC=site SITE_OVERLAY=/tmp/ov go run ./cmd/kaas-site build
```

Reasoning from gpt-oss (a separate `reasoning_content`/`reasoning` field or
inline harmony channels) is never streamed to the client. Guardrails (input
and output filters, the Llama Guard classifier, share integrity, `/metrics`)
are described in `SPEC-site.md`.

## Install

Helm, into any Kubernetes cluster, with a chat model you already run (or
`--set model.enabled=true` for the bundled gpt-oss-20b on CPU):

```sh
helm install kaas oci://ghcr.io/tym83/charts/kaas --version 0.1.0 \
  -n kvaps --create-namespace \
  --set chat.baseUrl=http://llm-gptoss.models.svc:8080
kubectl -n kvaps port-forward svc/kaas 8080:80
```

Cozystack, as a marketplace app: add the catalog once, then order `Kvaps`
in a tenant from the dashboard (PaaS) or with
[`cozystack/examples/kvaps.yaml`](cozystack/examples/kvaps.yaml):

```sh
kubectl apply -f https://raw.githubusercontent.com/tym83/kaas/main/cozystack/init.yaml
```

Values, presets, the Kimi login and a recorded live install of both paths
are in [docs/install.md](docs/install.md).

## Deploy

Two images are built from the one `Dockerfile` and pushed on every push to
`main`. `ghcr.io/tym83/kaas-site` (distroless, the default target) carries
both binaries, a pinned static `hugo` and the site sources in `/srv/site`;
the pod's `kaas-site` container runs it. `ghcr.io/tym83/kaas-agent`
(`--target agent`, Debian slim) carries the `kaas-agent` binary, the site
sources and what the Kimi Code CLI needs; the sidecar runs it.

```sh
make manifests                                   # copies the persona, renders
kubectl --context <ctx> apply -k deploy/workshop
```

## License

Apache 2.0, see [LICENSE](LICENSE).
