import type { MCPServer, RecommendedServer } from "../../hooks/mcp-queries";
import { isMaskedSecret } from "./MCPSecretInput";

/**
 * The recommended entry an installed server runs, or undefined.
 *
 * The server decides it (MCPServer.recommendedName: the same command and
 * args, or URL and headers, as the entry), never the name alone. A custom server that
 * shares an entry's name, or one installed from an older version of an entry,
 * reads different settings than the entry's config fields name, so the
 * entry's fields, setup state and display name do not describe it.
 */
export function recommendedEntryFor(
  server: MCPServer,
  recommendedByName: ReadonlyMap<string, RecommendedServer>,
): RecommendedServer | undefined {
  if (!server.recommendedName) return undefined;
  return recommendedByName.get(server.recommendedName);
}

/**
 * What Settings → Edit shows for an installed server: its recommended entry's
 * guided fields when it runs that entry, otherwise the settings it really has,
 * each env key under its own name. A stored value arrives masked and stays a
 * password field; a ${VAR} reference is shown as written. null when the
 * server has no settings to edit.
 *
 * Edit saves through UpdateServerConfig, which only sets env values, so a
 * field must name a key the installed command reads.
 */
export function editableServerFor(
  server: MCPServer,
  recommendedByName: ReadonlyMap<string, RecommendedServer>,
): RecommendedServer | null {
  const entry = recommendedEntryFor(server, recommendedByName);
  if (entry) return entry;

  const fields = (server.config.env ?? []).flatMap((envVar) => {
    const [key, ...valueParts] = envVar.split("=");
    if (!key) return [];
    const value = valueParts.join("=");
    return [
      {
        key,
        label: key,
        type: isMaskedSecret(value) ? "password" : "text",
        required: false,
      },
    ];
  });
  if (fields.length === 0) return null;

  return {
    name: server.name,
    displayName: server.name,
    description:
      "The settings this server was installed with, each passed to it as an environment variable of the same name.",
    category: "",
    configFields: fields,
    config: server.config,
    installed: true,
  };
}
