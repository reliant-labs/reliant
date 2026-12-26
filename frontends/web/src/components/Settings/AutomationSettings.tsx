import { useId } from "react";
import { cn } from "../../lib/utils";
import { useProjectStore } from "../../store/projectStore";
import {
  useBatchUpsertSettings,
  useDeleteSetting,
  useListSettings,
} from "../../hooks/settings-service-hooks_gen";
import { SettingsPageHeader } from "./SettingsPageHeader";
import { TimeZoneSetting } from "./TimeZoneSetting";

/**
 * Settings → Automations: your time zone (TimeZoneSetting), and when an
 * agent's change to a trigger activation needs your approval card. "never" also
 * covers an agent's machine and machine pool changes in a chat
 * (internal/llm/tools/machine_tools.go), and "skip_all" the cards every other
 * mode shows (standingApprovalTools in internal/automationpolicy/approvals.go).
 * The server reads `automation.approvals` (account-wide, or a project's own
 * row, which wins there) and decides each call with it. Pausing never needs a
 * card.
 */
export const AUTOMATION_APPROVALS_KEY = "automation.approvals";

export type AutomationApprovalMode = "always" | "on_capability_change" | "never" | "skip_all";

export const DEFAULT_AUTOMATION_APPROVAL_MODE: AutomationApprovalMode = "on_capability_change";

interface ApprovalOption {
  value: AutomationApprovalMode;
  label: string;
  description: string;
  /** Lists shown under the description, each with its own lead-in. */
  details?: ReadonlyArray<{ lead: string; items: readonly string[] }>;
  /** A last line under the lists. */
  note?: string;
}

export const AUTOMATION_APPROVAL_OPTIONS: readonly ApprovalOption[] = [
  {
    value: "on_capability_change",
    label: "When a change widens its power (default)",
    description:
      "Edits, resumes and definition changes apply right away and are recorded in the activation's history. A card is still required for a new activation, a new or different connection or scope, a change of who it acts as, a new machine, new secrets, or a production deploy step.",
  },
  {
    value: "never",
    label: "Never",
    description:
      "Every change an agent makes applies without a card, from interactive and unattended runs alike, and is recorded in the activation's history with what it added and removed. In a chat, agents also start, resize and label your machines and change machine pools without a card. Starting or resizing a machine can cost money.",
  },
  {
    value: "skip_all",
    label: "Skip all approvals",
    description:
      "Everything under Never. In a chat, when you wrote the latest message, agents also do the following without asking you:",
    details: [
      {
        lead: "Skipped",
        items: [
          "Run commands with your stored secrets",
          "Create and change workflows that use secrets, including where those secrets are sent",
          "Send prospect emails from your Gmail",
          "Launch, ramp up and roll out Forge Changes",
          "Delete automations, which cannot be undone",
        ],
      },
      {
        lead: "You are still asked",
        items: [
          "To connect a new account or credential, because only you can sign in to it",
          "Before an automation can approve or deny requests itself, because it could then approve its own",
          "For a Forge Change in a protected environment, such as production, because it needs a person's own approval",
          "When an agent runs reliant secret exec in a shell, because that request can't be tied to your message",
        ],
      },
    ],
    note: "If someone you share a chat with wrote the latest message, you still get the card. Runs with nobody in the chat skip nothing extra: what they are refused today stays refused. Your organization can require cards whatever you choose here. Each skipped card is recorded as approved by this setting.",
  },
  {
    value: "always",
    label: "Always",
    description: "Every create, edit and resume needs your card. Unattended runs can only pause.",
  },
];

export function parseAutomationApprovalMode(value: string | undefined): AutomationApprovalMode | undefined {
  return AUTOMATION_APPROVAL_OPTIONS.find((option) => option.value === value)?.value;
}

function ModeChoices({
  value,
  onChange,
  disabled,
  inherit,
  label,
}: {
  value: AutomationApprovalMode | "inherit";
  onChange: (value: AutomationApprovalMode | "inherit") => void;
  disabled?: boolean;
  /** When set, offers "use the account setting", naming what it currently is. */
  inherit?: string;
  /** The group's accessible name. */
  label: string;
}) {
  const name = useId();
  const choices: Array<Omit<ApprovalOption, "value"> & { value: AutomationApprovalMode | "inherit" }> = [
    ...(inherit ? [{ value: "inherit" as const, label: "Use the account setting", description: inherit }] : []),
    ...AUTOMATION_APPROVAL_OPTIONS,
  ];
  return (
    <div role="radiogroup" aria-label={label} className="divide-y divide-border rounded-lg border border-border bg-card">
      {choices.map((choice) => {
        const id = `${name}-${choice.value}`;
        return (
          <label
            key={choice.value}
            className={cn(
              "flex cursor-pointer items-start gap-3 px-4 py-3",
              disabled && "cursor-not-allowed opacity-60",
            )}
          >
            <input
              type="radio"
              name={name}
              className="mt-1"
              aria-labelledby={`${id}-label`}
              aria-describedby={`${id}-description`}
              checked={value === choice.value}
              disabled={disabled}
              onChange={() => onChange(choice.value)}
            />
            <span className="min-w-0 space-y-1">
              <span id={`${id}-label`} className="block text-sm font-medium">{choice.label}</span>
              <span id={`${id}-description`} className="block space-y-2 text-xs text-muted-foreground">
                <span className="block">{choice.description}</span>
                {choice.details?.map((detail) => (
                  <span key={detail.lead} className="block">
                    <span className="block font-medium text-foreground">{detail.lead}</span>
                    {detail.items.map((item) => (
                      <span key={item} className="flex gap-2">
                        <span aria-hidden="true">•</span>
                        <span className="min-w-0">{item}</span>
                      </span>
                    ))}
                  </span>
                ))}
                {choice.note && <span className="block">{choice.note}</span>}
              </span>
            </span>
          </label>
        );
      })}
    </div>
  );
}

function labelOf(mode: AutomationApprovalMode): string {
  return AUTOMATION_APPROVAL_OPTIONS.find((option) => option.value === mode)?.label ?? mode;
}

export function AutomationSettings() {
  const currentProject = useProjectStore((state) => state.currentProject);
  const projectId = currentProject?.id;
  const account = useListSettings({});
  const project = useListSettings({ projectId }, { enabled: !!projectId });
  const upsert = useBatchUpsertSettings();
  const remove = useDeleteSetting();

  const find = (settings: Array<{ key: string; value: string }> | undefined) =>
    settings?.find((setting) => setting.key === AUTOMATION_APPROVALS_KEY)?.value;
  const accountMode = parseAutomationApprovalMode(find(account.data?.settings)) ?? DEFAULT_AUTOMATION_APPROVAL_MODE;
  const projectValue = projectId ? find(project.data?.settings) : undefined;
  const projectMode = parseAutomationApprovalMode(projectValue);
  const busy = upsert.isPending || remove.isPending;

  const save = (mode: AutomationApprovalMode, scope?: string) =>
    upsert.mutate({ settings: [{ key: AUTOMATION_APPROVALS_KEY, value: mode }], projectId: scope });

  return (
    <div className="space-y-8">
      <SettingsPageHeader
        title="Automations"
        description="When your schedules run, and what an agent may change about your automations without asking you."
      />

      <TimeZoneSetting />

      <section className="space-y-3">
        <div>
          <h3 className="text-sm font-semibold">Automation approvals</h3>
          <p className="text-xs text-muted-foreground">
            When an agent creates, edits or resumes one of your trigger activations, this decides whether it needs your
            approval card. Never and Skip all approvals also cover other things agents do in a chat. Pausing never
            needs a card, and every change is recorded in the activation's history either way. For every project,
            unless the project sets its own below.
          </p>
        </div>
        <ModeChoices label="Automation approvals" value={accountMode} disabled={busy || account.isLoading} onChange={(mode) => mode !== "inherit" && save(mode)} />
      </section>

      {projectId && (
        <section className="space-y-3">
          <div>
            <h3 className="text-sm font-semibold">This project: {currentProject?.name ?? projectId}</h3>
            <p className="text-xs text-muted-foreground">Overrides the account setting for chats and activations in this project.</p>
          </div>
          <ModeChoices
            label="Automation approvals for this project"
            value={projectMode ?? "inherit"}
            disabled={busy || project.isLoading}
            inherit={`Currently: ${labelOf(accountMode)}`}
            onChange={(mode) =>
              mode === "inherit"
                ? remove.mutate({ key: AUTOMATION_APPROVALS_KEY, projectId })
                : save(mode, projectId)
            }
          />
        </section>
      )}

      {(upsert.error || remove.error) && (
        <p role="alert" className="text-sm text-destructive">
          The setting could not be saved. Try again.
        </p>
      )}
    </div>
  );
}
