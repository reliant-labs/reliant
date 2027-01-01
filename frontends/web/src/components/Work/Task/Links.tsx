// Copyright (c) 2026 Reliant Labs

/**
 * A task's or goal's links, as its attributes: pull requests by repository,
 * chats, runs and the rest. A private one says only what kind it is. A pull
 * request shows a status only when the server knows it. A URL someone wrote is
 * followed only when it is http(s) (externalHref).
 */

import {
  CircleAlert,
  CircleDot,
  Globe,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  GitPullRequestDraft,
  Lock,
  MessageSquare,
  Play,
  SquareCheckBig,
  Tag,
  X,
  type LucideIcon,
} from "lucide-react";
import { useId, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import { externalHref } from "@/components/Gtm/shared/ui";
import { WorkLinkKind, WorkLinkStatus, type WorkLink } from "@/gen/reliant/v1/work_pb";
import { chatPath, runPath, taskPath } from "@/lib/paths";
import { isHttpUrl } from "@/lib/url";
import { cn } from "@/lib/utils";

import { useReturnFocus } from "../shared/focus";
import { ago, dateOf, parsePullRequestRef } from "../shared/model";
import type { Who } from "../shared/people";
import { FOCUS_RING, WriteError } from "../shared/ui";
import { useWorkWrite } from "../shared/writes";
import { useWorkOrgId } from "../shared/WorkShell";

const KINDS: Record<WorkLinkKind, { one: string; many: string; icon: LucideIcon }> = {
  [WorkLinkKind.UNSPECIFIED]: { one: "link", many: "Links", icon: Globe },
  [WorkLinkKind.CHAT]: { one: "chat", many: "Chats", icon: MessageSquare },
  [WorkLinkKind.RUN]: { one: "run", many: "Runs", icon: Play },
  [WorkLinkKind.PULL_REQUEST]: { one: "pull request", many: "Pull requests", icon: GitPullRequest },
  [WorkLinkKind.RELEASE]: { one: "release", many: "Releases", icon: Tag },
  [WorkLinkKind.ERROR_ISSUE]: { one: "error", many: "Errors", icon: CircleAlert },
  [WorkLinkKind.GITHUB_ISSUE]: { one: "GitHub issue", many: "GitHub issues", icon: CircleDot },
  [WorkLinkKind.LINEAR_ISSUE]: { one: "Linear issue", many: "Linear issues", icon: CircleDot },
  [WorkLinkKind.TASK]: { one: "task", many: "Tasks", icon: SquareCheckBig },
  [WorkLinkKind.URL]: { one: "link", many: "Links", icon: Globe },
};

const PR_STATUS: Partial<Record<WorkLinkStatus, { word: string; icon: LucideIcon; tone: string }>> = {
  [WorkLinkStatus.OPEN]: { word: "open", icon: GitPullRequest, tone: "text-info" },
  [WorkLinkStatus.DRAFT]: { word: "draft", icon: GitPullRequestDraft, tone: "text-muted-foreground" },
  [WorkLinkStatus.CLOSED]: { word: "closed", icon: GitPullRequestClosed, tone: "text-muted-foreground" },
  [WorkLinkStatus.MERGED]: { word: "merged", icon: GitMerge, tone: "text-success" },
};

const ORDER = [
  WorkLinkKind.PULL_REQUEST,
  WorkLinkKind.CHAT,
  WorkLinkKind.RUN,
  WorkLinkKind.RELEASE,
  WorkLinkKind.ERROR_ISSUE,
  WorkLinkKind.GITHUB_ISSUE,
  WorkLinkKind.LINEAR_ISSUE,
  WorkLinkKind.TASK,
  WorkLinkKind.URL,
  WorkLinkKind.UNSPECIFIED,
];

export interface LinkGroup {
  heading: string;
  links: WorkLink[];
}

/** The links under one heading each, pull requests first. */
export function linkGroups(links: readonly WorkLink[]): LinkGroup[] {
  const groups = new Map<string, WorkLink[]>();
  for (const kind of ORDER) {
    const of = links.filter((link) => (KINDS[link.kind] ? link.kind : WorkLinkKind.UNSPECIFIED) === kind);
    if (of.length) groups.set(KINDS[kind].many, [...(groups.get(KINDS[kind].many) ?? []), ...of]);
  }
  return [...groups].map(([heading, grouped]) => ({ heading, links: grouped }));
}

/** Where a link opens: an app page, a checked external URL, or nowhere. */
function hrefOf(link: WorkLink): { href: string; external: boolean } | null {
  if (link.private) return null;
  if (link.kind === WorkLinkKind.CHAT && link.ref) return { href: chatPath(link.ref), external: false };
  if (link.kind === WorkLinkKind.RUN && link.ref) return { href: runPath(link.ref), external: false };
  if (link.kind === WorkLinkKind.TASK && link.ref) return { href: taskPath(link.ref), external: false };
  const external = externalHref(link.url) ?? externalHref(link.ref);
  return external ? { href: external, external: true } : null;
}

function LinkRow({ link, who }: { link: WorkLink; who: Who }) {
  const { run, error, clearError, busy } = useWorkWrite();
  const orgId = useWorkOrgId();
  const kind = KINDS[link.kind] ?? KINDS[WorkLinkKind.UNSPECIFIED];
  const pr = link.kind === WorkLinkKind.PULL_REQUEST && !link.private ? parsePullRequestRef(link.ref) : null;
  const status = link.private ? undefined : PR_STATUS[link.status];
  const Icon = link.private ? Lock : (status?.icon ?? kind.icon);
  // A chat, run or task link's ref is an id: with no title it is named by its
  // kind, who linked it and when. A private one carries none of that.
  const byId = link.kind === WorkLinkKind.CHAT || link.kind === WorkLinkKind.RUN || link.kind === WorkLinkKind.TASK;
  const untitled = byId && !link.private && !link.title;
  const linker = who.authorName(link.createdBy);
  const unnamed = `${kind.one.charAt(0).toUpperCase()}${kind.one.slice(1)} linked by ${linker === "You" ? "you" : linker}`;
  const name = link.private ? `Private ${kind.one}` : link.title || (byId ? unnamed : link.ref || link.url);
  const target = hrefOf(link);
  const detail = [pr ? `#${pr.number}` : "", status?.word ?? "", untitled ? ago(dateOf(link.createdAt)) : ""].filter(Boolean).join(" · ");

  return (
    <li className="group flex items-start gap-2">
      <Icon className={cn("mt-0.5 size-3.5 shrink-0", status?.tone ?? "text-muted-foreground")} aria-hidden="true" />
      <div className="min-w-0 flex-1">
        {target ? (
          <Link
            href={target.href}
            {...(target.external ? { target: "_blank", rel: "noopener noreferrer" } : {})}
            className={cn("break-words text-ui text-foreground hover:underline", FOCUS_RING)}
          >
            {name}
          </Link>
        ) : (
          <span className={cn("break-words text-ui", link.private ? "text-muted-foreground" : "text-foreground")}>{name}</span>
        )}
        {detail && <p className="text-meta text-muted-foreground">{detail}</p>}
        <WriteError message={error} onDismiss={clearError} />
      </div>
      <button
        type="button"
        onClick={() => void run((m) => m.removeWorkLink({ orgId, linkId: link.id }))}
        disabled={busy}
        aria-label={`Remove link: ${name}`}
        className={cn("shrink-0 p-0.5 text-muted-foreground opacity-0 hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100 touch:opacity-100", FOCUS_RING)}
      >
        <X className="size-3.5" aria-hidden="true" />
      </button>
    </li>
  );
}

/** The rows of one heading; pull requests sit under their repository's name. */
export function LinkList({ links, who }: { links: WorkLink[]; who: Who }) {
  const repos = new Map<string, WorkLink[]>();
  for (const link of links) {
    const repo = link.kind === WorkLinkKind.PULL_REQUEST && !link.private ? (parsePullRequestRef(link.ref)?.repo ?? "") : "";
    repos.set(repo, [...(repos.get(repo) ?? []), link]);
  }
  return (
    <div className="space-y-2">
      {[...repos].map(([repo, rows]) => (
        <div key={repo}>
          {repo && <p className="mb-1 text-meta text-muted-foreground">{repo}</p>}
          <ul className="space-y-1.5">
            {rows.map((link) => (
              <LinkRow key={link.id} link={link} who={who} />
            ))}
          </ul>
        </div>
      ))}
    </div>
  );
}

/** What a pasted target is: a pull request, or a web page. Null: neither. */
export function parseLinkTarget(input: string): { kind: WorkLinkKind; ref: string; url: string } | null {
  const value = input.trim();
  const short = /^([\w.-]+)\/([\w.-]+)#(\d+)$/.exec(value);
  if (short) {
    const [, owner, name, number] = short;
    return { kind: WorkLinkKind.PULL_REQUEST, ref: `${owner}/${name}#${number}`, url: `https://github.com/${owner}/${name}/pull/${number}` };
  }
  if (!isHttpUrl(value)) return null;
  const pull = /^https:\/\/github\.com\/([\w.-]+)\/([\w.-]+)\/pull\/(\d+)(?:[/?#].*)?$/i.exec(value);
  if (pull) return { kind: WorkLinkKind.PULL_REQUEST, ref: `${pull[1]}/${pull[2]}#${pull[3]}`, url: value };
  return { kind: WorkLinkKind.URL, ref: value, url: value };
}

export function AddLinkDialog({ orgId, target, onClose }: { orgId: string; target: { taskId: string } | { goalId: string }; onClose: () => void }) {
  const [value, setValue] = useState("");
  const [title, setTitle] = useState("");
  const { run, error, clearError, busy } = useWorkWrite();
  useReturnFocus();
  const targetId = useId();
  const titleId = useId();
  const parsed = parseLinkTarget(value);
  const add = async () => {
    if (!parsed || busy) return;
    const result = await run((m) => m.addWorkLink({ orgId, ...target, ...parsed, title: title.trim() }));
    if (result.ok) onClose();
  };
  return (
    <Modal
      open
      onClose={onClose}
      size="sm"
      className="forge-ui"
      title="Add a link"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button onClick={() => void add()} loading={busy} disabled={!parsed}>
            Add link
          </Button>
        </>
      }
    >
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          void add();
        }}
      >
        <div>
          <label htmlFor={targetId} className="mb-1 block text-ui text-foreground">
            Pull request or web address
          </label>
          <Input id={targetId} autoFocus value={value} onChange={(e) => setValue(e.target.value)} placeholder="owner/name#123 or https://…" />
          {value.trim() && !parsed && <p className="mt-1 text-meta text-destructive-ink">Enter owner/name#123, or an address starting with http:// or https://.</p>}
        </div>
        <div>
          <label htmlFor={titleId} className="mb-1 block text-ui text-foreground">
            Title (optional)
          </label>
          <Input id={titleId} value={title} onChange={(e) => setTitle(e.target.value)} />
        </div>
        <button type="submit" className="sr-only" tabIndex={-1} aria-hidden="true">
          Add link
        </button>
        <WriteError message={error} onDismiss={clearError} />
      </form>
    </Modal>
  );
}
