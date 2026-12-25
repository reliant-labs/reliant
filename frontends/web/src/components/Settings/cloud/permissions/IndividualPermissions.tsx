/**
 * "Show individual permissions": every org permission as its own box, for
 * whoever wants the scopes rather than the levels. Each saves the member's
 * complete set like every other control here.
 *
 * A scope held org-wide that this page does not know (granted by a newer
 * console, or the API) is listed apart: never offered, and kept on save.
 */

import { useId, useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import { ORG_PERMISSION_GROUPS, orgPermission } from "@/services/controlPlane/orgPermissions";

import { PermissionCheckbox } from "./PermissionCheckbox";
import { orgWideBlock, toggled, type MemberPanelProps } from "./shared";

export function IndividualPermissions(props: MemberPanelProps) {
  const { member, onSave } = props;
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const unknown = member.scopes.filter((s) => !orgPermission(s));
  const preview = member.scopes.slice(0, 2).join(", ");

  return (
    <div>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={() => setOpen((o) => !o)}
        className="flex items-start gap-1.5 text-left text-sm text-muted-foreground hover:text-foreground"
      >
        {open ? (
          <ChevronDown className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        ) : (
          <ChevronRight className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        )}
        <span>
          {open ? "Hide individual permissions" : "Show individual permissions"}
          {!open && preview && (
            <span className="font-mono text-xs">
              {" "}({preview}
              {member.scopes.length > 2 ? "…" : ""})
            </span>
          )}
        </span>
      </button>
      {open && (
        <div id={panelId} className="mt-3 space-y-4" data-testid="permissions-individual">
          <p className="text-xs text-muted-foreground">Held everywhere in the org. Ticking one here is the same as adding it above.</p>
          <div className="grid gap-x-6 gap-y-4 lg:grid-cols-2">
            {ORG_PERMISSION_GROUPS.map((group) => (
              <fieldset key={group.id} className="min-w-0">
                <legend className="mb-1 text-xs font-medium text-muted-foreground">{group.title}</legend>
                {group.permissions.map((p) => (
                  <PermissionCheckbox
                    key={p.scope}
                    scope={p.scope}
                    label={`${member.email} ${p.scope}`}
                    checked={member.scopes.includes(p.scope)}
                    blockedBy={orgWideBlock(props, p.scope)}
                    onToggle={() => onSave({ scopes: toggled(member.scopes, p.scope), environmentGrants: member.environmentGrants })}
                  />
                ))}
              </fieldset>
            ))}
          </div>
          {unknown.length > 0 && (
            <div data-testid="permissions-unknown">
              <p className="text-xs font-medium text-muted-foreground">Not shown on this page, kept when you save</p>
              <p className="font-mono text-xs text-foreground">{unknown.join(", ")}</p>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
