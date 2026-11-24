import {
  ChevronsUpDownIcon,
  GaugeIcon,
  KeyRoundIcon,
  LaptopIcon,
  LogOutIcon,
  RadioTowerIcon,
  ServerIcon,
  UsersIcon,
  WaypointsIcon,
} from "lucide-react";
import type * as React from "react";
import { NavLink, useLocation } from "react-router-dom";

import { resolveAll, summarize } from "@/api/health";
import { useClients, useServers, useTowerInfo, useTunnels } from "@/api/hooks";
import { towerHost } from "@/api/tower";
import { useAuth } from "@/auth/AuthContext";
import { Badge } from "@/components/reui/badge";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar";

interface NavEntry {
  title: string;
  url: string;
  icon: React.ElementType;
  /** Shown only when non-zero, so any number in the nav means something needs attention. */
  count?: number;
}

export function AppSidebar({ ...props }: React.ComponentProps<typeof Sidebar>) {
  const info = useTowerInfo();

  // The shell reads the same three lists the pages do. React Query dedupes them
  // against the pages' own hooks, so the nav counts cost no extra requests.
  const tunnels = useTunnels();
  const clients = useClients();
  const servers = useServers();

  const health = resolveAll(
    tunnels.data?.tunnels ?? [],
    clients.data?.clients ?? [],
    servers.data?.servers ?? [],
    !clients.isPending && !servers.isPending,
  );
  const mesh = summarize(health, clients.data?.clients ?? [], servers.data?.servers ?? []);

  const mesh_nav: NavEntry[] = [
    { title: "Overview", url: "/", icon: GaugeIcon },
    { title: "Tunnels", url: "/tunnels", icon: WaypointsIcon, count: mesh.unreachable },
    {
      title: "Clients",
      url: "/clients",
      icon: LaptopIcon,
      count: mesh.clientsTotal - mesh.clientsOnline,
    },
    {
      title: "Servers",
      url: "/servers",
      icon: ServerIcon,
      count: mesh.serversTotal - mesh.serversUsable,
    },
  ];

  // Only offered when this tower owns its accounts AND the caller may administer
  // them, so the link never leads somewhere the caller cannot act.
  const access: NavEntry[] = [];
  if (info.data?.user_management === true && info.data?.account_admin === true) {
    access.push({ title: "Users", url: "/users", icon: UsersIcon });
  }
  if (info.data?.token_management === true && info.data?.token_admin === true) {
    access.push({ title: "Tokens", url: "/tokens", icon: KeyRoundIcon });
  }

  return (
    <Sidebar collapsible="icon" {...props}>
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton
              asChild
              size="lg"
              tooltip="mole tower"
              className="data-[slot=sidebar-menu-button]:p-1.5!"
            >
              <NavLink to="/">
                <RadioTowerIcon className="size-5!" />
                <div className="grid flex-1 text-left leading-tight">
                  <span className="truncate text-base font-semibold">mole tower</span>
                  <span className="text-muted-foreground truncate text-xs">
                    {towerHost(info.data?.external_url)}
                  </span>
                </div>
              </NavLink>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>

      <SidebarContent>
        <NavGroup label="Mesh" items={mesh_nav} />
        {access.length > 0 && <NavGroup label="Access" items={access} />}
      </SidebarContent>

      <SidebarFooter>
        <AccountMenu
          userID={info.data?.user_id}
          profile={info.data?.profile}
          admin={info.data?.admin === true}
        />
      </SidebarFooter>
    </Sidebar>
  );
}

/**
 * NavGroup shows a count only when it is non-zero, so a healthy mesh has a quiet nav
 * and any number in it means something needs attention.
 */
function NavGroup({ label, items }: { label: string; items: NavEntry[] }) {
  const { pathname } = useLocation();

  return (
    <SidebarGroup>
      <SidebarGroupLabel>{label}</SidebarGroupLabel>
      <SidebarGroupContent>
        <SidebarMenu>
          {items.map((item) => {
            // Overview owns "/" exactly; the others own their subtree.
            const active = item.url === "/" ? pathname === "/" : pathname.startsWith(item.url);
            const count = item.count ?? 0;

            return (
              <SidebarMenuItem key={item.url}>
                <SidebarMenuButton asChild isActive={active} tooltip={item.title}>
                  <NavLink to={item.url}>
                    <item.icon />
                    <span>{item.title}</span>
                  </NavLink>
                </SidebarMenuButton>
                {count > 0 && (
                  <>
                    <SidebarMenuBadge className="text-down">
                      {count}
                      <span className="sr-only"> needing attention</span>
                    </SidebarMenuBadge>
                    {/* The badge cannot fit once the rail is icon-width, but the fact
                        that something needs attention still has to survive: the count
                        degrades to a dot rather than disappearing with the label. */}
                    <span
                      aria-hidden
                      className="bg-down pointer-events-none absolute top-1.5 right-1.5 hidden size-2 rounded-full group-data-[collapsible=icon]:block"
                    />
                  </>
                )}
              </SidebarMenuItem>
            );
          })}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  );
}

interface AccountProfile {
  display_name?: string;
  username?: string;
  email?: string;
  picture_url?: string;
}

function accountInitials(identity: string): string {
  const identityParts = identity
    .trim()
    .replace(/^@/, "")
    .split(/[\s._@-]+/u)
    .filter(Boolean);
  const [firstIdentityPart = "", secondIdentityPart = ""] = identityParts;
  if (secondIdentityPart) {
    return `${Array.from(firstIdentityPart)[0] ?? ""}${Array.from(secondIdentityPart)[0] ?? ""}`.toUpperCase();
  }

  return Array.from(firstIdentityPart).slice(0, 2).join("").toUpperCase() || "AS";
}

function AccountMenu({
  userID,
  profile,
  admin,
}: {
  userID?: string;
  profile?: AccountProfile;
  admin: boolean;
}) {
  const { signOut } = useAuth();
  const { isMobile, state } = useSidebar();
  const displayName = profile?.display_name?.trim();
  const username = profile?.username?.trim();
  const email = profile?.email?.trim();
  const pictureURL = profile?.picture_url?.trim();
  const normalizedUserID = userID?.trim();
  const primaryIdentity =
    displayName || username || email || normalizedUserID || "Authenticated session";
  const secondaryIdentity =
    username && username !== primaryIdentity
      ? `@${username}`
      : email && email !== primaryIdentity
        ? email
        : undefined;
  const menuSide = isMobile || state === "collapsed" ? "right" : "top";
  const menuAlign = menuSide === "top" ? "end" : "start";
  const initials = accountInitials(primaryIdentity);

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <SidebarMenuButton size="lg" tooltip="Account">
              <Avatar className="size-8 rounded-lg">
                {pictureURL && <AvatarImage src={pictureURL} alt="" className="rounded-lg" />}
                <AvatarFallback aria-hidden className="rounded-lg">
                  {initials}
                </AvatarFallback>
              </Avatar>
              <span className="min-w-0 flex-1 text-left leading-tight">
                <span className="block truncate font-medium" title={primaryIdentity}>
                  {primaryIdentity}
                </span>
                {secondaryIdentity && (
                  <span
                    className="text-muted-foreground block truncate text-xs"
                    title={secondaryIdentity}
                  >
                    {secondaryIdentity}
                  </span>
                )}
              </span>
              <ChevronsUpDownIcon className="ml-auto" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            side={menuSide}
            align={menuAlign}
            sideOffset={8}
            className="w-64 max-w-[calc(100vw-1rem)]"
          >
            <DropdownMenuGroup>
              <DropdownMenuLabel className="flex min-w-0 items-center gap-2">
                <span className="min-w-0 flex-1 leading-tight">
                  <span className="block truncate" title={primaryIdentity}>
                    {primaryIdentity}
                  </span>
                  {secondaryIdentity && (
                    <span
                      className="text-muted-foreground mt-0.5 block truncate text-xs font-normal"
                      title={secondaryIdentity}
                    >
                      {secondaryIdentity}
                    </span>
                  )}
                </span>
                {admin && (
                  <Badge variant="warning-light" size="sm" className="shrink-0">
                    admin
                  </Badge>
                )}
              </DropdownMenuLabel>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuItem variant="destructive" onSelect={signOut}>
                <LogOutIcon />
                <span>Sign out</span>
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  );
}
