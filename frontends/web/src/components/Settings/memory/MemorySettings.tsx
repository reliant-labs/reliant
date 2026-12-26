// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Memory: what Reliant knows about you (MEMORY_DESIGN.md §5.5).
 *
 *   - Your memory switch (on, don't learn, off) and, for your active org, its
 *     "Share learned project facts with the team" setting, which only its
 *     owners and admins change (the server says who: can_edit).
 *   - Facts, by namespace (the switcher, with counts), then by scope. Each
 *     shows where it came from (a link to the chat), its status, expiry and
 *     confidence, and the actions the server may allow: edit (a new version),
 *     retire, approve or reject a candidate, delete your own, and forget
 *     everything a chat taught.
 *   - The review queue: the weekly memory review's items on any day.
 *
 * The server decides every permission (MemoryService, through ScopeFor); this
 * page offers the actions and shows a refusal in its own words.
 */

import { useMemo, useState } from "react";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import Tabs from "@/components/forge-ui/tabs";
import Textarea from "@/components/forge-ui/textarea";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import {
  MemoryMode,
  MemoryReviewAction,
  MemoryScope,
  MemoryStatus,
  MemoryAuthorKind,
  ReviseMemoryAction,
  type Memory,
  type MemoryReviewItem,
} from "@/gen/reliant/v1/memory_pb";
import {
  useDeleteMemory,
  useForgetChatMemories,
  useGetMemorySettings,
  useGetOrgMemorySettings,
  useListMemories,
  useListMemoryNamespaces,
  useListReviewCandidates,
  useResolveReview,
  useRevise,
  useUpdateMemorySettings,
  useUpdateOrgMemorySettings,
} from "@/hooks/memories-service-hooks_gen";
import { useActiveOrg } from "@/hooks/useOrgs";
import { useAuthUserId } from "@/lib/auth/use-auth";
import { chatPath } from "@/lib/paths";
import { toast } from "@/lib/toast-manager";
import { describeError } from "@/services/controlPlane/environments";

import { SettingsPageHeader } from "../SettingsPageHeader";

const PANEL = "rounded-xl border border-border bg-card p-4";

/** Scopes in the order the page groups them. */
export const SCOPE_GROUPS: { scope: MemoryScope; label: string; hint: string }[] = [
  { scope: MemoryScope.USER, label: "About you", hint: "Only you, and only in chats no one else can see." },
  { scope: MemoryScope.PROJECT, label: "Projects", hint: "Whoever can read the project." },
  { scope: MemoryScope.REPO, label: "Repositories", hint: "Whoever can read a project of the repository." },
  { scope: MemoryScope.ORG, label: "Organization", hint: "Every member, once a person approves it." },
];

const STATUS_LABEL: Record<MemoryStatus, string> = {
  [MemoryStatus.UNSPECIFIED]: "Unknown",
  [MemoryStatus.CANDIDATE]: "Awaiting approval",
  [MemoryStatus.ACTIVE]: "Active",
  [MemoryStatus.SUPERSEDED]: "Replaced",
  [MemoryStatus.RETIRED]: "Retired",
  [MemoryStatus.REJECTED]: "Rejected",
};

const AUTHOR_LABEL: Record<MemoryAuthorKind, string> = {
  [MemoryAuthorKind.UNSPECIFIED]: "Added",
  [MemoryAuthorKind.USER]: "Added by a person",
  [MemoryAuthorKind.AGENT]: "Added by an agent",
  [MemoryAuthorKind.CONSOLIDATOR]: "Learned from your past chats",
  [MemoryAuthorKind.IMPORT]: "Imported from a file",
};

const REVIEW_ACTION_LABEL: Partial<Record<MemoryReviewAction, string>> = {
  [MemoryReviewAction.KEEP]: "Keep",
  [MemoryReviewAction.RETIRE]: "Retire",
  [MemoryReviewAction.KEEP_A]: "Keep the first",
  [MemoryReviewAction.KEEP_B]: "Keep the second",
  [MemoryReviewAction.KEEP_BOTH]: "Keep both",
  [MemoryReviewAction.MERGE]: "Merge",
  [MemoryReviewAction.APPROVE]: "Approve",
  [MemoryReviewAction.REJECT]: "Reject",
};

function formatDate(ts: Timestamp | undefined): string {
  if (!ts) return "";
  return timestampDate(ts).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
}

/** The caller's local date, YYYY-MM-DD: the review is asked for today. */
function localDate(now = new Date()): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
}

export function MemorySettings() {
  const [tab, setTab] = useState("facts");
  return (
    <div className="forge-ui space-y-6" data-testid="memory-settings">
      <SettingsPageHeader
        title="Memory"
        description="What Reliant knows about you, your projects and your organization: facts agents learned or you told them, and where each came from."
      />
      <SettingsCard />
      <Tabs
        ariaLabel="Memory"
        activeTab={tab}
        onChange={setTab}
        tabs={[
          { id: "facts", label: "Facts" },
          { id: "review", label: "Review queue" },
        ]}
      />
      {tab === "facts" ? <FactsView /> : <ReviewQueue />}
    </div>
  );
}

function SettingsCard() {
  const settings = useGetMemorySettings({});
  const update = useUpdateMemorySettings({
    onError: (err) => toast.error(describeError(err, "Could not change your memory setting. Try again.")),
  });
  const mode = settings.data?.settings?.mode ?? MemoryMode.ON;
  const on = mode !== MemoryMode.OFF;
  const learning = mode === MemoryMode.ON;
  const { active: org } = useActiveOrg();
  return (
    <section className={PANEL} aria-labelledby="memory-switches" data-testid="memory-switches">
      <h2 id="memory-switches" className="text-section text-foreground">
        Settings
      </h2>
      <div className="mt-3 space-y-3">
        <ToggleSwitch
          checked={on}
          disabled={settings.isLoading || update.isPending}
          onChange={(next) => update.mutate({ mode: next ? MemoryMode.ON : MemoryMode.OFF })}
          label="Memory"
          description="Agents read and remember facts for you. Off, nothing is read or written."
        />
        <ToggleSwitch
          checked={learning}
          disabled={!on || settings.isLoading || update.isPending}
          onChange={(next) => update.mutate({ mode: next ? MemoryMode.ON : MemoryMode.NO_LEARN })}
          label="Learn from chats"
          description="Off, agents still read what is remembered, and only what you add yourself is kept."
        />
        {org && <OrgShareSwitch key={org.id} orgId={org.id} orgName={org.name} />}
      </div>
    </section>
  );
}

function OrgShareSwitch({ orgId, orgName }: { orgId: string; orgName: string }) {
  // Waits for the org it names (orgScopedQueries.guard): the request names
  // the org, so one org's answer is never served as another's.
  const org = useGetOrgMemorySettings({ orgId }, { enabled: !!orgId });
  const update = useUpdateOrgMemorySettings({
    onSuccess: (res) =>
      toast.success(
        res.settings?.shareLearnedFacts ? `Learned project facts are shared in ${orgName}.` : `Learned project facts stay with their authors in ${orgName}.`,
      ),
    onError: (err) => toast.error(describeError(err, "Could not change the organization's memory setting. Try again.")),
  });
  if (org.isError) return null;
  const st = org.data?.settings;
  const canEdit = st?.canEdit === true;
  return (
    <div className="space-y-1">
      <ToggleSwitch
        checked={st?.shareLearnedFacts ?? true}
        disabled={!canEdit || org.isLoading || update.isPending}
        onChange={(next) => update.mutate({ orgId, shareLearnedFacts: next })}
        label="Share learned project facts with the team"
        description={`For ${orgName}. Off, a fact an agent learned in a project is its author's alone until a person promotes it.`}
      />
      {st && !canEdit && (
        <p className="text-meta text-muted-foreground" data-testid="memory-org-share-note">
          Only an owner or admin of {orgName} can change this.
        </p>
      )}
    </div>
  );
}

function FactsView() {
  const namespaces = useListMemoryNamespaces({});
  const [ns, setNs] = useState("general");
  const [offsets, setOffsets] = useState([0]);
  const list = useListMemories({ namespaces: [ns], limit: 200, offset: offsets[offsets.length - 1] });
  const groups = useMemo(() => {
    const facts = list.data?.memories ?? [];
    return SCOPE_GROUPS.map((g) => ({ ...g, facts: facts.filter((m) => m.scope === g.scope) })).filter((g) => g.facts.length > 0);
  }, [list.data]);
  const tabs = (namespaces.data?.namespaces ?? []).map((n) => ({ id: n.name, label: n.displayName || n.name, badge: n.count }));
  return (
    <div className="space-y-4">
      {tabs.length > 0 && <Tabs ariaLabel="Namespaces" variant="pills" activeTab={ns} onChange={(next) => { setNs(next); setOffsets([0]); }} tabs={tabs} />}
      {list.isLoading ? (
        <p className="text-ui text-muted-foreground" role="status">
          Loading…
        </p>
      ) : list.isError ? (
        <p className="text-ui text-muted-foreground" role="status">
          {describeError(list.error, "Could not load memory.")}
        </p>
      ) : groups.length === 0 ? (
        <p className="text-ui text-muted-foreground" role="status" data-testid="memory-empty">
          Nothing remembered here yet.
        </p>
      ) : (
        groups.map((g) => (
          <section key={g.scope} className={PANEL} aria-label={g.label} data-testid={`memory-scope-${g.scope}`}>
            <h2 className="text-section text-foreground">{g.label}</h2>
            <p className="text-meta text-muted-foreground">{g.hint}</p>
            <ul className="mt-3 divide-y divide-border-subtle">
              {g.facts.map((m) => (
                <FactRow key={m.id} fact={m} />
              ))}
            </ul>
          </section>
        ))
      )}
      {offsets.length > 1 && (
        <Button variant="ghost" disabled={list.isLoading} onClick={() => setOffsets((pages) => pages.slice(0, -1))}>
          Previous facts
        </Button>
      )}
      {!list.isError && !!list.data?.nextOffset && (
        <Button variant="ghost" disabled={list.isLoading} onClick={() => setOffsets((pages) => [...pages, list.data!.nextOffset])}>
          Next facts
        </Button>
      )}
    </div>
  );
}

function FactRow({ fact }: { fact: Memory }) {
  const me = useAuthUserId();
  const [editing, setEditing] = useState(false);
  const [subject, setSubject] = useState(fact.subject);
  const [body, setBody] = useState(fact.body);
  const onError = (what: string) => (err: unknown) => toast.error(describeError(err, `Could not ${what}. Try again.`));
  const revise = useRevise({ onError: onError("change this fact") });
  const del = useDeleteMemory({ onError: onError("delete this fact") });
  const forget = useForgetChatMemories({
    onSuccess: (res) => toast.success(`Forgot ${res.retiredIds.length} fact${res.retiredIds.length === 1 ? "" : "s"} from that chat.`),
    onError: onError("forget that chat"),
  });
  const busy = revise.isPending || del.isPending || forget.isPending;
  const act = (action: ReviseMemoryAction) => revise.mutate({ id: fact.id, action });
  const candidate = fact.status === MemoryStatus.CANDIDATE;
  const chats = [...new Set(fact.sources.map((s) => s.chatId).filter(Boolean))];

  return (
    <li className="py-3" data-testid={`memory-fact-${fact.id}`}>
      {editing ? (
        <form
          className="space-y-2"
          onSubmit={(e) => {
            e.preventDefault();
            revise.mutate(
              { id: fact.id, action: ReviseMemoryAction.SUPERSEDE, newSubject: subject, newBody: body },
              { onSuccess: () => setEditing(false) },
            );
          }}
        >
          <input
            aria-label="Subject"
            className="w-full rounded-md border border-border bg-background px-2 py-1 text-ui text-foreground"
            value={subject}
            maxLength={200}
            onChange={(e) => setSubject(e.target.value)}
          />
          <Textarea aria-label="Fact" value={body} maxLength={2000} onChange={(e) => setBody(e.target.value)} />
          <div className="flex gap-2">
            <Button type="submit" size="sm" variant="primary" disabled={busy}>
              Save
            </Button>
            <Button type="button" size="sm" variant="ghost" onClick={() => setEditing(false)}>
              Cancel
            </Button>
          </div>
        </form>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-ui font-medium text-foreground">{fact.subject}</span>
            <Badge label={STATUS_LABEL[fact.status]} variant={candidate ? "warning" : "neutral"} dot size="sm" />
            {fact.untrusted && <Badge label="From outside text" variant="warning" size="sm" />}
          </div>
          <p className="mt-1 whitespace-pre-wrap text-ui text-muted-foreground">{fact.body}</p>
        </>
      )}
      <dl className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-meta text-muted-foreground">
        <div>
          <dt className="sr-only">Author</dt>
          <dd>{fact.authorKind === MemoryAuthorKind.USER && fact.ownerUserId === me ? "Added by you" : AUTHOR_LABEL[fact.authorKind]}</dd>
        </div>
        <div>
          <dt className="inline">Confidence </dt>
          <dd className="inline tabular-nums">{Math.round(fact.confidence * 100)}%</dd>
        </div>
        <div>
          <dt className="inline">Expires </dt>
          <dd className="inline">{fact.expiresAt ? formatDate(fact.expiresAt) : "never"}</dd>
        </div>
        {chats.map((chatId) => (
          <div key={chatId} className="flex items-center gap-2">
            <dt className="sr-only">Learned in</dt>
            <dd>
              <Link href={chatPath(chatId)} className="underline underline-offset-2">
                Learned in a chat
              </Link>
            </dd>
            <dd>
              <button
                type="button"
                className="underline underline-offset-2 hover:text-foreground"
                disabled={busy}
                onClick={() => forget.mutate({ chatId })}
              >
                Forget everything from this chat
              </button>
            </dd>
          </div>
        ))}
      </dl>
      {!editing && (
        <div className="mt-2 flex flex-wrap gap-2">
          {candidate && (
            <>
              <Button size="xs" variant="outline" disabled={busy} onClick={() => act(ReviseMemoryAction.APPROVE)}>
                Approve
              </Button>
              <Button size="xs" variant="ghost" disabled={busy} onClick={() => act(ReviseMemoryAction.REJECT)}>
                Reject
              </Button>
            </>
          )}
          <Button size="xs" variant="ghost" disabled={busy} onClick={() => setEditing(true)}>
            Edit
          </Button>
          <Button size="xs" variant="ghost" disabled={busy} onClick={() => act(ReviseMemoryAction.RETIRE)}>
            Retire
          </Button>
          {fact.ownerUserId === me && (
            <Button
              size="xs"
              variant="ghost"
              disabled={busy}
              onClick={() => {
                if (window.confirm("Delete this fact and every earlier version of it for good?")) del.mutate({ id: fact.id });
              }}
            >
              Delete
            </Button>
          )}
        </div>
      )}
    </li>
  );
}

function ReviewQueue() {
  const review = useListReviewCandidates({ localDate: localDate(), force: true, maxItems: 25 });
  const items = review.data?.items ?? [];
  if (review.isLoading) {
    return (
      <p className="text-ui text-muted-foreground" role="status">
        Loading…
      </p>
    );
  }
  if (items.length === 0) {
    return (
      <p className="text-ui text-muted-foreground" role="status" data-testid="memory-review-empty">
        Nothing to review.
      </p>
    );
  }
  return (
    <ul className={`${PANEL} divide-y divide-border-subtle`} aria-label="Review queue">
      {items.map((it) => (
        <ReviewRow key={it.key} item={it} />
      ))}
    </ul>
  );
}

function ReviewRow({ item }: { item: MemoryReviewItem }) {
  const resolve = useResolveReview({
    onError: (err) => toast.error(describeError(err, "Could not apply that decision. Try again.")),
  });
  return (
    <li className="py-3" data-testid={`memory-review-${item.key}`}>
      {item.facts.map((f) => (
        <div key={f.id}>
          <span className="text-ui font-medium text-foreground">{f.subject}</span>
          <p className="text-ui text-muted-foreground">{f.body}</p>
        </div>
      ))}
      {item.detail && <p className="mt-1 text-meta text-muted-foreground">{item.detail}</p>}
      <div className="mt-2 flex flex-wrap gap-2">
        {item.actions
          .filter((a) => REVIEW_ACTION_LABEL[a])
          .map((a) => (
            <Button key={a} size="xs" variant="ghost" disabled={resolve.isPending} onClick={() => resolve.mutate({ itemKey: item.key, action: a })}>
              {REVIEW_ACTION_LABEL[a]}
            </Button>
          ))}
      </div>
    </li>
  );
}
