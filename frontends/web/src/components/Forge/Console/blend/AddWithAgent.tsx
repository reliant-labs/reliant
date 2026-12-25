// Copyright (c) 2026 Reliant Labs

/**
 * "Add a database with an agent": the agent action of a blended page that
 * has nothing to show (Data, Storage, Domains). It opens a new chat with the
 * addition written up (askReliantPrompt `add`), waiting for the reader to
 * send it, as DeployWithAgentButton does for a deploy.
 *
 * The chat is about ONE app, so across several it asks which first, as
 * ChooseAppMenu does for a create action; with one app shown it is a button.
 */

import { useEffect, useRef, useState } from "react";
import { Bot } from "lucide-react";

import Button from "@/components/forge-ui/button";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";

import { ProjectMark } from "../../../Layout/ProjectMark";
import { useAskReliant } from "../../Observability/AskReliant/AskReliant";
import type {
  AskEnv,
  AskResource,
} from "../../Observability/AskReliant/askReliantPrompt";
import type { SeveralApp } from "../severalProjects";

export const ADD_WITH_AGENT_LABEL: Record<AskResource, string> = {
  database: "Add a database with an agent",
  bucket: "Add a bucket with an agent",
  domain: "Add a domain with an agent",
};

export function AddWithAgent({
  resource,
  env,
  apps,
  variant = "primary",
}: {
  resource: AskResource;
  env: AskEnv;
  /** The apps it can add to; it asks which when there is more than one. */
  apps: readonly SeveralApp[];
  /** "outline" where the page already has its one primary action (Domains' Add domain). */
  variant?: "primary" | "outline";
}) {
  const only = apps.length === 1 ? apps[0] : undefined;
  // The app picked from the menu; `seq` starts the ask again when the same app is picked twice.
  const [picked, setPicked] = useState<{ app: string; seq: number } | null>(
    null,
  );
  const seq = useRef(0);
  const { ask, busy, dialog } = useAskReliant({
    forgeProject: only?.app ?? picked?.app,
  });
  // Asked after the render that carries the picked app, so the chat and the prompt are that app's.
  useEffect(() => {
    if (picked) void ask({ kind: "add", resource, env });
  }, [picked]); // eslint-disable-line react-hooks/exhaustive-deps -- once per pick, not when ask's identity changes

  const label = ADD_WITH_AGENT_LABEL[resource];
  const title = `Open a new chat with this written up for an agent. Nothing runs until you send it.`;
  const testId = `add-with-agent-${resource}`;
  if (apps.length <= 1) {
    return (
      <>
        <Button
          variant={variant}
          size="md"
          leftIcon={<Bot className="h-4 w-4" />}
          onClick={() => void ask({ kind: "add", resource, env })}
          loading={busy}
          disabled={!only}
          title={title}
          data-testid={testId}
        >
          {label}
        </Button>
        {dialog}
      </>
    );
  }
  return (
    <>
      <DropdownMenu
        label={`${label}: which app`}
        align="left"
        menuClassName="min-w-[13rem] max-h-80 overflow-y-auto"
        groups={[
          {
            label: "Which app?",
            items: apps.map((app) => ({
              label: app.name,
              icon: <ProjectMark name={app.name} id={app.key} />,
              hint: app.app !== app.name ? app.app : undefined,
              onClick: () => setPicked({ app: app.app, seq: ++seq.current }),
              testId: `${testId}-${app.app}`,
            })),
          },
        ]}
        trigger={(props) => (
          <Button
            {...props}
            variant={variant}
            size="md"
            leftIcon={<Bot className="h-4 w-4" />}
            loading={busy}
            title={title}
            data-testid={testId}
          >
            {label}
          </Button>
        )}
      />
      {dialog}
    </>
  );
}
