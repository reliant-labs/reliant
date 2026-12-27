// Copyright (c) 2026 Reliant Labs

/**
 * What the environments' releases declare (useDeclaredChanges), as the flag
 * pages use it: the declared keys nobody has created a flag for yet, listed as
 * off beside the flags, and what could not be read. "Declares no flags" and
 * "we don't know" are different answers and stay different: a control plane
 * without the list, a release that could not be read, and an environment the
 * reader may not see are each said in words.
 */

import { useCallback, useMemo } from "react";

import { useDeclaredChanges } from "@/hooks/changes-queries";
import type { Change, ChangeDeclaration, DeclaredEnvironment } from "@/services/controlPlane/changes/changesTypes";
import { changeErrorKind, describeChangeError } from "@/services/controlPlane/changes/errors";

/** A declared key with no flag yet: off, so everyone gets the code's default. */
export interface DeclaredFlag {
  key: string;
  environmentId: string;
  project: string;
  declaration: ChangeDeclaration;
  approvalRequired: boolean;
}

export interface DeclarationsEnv {
  id: string;
  /** How a note names it. */
  name: string;
}

const listed = (names: string[]) => new Intl.ListFormat("en", { type: "conjunction" }).format(names);

export function undraftedFlags(environments: readonly DeclaredEnvironment[], changes: readonly Change[]): DeclaredFlag[] {
  const drafted = new Set(changes.map((change) => `${change.environmentId}\n${change.key}`));
  return environments.flatMap((env) =>
    env.changes.flatMap(({ key, declaration, changeId }) =>
      declaration && !changeId && !drafted.has(`${env.environmentId}\n${key}`)
        ? [{ key, declaration, environmentId: env.environmentId, project: env.project, approvalRequired: env.approvalRequired }]
        : []
    )
  );
}

export function useDeclarations(envs: readonly DeclarationsEnv[]) {
  const query = useDeclaredChanges(envs.map((env) => env.id));
  const environments = useMemo(() => query.data ?? [], [query.data]);
  const byId = useMemo(() => new Map(environments.map((env) => [env.environmentId, env])), [environments]);
  const unavailable = !!query.error && changeErrorKind(query.error) === "not-available";

  /** Whether the environment's release declares the key; null when that could not be read. */
  const declares = useCallback(
    (environmentId: string, key: string): boolean | null => {
      const env = byId.get(environmentId);
      return query.error || !env || env.unreadable ? null : env.changes.some((change) => change.key === key);
    },
    [byId, query.error]
  );
  const unreadable = useCallback((environmentId: string) => byId.get(environmentId)?.unreadable ?? false, [byId]);

  /** What is not known about these environments, in words. Empty: every one was read. */
  const gaps = (environmentIds: ReadonlySet<string>): string[] => {
    const asked = envs.filter((env) => environmentIds.has(env.id));
    if (asked.length === 0 || query.isLoading) return [];
    if (unavailable) return ["This control plane can't list the flags your releases declare, so only flags someone has already created are shown."];
    if (query.error && !query.data) {
      return [`Couldn't read which flags your releases declare, so only flags someone has already created are shown. ${describeChangeError(query.error)}`];
    }
    const failed = asked.filter((env) => unreadable(env.id)).map((env) => env.name);
    const hidden = asked.filter((env) => !byId.has(env.id)).map((env) => env.name);
    return [
      ...(failed.length > 0 ? [`Couldn't read what's declared in ${listed(failed)}, so flags may be missing here.`] : []),
      ...(hidden.length > 0 ? [`You don't have access to what's declared in ${listed(hidden)}, so flags may be missing here.`] : []),
    ];
  };

  return { loading: query.isLoading, environments, declares, unreadable, gaps };
}
