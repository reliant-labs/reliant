// Copyright (c) 2025 Reliant Labs

import { useId, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";

import { controlPlaneBaseUrl } from "@/lib/connect";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import { useUpdateOrganization } from "@/hooks/controlplane/organization-service-hooks_gen";
import { toast } from "@/lib/toast-manager";
import { canAdministerMembers, memberErrorMessage, ORG_NAME_MAX } from "@/services/controlPlane/members";
import type { MyOrg } from "@/services/controlPlane/orgs";

/**
 * The org's display name, and renaming it (OrganizationService.UpdateOrganization).
 * Admins and owners rename; a member sees the name only. The server re-reads
 * the caller's role, so a refusal still arrives as a reason with its words.
 *
 * Only the name changes: the org's URL slug (`/o/<slug>/…`) stays as it is, so
 * every link keeps working. The generated mutation invalidates the
 * OrganizationService reads, the membership list among them, so the switcher
 * and every page that names the org show the new name on their next render.
 */
export function OrganizationName({ org }: { org: MyOrg }) {
  // Keep error recovery local to this mounted organization/server context.
  return <OrganizationNameEditor key={JSON.stringify([org.id, controlPlaneBaseUrl()])} org={org} />;
}

function OrganizationNameEditor({ org }: { org: MyOrg }) {
  const canRename = canAdministerMembers(org.role);
  const [unsupported, setUnsupported] = useState(false);
  const [editing, setEditing] = useState(false);
  const [value, setValue] = useState(org.name);
  const [error, setError] = useState<string | null>(null);
  const inputId = useId();
  const rename = useUpdateOrganization({
    // Shown inline, beside the field.
    meta: { silenceErrorToast: true },
    onSuccess: (res) => {
      setEditing(false);
      if (res.changed) toast.success(`Renamed to ${res.organization?.name ?? value.trim()}.`);
    },
    onError: (err) => {
      if (ConnectError.from(err).code === Code.Unimplemented) {
        setUnsupported(true);
        setEditing(false);
        return;
      }
      setError(memberErrorMessage(err, "rename", "Could not rename the organization. Try again."));
    },
  });

  const trimmed = value.trim();
  // Characters, as the server counts them (runes), not UTF-16 units.
  const tooLong = [...trimmed].length > ORG_NAME_MAX;
  const lengthRule = `Use 1 to ${ORG_NAME_MAX} characters.`;
  const shown = error ?? (tooLong ? lengthRule : null);

  const start = () => {
    setValue(org.name);
    setError(null);
    setEditing(true);
  };

  const save = () => {
    if (trimmed === org.name) {
      setEditing(false);
      return;
    }
    if (!trimmed || tooLong) {
      setError(lengthRule);
      return;
    }
    setError(null);
    rename.mutate({ orgId: org.id, name: trimmed });
  };

  return (
    <section className="space-y-3 rounded-lg border border-border bg-card p-4" aria-labelledby="org-name-heading" data-testid="org-name">
      <div>
        <h3 id="org-name-heading" className="text-sm font-semibold text-foreground">
          Organization name
        </h3>
        <p className="mt-1 text-sm text-muted-foreground">
          {canRename
            ? "Shown to every member, in the organization switcher and in invitations. Renaming keeps its links working."
            : "Shown to every member. Only an admin or owner can rename it."}
        </p>
      </div>
      {editing ? (
        <form
          className="flex flex-col gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            save();
          }}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              setEditing(false);
            }
          }}
          data-testid="org-name-form"
        >
          <label htmlFor={inputId} className="sr-only">
            Organization name
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <Input
              id={inputId}
              value={value}
              onChange={(e) => {
                setValue(e.target.value);
                if (error) setError(null);
              }}
              invalid={Boolean(shown)}
              autoComplete="off"
              autoFocus
              disabled={rename.isPending}
              inputSize="sm"
              className="max-w-xs"
            />
            <Button type="submit" variant="primary" size="sm" loading={rename.isPending} disabled={!trimmed || tooLong} data-testid="org-name-save">
              Save
            </Button>
            <Button type="button" variant="ghost" size="sm" disabled={rename.isPending} onClick={() => setEditing(false)}>
              Cancel
            </Button>
          </div>
          {shown && (
            <p role="alert" className="text-sm text-destructive-ink" data-testid="org-name-error">
              {shown}
            </p>
          )}
        </form>
      ) : (
        <div className="flex flex-wrap items-center gap-3">
          <p className="min-w-0 truncate text-sm text-foreground" data-testid="org-name-value">
            {org.name}
          </p>
          {unsupported && <p role="alert">Renaming organizations isn't available on this server yet.</p>}
          {canRename && !unsupported && (
            <Button variant="outline" size="sm" onClick={start} data-testid="org-name-rename">
              Rename
            </Button>
          )}
        </div>
      )}
    </section>
  );
}
