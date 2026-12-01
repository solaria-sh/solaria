---
status: proposed
date: 2026-12-01
decision-makers: Renan Tarouco da Fonseca
---

# The `claude-agent-sdk` launcher reports its status through OSC 7501

## Context and problem statement

People start Solaria's agents in terminals: their own, a multiplexer's, or [Herdr](https://herdr.dev)'s, whose apps list every terminal on every machine with its status. A run of the `claude-agent-sdk` launcher (ADR 0014) says nothing until it ends and prints its JSON result. A person watching several runs can't tell which are still working and which are done without reading each one.

Herdr takes a terminal's status from the program itself, through OSC 7501, an open escape sequence:

```sh
printf '\e]7501;state=working:app=reviewer\e\\'
```

The program says `working`, `blocked`, `idle` or `done`. Herdr doesn't scrape the screen or keep a list of known agents, so any program that writes the sequence has a status there. The [Herdr spike](../spikes/2026-11-herdr-and-openbot.md) ranked this the second cheapest way to integrate, after starting runs with `hc run`, which needs no change at all. It doesn't depend on a `herdr` placement (ADR 0027).

Should the launcher report its status, and how, without changing what scripts read from it?

## Decision drivers

- A script that reads the launcher's stdout, or its exit code, sees no change (ADR 0014's invocation).
- No host-specific code: the launcher writes an open escape sequence, and does nothing else for Herdr.
- Nothing in the agent's environment changes, so runs stay as hermetic as ADR 0014 makes them.
- It works wherever the launcher runs in a terminal: `process`, `docker` started with `-t`, or a Herdr machine.

## Considered options

- The launcher writes OSC 7501 to stderr when stderr is a terminal.
- The caller wraps the command and reports the status itself.
- Nothing: status stays a matter for each caller.

## Decision outcome

Chosen option: "The launcher writes OSC 7501 to stderr when stderr is a terminal", because the launcher is the one part that knows when a run starts and ends, and stderr is where a terminal shows it without touching the result on stdout.

This amends ADR 0014's list of what the launcher does on every run:

- **When the run starts,** before any setup steps (ADR 0022) and the query, it writes `state=working`.
- **When the run ends,** whatever the result, it writes `state=done`, just before it prints the result and exits. A run that can't start (exit 2) writes `done` too, if it wrote `working`.
- **It never writes `blocked`.** Unattended runs deny `permissions.ask` tools rather than wait for an answer (ADR 0004), so a run never waits on a person.
- **Each sequence names the agent,** as `app=<agent>`, with the agent's name from its logical ID.
- **Only on a terminal.** The launcher writes the sequences only when stderr is a terminal (`isatty`), so pipes, files and CI logs see nothing new. Terminals that don't know OSC 7501 ignore it, as they ignore any OSC sequence they don't know.
- **Both launchers,** `launch.mjs` and `launch.py`, write the same bytes. The prelude runs first, so writing to stderr changes nothing about the run's environment.

Nothing else reports a status. `gitagent` and `docker-agent` (ADR 0025) run their own programs, which would have to write OSC 7501 themselves; Solaria adds nothing to them. Managed Agents runs no terminal.

The launcher is part of every `claude-agent-sdk` bundle, so changing it changes every bundle's build digest. The next apply updates each bundle once, though no agent's digests change, as with any launcher change.

### Consequences

- Good, because a person sees which runs are working and which are done, in Herdr's apps on a desktop or a phone, without reading each terminal.
- Good, because scripts see no change: stdout still carries only the result, and nothing is written when stderr isn't a terminal.
- Good, because it works with no `herdr` placement: `hc run --bg <recorded command>` already shows the status.
- Bad, because a `docker` run shows it only when started with `-t`, which the recorded command doesn't add, since `-t` would mix stderr into stdout.
- Bad, because the next apply rebuilds every `claude-agent-sdk` bundle once.
- Neutral: a terminal that shows unknown OSC sequences as text, which is rare, would print them.

### Confirmation

- Launcher tests in both languages, under a pseudo-terminal: `working` then `done` on stderr, in order, with `app=<agent>`, and stdout byte-for-byte unchanged.
- The same tests with stderr on a pipe: no sequence at all.
- A test that a run failing before its query, with exit 2, writes `done` after `working`.

## Pros and cons of the options

### The launcher writes OSC 7501 to stderr on a terminal

- Good, because the launcher knows exactly when a run starts and ends.
- Good, because it needs nothing from the caller.
- Bad, because every bundle is rebuilt once.

### The caller wraps the command

- Good, because Solaria doesn't change. The spike shows the shape: `hc run --bg sh -c '<command> … | hc send "$HC_TERMINAL_ID"'`.
- Bad, because every caller writes the same wrapper, and a wrapper only knows when the command starts and exits, not when the query does.

### Nothing

- Good, because Solaria doesn't change.
- Bad, because runs in Herdr show no status, which is the main thing Herdr adds for people watching agents.

## More information

- [The Herdr and OpenBot spike](../spikes/2026-11-herdr-and-openbot.md): OSC 7501, and why it's the cheapest integration after `hc run`.
- [ADR 0014](0014-process-placement-and-claude-agent-sdk.md): the launcher, its result and its exit codes, which this amends.
- [ADR 0022](0022-environment-setup-steps.md): setup steps, which run after `working` is written.
- [ADR 0027](0027-herdr-placement.md): the `herdr` placement, where this status matters most.
- [herdr-core](https://herdr.dev/core/): "Status from the source", and the sequence's states.
