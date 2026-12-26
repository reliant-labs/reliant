// Copyright (c) 2025 Reliant Labs

/**
 * "Make default": makes one of the user's machines the one work runs on when
 * it names none (DaemonRegistryService.SetDefaultDaemon). The generated
 * mutation invalidates the shared daemon list (hooks/daemon-registry-queries),
 * so every reader — the machine picker, Settings → Machines, the composer's
 * wake status — sees the new `isDefault` on its next render. "" clears it: new
 * chats then go to the least busy machine.
 */

import { useQueryClient } from "@tanstack/react-query";
import { toast } from "@/lib/toast-manager";
import { chatServiceKeys } from "./chat-service-hooks_gen";
import { useSetDefaultDaemon } from "./daemon-registry-service-hooks_gen";

export function useMakeDefaultMachine(): { makeDefault: (daemonId: string) => void; isPending: boolean } {
  const queryClient = useQueryClient();
  const mutation = useSetDefaultDaemon({
    // Where the next chat goes follows the default (hooks/useNewChatMachine).
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: chatServiceKeys.getNewChatMachine.all }),
    onError: (err) => void toast.error(err),
  });
  return {
    makeDefault: (daemonId: string) => mutation.mutate({ daemonId }),
    isPending: mutation.isPending,
  };
}
