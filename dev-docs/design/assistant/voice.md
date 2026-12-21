# Voice

Voice lets a person talk to Reliant out loud: a fast front agent that answers in
a sentence or two and hands real work to Reliant's sub-agents. This document is
different from its siblings in one way that matters more than anything else in
it: **almost none of it is merged.** What has landed on `main` is infrastructure
(a LiteLLM upgrade). The pipeline, the page and the billing live on an unmerged
prototype branch in each of two repositories, and the Flux speech recognizer the
design depends on does not yet work end to end. Everything below is labelled
**merged**, **in review** or **prototype**, and a prototype is a working
experiment, not a product.

On 2026-12-21 the whole prototype ran live on a dev worktree stack, Flux included,
and its live E2E passed: transcript, streamed think, early TTS, barge-in, and a real
`spawn` with its completion spoken. End of speech to first audio: about 0.62 s
(Flux with eager start, Haiku on us-east5), down from 1.7–2.0 s (nova-3); see
[Running the prototype](#running-the-prototype-dev).

## Where each piece stands

| Piece | Repo | Status |
|---|---|---|
| LiteLLM v1.114.0 and the Deepgram WebSocket pass-throughs (#5300) | control-plane | **merged**, 2026-12-17 |
| Patched LiteLLM image for Flux, `/deepgram/v2/listen` (#5436) | control-plane | **in review** (open PR) |
| Tracking issue for the Flux patch (#5313) | control-plane | open |
| Upstream LiteLLM PR adding the Flux route and prices (BerriAI/litellm#59585) | BerriAI/litellm | **draft**, not merged upstream |
| Voice session pipeline `internal/voicesession` | control-plane, branch `proto/voice-front-agent` (`00bb619af7`) | **prototype**, unmerged |
| `/voice-proto` page and spawn-family delegate | reliant, branch `proto/voice-front-agent` (`befc78329`) | **prototype**, unmerged |
| `llmcatalog.GatewayTagModels` | reliant, same branch (`a03cbd434`) | **prototype**, unmerged |

## What it is

The goal is a conversation, not a dictation box. The person speaks, the agent
starts answering before they have fully finished, they can interrupt it, and it
speaks up on its own when a sub-agent finishes or has a question. The front agent
is deliberately small: its system prompt (`frontAgentPrompt.ts:9` on the reliant
branch) tells it to answer in one or two spoken sentences, never read ids or code
aloud, never write code or reason at length, and never approve anything, enter a
secret or claim work is done unless a tool said so. Anything substantial goes to
Reliant's own sub-agent machinery.

## The model: a streaming pipeline

The owner's ruling (2026-12-16) was to build Reliant's own pipeline, with every
stage reached through LiteLLM, so that billing stays in one place and a vendor is
a swap rather than a rewrite. The pipeline has three stages and one orchestrator.

```
browser ⇄ /v1/voice/session  (control-plane platform-api, beside the LLM proxy)
            ├─ STT    Deepgram   LiteLLM WebSocket /deepgram/v1/listen   (Flux wanted: /v2/listen)
            ├─ think  streaming  this gateway's /v1/chat/completions   (model tag `fast`)
            └─ TTS    Deepgram   LiteLLM WebSocket /deepgram/v1/speak
```

The browser opens one WebSocket to `/v1/voice/session`. It authenticates with its
own session token sent as the subprotocol pair `["bearer", <token>]`, since a
browser cannot set a header on a WebSocket (`voiceProtocol.ts`, `handler.go:172`).
Microphone audio goes up as binary frames of 16 kHz mono linear16; synthesized
speech comes down as 24 kHz linear16; everything else is JSON events in both
directions. The browser never connects to Deepgram or LiteLLM and never sees a key.
Its first message is `settings`: the front agent's prompt, the tool definitions,
an optional greeting and the end-of-turn thresholds (`buildSettings`,
`voiceProtocol.ts`; the defaults in `DEFAULT_TUNING` at `:57` are 0.7 for
end-of-turn, 0.4 for eager end-of-turn and a 3-second hard timeout).

The orchestrator (`internal/voicesession/session.go`) is a single goroutine that
owns all of a session's state, driven by Deepgram Flux's four turn events:

- **`EagerEndOfTurn`** means Flux thinks the person has probably finished. The
  session starts the reply speculatively, streaming the model's tokens but holding
  them uncommitted (`onTurnEvent`, `session.go:268`).
- **`TurnResumed`** means they kept talking. The speculative reply is cancelled and
  discarded.
- **`EndOfTurn`** commits the turn. If the transcript matches the speculative
  candidate, the already-running reply simply becomes the real one, which is where
  the latency win comes from; if it differs, the candidate is dropped and a fresh
  reply starts (`commit`, `:408`).
- **`StartOfTurn`** while the agent is speaking is a barge-in (`bargeIn`, `:551`).
  The model and TTS stop, the browser stops playback and reports how many
  milliseconds it actually played, and the turn is recorded as cut with only the
  text the person heard (`finishCut`, `:565`, `heardText`, `:603`), so the model's
  next turn does not claim to have said what the person never heard. If the browser
  does not answer within 1.5 seconds, the server's own estimate stands.

Committed tokens are cut at clause boundaries (`chunker.go:16`) and streamed into
TTS as they arrive, and audio goes to the browser as it is produced, so speech
begins before the model has finished writing. Each stage is a small interface
(`STT`, `TTS`, `LLM` at `stages.go:70`, `:83`, `:148`), so another vendor reached
through LiteLLM is a new implementation, not a new session.

Think is a streaming `/v1/chat/completions` call to the control-plane gateway's
own address on a call-scoped key, so it is metered and billed in-band like every
other gateway call. The model comes from a *tag*, not a name: `voice_proto.think_tag`
defaults to `fast`, and at start-up it resolves to the first model of that tag the
gateway serves (`resolveVoiceThinkModel`, `internal/app/voice_proto_wire.go:101`),
using `llmcatalog.GatewayTagModels` (reliant `pkg/llmcatalog/catalog.go:192`, which
exists only on the reliant branch).

### Tools: Reliant's spawn family, through a backing chat

The owner ruled (2026-12-16) that the voice agent gets exactly `spawn`,
`spawn_send`, `spawn_status` and `spawn_stop`, defined and run by Reliant itself,
plus one instant read, `call_status`. Nothing custom. Those four tools only exist
inside a chat's workflow, so a call is backed by a real chat. When a call starts,
the page creates a chat on `builtin://agent` (`StartChat`, `delegateChat.ts:171`)
offered exactly those tools. When the voice model makes a tool call, the server
forwards it to the browser, the browser delivers it to that chat with `SendMessage`
as an instruction to make that one call, Reliant's executor runs it, and the
result is read back with `ListMessages` and `GetToolResult`. The session itself is
tool-agnostic: the browser declares the tools in `settings`, and a tool call waits
for `tool_result` for up to 20 seconds (`session.go:146`). `call_status` is
answered without a model turn by combining `GetChat`, `ListMessages` and
`ListPendingQuestions`. A poller turns sub-agent completion, failure and
cancellation messages, and new pending questions, into spoken updates through a
`narrate` message, which the server speaks only when nobody is talking
(`narrate`, `session.go:661`). No new rpc was added.

### Two recognizers, one of them an interim

The session picks its recognizer from the configured model name (`newSTT`,
`deepgram.go:143`). A `flux-*` model uses `fluxSTT`, which reads Flux's turn events
directly. Any other model uses `endpointSTT`, which streams Deepgram's v1 results
and derives turns itself: the first words are a start of turn, silence of 500 ms
(`endpointingMS`, `:170`) or Deepgram's `UtteranceEnd` word-gap backstop of 1000 ms
is the end of turn, and there is **no eager start**. The interim exists because
LiteLLM v1.114.0 relays only Deepgram's v1 listen endpoint and has no price row for
Flux, so Flux is refused at connect. Dev therefore runs `nova-3`
(`deploy/kcl/dev/config.k:112` on the control-plane branch), where a reply starts
only after half a second of silence. Eager start is most of the latency difference
from a native voice mode, which is why the Flux patch below matters.

## The Flux patch (merged infrastructure, open patch)

**#5300 (merged, 2026-12-17)** moved LiteLLM from v1.104.0 to v1.114.0 in every
environment and declared the Deepgram wiring. v1.114.0 serves the pass-throughs
`/deepgram/v1/listen` and `/deepgram/v1/speak`, writes one spend-log row when each
socket closes (STT as seconds times channels times the model's per-second rate, TTS
as characters times the Aura generation's per-character rate), and refuses a model
that has no price row at connect, so nothing is relayed unbilled. The PR also
carries a breaking-change review of the ten-release jump (migrations, config keys,
virtual-key behaviour, cost headers, image user) and found nothing that affects
control-plane. It deliberately left the control-plane proxy allowlist unchanged:
"no client can reach the Deepgram routes until a route is added for them".

Flux is a different matter. Flux exists only on Deepgram's v2 listen endpoint, which
LiteLLM v1.114.0 does not forward to, and its cost map has no Flux rows. Issue
**#5313** (open) records the plan, and **#5436** (open) implements the second step:
a LiteLLM image pinned by digest, built on the official v1.114.0 image with only
the touched modules, the backup cost map and the Rust extension replaced, that adds
a `/deepgram/v2/listen` route "built like `/deepgram/v1/listen`" and the
`deepgram/streaming/flux-general-{en,multi}` price rows (and their pinned `-v1.0`
and `-v1.5` names). **BerriAI/litellm#59585** (draft) is the same change upstream.
It stays a draft because live proof needs a Deepgram key nobody has had a way to
use; it also notes that Flux sends no `Metadata` summary, so billed seconds are the
last `TurnInfo` frame's `audio_window_end`, and that audio still buffered when a
socket drops is not billed. English Flux is priced at the $0.0077 per minute list
rate, although Deepgram's pricing page showed a $0.0065 promotion through
2027-02-13 on 2026-12-18. The patched image is to be dropped at the first upstream
release that contains it.

Two things in #5436 are worth knowing. It does not switch Flux on: on the prototype
branch both `stt_model` and `stt_path` must move together, to a Flux model and
`/deepgram/v2/listen`, because the handler dials the path it is configured with and
the default path is still `/deepgram/v1/listen`. And the patched image lives in a
private Artifact Registry, so host dev would need `gcloud` credentials for every
developer; prod nodes already read that registry, but the k3d environments (e2e and
dev-k8s) stay on the unpatched image for the same reason. The owner's record leaves
this open with a recommendation: official image in dev, patched image in prod only.

## Running the prototype (dev)

The prototype runs on control-plane's full dev stack, with this repo beside it.
Both checkouts are on `proto/voice-front-agent`, as siblings named
`voice` (control-plane) and `reliant`: the stack builds `../reliant`.

1. **Lay out the checkouts** (worktrees are fine):
   `git worktree add <dir>/reliant proto/voice-front-agent` here and
   `git worktree add <dir>/voice proto/voice-front-agent` in control-plane.
2. **Give LiteLLM the Deepgram key.** It reads `DEEPGRAM_API_KEY` from the
   compose process environment (docker-compose.yml `litellm`), filled from
   control-plane's dev store. Put the key in control-plane's
   `secrets/dev.yaml` (`printf %s "$KEY" | reliant forge env secret set --env dev DEEPGRAM_API_KEY`),
   copy that file into the `voice` worktree, and recreate the shared compose
   LiteLLM with it, from the primary control-plane checkout:
   `LITELLM_MASTER_KEY=<store value> DEEPGRAM_API_KEY=<store value> docker compose -p control-plane up -d --force-recreate --no-deps litellm`.
   Pass the master key too: compose's default is not the stack's.
   `reliant secret exec` cannot do this on a BYO machine today (its daemon
   credential is not machine-bound), so the key goes in by hand.
3. **Bring the stack up** in `voice`: `reliant forge env up dev --watch` (nova-3,
   compose's official LiteLLM). For Flux, run a LiteLLM from prod's patched image
   beside compose's, on the same database and config, and point this stack's host
   processes at it:
   `reliant forge env up dev --watch -D litellm_url=http://localhost:<its port> -D voice_stt=flux`.
   That LiteLLM's config pins `claude-haiku-4-5` to Vertex `us-east5` (measured TTFT
   median 320 ms vs 440 ms on `global`). Leave every other model on the shared region:
   us-east5 has no Opus quota.
   `reliant forge env config dev --workload reliant-web` names the web port
   (`FRONTEND_PORT`). `/v1/voice/session` is mounted when platform-api logs
   `voice-proto: mounted /v1/voice/session (dev only)` with `think_model`
   (the `fast` tag, `claude-haiku-4-5` in dev).
4. **Sign in** with a dev link (dev accepts HS256 tokens; control-plane
   `docs/runbooks/deploy-e2e.md`), as the dev owner who holds a machine plan:
   `go run ./cmd/control-plane auth mint-dev-token --sub 27fc6b17-0d71-4684-9643-2c337b91b4a0 --ttl 24h --web-url http://localhost:<web port>`.
   The user needs a funded org wallet (voice and think bill like any gateway
   call), a machine (`DaemonService/CreateDaemon`, managed) and a project on it
   for the backing chat. In the app, Settings syncs the Reliant provider; by
   hand it is `reliant.v1.SettingsService/SyncReliantProvider`.
5. **Open** `http://localhost:<web port>/voice-proto` (dev builds only, not in
   the nav) and press the mic.

**Live E2E.** `frontends/web/scripts/voice-proto-e2e.sh <voice dir>` runs
`src/components/VoiceProto/__live__/` (vitest.voice-live.config.ts) against the
running stack: Deepgram TTS (through LiteLLM) speaks the user's lines into the
page's own `VoiceSession`, which asserts the transcript, a streamed think
(`llm_streamed`), TTS audio before the LLM finished, end-of-speech to first
audio byte, a barge-in (`barge_in`, `turn_cut`), and one `spawn` that starts a
real sub-agent through the backing chat followed by its spoken completion.
`--backing-chat-only` runs only the spawn half, which needs no Deepgram key.

**Dev-stack traps met on 2026-12-19** (none are voice code):
- The latency event splits think: `eot_to_think_request_ms` (negative when eager),
  `think_request_to_headers_ms`, `think_headers_to_first_token_ms`.
- A managed daemon pod's dockerd puts its own `docker0` on 172.17.0.1, which is
  also `host.k3d.internal`, so the daemon cannot reach the gateway (reported).
- `~/.config/gcloud/application_default_credentials.json` must be a FILE:
  docker creates a directory there when it is missing, and every Vertex think
  call then fails with `Is a directory`.
- `forge env up dev --target …` leaves out the stack's Gateway objects; run it
  untargeted once so the daemon gateway's listener exists.

## Public surfaces

None of these is merged except the first. Line numbers are on the cited branch.

| Surface | Where | Status |
|---|---|---|
| LiteLLM v1.114.0; optional `DEEPGRAM_API_KEY` from secret `control-plane-deepgram`/`api-key` (k8s) and a `forge.SecretRef` (dev) | `deploy/kcl/lib/infra.k`, `docker-compose.yml`, `deploy/litellm/config.yaml` | **merged**, #5300 |
| Patched LiteLLM image, `deploy/litellm/image/Dockerfile` and patch | #5436 | **in review** |
| `GET`/WebSocket `/v1/voice/session` | control-plane `internal/voicesession/handler.go:26` (`Path`), `:100` (`NewHandler`), `:244` (`serve`) | **prototype** |
| Mounting, gating, think-model resolution | `internal/app/voice_proto_wire.go:34`, `:101` | **prototype** |
| `VoiceProtoConfig` (`voice_proto = 230`): `enabled`, `think_tag`, `stt_path`, `stt_model`, `tts_path`, `tts_model`, `markup_percent`, `settle_delay` | `proto/control_plane/config/v1/config.proto:506` | **prototype** |
| Step-key protocol `openai-chat` for the voice consumer | `internal/llmstepkey/protocol.go:25` | **prototype** |
| STT, TTS and LLM interfaces; Flux and endpointing recognizers; Deepgram TTS | `stages.go:70`-`:148`; `deepgram.go:60`, `:159`, `:280` | **prototype** |
| Orchestrator and barge-in | `session.go:141`-`:661` | **prototype** |
| Settlement of STT and TTS spend | `settle.go:40`, `:60` | **prototype** |
| `/voice-proto` page (dev builds only, linked from nowhere), voice protocol, tools, delegate chat | reliant `frontends/web/src/routes.tsx:944`; `components/VoiceProto/voiceProtocol.ts:18`, `voiceTools.ts:36`, `delegateChat.ts:49`, `:117` | **prototype** |
| `llmcatalog.GatewayTagModels` | reliant `pkg/llmcatalog/catalog.go:192` | **prototype** |

Voice is mounted only when `voice_proto.enabled` is true (only dev's config turns it
on) and LiteLLM, the database, the step-key service and the JWT validator are all
present; any gap leaves the route unmounted with one log line saying why. A reader
should note one discrepancy with the owner's record: the record places the pipeline
in control-plane's `internal/llmproxy`, but the code lives in a sibling package,
`internal/voicesession`, mounted beside the proxy. It is the same process and the
same idea, but anyone looking for the code under `llmproxy` will not find it.

The branch's history shows the design converging. The first reliant commit
(`ea966bc24`) was a prototype on Deepgram's all-in-one Voice Agent API with a
reliant-side token route; owner corrections the same day (no environment-variable
key path, billing through the gateway) replaced it first with a control-plane mint
route and then with the pipeline described here. That earlier route no longer
exists on either branch.

## Safety rules

**No key reaches the browser.** The Deepgram key is LiteLLM's provider credential
and platform-api holds none (config proto comment, `config.proto` on the branch).
Each session runs on a call-scoped LiteLLM virtual key that the server mints and
keeps, scoped to the think model plus the two speech models, with a $3 budget and a
30-minute lifetime by default (`handler.go:146`, `:149`), tagged with the run id
`voice-session:<id>` and revoked when the session ends (`revoke`, `:327`). An
unauthenticated caller is answered 401 before any upgrade, so no key is minted and
nothing is dialed. Callers are either an `rlat_` access token holding the
`llm:invoke` scope or a person's session (bearer token or cookie) through the same
middleware as the rest of the app, and the WebSocket origin is checked against the
configured origins (`checkOrigin`, `:156`).

**Deepgram's model-improvement programme is opted out**, on both listen paths and on
speak, with `mip_opt_out=true` (`deepgram.go:81`, `:188`, `:291`), per the owner's
ruling.

**Deepgram's key is never in a file.** The owner's rule is secret management only,
never a `.env` or any file. In k8s the litellm Deployment reads the key from an
optional secret reference; in dev it is an optional `forge.SecretRef`, optional
because `secrets/dev.yaml` does not and must not hold it. With no key, LiteLLM
starts normally and only the two Deepgram routes refuse, with a 403 on the handshake.

**The voice agent holds no approvals.** It can start work only through the spawn
tools, which run in a backing chat under Reliant's normal permission model, so an
approval request from a sub-agent surfaces as a pending question the person answers
in the app; the agent only announces it. Its prompt forbids it from approving or
entering secrets.

**Untrusted input is not yet handled.** This is a real gap, not a rule. Sub-agent
completion and failure reports, and pending-question text, are clipped to 220
characters and passed to the voice model inside a bracketed instruction by
`narrate` (`delegateChat.ts`, `poll`; `session.go:661`) with no untrusted-data
wrapping. A sub-agent that has read a hostile web page could therefore put text in
front of a model that holds the spawn tools. Before voice leaves prototype, that
text should go through the same quoting the brief and memory use.

## Billing

The owner's rulings: Reliant pays for nothing, in beta or after, and voice bills
through the user's normal billing. Speech is pass-through at Deepgram's cost plus
5% for card fees, and think tokens bill like any other model call.

In the prototype, think is billed in-band by the gateway, because it is an ordinary
`/v1/chat/completions` call on the session's key. STT and TTS never pass through
the proxy, so nothing else would ever charge them. After a session ends, a
settler waits `settle_delay` (2 minutes by default, since LiteLLM writes spend logs
in batches), reads the session key's spend-log rows, skips the think rows, and
charges each remaining Deepgram row once to the wallet at LiteLLM's recorded cost
times `1 + markup_percent/100` (default 5), using the LiteLLM call id as the ledger
key so a retry cannot double-charge (`settle.go:40`, `:60`). It retries four times
a minute apart and, if it never finds the spend, logs that the session's speech is
UNBILLED.

That is acceptable for a dev prototype and explicitly not for production. Issue
#5313 names the two gaps to close first: the settler is in memory, so a restart
inside the settle window loses the charge, and the budget is checked only at
connect, so a session can overrun it. The settler belongs on the settlement
worker's durable queue.

## Open follow-ups and gaps

- **The key path.** Dev cannot reach `DEEPGRAM_API_KEY` from LiteLLM without a
  file: this is forge bug `c052b105`. The owner shelved the OpenBao host-secrets
  work (forge branch `feat/host-secrets-openbao`, unpushed). Options named in
  #5313 are dev-k8s with OpenBao and the external secrets operator, or reviving
  that branch. No environment declares a producer for `control-plane-deepgram` yet.
  This is why voice is parked.
- **No live proof.** No Flux session has run, so it is unverified that
  `EagerEndOfTurn` arrives through the patched route and that the spend row is
  written. The upstream PR stays a draft until it is.
- **Which image dev runs** (#5436, open in the record).
- **Flux versus the interim recognizer.** The owner's record says "no fallbacks".
  The branch carries a `nova-3` endpointing recognizer so dev can run today. Once
  Flux works the owner should say whether to delete it.
- **Durable, pre-checked billing** as above.
- **Untrusted narration** as above.
- **Voice and memory are not connected.** Memory has a `voice` source kind
  (`internal/memory/types.go:94`) but nothing writes it, and the voice agent has no
  memory tools. The Memory rpcs were built so voice could use them; see
  [memory](memory.md).
- **Voice and the brief are not connected.** The brief produces a `spoken_summary`
  nothing speaks; see [daily brief](daily-brief.md).
- **Not in scope, by ruling:** no subscription voice, no Twilio or phone calls, in-app
  only, and no fallback vendors.

## Owner decisions

| Decision | Ruling | Date | Where it shows up |
|---|---|---|---|
| Voice approved; STT through LiteLLM so billing stays on the gateway and the vendor is swappable | Owner-approved | 2026-12-16 (#5313) | `internal/voicesession` package doc |
| One path: Reliant's own pipeline | STT Deepgram Flux via `/deepgram/v2/listen`, think on tag `fast` via `/v1/chat/completions`, TTS Deepgram via `/deepgram/v1/speak`; all streaming; eager start on `EagerEndOfTurn`; no fallbacks, no subscription voice, no Twilio, in-app only | 2026-12-16 package doc; the record is undated | `session.go`, `deepgram.go` |
| Billing | Speech is pass-through at Deepgram cost plus 5% (card fees); think bills like any model call; Reliant pays for nothing | 2026-12-16 (`markup_percent` description); record 2026-12-18 | `settle.go`, `config.proto:506` |
| Browser never talks to Deepgram | In the record | undated | WebSocket to `/v1/voice/session` only |
| Deepgram MIP | Opt out | undated | `mip_opt_out=true` |
| Agent tools | `spawn`, `spawn_send`, `spawn_status`, `spawn_stop` through a backing chat, plus `call_status`; nothing custom | 2026-12-16 (`a9d8d6b5e`, `7f61c2ee74`) | `delegateChat.ts`, `voiceTools.ts` |
| Deepgram key | Secret management only, never a `.env` or any file | undated | `infra.k`, `docker-compose.yml` |
| Parked | Until the key path exists; the OpenBao host-secrets work shelved | undated | forge bug `c052b105` |
| Flux upstream | BerriAI/litellm#59585 stays draft until a live call; patched image control-plane#5436; tracking #5313 | opened 2026-12-17/18 | PRs above |
| Dev image | Open: recommendation is the official image in dev and the patched image in prod only | open | #5436 |
| Out of scope | Coordinator and home chat punted; no legal review; never browser cookies or Cloudflare tokens | undated | record |

## Related

[Daily brief](daily-brief.md) produces text voice could read. [Memory](memory.md)
is where voice-learned facts would land. The [index](README.md) lists the open PRs
and the other disagreements between the record and the code.
