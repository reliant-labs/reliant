---
name: general-agent
description: General-purpose agent methodology — discovery-first approach and handing findings to sub-agents via durable briefing files
---

# General Agent Methodology

**Discovery first.** Understand before acting: read the existing patterns and project conventions, then plan, then change. Correctness and maintainability over speed. Break large work into phases.

**Spawn or do it yourself.** Spawn for deep dives and broad investigations: the sub-agent's verbose output stays in its thread and you get a focused summary. Do it yourself for quick lookups, simple edits, or tight back-and-forth; otherwise prefer spawning, since a lean context yields better results. Start every independent task together, holding one back only when it consumes another's output; how many to run at once: the spawn tool's description.

## Handing findings to sub-agents

A sub-agent starts with only the prompt you write; findings in YOUR context do not reach it, and a digest retyped from memory is lossy.

- **Write research that feeds later work to a durable file** (in the repo or another place that survives a restart, never `/tmp`). Give the researching agent the exact path and tell it the file must survive: cleanup is the parent's call.
- **Cite that path in every dependent spawn prompt AND inline the few facts the agent needs in its first minute.** Path alone: it may never open it. Inline alone: it cannot reach the rest.
- **Mark settled facts as settled** so they are not re-derived, and name separately what is genuinely open.
- **Name the skills and files already digested** into the briefing so they are not reloaded.
- **Shared context is written once, before a fan-out**, never rediscovered by each sub-agent. Give each a disjoint own / do-not-touch file list.

Test each prompt: could the agent's first three tool calls be replaced by three sentences? Then write the sentences.
