// Whether a scrolling pane (the live feed, the console) should stick to the
// bottom when new lines arrive. Pure: takes the measurements, not the element.

/** Within this many pixels of the bottom counts as "at the bottom". */
export const STICK_THRESHOLD = 24;

/** True when the pane is scrolled to (or within `threshold` of) its end, or does not scroll at all. */
export function isAtBottom({ scrollTop, scrollHeight, clientHeight }, threshold = STICK_THRESHOLD) {
  if (![scrollTop, scrollHeight, clientHeight].every((n) => typeof n === 'number' && Number.isFinite(n))) return true;
  return scrollHeight - clientHeight - scrollTop <= threshold;
}

/**
 * The decision after new content: stick (scroll to the end) when the operator
 * was at the bottom before it arrived; otherwise leave the position alone and
 * offer "jump to latest".
 */
export function stickDecision(before, threshold = STICK_THRESHOLD) {
  const stick = isAtBottom(before, threshold);
  return { stick, showJump: !stick };
}
