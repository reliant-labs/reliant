const HOSTED_API_ORIGIN = "https://api.reliantapi.com";
const HOSTED_WEB_ORIGIN = "https://app.reliantlabs.io";

/** Local and self-hosted builds do not infer a web host. */
export function chatWebOrigin(
  configuredOrigin: string | undefined,
  apiUrl: string | undefined,
  hostedAuth: boolean,
): string | undefined {
  return (
    configuredOrigin ??
    (hostedAuth && apiUrl?.replace(/\/+$/, "") === HOSTED_API_ORIGIN
      ? HOSTED_WEB_ORIGIN
      : undefined)
  );
}

/** Only a trusted first-party or explicitly configured web origin may receive a chat identifier. */
export function chatWebUrl(base: string | undefined, chatId: string): string | undefined {
  if (
    !base ||
    !chatId ||
    chatId === "." ||
    chatId === ".." ||
    !/^https?:\/\/[^/?#\\\s]+\/?$/i.test(base)
  )
    return undefined;
  try {
    const url = new URL(base);
    if (url.username || url.password || url.pathname !== "/" || url.search || url.hash)
      return undefined;
    if (
      url.protocol !== "https:" &&
      !(
        url.protocol === "http:" &&
        (url.hostname === "localhost" || url.hostname === "127.0.0.1" || url.hostname === "[::1]")
      )
    )
      return undefined;
    return `${url.origin}/m/chats/${encodeURIComponent(chatId)}`;
  } catch {
    return undefined;
  }
}
