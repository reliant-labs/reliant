import { useEffect, useMemo, useState } from "react";
import { toast } from "sonner";
import Modal from "../forge-ui/modal";
import { ExternalLink } from "lucide-react";
import { FormError, FormField } from "../forge-ui/form";
import Input from "../forge-ui/input";
import Label from "../forge-ui/label";
import Button from "@/components/forge-ui/button";
import Card from "../forge-ui/card";
import Tag from "../forge-ui/tag";
import { ConfigScopeSelector, getScopeLabel } from "./ConfigScopeSelector";
import { MCPSecretInput, isMaskedSecret } from "./MCPSecretInput";
import type { MCPServerConfig, RecommendedServer } from "../../hooks/mcp-queries";
import { ConfigScope } from "../../hooks/mcp-queries";

/** Text with its URLs as links: config help text names where to get a key. */
function withLinks(text: string) {
  return text.split(/(https?:\/\/[^\s]+)/g).map((part, index) =>
    /^https?:\/\//.test(part) ? (
      <a
        key={index}
        href={part}
        target="_blank"
        rel="noopener noreferrer"
        className="inline-flex items-center gap-0.5 text-primary-ink underline hover:text-primary-ink/80"
      >
        {part}
        <ExternalLink className="h-2.5 w-2.5" aria-hidden="true" />
      </a>
    ) : (
      <span key={index}>{part}</span>
    ),
  );
}

/** One labelled field: forge's FormField binds the label to the control. */
function ConfigField({
  label,
  envKey,
  hint,
  error,
  children,
}: {
  label: string;
  /** The env variable the value is stored under, shown beside the label. */
  envKey?: string;
  hint?: string;
  error?: string;
  children: React.ReactNode;
}) {
  return (
    <FormField className="forge-ui">
      <Label>
        {envKey ? (
          <span className="inline-flex items-center gap-2">
            {label}
            <Tag className="font-mono">{envKey}</Tag>
          </span>
        ) : (
          label
        )}
      </Label>
      {children}
      {hint && !error && <p className="mt-1 text-xs text-ink-muted">{withLinks(hint)}</p>}
      <FormError message={error} />
    </FormField>
  );
}

/**
 * install: a recommended server, into a scope the user picks. edit: an
 * installed server's settings. replace: a recommended server in place of an
 * installed one that needs attention, under its name and in its scope.
 */
type WizardMode = "install" | "edit" | "replace";
type HTTPAuthPreset = "none" | "bearer";

type InstallWizardOptions = {
  configOverrides?: Partial<MCPServerConfig>;
};

interface MCPSetupWizardProps {
  mode: WizardMode;
  server: RecommendedServer;
  currentConfig?: Record<string, string>;
  defaultScope?: ConfigScope;
  onInstall: (
    config: Record<string, string>,
    scope: ConfigScope,
    rememberScope: boolean,
    options?: InstallWizardOptions,
  ) => Promise<void>;
  onUpdate: (config: Record<string, string>) => Promise<void>;
  onClose: () => void;
  /** replace: the installed server's name. */
  replaceName?: string;
  /** replace: what the window says first, in place of the entry's own setup instructions. */
  replaceNote?: string;
}

export function MCPSetupWizard({
  mode,
  server,
  currentConfig = {},
  defaultScope = ConfigScope.PROJECT,
  onInstall,
  onUpdate,
  onClose,
  replaceName,
  replaceNote,
}: MCPSetupWizardProps) {
  const replacing = mode === "replace";
  const [values, setValues] = useState<Record<string, string>>(currentConfig);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [scope, setScope] = useState<ConfigScope>(defaultScope);
  const [rememberScope, setRememberScope] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [httpAuthPreset, setHttpAuthPreset] = useState<HTTPAuthPreset>("none");
  const [httpHeaderName, setHTTPHeaderName] = useState("Authorization");
  const [httpHeaderValueTemplate, setHTTPHeaderValueTemplate] = useState("");
  const [httpAuthPresetTouched, setHTTPAuthPresetTouched] = useState(false);

  useEffect(() => {
    setValues(currentConfig);
    setErrors({});
    setSubmitError(null);
  }, [currentConfig, mode, server.name]);

  useEffect(() => {
    setScope(defaultScope);
  }, [defaultScope]);

  const resolvedTransport = useMemo<"stdio" | "http">(() => {
    const transport = server.config?.type?.trim().toLowerCase() || "stdio";
    return transport === "sse" || transport === "http" ? "http" : "stdio";
  }, [server.config?.type]);

  const inferTokenFieldKey = useMemo(() => {
    const fields = server.configFields || [];
    const preferred = fields.find((f) => /token|api[_-]?key/i.test(f.key));
    return preferred?.key || fields[0]?.key || "ACCESS_TOKEN";
  }, [server.configFields]);

  useEffect(() => {
    if (resolvedTransport !== "http") {
      setHttpAuthPreset("none");
      setHTTPHeaderName("Authorization");
      setHTTPHeaderValueTemplate("");
      setHTTPAuthPresetTouched(false);
      return;
    }

    const existingHeaders = Object.entries(server.config.headers || {});
    if (existingHeaders.length > 0) {
      const [key, value] = existingHeaders[0];
      setHttpAuthPreset("bearer");
      setHTTPHeaderName(key);
      setHTTPHeaderValueTemplate(value);
    } else {
      setHttpAuthPreset("none");
      setHTTPHeaderName("Authorization");
      setHTTPHeaderValueTemplate(`Bearer \${${inferTokenFieldKey}}`);
    }

    setHTTPAuthPresetTouched(false);
  }, [resolvedTransport, inferTokenFieldKey, server.name, server.config.headers]);

  const cleanedConfig = useMemo(() => {
    const out: Record<string, string> = {};
    Object.entries(values).forEach(([key, value]) => {
      const trimmed = value.trim();
      if (trimmed) out[key] = trimmed;
    });
    return out;
  }, [values]);

  const validateField = (
    field: NonNullable<RecommendedServer["configFields"]>[number],
    value: string,
  ) => {
    const trimmed = value.trim();

    // A masked value is the stored one, kept as it is: there is nothing typed to check.
    if (isMaskedSecret(trimmed)) return null;

    if (field.required && !trimmed) {
      return `${field.label} is required`;
    }

    if (!trimmed || !field.validationRegex) {
      return null;
    }

    try {
      const regex = new RegExp(field.validationRegex);
      if (!regex.test(trimmed)) {
        return field.validationMessage || `Invalid ${field.label} format`;
      }
    } catch {
      return "This field has an invalid validation rule configured";
    }

    return null;
  };

  const validateAll = () => {
    const nextErrors: Record<string, string> = {};

    server.configFields?.forEach((field) => {
      const error = validateField(field, values[field.key] || "");
      if (error) {
        nextErrors[field.key] = error;
      }
    });

    if (resolvedTransport === "stdio") {
      const command =
        values.command?.trim() || server.config.command?.trim() || "";
      if (!command) {
        nextErrors.command = "Command is required for stdio transport";
      }
    }

    if (resolvedTransport === "http") {
      const url = values.url?.trim() || server.config.url?.trim() || "";
      if (!url) {
        nextErrors.url = "URL is required for HTTP/SSE transport";
      } else if (!/^https?:\/\//i.test(url)) {
        nextErrors.url = "URL must start with http:// or https://";
      }

      if (httpAuthPreset === "bearer") {
        if (!httpHeaderName.trim()) {
          nextErrors.http_header_name =
            "Header name is required for bearer auth";
        }
        if (!httpHeaderValueTemplate.trim()) {
          nextErrors.http_header_value =
            "Header value template is required for bearer auth";
        }
      }
    }

    setErrors(nextErrors);
    return nextErrors;
  };

  // Replace starts with nothing typed and is ready once every required field
  // holds a value.
  const requiredFilled = (server.configFields ?? []).every(
    (field) => !field.required || Boolean(values[field.key]?.trim()),
  );

  const handleSubmit = async () => {
    setSubmitError(null);

    const nextErrors = validateAll();
    if (Object.keys(nextErrors).length > 0) {
      toast.error("Please fix validation errors before continuing");
      return;
    }

    setSubmitting(true);
    try {
      if (replacing) {
        // The replacement is the entry's own config, under the installed
        // server's name and scope: the caller holds both.
        await onInstall(cleanedConfig, scope, false);
      } else if (mode === "install") {
        let options: InstallWizardOptions | undefined;

        if (resolvedTransport === "http" && httpAuthPresetTouched) {
          const headers: Record<string, string> =
            httpAuthPreset === "bearer"
              ? {
                  [httpHeaderName.trim() || "Authorization"]:
                    httpHeaderValueTemplate.trim(),
                }
              : {};

          options = {
            configOverrides: {
              headers,
            },
          };
        }

        await onInstall(cleanedConfig, scope, rememberScope, options);
      } else {
        await onUpdate(cleanedConfig);
      }

      onClose();
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      setSubmitError(message);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={true}
      onClose={onClose}
      size="lg"
      title={
        replacing
          ? `Replace ${replaceName ?? server.name}`
          : `${mode === "install" ? "Install" : "Edit"} ${server.displayName}`
      }
    >
      <div className="space-y-4">
        {replacing ? (
          <p className="text-ui text-foreground whitespace-pre-line">
            {replaceNote ?? server.setupInstructions ?? server.description}
          </p>
        ) : (
          <Card padding="sm" className="space-y-2">
            <p className="text-sm text-muted-foreground">{server.description}</p>
            {server.setupInstructions && (
              <p className="text-xs text-muted-foreground whitespace-pre-line">
                {server.setupInstructions}
              </p>
            )}
          </Card>
        )}

        {mode === "install" && (
          <Card padding="sm" className="space-y-3">
            <ConfigScopeSelector
              value={scope}
              onChange={setScope}
              showRememberChoice={true}
              rememberChoice={rememberScope}
              onRememberChoiceChange={setRememberScope}
              label="Install scope"
              helpText="Choose where this MCP configuration should be stored"
            />
          </Card>
        )}

        {mode === "install" && resolvedTransport === "http" && (
          <Card padding="sm" className="space-y-3">
            <div className="space-y-1">
              <p className="text-sm font-medium text-foreground">
                Authentication preset
              </p>
              <p className="text-xs text-muted-foreground">
                Choose a standard HTTP auth pattern. This works for any HTTP/SSE
                MCP provider and remains fully editable.
              </p>
            </div>
            <div className="flex gap-2">
              <Button
                type="button"
                size="sm"
                variant={httpAuthPreset === "none" ? "primary" : "outline"}
                onClick={() => {
                  setHttpAuthPreset("none");
                  setHTTPAuthPresetTouched(true);
                }}
              >
                No static auth header
              </Button>
              <Button
                type="button"
                size="sm"
                variant={httpAuthPreset === "bearer" ? "primary" : "outline"}
                onClick={() => {
                  setHttpAuthPreset("bearer");
                  setHTTPAuthPresetTouched(true);
                }}
              >
                Bearer header
              </Button>
            </div>
            {httpAuthPreset === "bearer" && (
              <div className="grid grid-cols-1 gap-2 md:grid-cols-2">
                <ConfigField label="Header name" error={errors.http_header_name}>
                  <Input
                    value={httpHeaderName}
                    onChange={(e) => {
                      setHTTPHeaderName(e.target.value);
                      setHTTPAuthPresetTouched(true);
                    }}
                    placeholder="Authorization"
                    invalid={!!errors.http_header_name}
                  />
                </ConfigField>
                <ConfigField label="Header value template" error={errors.http_header_value}>
                  <Input
                    value={httpHeaderValueTemplate}
                    onChange={(e) => {
                      setHTTPHeaderValueTemplate(e.target.value);
                      setHTTPAuthPresetTouched(true);
                    }}
                    placeholder={`Bearer \${${inferTokenFieldKey}}`}
                    invalid={!!errors.http_header_value}
                  />
                </ConfigField>
              </div>
            )}
            <div className="rounded-md border border-border/50 bg-background/50 p-3 text-xs text-muted-foreground">
              {httpAuthPreset === "bearer"
                ? "Reliant will set a static header using your template above (for example: Bearer ${API_TOKEN})."
                : "Reliant will not set static auth headers; use provider-native auth flow or unauthenticated endpoint as needed."}
            </div>
          </Card>
        )}

        <Card padding="sm" className="space-y-4">
          {server.configFields && server.configFields.length > 0 ? (
            server.configFields.map((field) => (
              <ConfigField
                key={field.key}
                label={field.label}
                envKey={replacing ? field.key : undefined}
                hint={field.helpText}
                error={errors[field.key]}
              >
                <MCPSecretInput
                  type={field.type || "text"}
                  aria-label={field.label}
                  value={values[field.key] || ""}
                  onChange={(next) => {
                    setValues((prev) => ({ ...prev, [field.key]: next }));
                    if (errors[field.key]) {
                      setErrors((prev) => {
                        const copy = { ...prev };
                        delete copy[field.key];
                        return copy;
                      });
                    }
                  }}
                  placeholder={field.placeholder}
                  required={field.required}
                  invalid={!!errors[field.key]}
                />
              </ConfigField>
            ))
          ) : (
            <p className="text-sm text-muted-foreground">
              No required fields. Install with defaults.
            </p>
          )}

          {submitError && (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive-ink">
              {submitError}
            </div>
          )}

          {!replacing && (
            <div className="rounded-md border border-border/50 bg-background/50 p-3 text-xs text-muted-foreground">
              {mode === "install"
                ? `Scope: ${getScopeLabel(scope)}`
                : "Updating existing server configuration"}
            </div>
          )}
        </Card>

        <div className="flex items-center justify-end gap-2 border-t border-border/50 pt-3">
          <Button
            variant="ghost"
            size="sm"
            onClick={onClose}
            disabled={submitting}
          >
            Cancel
          </Button>
          <Button
            variant="primary"
            size="sm"
            onClick={handleSubmit}
            disabled={submitting || (replacing && !requiredFilled)}
            loading={submitting}
          >
            {replacing ? "Replace server" : mode === "install" ? "Install" : "Update"}
          </Button>
        </div>
      </div>
    </Modal>
  );
}
