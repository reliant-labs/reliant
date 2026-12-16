// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY: /voice-proto, the voice front-agent prototype (Deepgram Voice
 * Agent API). Not in the nav; routes.tsx mounts it behind DevOnlyRoute. Each
 * call is minted by control-plane's platform-api (dev only, its key in the
 * env's secret store), so it runs on the full platform stack. Owner's guide:
 * VOICE_PROTO_README.md in the assistant briefing directory.
 *
 * Plain on purpose: a mic button, the live transcript (user partials from the
 * Flux sidecar, agent replies marked when cut off), the tool-call log, and the
 * latency panel.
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
import { createChatWatcher, narration } from "./chatWatcher";
import { DEFAULT_TUNING, type TokenGrant, type TurnTuning } from "./deepgramAgent";
import { FRONT_AGENT_GREETING, frontAgentPrompt } from "./frontAgentPrompt";
import { createVoiceTools } from "./voiceTools";
import {
  VoiceSession,
  initialVoiceState,
  summarizeLatency,
  type SocketLike,
  type TurnLatency,
  type VoiceState,
} from "./voiceSession";

/** platform-api's dev-only routes (control-plane internal/voiceproto). */
export const VOICE_TOKEN_PATH = "/api/dev/voice-proto/token";
export const VOICE_END_PATH = "/api/dev/voice-proto/end";

async function controlPlaneFetch(path: string, body?: unknown): Promise<Response> {
  const base = controlPlaneBaseUrl();
  if (base === null) {
    throw new Error("this stack has no control plane: run the full platform (control-plane's forge env up dev)");
  }
  const bearer = await getAuthTokenProvider().getToken();
  return fetch(`${base.replace(/\/$/, "")}${path}`, {
    method: "POST",
    credentials: "include",
    headers: {
      ...(bearer ? { Authorization: `Bearer ${bearer}` } : {}),
      ...(body === undefined ? {} : { "Content-Type": "application/json" }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    keepalive: true,
  });
}

/** Mint one call's Deepgram grant and think endpoint on platform-api. */
export async function fetchVoiceToken(): Promise<TokenGrant> {
  const res = await controlPlaneFetch(VOICE_TOKEN_PATH);
  if (res.status === 404) {
    throw new Error(
      "platform-api has no voice route: DEEPGRAM_API_KEY is missing from the dev secret store (see platform-api's log line 'voice-proto:')",
    );
  }
  if (!res.ok) throw new Error(`${res.status} ${(await res.text()).trim()}`);
  const type = res.headers.get("content-type") ?? "";
  if (!type.includes("json")) throw new Error("the token route answered with no JSON (is the dev proxy entry missing?)");
  return (await res.json()) as TokenGrant;
}

/** Revoke a call's think key (best effort: it expires on its own in 30 minutes). */
export function endVoiceCall(callId: string | undefined): void {
  if (!callId) return;
  void controlPlaneFetch(VOICE_END_PATH, { call_id: callId }).catch(() => undefined);
}

function ms(v: number | null | undefined): string {
  return v === null || v === undefined ? "–" : `${Math.round(v)} ms`;
}

function sec(v: number | undefined): string {
  return v === undefined ? "–" : `${Math.round(v * 1000)} ms`;
}

export default function VoiceProtoPage() {
  const [state, setState] = useState<VoiceState>(initialVoiceState);
  const [tuning, setTuning] = useState<TurnTuning>(DEFAULT_TUNING);
  const [partials, setPartials] = useState(true);
  const [watching, setWatching] = useState<string[]>([]);
  const sessionRef = useRef<VoiceSession | null>(null);
  const watcherRef = useRef<ReturnType<typeof createChatWatcher> | null>(null);
  const callIdRef = useRef<string | undefined>(undefined);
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
      endVoiceCall(callIdRef.current);
      watcherRef.current?.stop();
    },
    [],
  );

  const live = state.status === "live" || state.status === "connecting";

  async function startCall() {
    const watcher = createChatWatcher(clients, (news) => sessionRef.current?.narrate(narration(news)));
    watcherRef.current = watcher;
    const tools = createVoiceTools(clients, {
      onChatStarted: (chat) => {
        watcher.watch(chat);
        setWatching(watcher.watching());
      },
    });
    let projectNames: string[] = [];
    try {
      projectNames = (await tools.projects()).map((p) => p.name);
    } catch {
      // The prompt just lists no projects.
    }
    const session = new VoiceSession({
      fetchToken: async () => {
        const grant = await fetchVoiceToken();
        callIdRef.current = grant.call_id;
        return grant;
      },
      // A real WebSocket is a SocketLike; its handlers are just typed narrower.
      createSocket: (url, protocols) => new WebSocket(url, protocols) as unknown as SocketLike,
      audio: createBrowserAudio(),
      tools,
      prompt: frontAgentPrompt({ projects: projectNames, today: new Date().toDateString() }),
      tuning,
      partials,
      greeting: FRONT_AGENT_GREETING,
      onChange: setState,
    });
    sessionRef.current = session;
    await session.start();
  }

  function endCall() {
    sessionRef.current?.stop();
    endVoiceCall(callIdRef.current);
    callIdRef.current = undefined;
    watcherRef.current?.stop();
    setWatching([]);
  }

  const summary = summarizeLatency(state.turns);

  return (
    <div className="mx-auto flex h-full max-w-[var(--page-max)] flex-col gap-4 overflow-y-auto p-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-title text-foreground">Voice front agent (prototype)</h1>
          <p className="text-meta text-muted-foreground">
            Dev only. Deepgram Voice Agent with Flux turn detection. Think: {state.model ?? "the LLM gateway, minted per call"}.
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
        <label className="flex items-center gap-2">
          <input type="checkbox" disabled={live} checked={partials} onChange={(e) => setPartials(e.target.checked)} />
          <span>Live partials (a second Flux stream)</span>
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
            <h2 className="text-section text-foreground">Watched chats</h2>
            <p className="mt-2 text-meta text-muted-foreground">
              {watching.length === 0
                ? "Chats started in this call are watched here; their end or question is spoken unprompted."
                : `${watching.length} watched · ${state.narrationQueue.length} update(s) waiting to be spoken`}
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
        Measured: end of your speech (last mic frame above the VAD level) → the reply's first audio sounding here. Deepgram: its
        own LatencyReport (utterance end → first audio byte sent).
      </p>
      <dl className="mt-3 grid grid-cols-4 gap-2 text-ui">
        <div>
          <dt className="text-meta text-muted-foreground">Replies</dt>
          <dd className="text-2xl tabular-nums text-foreground">{summary.count}</dd>
        </div>
        <div>
          <dt className="text-meta text-muted-foreground">Avg</dt>
          <dd className="text-2xl tabular-nums text-foreground">{ms(summary.avgMs)}</dd>
        </div>
        <div>
          <dt className="text-meta text-muted-foreground">p50 / max</dt>
          <dd className="text-ui tabular-nums text-foreground">
            {ms(summary.p50Ms)} / {ms(summary.maxMs)}
          </dd>
        </div>
        <div>
          <dt className="text-meta text-muted-foreground">Deepgram avg</dt>
          <dd className="text-ui tabular-nums text-foreground">{ms(summary.avgDeepgramMs)}</dd>
        </div>
      </dl>
      <table className="mt-3 w-full text-left text-meta tabular-nums">
        <thead className="text-muted-foreground">
          <tr>
            <th className="font-medium">Turn</th>
            <th className="font-medium">Measured</th>
            <th className="font-medium">DG total</th>
            <th className="font-medium">LLM 1st token</th>
            <th className="font-medium">TTS</th>
            <th className="font-medium" />
          </tr>
        </thead>
        <tbody className="text-foreground">
          {[...turns].reverse().slice(0, 12).map((t) => (
            <tr key={t.id} className="border-t border-border-subtle">
              <td className="max-w-[10rem] truncate" title={t.userText}>
                {t.kind === "reply" ? t.userText || "(reply)" : t.kind}
              </td>
              <td>{ms(t.clientMs)}</td>
              <td>{sec(t.deepgram.total_latency)}</td>
              <td>{sec(t.deepgram.ttt_token_latency)}</td>
              <td>{sec(t.deepgram.tts_latency)}</td>
              <td className="text-destructive">{t.cut ? "cut" : ""}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}
