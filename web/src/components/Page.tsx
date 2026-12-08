import type { ReactNode } from "react";

/**
 * Page is the shared frame for a routed page: padding, the lead sentence and the primary
 * action. It has no title because SiteHeader already names the page. The lead sentence
 * says what the page derived and from what, since the tower does not report reachability.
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
