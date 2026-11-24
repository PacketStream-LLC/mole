import type { ReactNode } from "react";

/**
 * Page is the shared frame for a routed page: one padding rhythm, one place for the
 * lead sentence and the primary action.
 *
 * The page is not titled here. SiteHeader already names it, and it stays on screen
 * when the page scrolls, so repeating the word directly beneath it would cost a line
 * and say nothing.
 *
 * The lead sentence is not decoration. Reachability here is derived rather than
 * reported, and each page uses it to say what it derived and from what -- otherwise
 * the operator has to trust a status word with no stated basis.
 */
export function Page({
  description,
  actions,
  children,
}: {
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-1 flex-col gap-4 p-4 md:gap-6 md:p-6">
      {(description || actions) && (
        <div className="flex flex-wrap items-start justify-between gap-3">
          {description && (
            <p className="text-muted-foreground max-w-2xl text-sm">{description}</p>
          )}
          {actions && (
            <div className="ml-auto flex shrink-0 items-center gap-2">{actions}</div>
          )}
        </div>
      )}
      {children}
    </div>
  );
}
