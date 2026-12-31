// Copyright (c) 2026 Reliant Labs

/**
 * The days and time of one activation of a workflow's scheduled trigger. The
 * workflow declares a schedule; the person can set their own over it here, and
 * return to the workflow's. It edits with the same schedule sentence an
 * automation of their own uses.
 *
 * Inline rather than a dialog, and no <form>: it also sits inside the
 * automation dialog's form, so Enter saves this and not that.
 */

import { useState } from "react";
import { toast } from "sonner";

import Button from "@/components/forge-ui/button";
import {
  definitionFromTrigger,
  triggerErrorMessage,
  triggerSchedule,
  type Trigger,
  type TriggerDefinitionInput,
} from "@/hooks/trigger-model";
import { useUpdateTrigger } from "@/hooks/trigger-queries";
import { useDescribeSchedule } from "@/hooks/useOwnerTimeZone";
import { ScheduleSentence } from "./dialog/ScheduleSentence";
import {
  formFromSchedule,
  scheduleFromForm,
  validateScheduleForm,
  type ScheduleFormState,
} from "./scheduleForm";
import { validateTimezone } from "./timezone";

/** What a server without this setting leaves behind: it saves and ignores it. */
const NOT_SAVED =
  "This server could not save a schedule of your own yet. It still runs on the workflow's schedule.";

export function ActivationSchedule({
  trigger,
  label,
  onClose,
}: {
  trigger: Trigger;
  label?: string;
  /**
   * For a dialog of its own: it starts open for editing, and this is called
   * once the person cancels or the schedule is saved.
   */
  onClose?: (saved: boolean) => void;
}) {
  // label tells two scheduled triggers of one workflow apart.
  const schedule = triggerSchedule(trigger);
  const describeSchedule = useDescribeSchedule();
  const update = useUpdateTrigger();
  const [form, setForm] = useState<ScheduleFormState | null>(
    onClose && schedule ? formFromSchedule(schedule) : null,
  );
  const [timezone, setTimezone] = useState(
    (onClose && schedule?.timezone) || "",
  );
  const [error, setError] = useState<string>();

  if (!trigger.workflowTrigger || !schedule) return null;
  const own = trigger.ownSchedule;

  const open = () => {
    setForm(formFromSchedule(schedule));
    setTimezone(schedule.timezone);
    setError(undefined);
  };

  const send = async (
    change: Pick<TriggerDefinitionInput, "ownSchedule" | "clearOwnSchedule">,
    saved: string,
  ) => {
    setError(undefined);
    try {
      const result = await update.mutateAsync({
        id: trigger.id,
        input: { ...definitionFromTrigger(trigger), ...change },
      });
      if (change.ownSchedule && !result.ownSchedule) {
        setError(NOT_SAVED);
        return;
      }
      if (!onClose) setForm(null);
      toast.success(saved);
      onClose?.(true);
    } catch (err) {
      setError(triggerErrorMessage(err));
    }
  };

  const save = () => {
    if (!form || update.isPending) return;
    const problem = validateScheduleForm(form) ?? validateTimezone(timezone);
    if (problem) {
      setError(problem);
      return;
    }
    void send(
      { ownSchedule: { ...scheduleFromForm(form), timezone } },
      "Schedule saved",
    );
  };

  return (
    <div className="space-y-2" data-testid="activation-schedule">
      {label && <p className="font-mono text-xs text-foreground">{label}</p>}
      {own && trigger.declaredSchedule && (
        <p className="text-xs text-muted-foreground">
          You set this one: {describeSchedule(schedule)}. The workflow&apos;s
          schedule: {describeSchedule(trigger.declaredSchedule)}.
        </p>
      )}
      {form ? (
        <div
          className="space-y-2"
          onKeyDown={(event) => {
            if (
              event.key !== "Enter" ||
              !(event.target instanceof HTMLInputElement) ||
              event.defaultPrevented
            )
              return;
            event.preventDefault();
            save();
          }}
        >
          <ScheduleSentence
            idPrefix={`activation-schedule-${trigger.id}`}
            value={form}
            timezone={timezone}
            onChange={(patch) => setForm({ ...form, ...patch })}
            onTimezoneChange={setTimezone}
            disabled={update.isPending}
          />
        </div>
      ) : null}
      {error && (
        <p className="text-xs text-danger-ink" role="alert">
          {error}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {form ? (
          <>
            <Button
              type="button"
              size="sm"
              onClick={save}
              loading={update.isPending}
            >
              Save schedule
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                if (onClose) {
                  onClose(false);
                  return;
                }
                setForm(null);
                setError(undefined);
              }}
            >
              Cancel
            </Button>
          </>
        ) : (
          <Button type="button" variant="outline" size="sm" onClick={open}>
            Change days or time
          </Button>
        )}
        {own && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={update.isPending}
            onClick={() =>
              void send(
                { clearOwnSchedule: true },
                "Back to the workflow's schedule",
              )
            }
          >
            Reset to the workflow&apos;s schedule
          </Button>
        )}
      </div>
    </div>
  );
}
