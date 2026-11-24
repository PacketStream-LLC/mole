/**
 * sidebarOpenDefault recovers the rail's expanded/collapsed state from the cookie
 * that SidebarProvider writes on every toggle.
 *
 * shadcn's provider writes `sidebar_state` but never reads it: upstream the block
 * ships with a Next.js server layout that reads the cookie and feeds it back in as
 * `defaultOpen`. This console is a static SPA with no server render, so without this
 * the write is one-way and a collapsed rail springs back open on every reload.
 */
export function sidebarOpenDefault(): boolean {
  const match = document.cookie.match(/(?:^|;\s*)sidebar_state=(true|false)/);
  // Expanded is the honest default: the nav counts are only legible with labels.
  return match ? match[1] === "true" : true;
}
