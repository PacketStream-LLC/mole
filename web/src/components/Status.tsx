// Status renders one derived state as a word plus a distinctly shaped glyph.
//
// Colour is a reinforcement here, never the signal. Four different glyph geometries
// mean the states stay distinguishable in greyscale, at a glance across a room, and
// for an operator who cannot separate red from green -- which matters more in this
// product than most, since telling "up" from "down" IS the task.
//
// The chip itself is now reUI's Badge in its `-light` semantic variants: that is the
// reUI counterpart to the hand-rolled tinted pill this used to be, so status colour is
// themed by the same tokens as every other badge on the surface. What Badge does NOT
// carry is a fourth "connected but unusable" state, nor a shape that varies by meaning
// -- so the glyph stays, supplied as the child Badge renders beside the label.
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

// Each tone maps to the reUI Badge variant whose hue the console already aliases to
// this status colour, so a glyph and its chip never disagree. `idle` has no reUI state
// of its own -- nothing is being asserted -- so it takes the neutral secondary chip.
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
          which would otherwise force a square box and shear the non-square glyphs.
          SVG preserves each glyph's aspect ratio within this box. */}
      <Glyph className="size-2.5 shrink-0" />
      {children}
    </Badge>
  );
}
