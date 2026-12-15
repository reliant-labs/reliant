import Button from "@/components/forge-ui/button";
import Input from "../forge-ui/input";

/** Starts every masked env or header value the API returns; the server keeps the stored value when it is sent back unchanged. */
export const MASKED_SECRET_PREFIX = "••••••••";

export function isMaskedSecret(value: string): boolean {
  return value.startsWith(MASKED_SECRET_PREFIX);
}

interface MCPSecretInputProps {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  className?: string;
  /** Input type for a value being typed; a secret defaults to a password field. */
  type?: string;
  required?: boolean;
  invalid?: boolean;
  "aria-label"?: string;
}

/**
 * An env or header value. Stored values are write-only: one that arrives
 * masked is shown as it came, read-only, and only an explicit Replace clears it
 * for a new value. A value being typed is a password field.
 */
export function MCPSecretInput({
  value,
  onChange,
  placeholder,
  className,
  type = "password",
  required,
  invalid,
  "aria-label": ariaLabel,
}: MCPSecretInputProps) {
  if (isMaskedSecret(value)) {
    return (
      <div className="flex w-full items-center gap-2">
        <Input
          type="text"
          readOnly
          value={value}
          aria-label={ariaLabel ? `${ariaLabel} (stored, hidden)` : "Stored value (hidden)"}
          className={className}
        />
        <Button type="button" size="sm" variant="outline" onClick={() => onChange("")} className="whitespace-nowrap">
          Replace
        </Button>
      </div>
    );
  }
  return (
    <Input
      type={type}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      placeholder={placeholder}
      className={className}
      required={required}
      invalid={invalid}
      autoComplete={type === "password" ? "new-password" : undefined}
      aria-label={ariaLabel}
    />
  );
}
