// Status renders one derived state as a word plus a distinctly shaped glyph. Colour only
// reinforces: the four glyph shapes stay distinguishable in greyscale and for operators
// who cannot separate red from green.
//
// The chip is reUI's Badge. Badge has no shape that varies by meaning, so the glyph is
// passed as its child.
import { Badge } from "@/components/reui/badge";
import { cn } from "@/lib/utils";

import { GlyphDown, GlyphIdle, GlyphUp, GlyphWarn } from "./icons";

export type Tone = "up" | "down" | "warn" | "idle";

const glyphs = {
  up: GlyphUp,
  down: GlyphDown,
  warn: GlyphWarn,
  idle: GlyphIdle,
} as const;

// Each tone maps to the reUI Badge variant aliased to the same status colour. `idle`
// asserts nothing, so it takes the neutral secondary chip.
const variants = {
  up: "success-light",
  down: "destructive-light",
  warn: "warning-light",
  idle: "secondary",
} as const;

export function Status({
  tone,
  children,
  className,
}: {
  tone: Tone;
  children: React.ReactNode;
  className?: string;
}) {
  const Glyph = glyphs[tone];
  return (
    <Badge
      variant={variants[tone]}
      size="lg"
      className={cn("gap-1.5 px-2", tone === "idle" && "text-muted-foreground", className)}
    >
      {/* An explicit size class opts the glyph out of Badge's `[&_svg]:size-3` rule,
          which would force a square box and shear the non-square glyphs. */}
      <Glyph className="size-2.5 shrink-0" />
      {children}
    </Badge>
  );
}
