# Reliant assistant: design docs

Reliant's assistant work is three features that share one idea: the assistant
should be built from Reliant's existing primitives (workflows, tools, the model
gateway, normal billing) rather than from a new service for each feature. These
docs record what was actually built, as of 2026-12-18 at `main` `e9591dae0`.

They replace design documents that lived in a scratch directory and were wiped on
2026-12-18. They were rebuilt from merged code, PR bodies and the owner's decision
record, and where those disagree, the code wins and the disagreement is listed
[below](#where-the-code-and-the-record-disagree). Nothing here describes a plan
as if it had shipped: each doc marks what is merged, what is in review and what
is only a prototype.

| Doc | What it covers | State |
|---|---|---|
| [memory.md](memory.md) | The memory store: scopes, namespaces, the core block, agent tools, consolidation, the weekly review, and the no-leak rules | Core shipped; Memory page, importer and org-membership fix in review |
| [daily-brief.md](daily-brief.md) | The weekday brief: sources, the plan and its closer looks, the chief that writes it, delivery, and the continuation that handles replies, standing instructions and approved fixes | Shipped; the question card and changing the schedule by reply are not built |
| [voice.md](voice.md) | Voice calls: the composer's mic, the call bar, the voice chat behind each call, its saved transcript, and the streaming pipeline (Deepgram STT, a `fast` model, Deepgram TTS) behind one WebSocket | Reliant side in review (transcript RPC; call UI); control-plane session being productionised; a LiteLLM upgrade is merged; Flux support is in review |

Read memory first: the brief stores its state in memory, and voice is meant to
use memory's rpcs, so the other two docs lean on it.

## Rules that apply to all three

Three rulings from the owner govern every feature here, and each doc applies them
in its own terms.

**Reliant pays for nothing, in beta or after.** The brief, memory work and voice
all bill through the user's normal billing. Voice speech is passed through at
Deepgram's cost, with no markup: the card fee is the 5% service fee already
taken when the wallet is topped up. Think tokens bill like any other model call.

**Untrusted text never reaches anything that can act.** Email, pull request
titles, web pages and webhook payloads are quoted as data, reach only a tool-less
model where one must read them, and can start work only through an approval a
person sees. Personal memory never enters a chat that anyone else can see.

**No Reliant background jobs.** Memory consolidation, the weekly review and
episodes run as steps inside a user's own daily brief. A user without the brief
gets read-time expiry and nothing else.

## What is in review

These PRs are open and not on `main`. Anything that depends on them is described
in the docs as in review.

| PR | What | Doc | Notes |
|---|---|---|---|
| reliant #4758 | Slack DM and SMS delivery, quiet hours (brief B7) | [daily-brief](daily-brief.md#3-delivery) | Conflicts with `main` |
| reliant #4761 | Import agents' `.claude/memory` files via the daemon snapshot (memory PR7) | [memory](memory.md#the-importer-in-review-4761) | Conflicts with `main` |
| reliant #4770 | Memory settings page and its rpcs (memory PR5) | [memory](memory.md#public-surfaces) | Conflicts with `main` |
| reliant #4782 | Resolve a member's org from membership, not ownership | [memory](memory.md#open-follow-ups-and-gaps) | Conflicts with `main` |
| reliant #4724 | Core memory block and `memory:` plumbing (memory PR4) | [memory](memory.md#public-surfaces) | Already on `main` through #4781; still open |
| control-plane #5436 | Run LiteLLM patched for Deepgram Flux | [voice](voice.md#the-flux-patch-merged-infrastructure-open-patch) | Open; image choice for dev unresolved |
| control-plane #5313 | Tracking issue for the Flux patch | [voice](voice.md#the-flux-patch-merged-infrastructure-open-patch) | Open |
| BerriAI/litellm #59585 | Upstream Flux `/v2/listen` route and prices | [voice](voice.md#the-flux-patch-merged-infrastructure-open-patch) | Draft until a live call is recorded |

Voice's reliant side is two stacked PRs: the transcript RPC
(`feat/voice-transcript`) and the call UI on top of it (`feat/voice-call-ui`).
The prototype they came from (`proto/voice-front-agent` in reliant and
control-plane) is not for merge.

## Where the code and the record disagree

The decision record was reconstructed from memory after the original docs were
lost, so it is a guide to intent rather than to code. These are the places where
reading the code gave a different answer. Each is also noted in the relevant doc.

- **Voice code is not in `internal/llmproxy`.** The record places the pipeline
  there; it is in a sibling package, `internal/voicesession`, mounted beside the
  proxy by `internal/app/voice_proto_wire.go`.
- **Dev voice does not use Flux.** The record specifies Flux through
  `/deepgram/v2/listen` and "no fallbacks". The prototype's dev config runs
  `nova-3` on the v1 route with an endpointing recognizer, because LiteLLM
  v1.114.0 cannot relay Flux. That interim recognizer is itself a fallback the
  owner has not been asked about.
- **"Unless reused" is narrower than it sounds.** A recall hit counts toward
  ranking and the weekly review's "unused" test, but only an explicit confirm, a
  review "keep" or a consolidation reinforcement renews an agent fact's 90 days.
- **#4724 is open, but its work is on `main`.** #4781 was squashed with #4724's
  commits inside it. `main` has the core block and `memory:` plumbing; #4724
  conflicts with `main` and is expected to shrink to nothing.
- **Only the daily brief declares a namespace.** The record lists `pr-review` and
  `gtm` for their workflows; those declarations are not made.
- **Brief B5 is not built.** The record lists the `reliant_cloud` read actions as
  merged generic surfaces, which they are, but nothing in the brief reads them.
- **Memory's tool-history check has a different name.** The #4721 body names
  `store.ThreadCalledAnyTool`; the merged code is `ThreadReadOutsideText`, which
  also treats every `mcp__` tool as outside text.
- **No Memory UI exists yet.** The org sharing switch and the personal on, off and
  no-learn switch are in the schema and the service, but the rpcs and page that
  change them are #4770, so every user and org is at the defaults.

## Where the decisions came from

The owner's rulings were collected in a single decision record
(`assistant/DECISIONS.md` in a chat scratch directory, reconstructed on
2026-12-18). That file is not durable, so the substance of every ruling is
restated in the "Owner decisions" table at the end of each doc. The record dates
almost none of its rulings. Where a date is given in these docs it comes from a
PR body, a commit message or a source comment, and the source is named. The
dates the sources do give are the memory design's sign-off (2026-12-16), the voice
approval and pipeline rulings (2026-12-16), and the record's own reconstruction
(2026-12-18).

## Keeping these docs true

These describe a moving target: most of the open PRs above will merge within days.
When one does, move its row out of "in review" here, update the status labels in the
doc it touches, and re-check the file:line references, which were taken at
`e9591dae0` and drift with every edit to the files they cite. The voice doc should
be rewritten, not patched, when the prototype is ported to `main`.
