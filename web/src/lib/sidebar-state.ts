/**
 * sidebarOpenDefault reads the `sidebar_state` cookie that SidebarProvider writes on
 * every toggle. shadcn expects a server layout to read it back; this SPA has none, so
 * without this a collapsed rail reopens on every reload.
 */
export function sidebarOpenDefault(): boolean {
  const match = document.cookie.match(/(?:^|;\s*)sidebar_state=(true|false)/);
  // Expanded by default: the nav counts are only legible with labels.
  return match ? match[1] === "true" : true;
}
