// Leave at least 400 points for the conversation, including its composer.
export function chatLayout(width: number) {
  const listWidth = Math.min(320, Math.max(256, Math.round(width * 0.34)));
  return { split: width - listWidth >= 400, listWidth };
}
