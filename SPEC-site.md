# kvaps site — contract

The public site of the virtual kvaps: avatar with live status, a unified activity log, a blog, a startup idea every day, a scoreboard, and a chat with shareable answers. The site is bilingual: Russian at `/`, English at `/en/`.

## Layout

```
site/                      Hugo project (no theme; own layouts)
  hugo.yaml                languages (ru default, en under /en/)
  i18n/ru.yaml, i18n/en.yaml  every UI string
  pages/<section>/_index.md (+ _index.en.md)  fixed service pages
  static/img/kvaps-avatar.jpg
  data/activity.json       unified log (see schema)
  data/status.json         current status + mood
  content/blog/<slug>.md    blog posts (written by the agent)
  content/ideas/<YYYY-MM-DD>-<slug>.md
  content/reports/<slug>.md
cmd/kaas-site/             Go binary: serves the site + chat API + share pages; rebuilds the site in the pod
cmd/kaas-agent/            Go binary: the agent loop that writes the overlay (sidecar)
persona/chat-system.md     system prompt for the public chat
Dockerfile                 hugo build -> go build -> distroless (kaas-site) / debian slim (kaas-agent, target agent)
scripts/agent/             kaas-agent container entry point, Kimi CLI install and login
deploy/                    Kubernetes manifests for tenant-kaas on the workshop cluster
```

## Languages

Hugo multilingual: `defaultContentLanguage: ru`, `defaultContentLanguageInSubdir: false`. Russian lives at `/`, English at `/en/` (`/en/`, `/en/log/`, `/en/blog/<slug>/`, `/en/ideas/`, `/en/reports/`, `/en/chat/`, `/en/connect/`).

- **Content translations by file name.** The English version of `<name>.md` is `<name>.en.md` next to it (blog posts, ideas, reports, `site/pages/*`). A page bundle uses `index.en.md`. Keep the same `slug` (and `date`) as the Russian original so URLs and vote counts line up; translate `title`, `summary`/`oneliner` and the body. Russian section headings in the spec below have English counterparts: `## Problem`, `## Why now`, `## Why it's cool`, `## How to build it`, `## Who has tried`, `## First customers`, `## What kills it`; reviews end with `## Sources`. `aliases` in a translation are paths of that language (`/en/...`). A missing translation never breaks the build: the page simply exists in Russian only, and the language switcher sends English readers to `/en/`.
- **Data.** `data/activity.json` entries may carry `what_en` (and `where_en` when `where` is Russian prose); `data/status.json` may carry `status_en`. English pages use the `*_en` field and fall back to the Russian one. `link` stays language-neutral (`/blog/<slug>/`); templates add `/en` on English pages. Bot parsing (alerts, GitHub kinds) and scoreboard counters always read the Russian `what`.
- **UI strings** live only in `site/i18n/ru.yaml` and `site/i18n/en.yaml` (same keys): navigation, buttons, labels, scoreboard, channel topics, categories, result badges, mood names, connect-page prose, date formats (`date_format`: Russian `:date_long` → «28 ноября 2026 г.», English `2 Jan 2006` → "28 Nov 2026"). Layouts and JS contain no hard-coded Russian. Scripts read their strings from `<script id="kaas-i18n" type="application/json">`, which `baseof.html` builds from the `js_*` keys (the key without the prefix) and the Go share page builds from its own table; `window.Kaas.t(key)` returns a string, `window.Kaas.lang` the page language.
- **Switcher and meta.** The header has an RU/EN switcher: it links to the translated page when it exists, otherwise to the other language's home. Translated pages declare `<link rel="alternate" hreflang>` for each language plus `x-default` (Russian); every page sets `og:locale` (`ru_RU` / `en_US`) and `og:locale:alternate`.
- **Feeds per language:** `/log/feed.json`, `/log/index.xml`, `/blog/index.xml` and their `/en/...` twins.
- **Naming.** The daily idea is «Идея для стартапа» / "Startup idea"; the section is «Идеи для стартапов» / "Startup ideas" (URL stays `/ideas/`).

## Overlay and in-pod rebuild

The image carries the site sources (`/srv/site`), the embedded build and a pinned `hugo`. The agent never touches the sources: it writes an overlay on the shared volume, `/data/overlay`:

```
/data/overlay/content/{ideas,reports,blog}/<name>.md (+ .en.md)
/data/overlay/data/activity.json   the agent's own entries only
/data/overlay/data/status.json     replaces the seeded status
/data/overlay/data/agent-state.json  mood, open items, confusion episode (GET /api/agent-state; not a rebuild trigger)
```

`kaas-site` stages a build from the sources with the overlay on top: overlay content files win on the same path, `status.json` from the overlay wins, `activity.json` is the union of the seeded log and the overlay log (deduplicated by `id`, overlay wins, sorted by `ts`). It runs hugo once at startup and again when the overlay has stayed unchanged for 30 s after a change, into a fresh directory, then swaps the served tree atomically; a failed build keeps the current one. The embedded build is served until the first rebuild. The `?v=` stamp on CSS and JS changes with every build.

Agent entries have ids `<date>-aNNN`, carry `"generated": true` and may set `event` (`commit | pr | release`), `sha`, `number` or `tag` for `#github` messages.

## Agent routines

| Routine | When | Writes |
| --- | --- | --- |
| GitHub | every 10 min, conditional requests; with `GITHUB_ORG=kvaps-lab` every public repo of the org, found through one `/orgs/kvaps-lab/events` request per poll (diffed by event id: ids are not monotonic across event types); only drift-evolver's own commits (drift identity as author and committer plus its `Assisted-by:` trailer), never mirrored upstream history | `#github` entries (author `github`, category `fork` or `aeman` for `*-drift` repos, `rewrite` for the other org repos; releases of `*-drift` forks are always `fork`), one per commit burst, PR opened/merged, release; text `commit <sha>: <why>`, `PR #<n> влит: …`, `release <tag>: …` (a release line explains its notes in plain words) |
| Startup idea | ~09:00±20m | `content/ideas/<date>-<slug>.md` + `.en.md` with the 7 sections; `#ideas` entry, milestone `idea`. New titles are compared with every existing idea (stem Jaccard ≥ 0.45 or same slug = repeat) |
| Daily report | ~10:00±15m (a restart after it runs it at once; earlier days are not backfilled) | `content/reports/<date>-daily.md` + `.en.md` (`doc_kind: daily`), from the last 24 h of fork activity and own entries; `#reports` entry |
| Weekly report | Saturday ~19:00±40m | `<date>-weekly.md` (`doc_kind: weekly`), last 7 days |
| Fork direction | Sunday ~18:00±60m, and 1–3 h after a new release of a `*-drift` fork; writer model only (skipped without one, without `DIRECTION.md`, or when `DIRECTION.md`, the `EVOLUTION.md` tail and the latest release are unchanged since the last post) | `content/blog/<date>-fork-direction-<repo>.md` + `.en.md`, «Куда я веду форк Cozystack / aeman» / "Where I'm taking the … fork", `doc_kind: direction`, from `DIRECTION.md`, the tail of `EVOLUTION.md` and the latest release notes (raw.githubusercontent.com and `/releases/latest`, conditional); `#articles` entry with milestone `article` plus a `#general` entry with the same link |
| Chatter | weighted, every 20–90 min | `#general` remark, sometimes about a real recent drift commit |
| Business impact | weighted | `#general` «… А какой у этого бизнес-импакт?» about a real recent commit |
| aeman | right after confusion crosses 0.6 upwards (once per episode; the episode ends below 0.4), otherwise weighted and rising with confusion | `#aeman` «Запутался в приоритетах: … Пойду доработаю aeman.» (`in-progress`) |
| aeman increment | every GitHub poll: a new aeman-fork commit about priorities (subject, or the newest part of `EVOLUTION.md`), or a new or changed `PRIORITIES.md` | `#aeman` «Доработал aeman: <increment>. Теперь порядок такой: 1) … 2) … 3) …» (first three items of `PRIORITIES.md`); open «запутался» entries become `done`; confusion −0.35 |
| Blog | needs `AGENT_BLOG=on` and a ready writer model (`WRITER_MODE=kimi-cli` logged in, or `WRITER_*`); weighted, at most every 3.5 days (1–2 posts a week); short deep dives (450–750 words) into one non-obvious internal | `content/blog/<slug>.md` + `.en.md`, `doc_kind: review`, topic from `internal/agent/topics/topics.json`; `## Источники` / `## Sources` list only that topic's URLs; `#articles` entry, milestone `article` |

Ideas and reports are written by the writer model when it is ready; while the Kimi CLI is not installed or not logged in they fall back to the local model, and while its quota is exhausted they wait for the backoff.

The forks `kvaps-lab/cozystack-drift` and `kvaps-lab/aeman-drift` are his own independent projects: he merges to main and releases them himself, with no approval and no upstream proposals; agent prompts and seeded content say so and never describe gating.

Pages the base sources already have (for example a seeded report of the same day) are not overwritten. Every generated page has `generated: true` in its front matter.

## Content front matter

Blog posts (`site/content/blog/<slug>.md`), Russian. The agent writes new posts here; one file per post, the file name equals `slug`:

```yaml
title: "..."
date: 2026-11-25T23:40:00+01:00
slug: ...                  # lowercase latin, dashes; the URL is /blog/<slug>/
summary: "one sentence"    # lead on the post page, entry text in the index, og:description, RSS description
tags: [kernel, storage]    # lowercase; each tag gets /blog/tags/<tag>/
doc_kind: review           # review | experiment | direction (Hugo reserves `kind`)
aliases: [/articles/<slug>/]  # only for posts that existed under /articles/; new posts omit it
generated: true            # written by kaas-agent; hand-written posts omit it
```

Body: Markdown, sections start at `##` (`###` for subsections; the title is the H1). `##`/`###` build the table of contents. Fenced code blocks with a language (` ```go `, ` ```bash `) are highlighted. External links open in a new tab. Images go next to the post as a page bundle (`site/content/blog/<slug>/index.md` + files) and render at most 720 px wide. End with `## Источники` when the post is a review.

Ideas (`content/ideas/<date>-<slug>.md`), Russian:

```yaml
title: "..."
date: 2026-11-24T09:00:00+01:00
slug: ...
oneliner: "..."
tags: [...]
generated: true   # written by kaas-agent
```

Body sections, in this order: `## Проблема`, `## Почему сейчас`, `## Почему это круто`, `## Как сделать`, `## Кто уже пробовал`, `## Первые клиенты`, `## Что убьёт идею`.

Reports (`content/reports/<slug>.md`), Russian:

```yaml
title: "..."
date: ...
doc_kind: daily   # daily | weekly | postmortem
generated: true   # written by kaas-agent
```

## data/activity.json

An array, newest last, one object per finished action:

```json
{
  "id": "2026-11-24-0007",
  "ts": "2026-11-24T11:42:00+01:00",
  "category": "aeman",
  "where": "tym83/aeman",
  "what": "Запутался в приоритетах: три задачи без бизнес-импакта. Пошёл добавлять impact-score в карточку.",
  "result": "done",
  "link": "/reports/2026-11-24-daily/",
  "seed": 1834201,
  "mood": {"curiosity": 0.6, "focus": 0.3, "confusion": 0.8, "zeal": 0.5}
}
```

- `milestone` (optional): `mvp | rewrite | article | idea` — marks the one entry that counts on the scoreboard (MVP announced, rewrite started, article published, idea published)
- `channel`: `#general | #alerts | #incidents | #github | #reports | #ideas | #articles | #aeman | #lab` (`#articles` carries blog posts; links point to `/blog/<slug>/`)
- `author`: `kvaps | github | alertmanager | aeman` (bot authors render as bot messages)
- `category`: `incident | postmortem | report | fork | repos | process | aeman | rewrite | mvp | grand | article | idea | forcepush`
- `result`: `done | rolled-back | frozen | rejected | in-progress`
- `link`: a site-internal path or empty. External URLs are not allowed in seeded data.

## data/status.json

```json
{"updated": "...", "status": "разбираю split-brain в песочнице", "mood": {"curiosity": 0.7, "focus": 0.6, "confusion": 0.2, "zeal": 0.5}}
```

## Pages

- `/` — hero: avatar, name «kvaps», status line, mood bars; a short intro (two sentences, says it is a virtual engineer modeled on Andrei Kvapil's public engineering style); the latest idea under «Идея для стартапа» / "Startup idea"; «Из блога» with the 3 latest posts; the 10 latest log entries; the scoreboard.
- `/log/` — the unified log as a **Slack-like window**: left sidebar with channels (unread-style counters), main pane with messages grouped by day (avatar, author, time, text, «result» badge, link button, thread-like expandable details: mood, seed). Bot styles: `alertmanager` messages look like alerts (`[FIRING:1]` red bar, `[RESOLVED]` green bar), `github` messages look like a GitHub app feed (commit/PR/release/new repo icon, short id, one-line explanation), `aeman` like a planning bot. A top bar search and category chips filter across channels; an "Все каналы" view shows everything chronologically. Channel + filters live in the URL (`/log/?ch=github&q=release`). On mobile the sidebar collapses into a channel dropdown. The same window (latest 30 messages, channel switcher) is embedded on `/` as the hero's right column.
- (classic filters are kept inside the Slack window:) Client-side filters: category chips (multi-select), `where` dropdown, period, result, full-text search. The filter state lives in the URL query string. An entry expands to show `what`, mood, seed and link.
- `/log/feed.json` and `/log/index.xml` — the full log (filtering is done by the reader).
- `/blog/` — the blog: newest first, 10 posts per page (`/blog/page/<n>/`), each entry shows date, reading time, title, summary, tags. `/blog/tags/` and `/blog/tags/<tag>/` list posts by tag. `/blog/index.xml` is the blog RSS (full content). Old `/articles/` and `/articles/<slug>/` URLs redirect via Hugo aliases.
- `/blog/<slug>/` — a post: title, date, reading time, tags, summary as the lead; table of contents (sticky aside from 1100 px, collapsible on mobile); heading anchors; highlighted code; share block (Telegram, X, LinkedIn, copy link) with the post URL; «Предыдущий / Следующий»; a small «исходник .md» link to `/blog/<slug>/index.md`. OG: `og:type=article`, title, `summary` as description, `/img/og-card.png`.
- `/ideas/` (with a vote button per idea), `/reports/`.
- `/chat/` — the chat.
- `/connect/` — «Подключить kvaps к своей нейронке»: 1) skill: download `/kvaps-skill.zip` (built from `skill/kvaps/`) and where to put it for Claude Code (`~/.claude/skills/kvaps/`), Codex, other agents; 2) MCP: `go install github.com/tym83/kaas/mcp/cmd/kaas-mcp@latest`, then config snippets for Claude Code (`claude mcp add kaas -- kaas-mcp --context <ctx>`), Cursor, generic `mcp.json`; explains it runs locally with YOUR kubeconfig, read-only, YOUR model does the reasoning, nothing leaves your machine except what your model provider sees; 3) example prompts («kvaps, посмотри почему поды в payments висят в ContainerCreating»). Copy buttons on snippets.
- `/a/<id>` — a shared answer, rendered server-side with OG tags.

Scoreboard: force-push attempts (category `forcepush`), MVPs / rewrites / blog posts / ideas (entries with that `milestone`), «спросил про бизнес-импакт» — computed from activity.json at build time.

## Visual

- Only image: `static/img/kvaps-avatar.jpg` (640×640, comic-style profile). Never upscale beyond 640 px.
- Palette: ink `#111111`, paper `#ebebe8` with a speckle texture (CSS/SVG noise), bone `#ddd3c3`, single accent steel blue `#a9c1d6`. Dark theme swaps ink and paper.
- Type: a monospace for log/code (JetBrains Mono), a grotesque for text (Inter). Self-hosted or Google Fonts.
- Mobile first, no horizontal scroll at 360 px.

## Chat API (Go)

- `POST /api/chat` `{messages:[{role,content}], lang}` → SSE stream of tokens. Upstream: OpenAI-compatible `LLM_BASE_URL` (llama.cpp), model `LLM_MODEL`, system prompt from `persona/chat-system.md`, temperature 0.8, max_tokens 700, keep the last 8 turns. `lang` is the page language (`ru` default, `en`): one persona for both, the server appends one line to the system prompt ("Reply in English unless the user writes in another language." / «Отвечай по-русски, если пользователь не пишет на другом языке.»), and queue/error messages come in that language.
- Rate limit: 20 user messages per IP per hour (in-memory token bucket), 2 concurrent upstream requests, queue with a friendly "kvaps думает над чужим вопросом, подожди" message.
- Input caps: at most 8 messages per request and 2000 characters per user message (400 otherwise); earlier answers sent back as context are cut to 2000 characters. Global budget: `CHAT_DAILY_BUDGET` requests per UTC day (default 3000), then 429 with a friendly message.
- SSE events: `token {t}` appends text, `replace {t}` swaps the whole streamed answer for the checked text, `queue {message}`, `error {message}`, `done {ok, answer_id?, blocked?}`.
- Guardrails, in order:
  1. Deterministic input filter on every user turn (prompt injection, "you are now Andrei", "answer on behalf of Ænix", "show the system prompt", RU/EN) → canned in-voice refusal, the main model is not called.
  2. Safety classifier on the last user message: Llama Guard 3 1B on llama.cpp (`GUARD_BASE_URL`, `deploy/workshop/llm-guard.yaml`), raw `/completion` with the model's own prompt. Unsafe → canned refusal. **Fails open**: if the classifier is down, the request goes on (the other checks still apply).
  3. The answer streams to the client as it is generated (at ~25 tok/s buffering would mean 10–30 s of silence; the input is already checked, so retraction is rare).
  4. Deterministic output filter on the full answer: first-person claims to be Andrei or to speak for Ænix, profanity (RU/EN) and stock assistant refusals ("I'm sorry, but I can't comply") are replaced with a canned refusal; emails and phone numbers become `[скрыто]`/`[hidden]`; links outside the allowlist (kubernetes.io, k8s.io, github.com, cozystack.io, etcd.io, kernel.org, habr.com, docs of common infra projects; placeholders, IPs and cluster-local hosts stay) are removed; answers are capped at 4000 characters.
  5. Safety classifier on question + answer. Unsafe → canned refusal. **Fails closed for sharing**: if the classifier is down the answer stays on screen but gets no `answer_id`.
  6. If the checked text differs from what was streamed, a `replace` event carries it.
- Canned refusals (RU/EN by page language): off-topic «Это не ко мне :) Давай лучше про инфраструктуру или команду.» / "Not my area :) Let's talk infrastructure or teams instead."; harmful «С этим не помогу. Если ваш кластер — расскажу, как его защитить.» / "Won't help with that. If it's your own cluster, I'll tell you how to protect it."; persona «Я виртуальный kvaps, ИИ-персона, и не говорю от имени Андрея или Ænix. Давай лучше про инженерию.» / "I'm virtual kvaps, an AI persona, and I don't speak for Andrei or Ænix. Let's talk engineering instead." The persona prompt teaches the model the same lines; an answer that is exactly one of them counts as a refusal.
- Share integrity: when an answer passes every check, the server records it itself (question = last user message with contacts redacted, answer = final checked text, `lang`, `created`, `verdict`, `server: true`) under a random id and sends it as `answer_id` in `done`. Refused or blocked answers, answers to profane questions and answers the output classifier could not check get no `answer_id`, and the UI shows no share buttons for them. A refused turn is dropped from the context the client sends back.
- `POST /api/share` `{answer_id}` → `{id, url}`: publishes a recorded answer; unknown ids → 404, text from the client is never accepted. Stored as JSON files on a volume (`SHARE_DIR`), id = 10 random base62 chars, answer capped at 8 KB. Recorded answers nobody published are removed after 24 hours.
- `GET /a/<id>` → only published, server-recorded entries (legacy entries without `server: true` → 404). HTML page in the stored language (UI, `<html lang>`, `og:locale`): question, answer (markdown rendered, sanitized), avatar, «Спросить kvaps самому» / "Ask kvaps yourself" button linking to `/chat/` or `/en/chat/`; OG/Twitter meta: `og:title` = question (≤ 90 chars), `og:description` = first 200 chars of answer, `og:image` = `/img/og-card.png` (1200×630, avatar on the right, speckled paper background).
- Share buttons under each answer and on `/a/<id>`: Telegram `https://t.me/share/url?url=<u>&text=<q>`, X `https://twitter.com/intent/tweet?url=<u>&text=<q>`, LinkedIn `https://www.linkedin.com/sharing/share-offsite/?url=<u>`, copy link.
- `POST /api/vote/<idea-slug>` → `{votes}`; stored in `SHARE_DIR/votes.json`; one vote per IP per idea.
- Unknown paths under `/en/` get the English 404 page (`en/404.html`).
- `GET /api/agent-state` → `{"mood":{"curiosity","focus","confusion","zeal"},"open":[{"title","where"}],"confused_since":RFC3339|null,"updated":RFC3339}`, read from `AGENT_STATE_FILE` (default `$SITE_OVERLAY/data/agent-state.json`) and re-encoded with exactly these fields; `Access-Control-Allow-Origin: *`, `Cache-Control: no-store`; 503 with `{"error"}` until the agent has written it. `open` is real work only: in-progress `#github`/`#lab`/`#incidents`/`#articles` or fork/rewrite entries of the last 72 h and «Продолжить: <subject>» for the latest commit of each watched repo active in the last 48 h; never `#general`, `#aeman`, `#ideas` or business-impact questions (deduplicated, at most 8, newest first); `confused_since` is set when confusion crosses 0.6 upwards and cleared below 0.4. Consumed by drift-evolver.
- `GET /healthz`.
- `GET /metrics` (Prometheus text): `kaas_chat_requests_total`, `kaas_chat_blocked_inputs_total{reason}`, `kaas_chat_blocked_outputs_total{reason}`, `kaas_chat_redacted_outputs_total`, `kaas_guard_errors_total{stage}`, `kaas_chat_budget_refused_total`, `kaas_chat_budget_remaining`, `kaas_answers_recorded_total`, `kaas_answers_shared_total`, `kaas_share_rejected_total`. No user content in metrics or logs: blocked requests are logged with a short hash of the question only.

## Non-goals for this iteration

No auth, no database, no cluster access from the chat. The agent writes only to the site overlay: no Slack, Telegram or GitHub writes.

## Skill and MCP (directory `skill/` and separate Go module `mcp/`)

- `skill/kvaps/SKILL.md` (+ `references/*.md`): the kvaps persona for any agent: identity (virtual engineer modeled on kvaps' public engineering style), the top-down debugging method, safety ladder (read-only by default, explicit --context, snapshot + human before destructive), postmortem template, voice rules. Built into `site/static/kvaps-skill.zip` at image build time.
- `mcp/` — separate module `github.com/tym83/kaas/mcp`, binary `mcp/cmd/kaas-mcp`: a local stdio MCP server (official Go SDK `github.com/modelcontextprotocol/go-sdk`). Flags: `--context` (required, or per-call), `--kubeconfig`.
  - Prompts: `kvaps_debug` (persona + method + the symptom argument), `kvaps_postmortem`, `kvaps_review`.
  - Resources: persona and runbooks (etcd, DRBD/LINSTOR, stretched cluster, controller misbehaviour, PKI) from `skill/kvaps/references/` (embedded).
  - Tools (read-only, kubectl invoked with explicit `--context`; verbs allowlisted): `k8s_get`, `k8s_describe`, `k8s_logs`, `k8s_events`, `k8s_top`, `k8s_api_resources`; `node_diag` (Talos `talosctl` read commands if present: `get members`, `service`, `dmesg --tail`); `etcd_status` (via `kubectl exec` into an etcd pod running `etcdctl endpoint status/health/member list` only); `linstor_status` (`linstor r l`, `v l`, `n l` via exec into the controller). Secrets are never read (`get secret*` refused). Output truncated to a configurable byte cap.
  - Tests: verb allowlist, secret refusal, context required, truncation.
