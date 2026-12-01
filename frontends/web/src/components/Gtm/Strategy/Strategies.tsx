// Copyright (c) 2026 Reliant Labs

/**
 * The org's strategies (ideas are folded into them): the list by status
 * (ListStrategies), one strategy with its campaigns (GetStrategy), a person's
 * edits, and the first run, when there is none yet.
 *
 *   Tabs        Proposed / Active / Done (`?tab=`); Rejected and Archived sit
 *               under "Show rejected & archived" (`?closed=1`).
 *   A card      who proposed it (Agent or Person), its category, goal, target
 *               and period, the library play it came from, its evidence, its
 *               tailoring and suggested workflow, and the person's moves.
 *   First run   no strategy at all: Ask the agent, New strategy, and twelve
 *               library plays that fit the business, each "Add as strategy"
 *               (AddFromLibrary.tsx).
 *
 * Only a person moves a strategy to ACTIVE, REJECTED or DONE, or edits one
 * that is not PROPOSED (an agent proposes strategies and edits proposals
 * only). Every web user is a person, so the moves are buttons here, each on
 * the revision on screen (expected_revision). Several may be ACTIVE at once.
 */

import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { ArrowLeft, BookOpen, ExternalLink, Pencil, Plus } from "lucide-react";
import { useMemo, useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import Card, { CardBody } from "@/components/forge-ui/card";
import EmptyState from "@/components/forge-ui/empty_state";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tabs from "@/components/forge-ui/tabs";
import Textarea from "@/components/forge-ui/textarea";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { GtmStrategyCategory, GtmStrategyStatus, GtmTailorAnswerListSchema, type GtmCampaign, type GtmStrategy } from "@/gen/reliant/v1/gtm_pb";
import { useCreateStrategy, useGetStrategy, useGetStrategyLibraryEntry, useListStrategies, useUpdateStrategy } from "@/hooks/gtm-service-hooks_gen";
import { chatPath, gtmLibraryPath, gtmPath, withSearch } from "@/lib/paths";

import { STRATEGIES_ASK_PROMPT } from "../shared/askAgent";
import { AskAgentButton } from "../shared/AskAgentButton";
import { useGtmOrgId } from "../shared/GtmShell";
import { PersonOnlyTag } from "../shared/PersonAction";
import { SuggestedWorkflow } from "../shared/SuggestedWorkflow";
import { CAMPAIGN_STATUS, CARD, CategoryIcon, categoryLabel, CategoryLabel, Fields, formatDay, OutboundLink, SourceTag, STRATEGY_CATEGORIES, StrategyStatusBadge, tsMs } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";
import { LibraryStrip, TAILOR_ANSWER_MAX } from "./AddFromLibrary";
import { useStrategyNav } from "./nav";

/** A tab of the list, and the status it shows. */
export type StrategyTab = "proposed" | "active" | "done";

function proposalStatus(status: GtmStrategyStatus): GtmStrategyStatus {
  return status === GtmStrategyStatus.DRAFT ? GtmStrategyStatus.PROPOSED : status;
}

export const STRATEGY_TABS: { id: StrategyTab; label: string; status: GtmStrategyStatus }[] = [
  { id: "proposed", label: "Proposed", status: GtmStrategyStatus.PROPOSED },
  { id: "active", label: "Active", status: GtmStrategyStatus.ACTIVE },
  { id: "done", label: "Done", status: GtmStrategyStatus.DONE },
];

const CLOSED = [GtmStrategyStatus.REJECTED, GtmStrategyStatus.ARCHIVED];

/** The tab the URL names; else Proposed while anything waits for a decision, else Active. */
export function strategyTabOf(param: unknown, strategies: readonly Pick<GtmStrategy, "status">[]): StrategyTab {
  if (param === "proposed" || param === "active" || param === "done") return param;
  return strategies.some((s) => proposalStatus(s.status) === GtmStrategyStatus.PROPOSED) || !strategies.some((s) => proposalStatus(s.status) === GtmStrategyStatus.ACTIVE) ? "proposed" : "active";
}

/** A strategy's period: "Oct 27 – Apr 25", "From Oct 27", or "Open". Its dates are YYYY-MM-DD. */
export function periodOf(s: Pick<GtmStrategy, "periodStart" | "periodEnd">): string {
  const day = (ymd: string) => {
    const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd);
    return m ? formatDay(new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))) : ymd;
  };
  if (s.periodStart && s.periodEnd) return `${day(s.periodStart)} – ${day(s.periodEnd)}`;
  if (s.periodStart) return `From ${day(s.periodStart)}`;
  if (s.periodEnd) return `Until ${day(s.periodEnd)}`;
  return "Open";
}

export function StrategiesView() {
  const orgId = useGtmOrgId();
  const q = useListStrategies({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const [creating, setCreating] = useState(false);
  const nav = useStrategyNav();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const all = useMemo(() => [...(q.data?.strategies ?? [])].sort((a, b) => tsMs(b.updatedAt) - tsMs(a.updatedAt)), [q.data]);
  const tab = strategyTabOf(search.tab, all);
  const showClosed = search.closed === "1";
  const setSearch = (patch: Record<string, unknown>) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }), replace: true } as never);
  const count = (status: GtmStrategyStatus) => all.filter((s) => proposalStatus(s.status) === status).length;
  const shown = all.filter((s) => proposalStatus(s.status) === STRATEGY_TABS.find((t) => t.id === tab)!.status);
  const closed = all.filter((s) => CLOSED.includes(s.status));
  const firstRun = q.isSuccess && all.length === 0;

  const header = (
    <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
      <PageHeader
        title="Strategies"
        meta={
          firstRun || !q.isSuccess ? (
            <span>What you are going for, how you will know, and the campaigns that get you there.</span>
          ) : (
            <>
              <span>What you are going for, and how you will know.</span>
              <span className="tabular-nums">
                {count(GtmStrategyStatus.ACTIVE)} active · {count(GtmStrategyStatus.PROPOSED)} proposed · {count(GtmStrategyStatus.DONE)} done
              </span>
            </>
          )
        }
        className=""
      />
      {!firstRun && (
        <div className="flex flex-wrap gap-2">
          <Button variant="ghost" size="sm" leftIcon={<BookOpen />} onClick={nav.library}>
            Browse the library
          </Button>
          <AskAgentButton slug="strategies" prompt={STRATEGIES_ASK_PROMPT} />
          <Button variant="primary" size="sm" leftIcon={<Plus />} onClick={() => setCreating(true)} aria-haspopup="dialog">
            New strategy
          </Button>
        </div>
      )}
    </div>
  );

  return (
    <div className="space-y-5" data-testid="gtm-strategies">
      {header}
      {q.isPending ? (
        <SkeletonLoader variant="card" count={2} />
      ) : q.isError ? (
        <EmptyState title="Couldn't load strategies" description="Something went wrong reading this org's strategies." actionLabel="Try again" onAction={() => void q.refetch()} />
      ) : firstRun ? (
        <FirstRun onNew={() => setCreating(true)} onAdded={nav.strategy} />
      ) : (
        <>
          <div className="flex flex-wrap items-end justify-between gap-3">
            <Tabs
              tabs={STRATEGY_TABS.map((t) => ({ id: t.id, label: t.label, badge: count(t.status) }))}
              activeTab={tab}
              onChange={(id) => setSearch({ tab: id })}
              ariaLabel="Strategy status"
            />
            <ToggleSwitch size="sm" checked={showClosed} onChange={(on) => setSearch({ closed: on ? "1" : undefined })} label={`Show rejected & archived (${closed.length})`} />
          </div>
          {shown.length === 0 ? (
            <p className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-sm text-ink-muted" data-testid="gtm-strategies-tab-empty">
              {tab === "proposed"
                ? "Nothing waiting for a decision. Ask the agent for proposals, or add one from the library."
                : tab === "active"
                  ? "No active strategy. Activate a proposal to start working on it."
                  : "Nothing done yet. Mark an active strategy done when it has run its course."}
            </p>
          ) : (
            <StrategyGrid strategies={shown} onOpen={nav.strategy} />
          )}
          {showClosed && (
            <section aria-labelledby="gtm-strategies-closed" className="space-y-3">
              <h2 id="gtm-strategies-closed" className="text-sm font-medium text-ink-muted">
                Rejected & archived
              </h2>
              {closed.length === 0 ? <p className="text-sm text-ink-muted">None.</p> : <StrategyGrid strategies={closed} onOpen={nav.strategy} />}
            </section>
          )}
        </>
      )}
      {q.data?.nextPageToken ? <p className="text-xs text-ink-muted">Showing the first 200 strategies.</p> : null}
      {creating && <StrategyForm onClose={() => setCreating(false)} onSaved={(id) => nav.strategy(id)} />}
    </div>
  );
}

function StrategyGrid({ strategies, onOpen }: { strategies: GtmStrategy[]; onOpen: (id: string) => void }) {
  return (
    <ul className="grid gap-3 lg:grid-cols-2">
      {strategies.map((s) => (
        <li key={s.id}>
          <StrategyCard strategy={s} onOpen={() => onOpen(s.id)} />
        </li>
      ))}
    </ul>
  );
}

/** No strategy yet: what a strategy is, the three ways to start, and the library's spread. */
function FirstRun({ onNew, onAdded }: { onNew: () => void; onAdded: (strategyId: string) => void }) {
  return (
    <div className="space-y-8" data-testid="gtm-strategies-first-run">
      <div className="rounded-lg border border-border bg-surface p-6">
        <h2 className="text-lg font-semibold text-ink">Pick your first strategies</h2>
        <p className="mt-1 max-w-prose text-sm text-ink-muted">
          A strategy is what you are going for and how you will know it worked. Start from a proven play below, write your own, or ask the agent to propose a few from your positioning. Everything starts as a proposal for you to activate.
        </p>
        <div className="mt-4 flex flex-wrap gap-2">
          <AskAgentButton slug="strategies" prompt={STRATEGIES_ASK_PROMPT} variant="primary" />
          <Button variant="secondary" size="sm" leftIcon={<Plus />} onClick={onNew} aria-haspopup="dialog">
            New strategy
          </Button>
        </div>
      </div>
      <LibraryStrip onAdded={onAdded} />
    </div>
  );
}

/** A card's one-line summary: the goal, else the body's first paragraph (a heading's # dropped). */
export function summaryOf(s: Pick<GtmStrategy, "goalMd" | "bodyMd">): string {
  const text = s.goalMd.trim() || s.bodyMd.trim().split(/\r?\n\s*\r?\n/)[0] || "";
  return text.replace(/^#+\s*/, "").replace(/\s+/g, " ").trim();
}

/** Up to three evidence links, then a count. */
function EvidenceLinks({ strategy, limit = 3 }: { strategy: GtmStrategy; limit?: number }) {
  const ev = strategy.evidence;
  if (ev.length === 0) return null;
  return (
    <ul className="flex flex-wrap gap-x-3 gap-y-1 text-xs" aria-label="Evidence">
      {ev.slice(0, limit).map((e, i) => (
        <li key={`${e.title}-${i}`}>
          <OutboundLink url={e.url} className="inline-flex items-center gap-1 text-ink-muted underline underline-offset-2 hover:text-ink">
            {e.title || e.url || "Evidence"}
            {e.url && <ExternalLink className="size-3" aria-hidden="true" />}
          </OutboundLink>
        </li>
      ))}
      {ev.length > limit && <li className="text-ink-muted">+{ev.length - limit} more</li>}
    </ul>
  );
}

/** The library play a strategy came from, linked into the library. */
function PlaybookLink({ libraryKey }: { libraryKey: string }) {
  const orgId = useGtmOrgId();
  const q = useGetStrategyLibraryEntry({ orgId, key: libraryKey }, { enabled: !!orgId && libraryKey !== "", retry: false, staleTime: 5 * 60_000 });
  const name = q.data?.entry?.name;
  return (
    <span className="inline-flex min-w-0 items-center gap-1" data-testid="gtm-strategy-playbook">
      <BookOpen className="size-3 shrink-0" aria-hidden="true" />
      {q.isError && q.error.code === Code.NotFound ? (
        <span>
          Play <span className="font-mono">{libraryKey}</span> (no longer in the library)
        </span>
      ) : (
        <Link href={gtmLibraryPath(libraryKey)} className="truncate underline underline-offset-2 hover:text-ink">
          {name ?? libraryKey}
        </Link>
      )}
    </span>
  );
}

function StrategyCard({ strategy, onOpen }: { strategy: GtmStrategy; onOpen: () => void }) {
  const answered = strategy.tailorAnswers.filter((a) => a.answer.trim() !== "");
  const hasMore = answered.length > 0 || strategy.suggestedWorkflowMd.trim() !== "";
  return (
    <article className={CARD} aria-label={strategy.name} data-testid="gtm-strategy-card">
      <div className="flex flex-wrap items-center justify-between gap-2">
        {strategy.category !== GtmStrategyCategory.UNSPECIFIED ? <CategoryLabel category={strategy.category} /> : <span />}
        <span className="flex items-center gap-1.5">
          <SourceTag source={strategy.source} />
          <StrategyStatusBadge status={strategy.status} />
        </span>
      </div>
      <h3 className="mt-2 text-base font-semibold text-ink">
        <button type="button" onClick={onOpen} className="rounded-sm text-left hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          {strategy.name}
        </button>
      </h3>
      {summaryOf(strategy) && <p className="mt-1 line-clamp-2 max-w-prose text-sm text-ink-muted">{summaryOf(strategy)}</p>}
      <div className="mt-3 flex flex-wrap gap-x-4 gap-y-1 text-xs text-ink-muted">
        {(strategy.periodStart || strategy.periodEnd) && <span>{periodOf(strategy)}</span>}
        {strategy.targetMetric && <span>Target: {strategy.targetMetric}</span>}
        {strategy.libraryKey && <PlaybookLink libraryKey={strategy.libraryKey} />}
      </div>
      <div className="mt-2">
        <EvidenceLinks strategy={strategy} />
      </div>
      {hasMore && (
        <details className="group mt-3 rounded-md border border-border/60 bg-surface-sunken px-3 py-2 text-sm">
          <summary className="cursor-pointer select-none rounded-sm text-xs font-medium text-ink-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
            {[answered.length > 0 && `Tailored (${answered.length})`, strategy.suggestedWorkflowMd.trim() && "Suggested workflow"].filter(Boolean).join(" · ")}
          </summary>
          <div className="mt-3 space-y-4">
            {answered.length > 0 && (
              <dl className="space-y-2">
                {answered.map((a) => (
                  <div key={a.question}>
                    <dt className="text-xs text-ink-muted">{a.question}</dt>
                    <dd className="whitespace-pre-wrap text-ink">{a.answer}</dd>
                  </div>
                ))}
              </dl>
            )}
            <SuggestedWorkflow text={strategy.suggestedWorkflowMd} />
          </div>
        </details>
      )}
      <div className="mt-auto pt-4">
        <StatusMoves strategy={strategy} />
      </div>
    </article>
  );
}

/** The status moves a person may make from each status. */
export const MOVES: { to: GtmStrategyStatus; label: string; from: GtmStrategyStatus[] }[] = [
  { to: GtmStrategyStatus.ACTIVE, label: "Activate", from: [GtmStrategyStatus.PROPOSED, GtmStrategyStatus.DONE, GtmStrategyStatus.REJECTED, GtmStrategyStatus.ARCHIVED] },
  { to: GtmStrategyStatus.REJECTED, label: "Reject", from: [GtmStrategyStatus.PROPOSED] },
  { to: GtmStrategyStatus.DONE, label: "Mark done", from: [GtmStrategyStatus.ACTIVE] },
  { to: GtmStrategyStatus.ARCHIVED, label: "Archive", from: [GtmStrategyStatus.PROPOSED, GtmStrategyStatus.ACTIVE, GtmStrategyStatus.DONE, GtmStrategyStatus.REJECTED] },
];

/** A person's moves for one strategy, each on the revision on screen. */
function StatusMoves({ strategy, withTag = false }: { strategy: GtmStrategy; withTag?: boolean }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const update = useUpdateStrategy({ onError });
  const pending = update.isPending ? update.variables?.status : undefined;
  return (
    <div className="flex flex-wrap items-center gap-2" role="group" aria-label={`Decide: ${strategy.name}`} data-testid="gtm-strategy-status">
      {MOVES.filter((m) => m.from.includes(proposalStatus(strategy.status))).map((m) => (
        <Button
          key={m.to}
          variant={m.to === GtmStrategyStatus.ACTIVE ? "primary" : m.to === GtmStrategyStatus.ARCHIVED ? "ghost" : "outline"}
          size="sm"
          loading={pending === m.to}
          disabled={update.isPending}
          aria-label={`${m.label}: ${strategy.name}`}
          onClick={() => update.mutate({ orgId, id: strategy.id, expectedRevision: strategy.revision, status: m.to })}
        >
          {m.label}
        </Button>
      ))}
      {withTag && <PersonOnlyTag />}
    </div>
  );
}

export function StrategyDetail({ id }: { id: string }) {
  const orgId = useGtmOrgId();
  const nav = useStrategyNav();
  const q = useGetStrategy({ orgId, id }, { enabled: !!orgId && id !== "" });
  const [editing, setEditing] = useState(false);

  const back = (
    <Button variant="ghost" size="sm" leftIcon={<ArrowLeft />} onClick={nav.list}>
      All strategies
    </Button>
  );
  if (q.isPending) return <SkeletonLoader variant="card" count={2} />;
  const strategy = q.data?.strategy;
  if (q.isError && q.error.code !== Code.NotFound) {
    return (
      <div className="space-y-3">
        {back}
        <EmptyState title="Couldn't load this strategy" description="Something went wrong reading it." actionLabel="Try again" onAction={() => void q.refetch()} />
      </div>
    );
  }
  if (!strategy) {
    return (
      <div className="space-y-3">
        {back}
        <EmptyState title="Strategy not found" description="It may have been removed, or it belongs to another org." />
      </div>
    );
  }
  const campaigns = q.data?.campaigns ?? [];

  return (
    <div className="space-y-5" data-testid="gtm-strategy-detail">
      {back}
      <Card>
        <CardBody>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex min-w-0 gap-3">
              <CategoryIcon category={strategy.category} />
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <h2 className="text-lg font-semibold text-ink">{strategy.name}</h2>
                  <StrategyStatusBadge status={strategy.status} />
                  <SourceTag source={strategy.source} />
                </div>
                <p className="mt-0.5 text-xs text-ink-muted">{categoryLabel(strategy.category)}</p>
                {strategy.goalMd && <p className="mt-2 max-w-prose whitespace-pre-wrap text-sm text-ink">{strategy.goalMd}</p>}
              </div>
            </div>
            <Button variant="ghost" size="sm" leftIcon={<Pencil />} onClick={() => setEditing(true)} aria-haspopup="dialog">
              Edit
            </Button>
          </div>
          <div className="mt-4">
            <Fields
              columns={2}
              fields={[
                { label: "Target", value: strategy.targetMetric || "Not set" },
                { label: "Period", value: periodOf(strategy) },
                { label: "Started from", value: strategy.libraryKey ? <PlaybookLink libraryKey={strategy.libraryKey} /> : "Written here" },
                {
                  label: "Proposed by",
                  value: strategy.sourceChatId ? (
                    <Link href={chatPath(strategy.sourceChatId)} className="underline underline-offset-2">
                      {strategy.createdBy || "An agent"} (open the chat)
                    </Link>
                  ) : (
                    strategy.createdBy || "—"
                  ),
                },
              ]}
            />
          </div>
          <section aria-label="Status" className="mt-5 flex flex-wrap items-center gap-2 border-t border-border pt-4">
            <StatusMoves strategy={strategy} withTag />
          </section>
        </CardBody>
      </Card>
      {(strategy.bodyMd.trim() || strategy.evidence.length > 0) && (
        <Card>
          <CardBody>
            {strategy.bodyMd.trim() && (
              <section aria-label="The strategy" className="space-y-1.5">
                <h3 className="text-sm font-medium text-ink">The strategy</h3>
                <p className="max-w-prose whitespace-pre-wrap text-sm text-ink" data-testid="gtm-strategy-body">
                  {strategy.bodyMd.trim()}
                </p>
              </section>
            )}
            {strategy.evidence.length > 0 && (
              <section aria-label="Evidence" className={`space-y-2 ${strategy.bodyMd.trim() ? "mt-5 border-t border-border pt-4" : ""}`}>
                <h3 className="text-sm font-medium text-ink">Evidence</h3>
                <ul className="space-y-2 text-sm">
                  {strategy.evidence.map((e, i) => (
                    <li key={`${e.title}-${i}`}>
                      <OutboundLink url={e.url} className="font-medium text-ink underline underline-offset-2">
                        {e.title || e.url || "Evidence"}
                      </OutboundLink>
                      {e.summaryMd && <p className="mt-0.5 whitespace-pre-wrap text-ink-muted">{e.summaryMd}</p>}
                    </li>
                  ))}
                </ul>
              </section>
            )}
          </CardBody>
        </Card>
      )}
      {(strategy.libraryKey || strategy.tailorAnswers.length > 0 || strategy.suggestedWorkflowMd.trim()) && (
        <Card>
          <CardBody>
            <div className="space-y-5">
              <TailorAnswers strategy={strategy} />
              <SuggestedWorkflow text={strategy.suggestedWorkflowMd} />
            </div>
          </CardBody>
        </Card>
      )}
      <section aria-labelledby="gtm-strategy-campaigns" className="space-y-2">
        <h3 id="gtm-strategy-campaigns" className="text-sm font-medium text-ink">
          Campaigns ({campaigns.length}
          {q.data?.truncated ? "+" : ""})
        </h3>
        {campaigns.length === 0 ? (
          <p className="text-sm text-ink-muted">No campaigns yet. Create one on the Campaigns page and pick this strategy.</p>
        ) : (
          <CampaignList campaigns={campaigns} />
        )}
        {q.data?.truncated && <p className="text-xs text-ink-muted">Showing the first 200 campaigns.</p>}
      </section>
      {/* Keyed on the revision: when a conflict re-reads the strategy, the form starts again from the current version. */}
      {editing && <StrategyForm key={`${strategy.id}@${strategy.revision}`} strategy={strategy} onClose={() => setEditing(false)} />}
    </div>
  );
}

/** The questions to show: the entry's, in its order, then any answered question it no longer asks. */
export function tailorQuestionsOf(entryQuestions: readonly string[], answers: readonly { question: string }[]): string[] {
  const out = [...entryQuestions];
  for (const a of answers) if (!out.includes(a.question)) out.push(a.question);
  return out;
}

/**
 * The play's tailor questions, each with an answer box a person can fill in;
 * Save answers writes the whole list (UpdateStrategy tailor_answers) on the
 * revision on screen. The boxes hold only what was typed: a revision bump
 * from anywhere else (a status move, another tab) keeps an unsaved answer,
 * and shows the new saved value in every box not being edited.
 */
export function TailorAnswers({ strategy }: { strategy: GtmStrategy }) {
  const orgId = useGtmOrgId();
  const entryQ = useGetStrategyLibraryEntry({ orgId, key: strategy.libraryKey }, { enabled: !!orgId && strategy.libraryKey !== "", retry: false, staleTime: 5 * 60_000 });
  const questions = tailorQuestionsOf(entryQ.data?.entry?.tailorQuestions ?? [], strategy.tailorAnswers);
  const saved = (q: string) => strategy.tailorAnswers.find((a) => a.question === q)?.answer ?? "";
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const answerOf = (q: string) => drafts[q] ?? saved(q);
  const dirty = questions.some((q) => q in drafts && drafts[q] !== saved(q));
  const onError = useGtmWriteError();
  const update = useUpdateStrategy({ onSuccess: () => setDrafts({}), onError });
  if (questions.length === 0) return null;
  const save = () =>
    update.mutate({
      orgId,
      id: strategy.id,
      expectedRevision: strategy.revision,
      tailorAnswers: create(GtmTailorAnswerListSchema, {
        answers: questions.map((question) => ({ question, answer: answerOf(question).trim() })).filter((a) => a.answer !== ""),
      }),
    });
  return (
    <section aria-label="Tailored to this business" className="space-y-3 text-sm" data-testid="gtm-strategy-tailor">
      <div>
        <h3 className="font-medium text-ink">Tailored to this business</h3>
        <p className="text-xs text-ink-muted" data-testid="gtm-strategy-tailor-hint">
          Clear an answer and save to remove it.
        </p>
      </div>
      {questions.map((q, i) => (
        <div key={q} className="space-y-1">
          <label htmlFor={`gtm-tailor-${i}`} className="block text-ink-muted">
            {q}
          </label>
          <Textarea
            id={`gtm-tailor-${i}`}
            value={answerOf(q)}
            onChange={(e) => setDrafts((cur) => ({ ...cur, [q]: e.target.value }))}
            rows={2}
            resize="vertical"
            maxLength={TAILOR_ANSWER_MAX}
            placeholder="Not answered yet."
          />
        </div>
      ))}
      <div className="flex justify-end">
        <Button variant="primary" size="sm" onClick={save} loading={update.isPending} disabled={!dirty}>
          Save answers
        </Button>
      </div>
    </section>
  );
}

function CampaignList({ campaigns }: { campaigns: GtmCampaign[] }) {
  return (
    <ul className="divide-y divide-border rounded-lg border border-border bg-surface">
      {campaigns.map((c) => {
        const status = CAMPAIGN_STATUS[c.status];
        return (
          <li key={c.id} className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-3 py-2.5">
            <span className="flex min-w-0 flex-wrap items-center gap-2">
              <Link href={withSearch(gtmPath("campaigns"), { campaign: c.id })} className="font-medium text-ink underline-offset-2 hover:underline">
                {c.name}
              </Link>
              {status && <Badge label={status.label} variant={status.variant} size="sm" />}
            </span>
            {(c.periodStart || c.periodEnd) && (
              <span className="text-xs text-ink-muted">
                {formatDay(c.periodStart)} – {formatDay(c.periodEnd)}
              </span>
            )}
          </li>
        );
      })}
    </ul>
  );
}

const SELECT =
  "h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** Write or edit a strategy. A new one starts PROPOSED, from a person; an edit names the revision it read. */
function StrategyForm({ strategy, onClose, onSaved }: { strategy?: GtmStrategy; onClose: () => void; onSaved?: (id: string) => void }) {
  const orgId = useGtmOrgId();
  const [name, setName] = useState(strategy?.name ?? "");
  const [goal, setGoal] = useState(strategy?.goalMd ?? "");
  const [target, setTarget] = useState(strategy?.targetMetric ?? "");
  const [start, setStart] = useState(strategy?.periodStart ?? "");
  const [end, setEnd] = useState(strategy?.periodEnd ?? "");
  const [category, setCategory] = useState<GtmStrategyCategory>(strategy?.category ?? GtmStrategyCategory.UNSPECIFIED);
  const [body, setBody] = useState(strategy?.bodyMd ?? "");
  const onError = useGtmWriteError();
  const done = (id: string | undefined) => {
    if (id) onSaved?.(id);
    onClose();
  };
  const createS = useCreateStrategy({ onSuccess: (r) => done(r.strategy?.id), onError });
  const updateS = useUpdateStrategy({ onSuccess: (r) => done(r.strategy?.id), onError });
  const busy = createS.isPending || updateS.isPending;
  const badPeriod = start !== "" && end !== "" && end < start;

  function save() {
    if (!strategy) {
      createS.mutate({
        orgId,
        name: name.trim(),
        goalMd: goal,
        targetMetric: target,
        periodStart: start,
        periodEnd: end,
        bodyMd: body,
        ...(category === GtmStrategyCategory.UNSPECIFIED ? {} : { category }),
      });
      return;
    }
    // Only what changed, on the revision this form was opened on. A category
    // set back to "No category" is sent as UNSPECIFIED, which clears it.
    updateS.mutate({
      orgId,
      id: strategy.id,
      expectedRevision: strategy.revision,
      ...(name.trim() !== strategy.name ? { name: name.trim() } : {}),
      ...(goal !== strategy.goalMd ? { goalMd: goal } : {}),
      ...(target !== strategy.targetMetric ? { targetMetric: target } : {}),
      ...(start !== strategy.periodStart ? { periodStart: start } : {}),
      ...(end !== strategy.periodEnd ? { periodEnd: end } : {}),
      ...(category !== strategy.category ? { category } : {}),
      ...(body !== strategy.bodyMd ? { bodyMd: body } : {}),
    });
  }

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      sheetOnMobile
      title={strategy ? "Edit strategy" : "New strategy"}
      description={strategy?.name}
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" onClick={save} loading={busy} disabled={name.trim() === "" || badPeriod}>
            {strategy ? "Save" : "Create strategy"}
          </Button>
        </div>
      }
    >
      <div className="space-y-4 text-sm" data-testid="gtm-strategy-form">
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Name</span>
          <Input value={name} onChange={(e) => setName(e.target.value)} />
        </label>
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Goal</span>
          <Textarea value={goal} onChange={(e) => setGoal(e.target.value)} rows={3} />
        </label>
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Target</span>
            <Input value={target} onChange={(e) => setTarget(e.target.value)} placeholder="200 weekly active teams" />
          </label>
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Category</span>
            <select className={SELECT} value={category} onChange={(e) => setCategory(Number(e.target.value) as GtmStrategyCategory)} aria-label="Category">
              <option value={GtmStrategyCategory.UNSPECIFIED}>No category</option>
              {STRATEGY_CATEGORIES.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.label}
                </option>
              ))}
            </select>
          </label>
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Starts</span>
            <Input type="date" value={start} onChange={(e) => setStart(e.target.value)} />
          </label>
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Ends</span>
            <Input type="date" value={end} onChange={(e) => setEnd(e.target.value)} />
          </label>
        </div>
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">The strategy</span>
          <Textarea value={body} onChange={(e) => setBody(e.target.value)} rows={5} placeholder="What to do, why it fits now, the first step and how to measure it." />
        </label>
        {badPeriod && <p className="text-danger-ink">The end is before the start.</p>}
        {!strategy && <p className="text-xs text-ink-muted">It starts as a proposal. Activate it when you are ready to work on it.</p>}
      </div>
    </Modal>
  );
}
