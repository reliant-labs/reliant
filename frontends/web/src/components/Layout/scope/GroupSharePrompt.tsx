// Copyright (c) 2026 Reliant Labs

/**
 * THE GROUP'S SHARE PROMPT (owner, 2026-12-22; org-sharing mockup c): the
 * group editor's second step when a group everyone in the org sees has
 * projects that are private to the person editing it. Without it the group
 * looks empty to every teammate, and nothing says why.
 *
 *   Share these projects too   the editor's own private members, each ticked;
 *                              an unticked one stays private
 *   Projects only others can   a note, never a tick and never a name: only a
 *   share                      project's owner shares it, and the editor may
 *                              not even read it
 *   Share projects added later the group's share_added_projects (an explicit
 *                              group's only: a tag rule must never expose a
 *                              project because someone tagged it)
 *
 * One button says how many projects it shares; the group editor sends them
 * in the same request as the group's change, which the server applies in one
 * transaction (ProjectGroupService share_project_ids), so they land together
 * or not at all.
 */

import { ArrowRight } from "lucide-react";

import { ProjectMark } from "../ProjectMark";

export function projectCount(n: number): string {
  return `${n} ${n === 1 ? "project" : "projects"}`;
}

/** The confirming button's words: how many projects it shares. */
export function shareConfirmLabel({ ticked, becomesShared }: { ticked: number; becomesShared: boolean }): string {
  if (ticked === 0) return becomesShared ? "Share group only" : "Save without sharing";
  return becomesShared ? `Share group and ${projectCount(ticked)}` : `Share ${projectCount(ticked)}`;
}

/** Why the prompt is shown: the group is (or will be) seen by everyone, its projects are not. */
export function sharePromptReason({ count, orgName, becomesShared, added = false }: { count: number; orgName: string; becomesShared: boolean; added?: boolean }): string {
  const these = count === 1 ? "it" : "them";
  const is = count === 1 ? "is" : "are";
  // Nothing of theirs to share: the group alone is.
  if (count === 0) return `Everyone in ${orgName} will see this group.`;
  if (added && !becomesShared) {
    return `Everyone in ${orgName} sees this group, but the ${projectCount(count)} you’re adding ${is} private to you, so they won’t see ${these} unless you share ${these}.`;
  }
  return becomesShared
    ? `Everyone in ${orgName} will see this group, but ${projectCount(count)} in it ${is} private to you, so they won't see ${these} unless you share ${these}.`
    : `Everyone in ${orgName} already sees this group, but ${projectCount(count)} in it ${is} private to you, so they don't see ${these}.`;
}

export interface GroupSharePromptProps {
  orgName: string;
  becomesShared: boolean;
  /** The candidates are the projects this edit adds (to a group already shared). */
  added?: boolean;
  candidates: readonly { id: string; name: string }[];
  ticked: readonly string[];
  onToggle: (id: string) => void;
  /** Projects in the group the editor cannot read: someone else's, private. */
  othersPrivate: boolean;
  /** Null: not offered (a tag-rule group). */
  shareAdded: boolean | null;
  onShareAdded: (on: boolean) => void;
}

export function GroupSharePrompt({ orgName, becomesShared, added = false, candidates, ticked, onToggle, othersPrivate, shareAdded, onShareAdded }: GroupSharePromptProps) {
  return (
    <div className="space-y-5" data-testid="group-share-prompt">
      <p className="text-ui text-muted-foreground" data-testid="group-share-reason">
        {sharePromptReason({ count: candidates.length, orgName, becomesShared, added })}
      </p>

      {candidates.length > 0 ? (
        <section className="space-y-2" aria-labelledby="group-share-list">
          <h3 id="group-share-list" className="text-ui font-medium text-foreground">
            Share these projects too
          </h3>
          <ul className="overflow-hidden rounded-lg border border-border" data-testid="group-share-candidates">
            {candidates.map((project) => (
              <li key={project.id} className="[&+&]:border-t [&+&]:border-border-subtle">
                <label className="flex h-10 cursor-pointer items-center gap-2.5 px-3 hover:bg-foreground/5">
                  <input
                    type="checkbox"
                    className="size-4 accent-primary"
                    checked={ticked.includes(project.id)}
                    onChange={() => onToggle(project.id)}
                    data-testid={`group-share-candidate-${project.id}`}
                  />
                  <ProjectMark name={project.name} id={project.id} className="size-5 text-meta" />
                  <span className="min-w-0 flex-1 truncate text-ui text-foreground">{project.name}</span>
                  <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2 text-meta text-muted-foreground">
                    {ticked.includes(project.id) ? (
                      <>
                        Private
                        <ArrowRight className="size-3" aria-label="to" />
                        org
                      </>
                    ) : (
                      "Stays private"
                    )}
                  </span>
                </label>
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      {othersPrivate ? (
        <p className="text-meta text-muted-foreground" data-testid="group-share-others-private">
          The group also lists projects other people keep private. Only their owners can share them.
        </p>
      ) : null}

      {shareAdded !== null ? (
        <label className="flex cursor-pointer items-start gap-3" data-testid="group-share-added">
          <input type="checkbox" className="mt-1 size-4 accent-primary" checked={shareAdded} onChange={(e) => onShareAdded(e.target.checked)} />
          <span className="flex min-w-0 flex-col">
            <span className="text-ui text-foreground">Share projects added to this group later</span>
            <span className="text-meta text-muted-foreground">Only projects you own. You can make any of them private again.</span>
          </span>
        </label>
      ) : null}

      <p className="text-meta text-muted-foreground" data-testid="group-share-disclosure">
        Members see each project read-only: its name, git remote, repositories, apps and team memory. Your chats stay private until you share each one.
      </p>
    </div>
  );
}
