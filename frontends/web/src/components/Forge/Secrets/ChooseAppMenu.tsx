// Copyright (c) 2026 Reliant Labs

/**
 * A blended page's create action (dev-docs/design/group-console.md: "Add
 * secret asks which app"): one button, then a small menu of the shown apps,
 * each opening that app's own flow. The flow itself stays the app's page,
 * opened alone: the shell's several scope leaves the URL (Console/blend/oneApp.tsx).
 */

import type { ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";

import { ProjectMark } from "../../Layout/ProjectMark";
import { OneAppLinks } from "../Console/blend/oneApp";
import type { SeveralApp } from "../Console/severalProjects";

export function ChooseAppMenu({
  label,
  apps,
  hrefOf,
  icon,
  testId,
  disabled,
  title,
}: {
  label: string;
  apps: readonly SeveralApp[];
  /** Where the flow is for `app`. */
  hrefOf: (app: SeveralApp) => string;
  icon?: ReactNode;
  testId: string;
  disabled?: boolean;
  title?: string;
}) {
  return (
    <OneAppLinks>
      <DropdownMenu
        label={`${label} in which app`}
        align="right"
        menuClassName="min-w-[13rem] max-h-80 overflow-y-auto"
        disabled={disabled || apps.length === 0}
        groups={[
          {
            label: "Which app?",
            items: apps.map((app) => ({
              label: app.name,
              icon: <ProjectMark name={app.name} id={app.key} />,
              hint: app.app !== app.name ? app.app : undefined,
              href: hrefOf(app),
              testId: `${testId}-${app.app}`,
            })),
          },
        ]}
        trigger={(props) => (
          <Button {...props} variant="primary" size="sm" leftIcon={icon} disabled={disabled || apps.length === 0} title={title} data-testid={testId}>
            {label}
          </Button>
        )}
      />
    </OneAppLinks>
  );
}
