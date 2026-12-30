// Expo Device reports the host architecture in the simulator. Match the Duo's
// two simulator display sizes there, never use geometry to identify real devices.
export function isDuoDisplay(
  modelId: string | null,
  isDevice: boolean,
  width: number,
  height: number,
) {
  if (modelId === "iPhone19,4") return true;
  if (isDevice) return false;
  const short = Math.min(width, height);
  const long = Math.max(width, height);
  return (
    (Math.abs(short - 466) < 2 && Math.abs(long - 678) < 2) ||
    (Math.abs(short - 669) < 2 && Math.abs(long - 951) < 2)
  );
}

// Leave at least 400 points for the conversation, including its composer.
export function chatLayout(width: number) {
  const preferred = Math.min(320, Math.max(240, Math.round(width * 0.34)));
  // The unfolded Duo is 669 pt before insets. Let its rail give up a few
  // points before collapsing to one pane, but keep a usable reading width.
  const split = width >= 640;
  return { split, listWidth: split ? Math.min(preferred, width - 400) : preferred };
}
