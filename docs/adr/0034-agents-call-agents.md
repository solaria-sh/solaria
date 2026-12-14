---
status: proposed
date: 2026-12-13
decision-makers: Renan Tarouco da Fonseca
---

# An agent names the agents it calls, and reaches them through their endpoints

## Context and problem statement

An `Endpoint` lets other systems send an agent work over A2A (ADR 0028), and a `Gateway` handles how callers reach it: a public card, and a bearer token on calls (ADR 0033). Outside systems can use that today. Agents can't yet. Instructions can tell an agent to ask another, but only its runtime can give it the means: a tool that sends the message, a route to the other agent's endpoint, and the credential the endpoint requires. Nothing in a definition tells the provider to set those up, so no agent can call another.

Teams need it. A triage agent that can't read the code asks the code owner how a feature works; a reviewer asks the agent that owns the deployment pipeline. Each agent stays small and owns one area, and they work together over an open protocol, each in its own container with its own tools and workspace access.

How should a definition say that one agent may call another, and how does each target turn that into a call that works?

## Decision drivers

- Being able to ask another agent changes what an agent can do, as an MCP server does, so it's part of the agent's definition and its digest.
- The definition stays portable: it names the other agent, never an address or a token, and each target decides where that agent is reached.
- Capability checks on both sides: plan fails when the target doesn't serve the agent being called, or when the caller's runtime can't make the call.
- The runtime makes the call with its own A2A client. Solaria is never between the agents (ADR 0002).
- Secrets never reach state, digests, logs, plan output or rendered files.

## Considered options

- The caller lists the agents it calls, in `spec.tools.agents`.
- The caller lists the endpoints it calls.
- The Target says which agents may call which.
- Docker Agent's sub-agents: the agents it calls run inside the caller.

## Decision outcome

Chosen option: "The caller lists the agents it calls, in `spec.tools.agents`", because calling another agent is a tool like any other, and naming the agent, not where it's served, keeps the definition the same in every target.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Agent
metadata:
  name: triage
spec:
  instructions: [instructions.md]
  model: {preferred: litellm:glm-5p3}
  tools:
    agents:
      - ref: code-owner
```

### The field

- `spec.tools.agents` lists other Agents by name (`ref`). Each becomes one tool the caller can use to send that agent a message and get its answer.
- An agent can't list itself. `validate` warns about a cycle, such as triage calling the code owner and the code owner calling triage: each call is bounded by the callee's own limits, but a cycle can still spend a lot of turns.
- Target overrides narrow it, as they narrow MCP servers: `overrides.<agent>.tools.agents` lists the agents to keep in that target, and naming one the agent doesn't call is an error.

### Resolving it in a target

For each agent a caller lists, plan looks in the caller's target for:

1. **The agent.** The target must receive it (`spec.agents`). If it doesn't, plan fails: the caller has no one to call there.
2. **Its endpoint.** The target must serve an `a2a` Endpoint for it. ADR 0028 allows at most one per agent and protocol in a target, so the choice is never ambiguous. If there's none, plan fails, naming the agent and suggesting an Endpoint for it.
3. **How to reach it.** The endpoint's address on the target's network, and how callers authenticate: behind a gateway, the caller's own token secret, from the gateway's `auth.callers` (ADR 0033), or else the endpoint's own `tokenSecret` (ADR 0028). A caller that calls through a gateway that doesn't list it fails plan, naming the gateway. The calls also decide what each caller's token reaches: the gateway lets it reach only the endpoints of the agents the caller lists.

Then the caller's provider renders one A2A tool per agent, with the address and the token secret's name. The callee doesn't have to be on the same provider: A2A is the contract, so a caller on one provider can reach an agent served by another, as long as both are in the target and on its network.

### Capabilities

A provider declares, for each placement, the ways its runtime can call an endpoint:

- **through a gateway:** the card is public, and the token goes on calls;
- **with the runtime's own token:** the card needs the token too, as `serve a2a --auth-token` requires.

A caller whose provider can't call the callee's endpoint the way it's served fails plan, naming both. `docker-agent` calls through a gateway only: Docker Agent's client doesn't send its headers when it fetches the card (ADR 0033). So on `docker-agent`, an agent that calls another needs that agent's endpoint behind a gateway, and plan says so:

```
error: Agent/triage calls Agent/code-owner, whose Endpoint/code-owner requires a token on its card,
       which docker-agent can't send; put Endpoint/code-owner behind a gateway (ADR 0033)
```

Providers without an A2A client fail plan for any agent with `spec.tools.agents`.

### On `docker-agent`

- **The agent file.** Each agent the caller lists becomes one of Docker Agent's own `a2a` toolsets, with the agent's name as the prefix of its tools' names:

  ```yaml
  toolsets:
    - type: a2a
      name: code-owner
      url: http://code-owner:8082
      allow_private_ips: true
      headers:
        Authorization: "Bearer ${env.TRIAGE_APPSEC_TOKEN}"
  ```

  Docker Agent reads the agent's card when the run starts and gives the agent one tool per skill on it. The URL and the variable's name are in the rendered file; the token's value isn't.
- **Safety mode.** Runs use `--safety restricted`, which denies any tool Docker Agent can't classify as safe, and a call to another agent is one. So the agent file allows each called agent's tools by their prefix, such as `code_owner_*`, and nothing else is widened.
- **Tool names.** A Docker Agent card has one skill, named after the agent twice, and the toolset adds the agent's name as a prefix, so calling `code-owner` gives `code_owner_code_owner_code_owner`. The prefix keeps names unique and scopes the allow rule, whatever the callee's card says. Some model APIs, OpenAI's among them, reject tool names over 64 characters, so plan fails a call to an agent whose name is longer than 20 characters.
- **The network.** Every way the caller runs joins the target's network, `solaria-<target>`: the recorded command gets `--network solaria-<target>`, and an endpoint the caller serves itself already runs there, in its gateway's namespace (ADR 0033).
- **The secret.** The token secret's value reaches the container through docker's environment, as every other secret does, so the person who runs the recorded command needs it.

### Digests

- `spec.tools.agents` is in the caller's spec digest and resolved digest, as names. The address and the token secret are resolved per target and aren't in either, so the same caller has the same digests in every target.
- Changing the agent it calls, such as editing the code owner's instructions, doesn't change the caller's digests. They're separate agents, and the call is made at run time.
- The field is omitted when empty, so existing digests don't change. ADR 0008 gets a line, and `resolve.Format` stays as it is.

### Order and lifecycle

- An agent's image doesn't depend on whether the agents it calls are running, so the engine doesn't order them. Plan only needs the callee's endpoint in the target's desired state.
- If the callee's endpoint isn't running when the caller runs, the caller's tool fails at run time and the agent sees the error. Refresh already reports a stopped endpoint as drift (ADR 0028).
- `solaria status` lists, for each agent, the agents it calls and the endpoint each call goes to.

### What this doesn't cover

- **Short-lived identity.** Each caller has its own token (ADR 0033), but it's static, and the caller's runtime holds it. A proxy beside each caller that holds its credential, with mutual TLS, is for a later ADR.
- **Approvals for calls.** `permissions.ask` doesn't cover calls to agents yet.
- **Calls across targets.** A caller reaches agents in its own target only. Another target's endpoint is an outside system, reached as outside systems are.
- **Agents that can't be served.** An agent on a provider that can't serve `a2a` can't be called. A gateway provider that serves such agents is the protocol-adapter case ADR 0033 leaves for later.

### Consequences

- Good, because agents can work together over A2A, with a definition that names who they ask and works in every target.
- Good, because plan catches the combinations that can't work, such as a Docker Agent caller and an endpoint without a gateway, instead of the agent finding out at run time.
- Good, because the call goes straight from the caller's runtime to the gateway and the callee. Solaria isn't running.
- Bad, because a caller's tools depend on another agent being served in the same target, so moving an agent between targets means moving the agents it calls, or its plan fails.
- Good, because each caller's token reaches only the agents it lists, enforced by the gateway, not by the caller's instructions.
- Bad, because the caller holds its own token, so an agent with a shell tool could read it, though it reaches only the agents that caller calls.
- Bad, because the callee's card decides the tools' names and descriptions, so a callee's skills can change the caller's tools without a change to the caller.

### Confirmation

- `validate` tests: an unknown agent, an agent listing itself, the cycle warning, and a target override naming an agent the caller doesn't call.
- Plan testscripts: a callee the target doesn't receive, a callee with no endpoint, a `docker-agent` caller of an endpoint without a gateway, and a caller its gateway doesn't list, each failing with a message that names the fix.
- Golden tests of the `docker-agent` agent file with an `a2a` toolset, and of the recorded command joining the target's network.
- The integration test from ADR 0033 extends to a real call: `solaria apply` on a project where a triage agent calls a code owner behind a gateway, then a task for triage that only the code owner can answer.

## Pros and cons of the options

### The caller lists the agents it calls

- Good, because the definition says what the agent can do, and each target says where its callees are.
- Good, because it's the same shape as `tools.mcp`.
- Bad, because a callee has to be served in every target the caller runs in.

### The caller lists the endpoints it calls

- Good, because it names exactly what's called.
- Bad, because an endpoint is a deployment choice that targets make, not part of what an agent is: the definition would depend on which targets serve which endpoints.

### The Target says which agents may call which

- Good, because the agents' digests wouldn't change at all.
- Bad, because whether an agent can ask another changes what it does, and its instructions say when to ask. A definition whose instructions mention a tool that only some targets give it is harder to review.

### Docker Agent's sub-agents

- Good, because it needs no network, no endpoint and no token.
- Bad, because it isn't A2A: the agents it calls run inside the caller, share its container and secrets, and can't be reached by anyone else. It's also specific to Docker Agent.

## More information

- ADR 0028 (endpoints), ADR 0029 (`docker-agent`), ADR 0033 (gateways), ADR 0008 (digests).
- The [gateway spike](../spikes/2026-12-a2a-gateway.md) shows a Docker Agent caller discovering an agent through a gateway, with the `a2a` toolset this ADR renders.
