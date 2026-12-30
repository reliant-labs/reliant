import { CLOUD_PREVIEW } from "./auth/cloud";
import { PERSON_MODE } from "./auth/person";
import { chatWebOrigin } from "./chat-action-link";

// forge:lint-disable-next-line forgeconv-frontend-process-env: These public origins are fixed in the native build.
const configuredOrigin = process.env.EXPO_PUBLIC_RELIANT_WEB_URL;
// forge:lint-disable-next-line forgeconv-frontend-process-env: Only the pinned hosted API may select the hosted web origin.
const apiUrl = process.env.EXPO_PUBLIC_API_URL;

export const webBaseUrl = chatWebOrigin(configuredOrigin, apiUrl, PERSON_MODE || CLOUD_PREVIEW);
