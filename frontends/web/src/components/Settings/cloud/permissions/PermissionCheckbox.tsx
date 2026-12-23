import Tag from "@/components/forge-ui/tag";
import Tooltip from "@/components/forge-ui/tooltip";
import { cn } from "@/lib/utils";
import { isSensitive, orgPermission } from "@/services/controlPlane/orgPermissions";

/** The amber "sensitive" mark: the scope reveals secrets or users' data. */
export function SensitiveTag() {
  return (
    <Tag tone="warning" title="Reveals secrets or your users' data. Granted on its own, never by a level.">
      sensitive
    </Tag>
  );
}

/**
 * One permission as a checkbox: its plain words, the scope name beneath them,
 * and why it cannot be changed when it cannot.
 *
 * `label` is the box's accessible name. It carries the member (and the
 * environment), so a screen reader, and a test, can tell two people's
 * identical boxes apart.
 */
export function PermissionCheckbox({
  scope,
  label,
  checked,
  blockedBy,
  onToggle,
}: {
  scope: string;
  label: string;
  checked: boolean;
  blockedBy: string | null;
  onToggle: () => void;
}) {
  const permission = orgPermission(scope);
  const box = (
    <label
      className={cn(
        "flex items-start gap-2 rounded-md px-1 py-1 text-sm",
        blockedBy ? "text-muted-foreground" : "cursor-pointer text-foreground hover:bg-foreground/5"
      )}
    >
      <input
        type="checkbox"
        aria-label={label}
        checked={checked}
        disabled={blockedBy !== null}
        onChange={onToggle}
        className="mt-0.5 accent-primary"
      />
      <span className="min-w-0">
        <span className="flex flex-wrap items-center gap-1.5">
          <span>{permission?.short ?? scope}</span>
          {isSensitive(scope) && <SensitiveTag />}
        </span>
        {permission && <span className="block font-mono text-xs text-muted-foreground">{scope}</span>}
      </span>
    </label>
  );
  if (!blockedBy) return box;
  // Not a tab stop: a page of read-only boxes would bury the editable ones.
  // The reason still describes the box for assistive technology, and the
  // page says in words when everything is read-only.
  return (
    <Tooltip content={blockedBy} focusable={false} triggerClassName="flex">
      {box}
    </Tooltip>
  );
}
