import { getAuthTokenProvider } from "@/api/authProvider";
import { UserService } from "@/gen/controlplane/services/user/v1/user_pb";
import { getControlPlaneClient } from "@/services/controlPlane/client";

/**
 * Tell the control plane the address this person just added. It learns an
 * address from the token of a signed-in rpc, and a link that needed no
 * confirmation leaves the session's token without one. So: a fresh token
 * first, then a read with it. Until both are done, the action that was refused
 * for want of an email would be refused again.
 */
export async function syncLinkedEmail(): Promise<void> {
  if (!(await getAuthTokenProvider().refresh())) throw new Error("the session could not be refreshed");
  await getControlPlaneClient(UserService).getCurrentUser({});
}
