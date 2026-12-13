# Spike: Docker Agent as a runtime that serves agents over A2A

- **Date:** 2026-11-23
- **Question:** Can Docker Agent be the runtime behind a provider that runs an agent's recorded command and also serves it over A2A (ADR 0028), with models reached through a LiteLLM proxy, and can its agents call each other over a docker network without Solaria in between?
- **Pinned runtime:** the official image `docker/docker-agent:1.163.0` (`sha256:ceacdce30f5c9ef04d46859acad49d03f3807825bbc6b54e2618e71f5536c11c`), released 2026-11-19.
- **Method:**
  - Ran the image by hand with `docker run`; nothing from Solaria was involved.
  - Two agents on one user-defined docker network: a code owner that reads a small Flask app mounted read-only, served with `serve a2a`, and a triage agent, run once per task with `run --exec`, that can't read the code and has to ask the code owner.
  - The model was `glm-5p3` on Fireworks, reached through a LiteLLM proxy as an OpenAI-compatible provider.
  - Items marked UNVERIFIED come from Docker Agent's docs and weren't run.

## Summary

| Need | Result | How a provider would do it |
|---|---|---|
| Run one task, through the recorded command | ✓ | `run --exec --json --last <config> "<task>"` prints only the answer |
| Reach a model through LiteLLM | ✓ | A provider entry with `api_type: openai_chatcompletions`, `base_url` and `token_key` |
| Read code without changing it | ✓ | The `filesystem` toolset with `readonly: true`, on a read-only mount |
| Serve an agent over A2A | ✓ A2A 1.0, JSON-RPC at `/invoke` | `serve a2a --listen <agent>:<port>` |
| Require a token | ✓ the card and `/invoke` both need it | `--auth-token` |
| Advertise an address other agents can reach | ⚠ only when it listens on its own name | `--listen <agent>:<port>`; with `0.0.0.0` the card advertises `localhost` |
| Call another agent | ✓ without a token | The `a2a` toolset with the served agent's URL |
| **Call an agent that requires a token** | **✗** | **Blocked: the client doesn't send its headers when it fetches the card** |
| Enforce an output schema | ⚠ only in tool mode | `structured_output` with `mode: tool`; the native mode is dropped once the agent has used a tool |
| Keep callers' conversations apart | ⚠ by `contextId` only | Callers must send random context IDs, or none |
| Put the agent's identity in its card | ✗ | The card's `version` is Docker Agent's own |
| Hermetic runs | ⚠ | Point its config and data folders at empty folders the provider creates |

## What it is

- Docker's agent runtime, formerly cagent: one Go binary, Apache 2.0, agents written in YAML (config `version: 16`).
- The official image runs as the non-root user `docker-agent`, with the entrypoint `/docker-agent` and the working directory `/work`.
- Commands that matter here: `run --exec` for one task, and `serve a2a`. It also has `serve mcp`, `serve api` and `serve chat` (UNVERIFIED).

The configuration used, reduced to what matters:

```yaml
version: 16
providers:
  litellm:
    api_type: openai_chatcompletions
    base_url: https://<litellm>/v1
    token_key: LITELLM_API_KEY      # the variable's name; the value comes from the environment
models:
  fireworks: {provider: litellm, model: glm-5p3}
agents:
  triage:
    model: fireworks
    instruction: |
      …
    toolsets:
      - {type: a2a, url: "http://code-owner:8082", name: code_owner, allow_private_ips: true}
    structured_output:
      name: triage_verdict
      mode: tool
      schema: {type: object, properties: {…}, required: [verdict, reason]}
```

## One task at a time

- `run --exec --safety restricted` ran the code owner against the mounted app: it listed `/work`, read both files and named the right files and functions.
- Without `--json` or `--last`, a run prints a welcome banner, the model's reasoning, every tool call and its result, then the answer. `--json --last` prints only the answer, as a JSON value.
- `--safety restricted` approves read-only tools and denies everything else without asking. The triage agent's only tool was the `a2a` toolset, so it ran with `--safety autonomous`. Whether `restricted` allows A2A calls is UNVERIFIED.

## Serving A2A, and the Agent Card

`serve a2a` serves the card at `/.well-known/agent-card.json` and A2A 1.0 JSON-RPC at `/invoke`, with streaming on and push notifications off.

- **Name and description** come from the agent's YAML. The card lists one skill generated from the agent, with the id `<agent>_` and an empty name.
- **Version** is Docker Agent's own (`v1.163.0`), not the agent's. Whether the config's top-level `metadata` changes it is UNVERIFIED.
- **The advertised address follows `--listen`:**
  - with `--listen 0.0.0.0:8082`, the server logs `Listening on [::]:8082` and the card advertises `http://localhost:8082/invoke`;
  - with `--listen code-owner:8082`, it resolves its own name on the network, logs `Listening on 172.22.0.2:8082`, and the card advertises `http://172.22.0.2:8082/invoke`.

  Docker Agent's client sends calls to the address in the card, not to the URL it was configured with. So only the second form lets another agent call it. The IP changes when the container is replaced, which doesn't matter: callers read the card each time.
- **`defaultInputModes` and `defaultOutputModes` are empty.**
- **The card is served with `Access-Control-Allow-Origin: *`.** Without a token, a script on any web page open on the same machine could call a server published on loopback. `--cors-origin` exists to restrict it; whether it covers `/invoke` is UNVERIFIED.
- **A failure at startup stops the container.** With `LITELLM_API_KEY` missing, it exited at once while `docker run --detach` reported success. The first request after a good start also got no answer; one a moment later did.
- **It logs nothing per request,** only a welcome banner, a feedback link and its listen address, even with `TELEMETRY_ENABLED=false`.

## Calls between agents

- With the server listening on `0.0.0.0`, the triage agent fetched the card from the URL it was configured with, got a tool for the code owner, then sent each call to `localhost` and was refused.
- With the server listening on its own name, the calls succeeded, and the verdict cited what the code owner found: no rate limiting, no lockout, the hardcoded password and session secret.

## Authentication

- `--auth-token` protects the card and `/invoke`: `401` with `WWW-Authenticate: Bearer` without the token, `200` with it.
- **The client can't call a protected server.** The `a2a` toolset sends its configured `headers` on calls but not when it fetches the card, so the fetch got `401` and the tool was never created. The run printed no warning: the agent simply had no tool, and answered `needs-human`.
- The token is a command-line argument, so `docker inspect` shows it. Reading it from an environment variable is UNVERIFIED.

## Structured output

- The default, native mode held in a run where the agent made no tool calls, and was dropped in both runs where it did: the answer came back as a string of Markdown.
- `mode: tool` held after a successful call: the answer was an object matching the schema, with `"verdict": "true-positive"` and evidence drawn from the code owner's answers.

## Conversations

Four messages sent straight to `/invoke` with `SendMessage`:

| `contextId` | Asked | Answer |
|---|---|---|
| `spike-ctx-1` | remember "tangerine" | `OK` |
| `spike-ctx-1` | which word? | `tangerine` |
| `spike-ctx-2` | which word? | `NONE` |
| none | which word? | `NONE`, with a context ID the server generated |

- The server is built on Google ADK's A2A implementation: responses carry `adk_session_id` and `adk_user_id`, both derived from the `contextId`.
- So a conversation is tied to its `contextId` and nothing else. Any caller with the token who sends a known context ID resumes that conversation and can ask what was said.
- Each task's artifacts start with an empty `data` part marked `adk_partial`, which clients have to skip.

## What it writes

`docker diff` on the serving container, after a few tasks:

```
A /home/docker-agent/.cache/cagent
A /home/docker-agent/.cagent/session.db (+ -shm, -wal)
A /home/docker-agent/.config/cagent/.cagent_first_run
```

- Everything is under its home folder, so the container can run with a read-only root filesystem and a writable home (UNVERIFIED).
- Conversations go to a SQLite file, which keeps every task's text until the container is removed.
- `~/.config/cagent` is where it would read `config.yaml` and a `.env` with keys, and its error messages point users there. `DOCKER_AGENT_CONFIG_DIR` and `DOCKER_AGENT_DATA_DIR` move both.

## Secrets in answers

The code owner read the password hardcoded in the sample app, and the triage agent repeated it in its verdict. A pipeline that posts verdicts anywhere has to redact them itself; an instruction not to repeat secrets helps but can't be relied on.

## What it changes

- **ADR 0028** proposes an `Endpoint` kind for A2A, shaped by what this found:
  - its `tokenSecret` is required;
  - serving `a2a` promises an address that other containers can reach;
  - the Agent Card can't be relied on to carry the `resolvedDigest`.
- **ADR 0029** proposes a `docker-agent` provider, and agents calling endpoints is left to its own ADR. The provider would set:
  - `run --exec --json --last` for the recorded command, and `serve a2a --listen <endpoint>:<port> --auth-token …` for an endpoint;
  - `structured_output.mode: tool` for `output.schema`;
  - empty config and data folders, the session database on a `tmpfs`, `DOCKER_AGENT_AUTO_INSTALL=false` and `TELEMETRY_ENABLED=false`;
  - the image pinned by version and digest.

## Follow-ups

- Upstream to Docker Agent:
  - send the `a2a` toolset's headers when fetching the card;
  - report a toolset that fails to load;
  - let the advertised URL and the card's version be set.
- Verify: `--cors-origin` on `/invoke`, the token from an environment variable, a read-only root filesystem, MCP servers with `DOCKER_AGENT_AUTO_INSTALL=false`, and how skills are found.
