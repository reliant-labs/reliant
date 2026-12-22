// Copyright (c) 2026 Reliant Labs

/**
 * One field of an admin action's request form: the workflow builder's
 * renderer, except a timestamp, which is a date and time picker here (the
 * builder's text box takes an expression, which an admin form never does).
 *
 * The picker is in the reader's time zone and to the minute; the request
 * carries the RFC 3339 instant, printed under it. A half-typed date reads as
 * empty to the browser, so it is held as INCOMPLETE_DATE_TIME and refused:
 * sent as unset, a coupon meant to expire would never expire.
 */

import { useId, type SyntheticEvent } from "react";

import { ProtoFieldRenderer } from "@/components/workflow/ProtoFieldRenderer";

import { fromLocalInputValue, localTimeZone, toLocalInputValue } from "../Data/Backups/restoreModel";
import { INCOMPLETE_DATE_TIME, isDateTimeField, type AdminFormField } from "./adminActionForm";

export function AdminRequestField({ field, value, onChange, disabled }: { field: AdminFormField; value: unknown; onChange: (value: unknown) => void; disabled?: boolean }) {
  if (isDateTimeField(field)) return <DateTimeField field={field} value={value} onChange={onChange} disabled={disabled} />;
  return <ProtoFieldRenderer schema={field.schema} value={value} onChange={onChange} disabled={disabled} hideCELToggle preserveNumericInput />;
}

function DateTimeField({ field, value, onChange, disabled }: { field: AdminFormField; value: unknown; onChange: (value: unknown) => void; disabled?: boolean }) {
  const id = useId();
  const text = typeof value === "string" ? value : "";
  const at = Date.parse(text);
  const read = (event: SyntheticEvent<HTMLInputElement>) => {
    const input = event.currentTarget;
    const next = fromLocalInputValue(input.value);
    if (Number.isFinite(next)) {
      // Unchanged to the minute: keep the value as it came, seconds included.
      if (!Number.isFinite(at) || toLocalInputValue(at) !== input.value) onChange(new Date(next).toISOString());
    } else {
      const now = input.validity.badInput ? INCOMPLETE_DATE_TIME : "";
      if (now !== text) onChange(now);
    }
  };
  return (
    <div className="space-y-1.5" data-field-key={field.name}>
      <div className="cpv2-field-label">
        <label htmlFor={id}>{field.schema.label}</label>
      </div>
      <input
        id={id}
        type="datetime-local"
        className="cpv2-field-input !w-auto tabular-nums"
        value={Number.isFinite(at) ? toLocalInputValue(at) : ""}
        onChange={read}
        // A partly typed date fires no change event.
        onKeyUp={read}
        onBlur={read}
        disabled={disabled}
        aria-describedby={`${id}-hint`}
      />
      <p id={`${id}-hint`} className="cpv2-field-hint !mt-0">
        {field.schema.description && <span className="block whitespace-pre-line">{field.schema.description}</span>}
        <span className="block">
          In your time zone, {localTimeZone()}.{Number.isFinite(at) && <> Sent as <span className="font-mono">{text}</span>.</>}
        </span>
      </p>
    </div>
  );
}
