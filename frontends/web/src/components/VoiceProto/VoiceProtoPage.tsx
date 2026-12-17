// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY: /voice-proto, the voice front-agent prototype. Not in the nav;
 * routes.tsx mounts it behind DevOnlyRoute. The call is ONE WebSocket to
 * control-plane's voice session (platform-api /v1/voice/session), which runs
 * Reliant's own pipeline through LiteLLM (Deepgram STT, the gateway's think,
 * Deepgram TTS) and holds every key; so it runs on the full platform stack.
 * Owner's guide: VOICE_PROTO_README.md in the assistant briefing directory.
 *
 * Plain on purpose: a mic button, the live transcript (user partials, agent
 * replies marked when cut off), the tool-call log, and the latency panel.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import { Mic, MicOff } from "lucide-react";
import Button from "@/components/forge-ui/button";
import { ChatService } from "../../gen/reliant/v1/chat_pb";
import { ProjectService } from "../../gen/reliant/v1/project_pb";
import { QuestionService } from "../../gen/reliant/v1/question_pb";
import { connectClient, controlPlaneBaseUrl } from "../../lib/connect";
import { getAuthTokenProvider } from "../../api/authProvider";
import { cn } from "../../lib/utils";
import { createBrowserAudio } from "./audio";
import { DEFAULT_TUNING, bearerProtocols, voiceSessionUrl, type TurnTuning } from "./voiceProtocol";
import { FRONT_AGENT_GREETING, frontAgentPrompt } from "./frontAgentPrompt";
import { createDelegate, type DelegateChat } from "./delegateChat";
import { createVoiceTools } from "./voiceTools";
import {
  VoiceSession,
  initialVoiceState,
  summarizeLatency,
  type SocketLike,
  type TurnLatency,
  type VoiceState,
} from "./voiceSession";

function ms(v: number | null | undefined): string {
  return v === null || v === undefined ? "–" : `${Math.round(v)} ms`;
}

function yesNo(v: boolean | undefined): string {
  return v === undefined ? "–" : v ? "yes" : "no";
}

export default function VoiceProtoPage() {
  const [state, setState] = useState<VoiceState>(initialVoiceState);
  const [tuning, setTuning] = useState<TurnTuning>(DEFAULT_TUNING);
  const [backing, setBacking] = useState<string[]>([]);
  const sessionRef = useRef<VoiceSession | null>(null);
  const delegateRef = useRef<{ delegate: DelegateChat; timer: ReturnType<typeof setInterval> } | null>(null);
  const transcriptEnd = useRef<HTMLDivElement | null>(null);

  const clients = useMemo(
    () => ({
      chat: connectClient(ChatService),
      projects: connectClient(ProjectService),
      questions: connectClient(QuestionService),
    }),
    [],
  );

  useEffect(() => {
    transcriptEnd.current?.scrollIntoView({ block: "end" });
  }, [state.transcript.length, state.partial]);

  useEffect(
    () => () => {
      sessionRef.current?.stop();
      if (delegateRef.current) clearInterval(delegateRef.current.timer);
    },
    [],
  );

  const live = state.status === "live" || state.status === "connecting";

  async function startCall() {
    // The call's backing chat(s): started on the first delegated call, through
    // StartChat; sub-agent reports and questions become spoken updates.
    const delegate = createDelegate(clients, {
      thinkTag: "fast",
      onNews: (text) => sessionRef.current?.narrate(text),
    });
    const timer = setInterval(() => {
      void delegate.poll().catch(() => undefined);
      setBacking(delegate.chats());
    }, 3000);
    delegateRef.current = { delegate, timer };
    const tools = createVoiceTools(delegate);
    let projectNames: string[] = [];
    try {
      projectNames = (await delegate.projects()).map((p) => p.name);
    } catch {
      // The prompt just lists no projects.
    }
    const base = controlPlaneBaseUrl();
    if (base === null) {
      setState({ ...initialVoiceState(), status: "error", error: "This stack has no control plane: the voice session runs on control-plane's full dev stack." });
      return;
    }
    const session = new VoiceSession({
      url: voiceSessionUrl(base),
      protocols: async () => bearerProtocols(await getAuthTokenProvider().getToken()),
      // A real WebSocket is a SocketLike; its handlers are just typed narrower.
      createSocket: (url, protocols) => new WebSocket(url, protocols) as unknown as SocketLike,
      audio: createBrowserAudio(),
      tools,
      prompt: frontAgentPrompt({ projects: projectNames, today: new Date().toDateString() }),
      tuning,
      greeting: FRONT_AGENT_GREETING,
      onChange: setState,
    });
    sessionRef.current = session;
    await session.start();
  }

  function endCall() {
    sessionRef.current?.stop();
    if (delegateRef.current) clearInterval(delegateRef.current.timer);
    delegateRef.current = null;
  }

  const summary = summarizeLatency(state.turns);

  return (
    <div className="mx-auto flex h-full max-w-[var(--page-max)] flex-col gap-4 overflow-y-auto p-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-title text-foreground">Voice front agent (prototype)</h1>
          <p className="text-meta text-muted-foreground">
            Dev only. Reliant's voice pipeline on platform-api, every stage through LiteLLM. Think: {state.model ?? "the fast tag, resolved by the server"}.
          </p>
        </div>
        <div className="flex items-center gap-3">
          <span className="text-meta text-muted-foreground" data-testid="voice-status">
            {state.status}
            {state.agentThinking ? " · thinking" : ""}
          </span>
          {live ? (
            <Button variant="danger" leftIcon={<MicOff className="h-4 w-4" />} onClick={endCall}>
              End call
            </Button>
          ) : (
            <Button variant="primary" leftIcon={<Mic className="h-4 w-4" />} onClick={() => void startCall()}>
              Start call
            </Button>
          )}
        </div>
      </header>

      <section className="flex flex-wrap items-end gap-4 text-ui text-foreground">
        <label className="flex flex-col gap-1">
          <span className="text-meta text-muted-foreground">EOT threshold</span>
          <input
            type="number"
            step="0.05"
            min="0.5"
            max="1"
            disabled={live}
            value={tuning.eotThreshold}
            onChange={(e) => setTuning({ ...tuning, eotThreshold: Number(e.target.value) })}
            className="h-[var(--control-h)] w-24 rounded-md border border-border bg-background px-2"
          />
        </label>
        <label className="flex flex-col gap-1">
          <span className="text-meta text-muted-foreground">Eager EOT threshold</span>
          <input
            type="number"
            step="0.05"
            min="0.3"
            max="0.9"
            disabled={live}
            value={tuning.eagerEotThreshold}
            onChange={(e) => setTuning({ ...tuning, eagerEotThreshold: Number(e.target.value) })}
            className="h-[var(--control-h)] w-24 rounded-md border border-border bg-background px-2"
          />
        </label>
        <label className="flex flex-col gap-1">
          <span className="text-meta text-muted-foreground">EOT timeout (ms)</span>
          <input
            type="number"
            step="250"
            min="500"
            disabled={live}
            value={tuning.eotTimeoutMs}
            onChange={(e) => setTuning({ ...tuning, eotTimeoutMs: Number(e.target.value) })}
            className="h-[var(--control-h)] w-28 rounded-md border border-border bg-background px-2"
          />
        </label>
      </section>

      {state.error && <p className="text-ui text-destructive">{state.error}</p>}
      {state.warnings.length > 0 && (
        <ul className="text-meta text-muted-foreground">
          {state.warnings.slice(-5).map((w, i) => (
            <li key={i}>⚠ {w}</li>
          ))}
        </ul>
      )}

      <div className="grid min-h-0 flex-1 gap-4 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <section className="flex min-h-[320px] flex-col rounded-xl border border-border bg-card p-4">
          <h2 className="text-section text-foreground">Transcript</h2>
          <div className="mt-3 flex-1 space-y-2 overflow-y-auto">
            {state.transcript.map((e) =>
              e.role === "user" ? (
                <p key={e.id} className="text-copy text-foreground">
                  <span className="text-meta text-muted-foreground">You · </span>
                  {e.text}
                </p>
              ) : (
                <p key={e.id} className="text-copy text-foreground">
                  <span className="text-meta text-muted-foreground">{e.narration ? "Reliant (update) · " : "Reliant · "}</span>
                  {e.cut && e.heardChars !== null ? (
                    <>
                      {e.text.slice(0, e.heardChars)}
                      <span className="text-muted-foreground line-through">{e.text.slice(e.heardChars)}</span>
                      <span className="ml-2 text-meta text-destructive">cut off by barge-in</span>
                    </>
                  ) : (
                    e.text
                  )}
                </p>
              ),
            )}
            {state.partial && (
              <p className="text-copy italic text-muted-foreground" data-testid="voice-partial">
                {state.partial}…
              </p>
            )}
            <div ref={transcriptEnd} />
          </div>
        </section>

        <div className="flex min-h-0 flex-col gap-4">
          <LatencyPanel turns={state.turns} summary={summary} />

          <section className="rounded-xl border border-border bg-card p-4">
            <h2 className="text-section text-foreground">Tool calls</h2>
            {state.tools.length === 0 ? (
              <p className="mt-2 text-meta text-muted-foreground">None yet.</p>
            ) : (
              <ul className="mt-2 space-y-1">
                {[...state.tools].reverse().map((t) => (
                  <li key={t.id} className="text-code font-mono text-foreground" title={t.result}>
                    <span
                      className={cn(
                        "mr-2 inline-block h-2 w-2 rounded-full",
                        t.status === "ok" && "bg-success",
                        t.status === "running" && "bg-info",
                        t.status === "error" && "bg-destructive",
                        t.status === "cancelled" && "bg-muted-foreground",
                      )}
                    />
                    {t.name}({t.args}) · {t.status}
                    {t.ms !== undefined ? ` · ${t.ms} ms` : ""}
                  </li>
                ))}
              </ul>
            )}
          </section>

          <section className="rounded-xl border border-border bg-card p-4">
            <h2 className="text-section text-foreground">Backing chat</h2>
            <p className="mt-2 text-meta text-muted-foreground" data-testid="voice-backing-chats">
              {backing.length === 0
                ? "Started on the first spawn: a real chat whose agent makes the spawn-family calls and owns the sub-agents."
                : `${backing.join(", ")} · ${state.narrationQueue.length} update(s) waiting to be spoken`}
            </p>
          </section>
        </div>
      </div>
    </div>
  );
}

function LatencyPanel({ turns, summary }: { turns: TurnLatency[]; summary: ReturnType<typeof summarizeLatency> }) {
  return (
    <section className="rounded-xl border border-border bg-card p-4" data-testid="voice-latency">
      <h2 className="text-section text-foreground">Latency</h2>
      <p className="mt-1 text-meta text-muted-foreground">
        Played: the STT's end of turn (its event reaching this page) → the reply's first audio playing here. Sent: the same end of
        turn on the server → its first TTS audio byte sent. Eager: how much earlier the reply started thinking (Flux's EagerEndOfTurn; never with nova-3).
      </p>
      <dl className="mt-3 grid grid-cols-4 gap-2 text-ui">
        <div>
          <dt className="text-meta text-muted-foreground">Replies</dt>
          <dd className="text-2xl tabular-nums text-foreground">{summary.count}</dd>
        </div>
        <div>
          <dt className="text-meta text-muted-foreground">Played avg</dt>
          <dd className="text-2xl tabular-nums text-foreground">{ms(summary.avgMs)}</dd>
        </div>
        <div>
          <dt className="text-meta text-muted-foreground">p50 / max</dt>
          <dd className="text-ui tabular-nums text-foreground">
            {ms(summary.p50Ms)} / {ms(summary.maxMs)}
          </dd>
        </div>
        <div>
          <dt className="text-meta text-muted-foreground">Sent avg</dt>
          <dd className="text-ui tabular-nums text-foreground">{ms(summary.avgServerMs)}</dd>
        </div>
      </dl>
      <table className="mt-3 w-full text-left text-meta tabular-nums">
        <thead className="text-muted-foreground">
          <tr>
            <th className="font-medium">Turn</th>
            <th className="font-medium">Played</th>
            <th className="font-medium">Sent</th>
            <th className="font-medium">Eager</th>
            <th className="font-medium">LLM 1st token</th>
            <th className="font-medium">LLM total</th>
            <th className="font-medium" title="LLM streamed, and TTS audio started before the LLM finished">Streamed</th>
            <th className="font-medium" />
          </tr>
        </thead>
        <tbody className="text-foreground">
          {[...turns].reverse().slice(0, 12).map((t) => (
            <tr key={t.id} className="border-t border-border-subtle">
              <td className="max-w-[10rem] truncate" title={t.userText}>
                {t.kind === "reply" ? t.userText || "(reply)" : t.kind}
              </td>
              <td>{ms(t.playedFirstAudioMs)}</td>
              <td>{ms(t.serverFirstAudioMs)}</td>
              <td>{t.eager ? ms(t.server.eager_lead_ms) : "no"}</td>
              <td>{ms(t.server.eot_to_llm_first_token_ms)}</td>
              <td>{ms(t.server.llm_total_ms)}</td>
              <td>
                {yesNo(t.server.llm_streamed)} / {yesNo(t.server.tts_first_audio_before_llm_end)}
              </td>
              <td className="text-destructive">{t.cut ? "cut" : ""}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}
