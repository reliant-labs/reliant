// Copyright (c) 2026 Reliant Labs

/**
 * THE GROUP EDITOR (project groups, owner 2026-11-29; mockups-nav
 * group-editor.png, group-editor-explicit.png): New group and Edit group, one
 * dialog, opened through groupEditorStore.
 *
 *   Name
 *   Members     Pick projects (checked, in the order picked), or a Tag rule:
 *               the projects carrying any of its tags, with the projects it
 *               matches now, kept up to date as tags change
 *   Who sees it Just me, or everyone in the org. Sharing with the org is an
 *               owner's or admin's (the radio says so to anyone else); the
 *               server decides who may edit an org group (ProjectGroup.can_edit)
 *
 * Validation is lib/projectGroups.ts validateGroupDraft, shown once the person
 * tries to save. A new group opens in the shell when it is created.
 *
 * A group everyone in the org sees, whose projects are private to the person
 * editing it, looks empty to everyone else. So saving such a group (new, made
 * org, or already org: the owner's own case) goes through a second step,
 * GroupSharePrompt: those projects listed and ticked, one button that shares
 * the group's change and the ticked projects in one request.
 */

import { useEffect, useId, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Check, Lock, Search, Tag as TagIcon, Users, X } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import { useCreateProjectGroup, useDeleteProjectGroup, useUpdateProjectGroup } from "@/hooks/project-group-service-hooks_gen";
import { useIsOrgAdmin, useProjectTagCounts } from "@/hooks/project-group-queries";
import { projectServiceKeys } from "@/hooks/project-service-hooks_gen";
import { sharingServiceKeys } from "@/hooks/sharing-service-hooks_gen";
import { useActiveOrg } from "@/hooks/useOrgs";
import { useOrgScope } from "@/lib/orgScope";
import {
  createGroupRequest,
  draftOfGroup,
  emptyGroupDraft,
  hasErrors,
  privateOwnMembers,
  projectsTagged,
  scopeGroupFromProto,
  updateGroupRequest,
  validateGroupDraft,
  type GroupDraft,
  type GroupMembership,
  type ScopeGroup,
} from "@/lib/projectGroups";
import { latestPathname } from "@/lib/chatRoute";
import { normalizeTag } from "@/lib/urlState/shellScope";
import { toast } from "@/lib/toast-manager";
import { cn } from "@/lib/utils";
import type { ProjectCatalogRow } from "@/services/projects/catalog";

import { canShareProject } from "../../Sharing/shareTargets";

import { useSelectorCatalog } from "../../Projects/ProjectSelector";
import { ProjectMark } from "../ProjectMark";
import { closeGroupEditor, listenForGroupEditorRequests, useGroupEditorStore } from "./groupEditorStore";
import { GroupShareDialog } from "./GroupShareDialog";
import { GroupSharePrompt, projectCount, shareConfirmLabel } from "./GroupSharePrompt";
import { GroupMark, TagText } from "./ScopeMarks";
import { useScopeActions, useScopeGroups, useScopeNow } from "./scopeActions";

/** Mounted once, with the nav: the editor for the target the store names, and the answer to other surfaces' requests. */
export function GroupEditor() {
  const target = useGroupEditorStore((state) => state.target);
  useEffect(() => listenForGroupEditorRequests(), []);
  if (!target) return null;
  if (target.mode === "share") return <ShareGroup key={target.group.id} group={target.group} candidates={target.candidates} />;
  // A new key per target: the form starts from it.
  return (
    <GroupEditorDialog
      key={target.mode === "edit" ? target.group.id : "new"}
      group={target.mode === "edit" ? target.group : null}
      onCreated={target.mode === "new" ? target.onCreated : undefined}
      onClose={closeGroupEditor}
    />
  );
}

function ShareGroup({ group, candidates }: { group: ScopeGroup; candidates: readonly { id: string; name: string }[] }) {
  const { active } = useActiveOrg();
  return <GroupShareDialog group={group} orgName={active?.name ?? "your organization"} candidates={candidates} onClose={closeGroupEditor} />;
}

function errorText(error: unknown): string {
  return error instanceof Error && error.message ? error.message.replace(/^\[[a-z_]+\]\s*/, "") : "Something went wrong. Try again.";
}

const SEGMENT = "inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-ui transition-colors";

export function GroupEditorDialog({
  group,
  onClose,
  onCreated,
}: {
  group: ScopeGroup | null;
  onClose: () => void;
  /** A new group's id, for the surface that asked for it (it selects it); without one the shell opens the group. */
  onCreated?: (groupId: string) => void;
}) {
  const ids = { name: useId(), members: useId(), visibility: useId() };
  const { catalog } = useSelectorCatalog(undefined);
  const { groups } = useScopeGroups();
  const tagCounts = useProjectTagCounts();
  const isAdmin = useIsOrgAdmin();
  const { active } = useActiveOrg();
  const { orgId } = useOrgScope();
  const now = useScopeNow();
  const actions = useScopeActions(latestPathname());
  const [draft, setDraft] = useState<GroupDraft>(() => (group ? draftOfGroup(group) : emptyGroupDraft()));
  const [tried, setTried] = useState(false);
  const [memberQuery, setMemberQuery] = useState("");
  const [tagInput, setTagInput] = useState("");
  const [tagInputError, setTagInputError] = useState<string | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  // The share step (GroupSharePrompt): the projects it lists (fixed when it opens), those ticked, and why it opened.
  const [step, setStep] = useState<"form" | "share">("form");
  const [prompt, setPrompt] = useState<{ candidates: { id: string; name: string }[]; added: boolean }>({ candidates: [], added: false });
  const [shareIds, setShareIds] = useState<string[]>([]);
  const [shareAddedTouched, setShareAddedTouched] = useState(false);
  const queryClient = useQueryClient();
  const create = useCreateProjectGroup({ meta: { silenceErrorToast: true } });
  const update = useUpdateProjectGroup({ meta: { silenceErrorToast: true } });
  const remove = useDeleteProjectGroup({ meta: { silenceErrorToast: true } });
  const busy = create.isPending || update.isPending || remove.isPending;
  const failure = create.error ?? update.error ?? remove.error;

  const rows = useMemo(
    () => (catalog?.rows ?? []).filter((row): row is ProjectCatalogRow => row.kind === "project").sort((a, b) => a.name.localeCompare(b.name)),
    [catalog],
  );
  const orgName = active?.name ?? "your org";
  const otherGroups = useMemo(() => groups.filter((candidate) => candidate.id !== group?.id), [groups, group?.id]);
  const errors = validateGroupDraft(draft, { isAdmin, otherNames: otherGroups.map((g) => g.name), wasOrg: group?.visibility === "org" });
  const shown = tried ? errors : {};

  const set = (patch: Partial<GroupDraft>) => setDraft((prev) => ({ ...prev, ...patch }));
  const toggleMember = (id: string) =>
    set({ memberIds: draft.memberIds.includes(id) ? draft.memberIds.filter((x) => x !== id) : [...draft.memberIds, id] });

  const addTag = (raw: string) => {
    if (!raw.trim()) return;
    const tag = normalizeTag(raw);
    if (!tag) {
      setTagInputError("A tag is key:value, like team:mobile.");
      return;
    }
    setTagInputError(null);
    setTagInput("");
    if (!draft.tagRule.includes(tag)) set({ tagRule: [...draft.tagRule, tag] });
  };

  const matches = useMemo(
    () => projectsTagged(rows.map((row) => ({ id: row.project.id, name: row.name, tags: row.project.tags })), draft.tagRule),
    [rows, draft.tagRule],
  );
  // The person's own private members, which the org would not see (only an org group has any).
  const shareCandidates = useMemo(
    () =>
      privateOwnMembers(
        draft,
        rows.map((row) => ({
          id: row.project.id,
          name: row.name,
          tags: row.project.tags,
          shareable: !row.shared && canShareProject(row.project),
          shared: row.project.visibility === "org",
        })),
      ),
    [draft, rows],
  );
  // Projects the group lists that only their owners can share (never named: the editor may not read them).
  const othersPrivate = draft.visibility === "org" && !!group?.hasUnreadableMembers;
  const becomesShared = group?.visibility !== "org";
  // Of those, the ones this edit adds to a group already shared with the org (the rest were there before).
  const addedCandidates = useMemo(
    () => (group?.visibility === "org" ? shareCandidates.filter((p) => !group.memberIds.includes(p.id)) : shareCandidates),
    [group, shareCandidates],
  );
  const listedMembers = useMemo(() => {
    const q = memberQuery.trim().toLowerCase();
    const filtered = q ? rows.filter((row) => row.name.toLowerCase().includes(q)) : rows;
    // The picked first, in the order picked; then the rest by name.
    const picked = draft.memberIds.flatMap((id) => filtered.find((row) => row.project.id === id) ?? []);
    return [...picked, ...filtered.filter((row) => !draft.memberIds.includes(row.project.id))];
    // Re-sorting on every check would move the row under the pointer: the order is fixed while the list is open.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rows, memberQuery]);

  useEffect(() => setConfirmDelete(false), [draft]);

  /**
   * Opens the share step on `candidates`, all ticked. "Share projects added
   * later" starts ticked (mockup c) when the group becomes shared or the
   * person asked to share its private members, unless they set it
   * themselves; otherwise it shows what is stored.
   */
  const openSharePrompt = (candidates: { id: string; name: string }[], { added = false, pretickLater = false } = {}) => {
    setPrompt({ candidates: candidates.map(({ id, name }) => ({ id, name })), added });
    setShareIds(candidates.map((p) => p.id));
    if (pretickLater && !shareAddedTouched && draft.membership === "explicit") set({ shareAddedProjects: true });
    setStep("share");
  };

  /** The projects the request shared changed what others read: the lists re-read them, and the person is told. */
  const announceShared = (shared: readonly string[], name: string) => {
    if (shared.length === 0) return;
    void queryClient.invalidateQueries({ queryKey: projectServiceKeys.all });
    void queryClient.invalidateQueries({ queryKey: sharingServiceKeys.all });
    toast.success(`Shared ${name} and ${projectCount(shared.length)} with ${orgName}`);
  };

  const save = () => {
    setTried(true);
    if (hasErrors(errors) || busy) return;
    // Ask first (mockup c) only when the save would leave the editor's own projects private in a
    // group everyone sees for the first time: a group becoming (or created) shared, or projects this
    // edit adds to one. An unrelated edit (a rename) saves directly; the inline box shares the rest.
    if (step === "form" && draft.visibility === "org") {
      if (becomesShared && shareCandidates.length > 0) {
        openSharePrompt(shareCandidates, { pretickLater: true });
        return;
      }
      if (!becomesShared && addedCandidates.length > 0) {
        openSharePrompt(addedCandidates, { added: true });
        return;
      }
    }
    const listed = step === "share" ? prompt.candidates.map((p) => p.id) : [];
    const ids = shareIds.filter((id) => listed.includes(id));
    // Every project listed and left unticked stays private, even while the group shares what is added.
    const keepPrivate = listed.filter((id) => !ids.includes(id));
    if (group) {
      update.mutate(updateGroupRequest(group, draft, ids, keepPrivate), {
        onSuccess: (res) => {
          announceShared(res.sharedProjectIds, draft.name.trim());
          onClose();
        },
      });
      return;
    }
    create.mutate(createGroupRequest(draft, orgId, ids), {
      onSuccess: (res) => {
        announceShared(res.sharedProjectIds, draft.name.trim());
        onClose();
        if (!res.group) return;
        const id = scopeGroupFromProto(res.group).id;
        // The surface that asked selects it; else the new group opens in the shell.
        if (onCreated) onCreated(id);
        else actions.goLens({ kind: "group", groupId: id });
      },
    });
  };

  const del = () => {
    if (!group) return;
    if (!confirmDelete) {
      setConfirmDelete(true);
      return;
    }
    remove.mutate(
      { groupId: group.id },
      {
        onSuccess: () => {
          onClose();
          if (now.lens?.kind === "group" && now.lens.groupId === group.id) actions.goAll();
        },
      },
    );
  };

  const membership = (value: GroupMembership, label: string, icon: React.ReactNode) => (
    <button
      type="button"
      role="radio"
      aria-checked={draft.membership === value}
      data-testid={`group-editor-kind-${value}`}
      onClick={() => set({ membership: value })}
      className={cn(SEGMENT, draft.membership === value ? "bg-background font-medium text-foreground shadow-sm" : "text-muted-foreground hover:text-foreground")}
    >
      {icon}
      {label}
    </button>
  );

  const visibilityOption = (value: GroupDraft["visibility"], title: string, description: string, icon: React.ReactNode, disabled: boolean) => (
    <label
      className={cn(
        "flex cursor-pointer items-start gap-3 px-3 py-2.5 [&+&]:border-t [&+&]:border-border-subtle",
        disabled && "cursor-not-allowed opacity-60",
      )}
      data-testid={`group-editor-visibility-${value}`}
    >
      <input
        type="radio"
        name={ids.visibility}
        className="mt-1 size-4 accent-primary"
        checked={draft.visibility === value}
        disabled={disabled}
        onChange={() => set({ visibility: value })}
      />
      <span className="flex min-w-0 flex-col">
        <span className="flex items-center gap-1.5 text-ui font-medium text-foreground">
          {icon}
          {title}
        </span>
        <span className="text-meta text-muted-foreground">{description}</span>
      </span>
    </label>
  );

  const orgLocked = !isAdmin && group?.visibility !== "org";

  if (step === "share") {
    return (
      <Modal
        open
        onClose={onClose}
        size="md"
        title={`Share “${draft.name.trim()}” with ${orgName}`}
        footer={
          <div className="flex w-full items-center justify-end gap-2">
            <Button variant="outline" onClick={() => setStep("form")} disabled={busy} data-testid="group-share-back">
              Back
            </Button>
            <Button variant="primary" loading={create.isPending || update.isPending} onClick={save} data-testid="group-share-confirm">
              {shareConfirmLabel({ ticked: shareIds.length, becomesShared })}
            </Button>
          </div>
        }
      >
        <GroupSharePrompt
          orgName={orgName}
          becomesShared={becomesShared}
          added={prompt.added}
          candidates={prompt.candidates}
          ticked={shareIds}
          onToggle={(id) => setShareIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))}
          othersPrivate={othersPrivate}
          shareAdded={draft.membership === "explicit" ? !!draft.shareAddedProjects : null}
          onShareAdded={(on) => {
            setShareAddedTouched(true);
            set({ shareAddedProjects: on });
          }}
        />
        {failure ? (
          <p role="alert" className="mt-4 rounded-md border border-destructive/40 bg-background px-3 py-2 text-ui text-destructive-ink" data-testid="group-editor-error">
            {errorText(failure)}
          </p>
        ) : null}
      </Modal>
    );
  }

  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      title={
        <span className="flex items-center gap-2.5">
          <GroupMark className="size-6" />
          {group ? "Edit group" : "New group"}
        </span>
      }
      footer={
        <div className="flex w-full items-center gap-2">
          {group?.canEdit ? (
            <Button variant="ghost" className="mr-auto text-destructive-ink" onClick={del} disabled={busy} data-testid="group-editor-delete">
              {confirmDelete ? `Delete ${group.name}?` : "Delete group"}
            </Button>
          ) : (
            <span className="mr-auto" />
          )}
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={create.isPending || update.isPending} onClick={save} data-testid="group-editor-save">
            {group ? "Save changes" : "Create group"}
          </Button>
        </div>
      }
    >
      <form
        className="space-y-5"
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
        data-testid="group-editor"
      >
        <div className="space-y-1.5">
          <label htmlFor={ids.name} className="block text-ui font-medium text-foreground">
            Name
          </label>
          <Input
            id={ids.name}
            value={draft.name}
            autoFocus
            maxLength={120}
            invalid={!!shown.name}
            placeholder="Platform"
            onChange={(e) => set({ name: e.target.value })}
            data-testid="group-editor-name"
          />
          {shown.name ? <p className="text-meta text-destructive-ink">{shown.name}</p> : null}
        </div>

        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span id={ids.members} className="text-ui font-medium text-foreground">
              Members
            </span>
            <div role="radiogroup" aria-labelledby={ids.members} className="flex items-center gap-0.5 rounded-lg border border-border bg-foreground/[0.04] p-0.5">
              {membership("explicit", "Pick projects", <Check className="size-3.5" aria-hidden="true" />)}
              {membership("tag_rule", "Tag rule", <TagIcon className="size-3.5" aria-hidden="true" />)}
            </div>
          </div>

          {draft.membership === "explicit" ? (
            <>
              <div className="flex h-9 items-center gap-2 rounded-lg border border-border px-3">
                <Search className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                <input
                  value={memberQuery}
                  onChange={(e) => setMemberQuery(e.target.value)}
                  placeholder={`Search ${rows.length} projects`}
                  aria-label="Search projects"
                  className="min-w-0 flex-1 bg-transparent text-ui text-foreground placeholder:text-muted-foreground focus:outline-none"
                  data-testid="group-editor-member-search"
                />
                <span className="shrink-0 text-meta text-muted-foreground">{draft.memberIds.length} selected</span>
              </div>
              <ul className="max-h-60 overflow-y-auto rounded-lg border border-border" aria-label="Projects" data-testid="group-editor-members">
                {listedMembers.map((row) => {
                  const checked = draft.memberIds.includes(row.project.id);
                  const inOthers = otherGroups.filter((g) => g.memberIds.includes(row.project.id)).map((g) => g.name);
                  return (
                    <li key={row.project.id} className="[&+&]:border-t [&+&]:border-border-subtle">
                      <label className="flex h-9 cursor-pointer items-center gap-2.5 px-3 hover:bg-foreground/5">
                        <input type="checkbox" className="size-4 accent-primary" checked={checked} onChange={() => toggleMember(row.project.id)} />
                        <ProjectMark name={row.name} id={row.project.id} className="size-5 text-meta" />
                        <span className="min-w-0 flex-1 truncate text-ui text-foreground">{row.name}</span>
                        {inOthers.length > 0 ? (
                          <span className="shrink-0 text-meta text-muted-foreground">
                            {checked ? "Also in" : "In"} {inOthers.join(", ")}
                          </span>
                        ) : row.project.tags?.[0] ? (
                          <span className="shrink-0 rounded-md border border-border px-1.5">
                            <TagText tag={row.project.tags[0]} className="text-meta" />
                          </span>
                        ) : null}
                      </label>
                    </li>
                  );
                })}
              </ul>
              {shown.members ? <p className="text-meta text-destructive-ink">{shown.members}</p> : null}
            </>
          ) : (
            <>
              <div className={cn("flex flex-wrap items-center gap-1.5 rounded-lg border px-3 py-2", shown.tagRule ? "border-destructive" : "border-border")}>
                <span className="text-meta text-muted-foreground">Projects tagged</span>
                {draft.tagRule.map((tag, i) => (
                  <span key={tag} className="flex items-center gap-1.5">
                    {i > 0 ? <span className="text-meta text-muted-foreground">or</span> : null}
                    <span className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-foreground/[0.04] pl-2 pr-1" data-testid={`group-editor-tag-${tag}`}>
                      <TagText tag={tag} className="text-meta" />
                      <button
                        type="button"
                        aria-label={`Remove ${tag}`}
                        onClick={() => set({ tagRule: draft.tagRule.filter((t) => t !== tag) })}
                        className="grid size-5 place-items-center rounded-md text-muted-foreground hover:bg-foreground/10 hover:text-foreground"
                      >
                        <X className="size-3" aria-hidden="true" />
                      </button>
                    </span>
                  </span>
                ))}
                <input
                  value={tagInput}
                  list={`${ids.members}-tags`}
                  onChange={(e) => {
                    setTagInput(e.target.value);
                    setTagInputError(null);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === ",") {
                      e.preventDefault();
                      addTag(tagInput);
                    } else if (e.key === "Backspace" && !tagInput && draft.tagRule.length > 0) {
                      set({ tagRule: draft.tagRule.slice(0, -1) });
                    }
                  }}
                  onBlur={() => addTag(tagInput)}
                  placeholder={draft.tagRule.length ? "+ Condition" : "team:mobile"}
                  aria-label="Add a tag"
                  className="h-7 min-w-28 flex-1 bg-transparent font-mono text-meta text-foreground placeholder:font-sans placeholder:text-muted-foreground focus:outline-none"
                  data-testid="group-editor-tag-input"
                />
                <datalist id={`${ids.members}-tags`}>
                  {(tagCounts ?? []).map(({ tag }) => (
                    <option key={tag} value={tag} />
                  ))}
                </datalist>
              </div>
              {tagInputError || shown.tagRule ? <p className="text-meta text-destructive-ink">{tagInputError ?? shown.tagRule}</p> : null}
              {draft.tagRule.length > 0 ? (
                <div className="overflow-hidden rounded-lg border border-border" data-testid="group-editor-matches">
                  <div className="flex items-center justify-between border-b border-border-subtle bg-background px-3 py-1.5 text-meta text-muted-foreground">
                    <span>
                      Matches {matches.length} {matches.length === 1 ? "project" : "projects"} now
                    </span>
                    <span>Kept up to date as tags change</span>
                  </div>
                  <ul className="max-h-48 overflow-y-auto">
                    {matches.map((p) => (
                      <li key={p.id} className="flex h-9 items-center gap-2.5 px-3 [&+&]:border-t [&+&]:border-border-subtle">
                        <ProjectMark name={p.name} id={p.id} className="size-5 text-meta" />
                        <span className="min-w-0 flex-1 truncate text-ui text-foreground">{p.name}</span>
                        <span className="shrink-0 rounded-md border border-border px-1.5">
                          <TagText tag={p.tags?.find((tag) => draft.tagRule.includes(tag)) ?? ""} className="text-meta" />
                        </span>
                      </li>
                    ))}
                    {matches.length === 0 ? <li className="px-3 py-2 text-meta text-muted-foreground">No project carries these tags yet.</li> : null}
                  </ul>
                </div>
              ) : null}
            </>
          )}
        </div>

        <div className="space-y-2">
          <span className="text-ui font-medium text-foreground">Who sees it</span>
          <div className="overflow-hidden rounded-lg border border-border">
            {visibilityOption("private", "Just me", "Only in your switcher. Good for a personal working set.", <Lock className="size-3.5" aria-hidden="true" />, false)}
            {visibilityOption(
              "org",
              `Everyone in ${orgName}`,
              orgLocked
                ? "Only an org owner or admin can share a group with everyone."
                : "In everyone's switcher, and anyone can open it. Only admins can edit it.",
              <Users className="size-3.5" aria-hidden="true" />,
              orgLocked,
            )}
          </div>
          {shown.visibility ? <p className="text-meta text-destructive-ink">{shown.visibility}</p> : null}
          {draft.visibility === "org" && draft.membership === "explicit" ? (
            <label className="flex cursor-pointer items-start gap-3 px-1 pt-1" data-testid="group-editor-share-added">
              <input
                type="checkbox"
                className="mt-1 size-4 accent-primary"
                checked={!!draft.shareAddedProjects}
                onChange={(e) => {
                  setShareAddedTouched(true);
                  set({ shareAddedProjects: e.target.checked });
                }}
              />
              <span className="flex min-w-0 flex-col">
                <span className="text-ui text-foreground">Share projects added to this group later</span>
                <span className="text-meta text-muted-foreground">Only projects you own. You can make any of them private again.</span>
              </span>
            </label>
          ) : null}
          {shareCandidates.length > 0 || othersPrivate ? (
            <div className="space-y-2 rounded-lg border border-border/60 bg-background px-3 py-2.5" data-testid="group-editor-private-members">
              {shareCandidates.length > 0 ? (
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <p className="min-w-0 flex-1 text-meta text-muted-foreground">
                    {projectCount(shareCandidates.length)} in this group {shareCandidates.length === 1 ? "is" : "are"} private to you, so others in {orgName} won’t see{" "}
                    {shareCandidates.length === 1 ? "it" : "them"}.
                  </p>
                  <Button variant="outline" size="sm" onClick={() => openSharePrompt(shareCandidates, { pretickLater: true })} data-testid="group-editor-share-projects">
                    Share {projectCount(shareCandidates.length)}…
                  </Button>
                </div>
              ) : null}
              {othersPrivate ? (
                <p className="text-meta text-muted-foreground" data-testid="group-editor-others-private">
                  It also lists projects other people keep private. Only their owners can share them.
                </p>
              ) : null}
            </div>
          ) : null}
        </div>

        {failure ? (
          <p role="alert" className="rounded-md border border-destructive/40 bg-background px-3 py-2 text-ui text-destructive-ink" data-testid="group-editor-error">
            {errorText(failure)}
          </p>
        ) : null}
      </form>
    </Modal>
  );
}
