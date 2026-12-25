# steward

A **product-agnostic platform** for building AI ops & support agents over an
open-source project. The engine knows nothing about any specific product — a
"domain" is supplied entirely by a `domain.toml`. A worked example domain ships
under `examples/`; the same engine serves any storage/infra project.

Named opspilot until v0.51.0, opsdoctor until v0.50.0 and oss-agent until v0.38.0.
`OPSPILOT_*`, `OPSDOCTOR_*` and `OSS_*` environment variables are still read, in
that order, when the `STEWARD_*` name is unset.

## What it does

- **Builds a knowledge graph** of a project's source, docs, and internal know-how
  by importing [Understand-Anything](https://github.com/Egonex-AI/Understand-Anything)
  `knowledge-graph.json` (AST + LLM ontology) and/or semantically ingesting prose
  docs/skills — all stored in [cortexdb](https://github.com/liliang-cn/cortexdb)
  (vectors + graph).
- **Answers & diagnoses** via an [agent-go](https://github.com/liliang-cn/agent-go)
  `Agent` (ReAct loop): it calls read-only **probes** and a GraphRAG
  **knowledge_search** tool, grounds answers in the real code/docs, and is guarded
  by a deterministic **red-line wall** that blocks destructive one-liners.
- **Triages logs** (`analyze-log`): any file/dir/archive → de-duplicated, ranked
  findings (generic severities + the domain's `error_patterns`) → optional
  AI root-cause grounded in the knowledge graph.

## Architecture

```
domain.toml ──┐                         ┌── probes (read-only diagnostics)
              ├── engine (product-free) ─┼── knowledge_search (GraphRAG / cortexdb)
repos/docs ───┘                         └── red-line safety wall (deterministic)
                          │
        agent-go Agent (ReAct) ── LLM (OpenAI-compatible) + embedder (e.g. ollama)
```

- `internal/domain`  — loads `domain.toml` (persona, entity/relation types,
  error_patterns, probes, repos, red_lines). The only place a "product" enters.
- `internal/knowledge` — cortexdb wrapper (embed, semantic search, graph upsert).
- `internal/graphimport` — imports Understand-Anything `knowledge-graph.json`.
- `internal/ingest` — semantic text ingest for prose docs/skills.
- `internal/cligraph` — a command line's `--help` pages (cobra, clap, argparse) as a graph:
  `cli_command` / `cli_flag` / `cli_argument` nodes, `has_subcommand` / `has_flag` /
  `has_argument` edges, and `implemented_by` from a command to its handler in the code graph.
- `internal/apigraph` — an OpenAPI/Swagger spec as a graph: `api_operation` / `api_schema` nodes,
  `accepts` / `returns` / `references` edges, `implemented_by` to the server function and
  `calls_api` from the command that calls it.
- `internal/loganalyze` — product-agnostic log triage engine.
- `internal/agents` — wires the agent-go Agent (tools + lint). Plain
  function-calling, so a question gets one clean answer.
- `internal/safety` — the red-line filter (regex, severity → unlock-key gate).
- `internal/extract` — ingest-time LLM ontology extractor (raw LLM, no agent loop).

## Commands

```
steward ask <question>       one-shot Q&A (ReAct: probes + knowledge_search)
steward diagnose <symptom>   same loop, framed for troubleshooting
steward chat                 multi-turn (history kept across turns)
steward serve                start the HTTP API (STEWARD_HTTP_ADDR, default :7634)
steward analyze-log <path>   triage a log file / dir / .tar.gz / .tar.xz / .zip, + AI diagnosis
steward ingest <dir>         ingest *.md docs
steward sync <dir>           the same, only for what is new or changed, and removing what was deleted
                             (--dry-run to look first, --as NAME when the path varies)
steward ingest-cli [--repo R] <bin>   walk every subcommand's --help into a command reference AND a
                             graph (command → flag / argument / subcommand); with --repo, each
                             command is linked to the function in R's code graph that implements it
                             (--code-path <prefix>[,…] when that code is not named for the binary)
                             Commands in answers are then checked against it: one with a
                             made-up subcommand or option goes back to the model once,
                             and is marked with a warning if it is still there
steward purge <id> | --prefix <p>  remove a source (its chunks and graph nodes) from the knowledge base
steward ingest-api [--repo R [--code-path D]] [--cli BIN] <spec>   an OpenAPI 3 / Swagger 2 spec as a
                             graph: each operation (method, path, parameters, body and response
                             fields) and the schemas it takes and returns; --repo links each to the
                             server function of its name (--code-path prefixes, tried narrowest first),
                             --cli to the command spelled with the same words
steward ingest-repo <url>    clone → understand → import (graph), or text fallback
steward refresh <url|dir>    purge one source (catches deletions) and re-import it
steward import-graph [--repo R] <f>   import an Understand-Anything knowledge-graph.json
steward search <query>       query the knowledge base directly (no LLM)
steward search-graph <query> search + one-hop graph expansion (calls/contains/…)
steward check <command...>   test a command against the red-line wall
steward domain               print the loaded domain config
```

## HTTP API (`steward serve`)

A thin JSON layer over the same agent + knowledge store. Address via `STEWARD_HTTP_ADDR`
(default `:7634`). Without an LLM key it serves the search endpoints only.

```
GET  /healthz                     status + loaded domain
POST /ask            {question}                  → {answer}        (one-shot)
POST /chat           {session_id?, message}      → {session_id, answer}  (multi-turn; history persisted)
POST /ask/stream     {question} or ?q=           → SSE token stream (falls back to one chunk);
                                                   on `event: reset`, clear the text shown so far
POST /diagnose       {question}                  → {answer}        (troubleshooting framing)
POST /search         {query, top_k}              → {hits}
GET  /graph/all      ?limit=500                   → the best-connected nodes; without limit, all of them
POST /search-graph   {query, top_k}              → {hits, related_via_graph}
POST /analyze-log    multipart 'log' file OR {path}   → triage groups; ?diagnose=true adds AI root-cause
GET  /runs           ?limit=50&status=&agent=         → recorded agent runs (CortexDB execution graph)
GET  /runs/stats     ?since=&until=&kind=&model_id=   → aggregated token, cost, success-rate, p50/p95 latency
GET  /runs/detail    ?id=<run_id>                     → run metadata + ordered LLM/tool steps
```

`steward serve` has no login: anyone who can reach it can use it. To put the page and
API behind your own, embed it with `Agent.WebHandler` and tell it who is asking
(`WebOptions.User`). Each user's chats are then their own, and paths on the server
and `/runs` are off. `WebOptions.Settings` adds a view where those you allow change the
title and the AI service while it runs; you save the change.

`WebOptions.Systems` keeps what your users look after, such as clusters or sites
(`OpenSystems`). Each has a setup, a topology, notes and a history. You write the function
that reads one; it gets a connection that can only read, and `Systems.Run` calls it once a
day. A chat can be about one system: the model is told what is saved, reads the system
again when that is too old, and saves lasting facts that the user mentions.

To put the chat into another web page, add one line there:

```html
<script src="https://assistant.example.com/widget.js" defer></script>
```

It adds a button that opens the chat; `web/public/widget.js` lists the options, such as
filling an element of the page instead. The chat runs in a frame, so your login has to
let that page frame it (`Content-Security-Policy: frame-ancestors`), serve `/widget.js`
without a sign-in, and, for a page on another site, set its cookie with `SameSite=None;
Secure; Partitioned`. The other page's own policy, if it has one, must allow the
assistant in `script-src` and `frame-src`.

Multi-turn history is keyed by `session_id` and persisted by agent-go's session
store (at `STEWARD_DB_PATH`), so conversations survive across requests and restarts.

`/chat/stream` also takes a multipart form with `message`, `session_id` and up to four
`file` fields: logs, archives of logs, small text files, or PNG, JPEG, WebP or GIF
pictures for a model that reads them. Secrets, host names and addresses in the text files
are hidden from the model, as in `analyze-log`, and restored in the answer. Pictures go
out as they are.

Two memory layers on `/chat`:
- **within-session** — agent-go session history (same `session_id`).
- **cross-session** — every turn is also embedded into cortexdb's memory
  (global `conversations` bucket); each new question semantically recalls relevant
  turns from *any* past conversation and prepends them as optional context. The
  response's `recalled` field reports how many were pulled. Toggle with
  `STEWARD_CONV_MEMORY=off`.

## Configuration (env)

```
STEWARD_DOMAIN_FILE     path to the active domain.toml (e.g. examples/example/domain.toml)
STEWARD_LLM_API_KEY     LLM key (OpenAI-compatible)   STEWARD_LLM_BASE_URL / STEWARD_LLM_MODEL
STEWARD_LLM_REASONING_EFFORT  reasoning_effort sent on every chat call ("none", "low", …); a local
                        reasoning model (qwen3.x on ollama) thinks before every call without it
STEWARD_EMB_API_KEY     embedder key                  STEWARD_EMB_BASE_URL / STEWARD_EMB_MODEL / STEWARD_EMB_DIM
STEWARD_KNOWLEDGE_DB_PATH  cortexdb path (default ./data/knowledge.db)
STEWARD_EXECUTION_DB_PATH  dedicated cortexdb path for run/cost audit (default execution.db beside STEWARD_DB_PATH)
STEWARD_EXECUTION_AUDIT    record agent runs & steps into execution graph (default on; set "off" to disable)
STEWARD_PROMPT_CACHE       explicit prompt-cache breakpoints on LLM calls (default on; set "off" to disable)
STEWARD_HTTP_ADDR       HTTP API listen address for `serve` (default :7634)
STEWARD_CONV_MEMORY     cross-session chat memory on /chat (default on; set "off" to disable)
STEWARD_UNDERSTAND_CMD  command run in a repo to produce knowledge-graph.json
STEWARD_ALCHEMY_ADDR    alchemy gRPC address; prose is then extracted through alchemy (see below)
STEWARD_ALCHEMY_TOKEN   its bearer token   STEWARD_ALCHEMY_TLS=1 to use TLS
```

Any OpenAI-compatible endpoint works, and the LLM and the embedder need not be the
same provider. What we run:

```
STEWARD_LLM_BASE_URL=https://cpa.superleo.app/v1  STEWARD_LLM_MODEL=gemini-3.8-flash-high
```

`STEWARD_EMBEDDINGS=off` runs without an embedder: text is found by keyword, and nothing is
sent to an embedding service. Commands, states and error strings are found well; a question
in other words than the document, or in another language, may miss. A knowledge base is built
one way or the other, so switching means ingesting again.

`steward eval cases.json -retrieval-only -k 5` checks, without calling a model, that search finds
each question's `expect` text; add `-fail-under 0.8` to use it as a test.

### Keeping the base up to date

`steward sync <dir>` does a document again when its text changed, or when the vocabulary, the
prompt or the model did, and skips the rest. It removes only documents that a sync of the same
source put in. If the model fails partway, a document keeps the graph it had, the command exits
with an error, and the next sync finishes it. Without an LLM key it stops, because reading the
docs again without one would remove their graphs; `--no-graph` says that is meant.

What the model said about each piece of text is kept in `extract-cache.db` beside the knowledge
base (`STEWARD_EXTRACT_CACHE=<file>`, or `off`), so building a base from nothing pays only for
text it has not seen. It holds the extracted entities and relations, and `purge` does not clear
it: delete the file to forget them. Extraction through alchemy does not use it.

`steward resolve --apply --save merges.json` keeps the merges you approve, and
`steward resolve --from merges.json --apply` makes them again in a new base.

A model that reasons before it answers can spend its whole reply doing so during `ingest`, which is
slow and may extract nothing. Set `STEWARD_LLM_REASONING_EFFORT=none` for that command.

The embedder used to query must match the one used to build the store (e.g. ollama
`embeddinggemma`, 768-dim) — so the LLM above can be swapped for another at any
time, and the embedder cannot.

## Building a new domain

1. Write a `domain.toml` (see `examples/example/domain.toml`): persona,
   entity/relation types, `error_patterns`, `probes`, `repos`, `red_lines`.
2. Point `STEWARD_DOMAIN_FILE` at it.

### Extraction through alchemy

By default prose is read into the graph by a built-in extractor: one LLM call
per chunk under the domain's vocabulary. With `STEWARD_ALCHEMY_ADDR` set, it
is read by [alchemy](https://github.com/liliang-cn/alchemy) instead. Each
document becomes one alchemy job of its chunks, checked against the
vocabulary translated from `domain.toml`, and what comes back carries what the
built-in extractor cannot say:

- every node and edge records the job, producer, model and ontology version it
  came from (`alchemy_*` metadata), and whether a model *inferred* it or a
  source *stated* it;
- a type the vocabulary does not declare, two names alchemy could not decide
  were one thing, and a chunk it could not read are reported per document
  rather than swallowed;
- a document whose sources contradict each other is **held**: its vectors are
  stored, its graph is not written, and the log names the job and the conflict
  to rule on.

Entities keep the store's identity — the same gateway named in forty documents
is one node — and `refresh`, `resolve`, `doctor` and citations work as before.
`steward doctor` reports whether alchemy is reachable with the token given.

**What alchemy holds a job on is decided in `domain.toml`, not by alchemy.**
The hold above fires on three per-relation flags, and the default for each is
silence:

```toml
[[relation]]
name = "ACTIVE_ON"          # a resource is Primary on one node at a time
from = "ResourceGroup"
to   = "Node"
at_most_one_out = true      # a second such edge is a question for a person

[[relation]]
name = "replicates_to"      # both directions are true at once
from = ["Node", "Replica"]
to   = ["Node", "Replica"]
both_ways = true            # without this, alchemy reads the pair as a conflict
```

Both defaults are wrong for some relation in every real vocabulary. Undeclared,
a **symmetric** relation makes alchemy read the two directions as two sources
contradicting each other and withhold the whole document's graph — measured, not
hypothetical: a two-line document saying node-b and node-e replicate to each
other is held on `both_ways`'s absence and stores no edges. And without
`at_most_one_in` / `at_most_one_out` nothing can be a contradiction at all: a
document that says a resource is on node-b and then corrects itself to node-e
stores both edges and reports no disagreement, because two edges of one type
between different pairs are two facts unless the vocabulary says otherwise.

So a domain that declares no ends gets alchemy's provenance and none of its
refusals. `examples/example/domain.toml` shows both flags in place.
3. Ingest the project's repos (`ingest-repo`) and docs (`ingest-repo` text path).
4. `ask` / `analyze-log` away. No engine code changes.

## Use as a library

The CLI and HTTP server are one app built on the public package
`github.com/liliang-cn/steward` — embed the same engine in your own program:

```go
import steward "github.com/liliang-cn/steward"

// Zero-value fields fall back to STEWARD_* env vars, then defaults.
a, err := steward.New(steward.Config{DomainFile: "domain.toml"})
if err != nil { log.Fatal(err) }
defer a.Close()

answer, _ := a.Ask(ctx, "How do I recover a StandAlone resource?")

// Stream tool calls + the grounded, cited answer:
a.Stream(ctx, question, func(e steward.Event) {
    switch e.Kind {
    case steward.EventToolCall: log.Printf("tool %s %v", e.Tool, e.Args)
    case steward.EventText:     fmt.Print(e.Text)
    }
})
```

| method | what it does |
|---|---|
| `New(Config)` / `Close()` | build / release the agent (LLM + knowledge store) |
| `Ask` / `Diagnose` | one-shot grounded answer (ReAct: probes + knowledge_search + red-line wall) |
| `Chat(sessionID, msg)` | multi-turn with persisted per-session history |
| `Stream(q, on)` | live tool calls + answer deltas; returns the full answer + cited sources |
| `Search(q, k)` | top reranked knowledge chunks (no LLM) |
| `CheckCommand(cmd)` | run a command through the deterministic red-line wall |
| `AnalyzeLog(path)` | triage a log file / dir / archive into ranked problems |
| `DiagnoseLog(ctx, report)` | AI root cause for that report; secrets are removed, and host names and addresses are hidden from the model |
| `IngestDoc` / `IngestDir` | add docs to the knowledge base (embedded with the configured embedder) |
| `Sync(dir)` | ingest only what is new or changed in a directory of *.md docs, and remove what was deleted |
| `IngestCLI` / `IngestAPI` | a command line's help (run or saved) / an OpenAPI file, as a reference and a graph |
| `ResolveSpellings` / `ApplyMerges` | find entities spelled several ways / make approved merges again in a new base |
| `CheckRetrieval(cases)` | does search find the passages it should; no LLM |
| `Refresh(dir)` / `PurgeSource` | re-ingest a source (catches updates + deletions) / remove one |
| `MCPStatus()` | per-server outcome of mounting `Config.MCPServers` (read-only tools into ReAct) |

Updates re-embed with the Agent's embedder, so it **must** match the target DB's
model/dimension (e.g. the extracted `drbd-reactor.db` is `text-embedding-v4` / 1024-dim)
— mismatched vectors corrupt retrieval.

Config is env-first, so a process configured via `STEWARD_*` can call
`steward.New(steward.Config{})`. A runnable example lives in `examples/lib/`.

## License

MIT, see [LICENSE](LICENSE).
