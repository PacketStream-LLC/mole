import { useLocation } from "react-router-dom";

import { ProviderSettings } from "@/components/ProviderSettings";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";

const titles: Record<string, string> = {
  "/": "Overview",
  "/tunnels": "Tunnels",
  "/clients": "Clients",
  "/servers": "Servers",
  "/users": "Users",
  "/tokens": "Tokens",
};

/**
 * titleFor names the current page, keeping a detail route under its section's name.
 *
 * A detail page's own subject is already the first heading on the page, so repeating
 * it here would say it twice; what the header adds is where you are, which is the
 * section. Falling back to the section also means a new detail route cannot silently
 * render an untitled header.
 */
function titleFor(pathname: string): string {
  const exact = titles[pathname];
  if (exact) return exact;

  const section = `/${pathname.split("/")[1] ?? ""}`;
  return titles[section] ?? "mole tower";
}

/**
 * SiteHeader carries the sidebar trigger, the current page's name, and the scope
 * control.
 *
 * The scope belongs here rather than in the sidebar because it changes what every
 * page below it is showing -- a scope that looked like one more nav item would hide
 * that. It renders nothing on a deployment that does not use one.
 */
export function SiteHeader() {
  const { pathname } = useLocation();
  const title = titleFor(pathname);

  return (
    <header className="bg-background/95 supports-[backdrop-filter]:bg-background/80 sticky top-0 z-10 flex h-(--header-height) shrink-0 items-center gap-2 border-b backdrop-blur transition-[width,height] ease-linear">
      <div className="flex w-full items-center gap-1 px-4 lg:gap-2 lg:px-6">
        <SidebarTrigger className="-ml-1" />
        <Separator orientation="vertical" className="mx-2 data-[orientation=vertical]:h-4" />
        <h1 className="text-base font-medium">{title}</h1>
        <div className="ml-auto">
          <ProviderSettings />
        </div>
      </div>
    </header>
  );
}
