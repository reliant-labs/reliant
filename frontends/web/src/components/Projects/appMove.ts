// Copyright (c) 2025 Reliant Labs

/**
 * Whether the server can move an app between projects
 * (ProjectService.SetAppProject). An older server answers Unimplemented; once
 * it has, every "Move to another project" in this session is hidden.
 */
import { Code, ConnectError } from "@connectrpc/connect";
import { create } from "zustand";

export const useAppMoveSupport = create<{ unsupported: boolean; markUnsupported: () => void }>((set) => ({
  unsupported: false,
  markUnsupported: () => set({ unsupported: true }),
}));

export function isUnimplemented(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.Unimplemented;
}
