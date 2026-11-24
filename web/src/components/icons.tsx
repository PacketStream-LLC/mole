// Status glyphs, drawn here rather than pulled from a set.
//
// These four have a job no generic icon set does: each state must be told apart by
// SHAPE alone, because colour is not available to every operator or every screen. A
// filled disc, a hollow ring, a triangle and a dash are distinguishable in greyscale;
// four coloured dots are not.
//
// Everything else the console needs -- nav, actions, verdict marks -- now comes from
// lucide, which arrived with the shadcn primitives. Hand-drawing those bought nothing
// once the dependency was already present.

interface IconProps {
  /** Rendered size in px. */
  size?: number;
  className?: string;
}

/** Reachable: a filled disc. The only solid glyph, so "fine" reads instantly. */
export function GlyphUp({ size = 8, className }: IconProps) {
  return (
    <svg width={size} height={size} viewBox="0 0 8 8" aria-hidden className={className}>
      <circle cx="4" cy="4" r="4" fill="currentColor" />
    </svg>
  );
}

/** Unreachable: a triangle, the one glyph with corners. */
export function GlyphDown({ size = 9, className }: IconProps) {
  return (
    <svg width={size} height={size} viewBox="0 0 10 9" aria-hidden className={className}>
      <path d="M5 0.5 9.5 8.5H0.5z" fill="currentColor" />
    </svg>
  );
}

/** Degraded: a hollow ring. Present but not solid. */
export function GlyphWarn({ size = 8, className }: IconProps) {
  return (
    <svg width={size} height={size} viewBox="0 0 8 8" aria-hidden className={className}>
      <circle cx="4" cy="4" r="3.1" fill="none" stroke="currentColor" strokeWidth="1.8" />
    </svg>
  );
}

/** Unknown or offline: a dash. Nothing is being asserted. */
export function GlyphIdle({ size = 8, className }: IconProps) {
  return (
    <svg width={size} height={size} viewBox="0 0 8 8" aria-hidden className={className}>
      <rect x="0" y="3.1" width="8" height="1.8" rx="0.9" fill="currentColor" />
    </svg>
  );
}
