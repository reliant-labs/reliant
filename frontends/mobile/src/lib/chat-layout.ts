// Leave at least 400 points for the conversation, including its composer.
export function chatLayout(width: number) {
  const preferred = Math.min(320, Math.max(240, Math.round(width * 0.34)));
  // The unfolded Duo is 669 pt before insets. Let its rail give up a few
  // points before collapsing to one pane, but keep a usable reading width.
  const split = width >= 640;
  return { split, listWidth: split ? Math.min(preferred, width - 400) : preferred };
}
