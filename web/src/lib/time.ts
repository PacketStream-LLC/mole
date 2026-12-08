/** relativeTime renders a timestamp as "4m ago", which compares across rows at a glance. */
export function relativeTime(iso: string): string {
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return "—";

  const seconds = Math.round((Date.now() - then) / 1000);
  if (seconds < 45) return "just now";

  const minutes = seconds / 60;
  if (minutes < 60) return `${Math.round(minutes)}m ago`;

  const hours = minutes / 60;
  if (hours < 24) return `${Math.round(hours)}h ago`;

  const days = hours / 24;
  if (days < 365) return `${Math.round(days)}d ago`;

  return `${Math.round(days / 365)}y ago`;
}

/** absoluteTime spells a timestamp out in full, for correlating against a log line. */
export function absoluteTime(iso: string): string {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return "—";
  return at.toLocaleString();
}

/**
 * untilTime phrases a deadline forwards: "in 4m", or "expired" once it has passed.
 * relativeTime would render an upcoming deadline as a negative age.
 */
export function untilTime(iso: string): string {
  const at = new Date(iso).getTime();
  if (Number.isNaN(at)) return "—";

  const seconds = Math.round((at - Date.now()) / 1000);
  if (seconds <= 0) return "expired";
  if (seconds < 60) return `in ${seconds}s`;

  const minutes = seconds / 60;
  if (minutes < 60) return `in ${Math.round(minutes)}m`;

  const hours = minutes / 60;
  if (hours < 24) return `in ${Math.round(hours)}h`;

  return `in ${Math.round(hours / 24)}d`;
}

/** hasLapsed reports whether a deadline is already in the past. */
export function hasLapsed(iso: string): boolean {
  const at = new Date(iso).getTime();
  return !Number.isNaN(at) && at <= Date.now();
}
