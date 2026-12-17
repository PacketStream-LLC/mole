import { PlayIcon, TrashIcon, TriangleAlertIcon, WrenchIcon } from "lucide-react";
import { useState } from "react";

import { RELAYED, takesIngress } from "@/api/health";
import {
  useDeleteServer,
  useServers,
  useSetServerMaintenance,
  useSetZeroRating,
  useTowerInfo,
  useTunnels,
} from "@/api/hooks";
import { towerURL } from "@/api/tower";
import type { ServerInfo as Server } from "@/api/types";
import { ConfirmButton } from "@/components/ConfirmButton";
import { DataTable, EmptyState, type Column } from "@/components/DataTable";
import { Filters } from "@/components/Filters";
import { Page } from "@/components/Page";
import { Status } from "@/components/Status";
import { publicServerWarning, ZeroRatingButton } from "@/components/ZeroRatingButton";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";

/**
 * ServersPage lists the mesh servers that carry relayed tunnels. A server that is
 * connected but advertising no endpoint cannot carry anything, so it shows as degraded.
 */
export function ServersPage() {
  const [query, setQuery] = useState("");

  const servers = useServers(query);
  const info = useTowerInfo();
  // Relayed tunnels are what depend on these servers, so the page counts them.
  const tunnels = useTunnels();
  const del = useDeleteServer();
  const maintenance = useSetServerMaintenance();
  const zeroRating = useSetZeroRating();

  const isAdmin = info.data?.admin === true;
  const showOwner = isAdmin;

  const all = servers.data?.servers ?? [];
  const relayedCount = (tunnels.data?.tunnels ?? []).filter((t) => t.mode === RELAYED).length;
  const usable = all.filter(takesIngress).length;

  const columns: Column<Server>[] = [
    {
      key: "name",
      header: "Server",
      render: (s) => (
        <div className="flex flex-col gap-0.5">
          <span className="flex flex-wrap items-center gap-2 font-medium">
            {s.name?.trim() || "unnamed"}
            {s.zero_rated && (
              <Badge variant="secondary" size="sm">
                zero-rated
              </Badge>
            )}
          </span>
          <span className="text-muted-foreground font-mono text-xs">{s.id}</span>
        </div>
      ),
    },
    {
      key: "status",
      header: "Carrier capability",
      nowrap: true,
      render: (s) => {
        if (s.maintenance) return <Status tone="idle">Maintenance</Status>;
        if (!s.connected) return <Status tone="down">Offline</Status>;
        if ((s.endpoints?.length ?? 0) === 0) return <Status tone="warn">No endpoint</Status>;
        if (s.draining) return <Status tone="idle">Draining</Status>;
        // It forwards inside the mesh, but no client is given it.
        if (!s.allow_ingress) return <Status tone="idle">No ingress</Status>;
        return <Status tone="up">Ready</Status>;
      },
    },
    {
      key: "endpoints",
      header: "Endpoints",
      // A server advertises one endpoint per open transport, and the transport is what
      // a consumer matches on.
      render: (s) =>
        s.endpoints?.length ? (
          <ul className="flex flex-col gap-1">
            {s.endpoints.map((ep) => (
              <li
                key={`${ep.transport}|${ep.address}`}
                className="flex flex-wrap items-center gap-1.5"
              >
                <Badge variant="outline" size="sm" className="font-mono">
                  {ep.transport}
                </Badge>
                <span className="font-mono text-xs">{ep.address}</span>
              </li>
            ))}
          </ul>
        ) : s.connected ? (
          <span className="text-muted-foreground text-sm">
            Connected but advertising none, so it cannot carry a tunnel.
          </span>
        ) : (
          <span className="text-muted-foreground">—</span>
        ),
    },
    ...(showOwner
      ? [
          {
            key: "owner",
            header: "Owner",
            optional: true,
            render: (s: Server) => (
              <span className="text-muted-foreground font-mono text-xs">
                {s.owner_id ?? "—"}
              </span>
            ),
          },
        ]
      : []),
    {
      key: "actions",
      header: "",
      align: "end",
      render: (s) => (
        <div className="flex flex-wrap justify-end gap-2">
          {isAdmin && (
            <ZeroRatingButton
              subject={`server ${s.name || s.id}`}
              covers="this server carries"
              zeroRated={s.zero_rated === true}
              warning={publicServerWarning(s)}
              disabled={zeroRating.isPending}
              onChange={(on) => zeroRating.mutate({ on, kind: "server", id: s.id })}
            />
          )}
          {isAdmin &&
            (s.maintenance ? (
              <Button
                variant="outline"
                size="sm"
                disabled={maintenance.isPending}
                onClick={() => maintenance.mutate({ id: s.id, maintenance: false })}
              >
                <PlayIcon data-icon="inline-start" />
                Resume
              </Button>
            ) : (
              <ConfirmButton
                label="Maintenance"
                icon={<WrenchIcon data-icon="inline-start" />}
                title={`Put server ${s.name || s.id} into maintenance?`}
                description="Every client attached to it is evicted and re-attaches to another server. Open sessions through it are cut. It stays out of service, even across reconnects, until you resume it."
                confirmLabel="Evict and hold"
                disabled={maintenance.isPending}
                onConfirm={() => maintenance.mutate({ id: s.id, maintenance: true })}
              />
            ))}
          <ConfirmButton
            label="Delete"
            icon={<TrashIcon data-icon="inline-start" />}
            title={`Delete server ${s.name || s.id}?`}
            description="Relayed tunnels may lose their carrier. It registers again the next time the server connects."
            confirmLabel="Delete server"
            disabled={del.isPending}
            onConfirm={() => del.mutate(s.id)}
          />
        </div>
      ),
    },
  ];

  return (
    <Page
      description="The mesh backbone. A relayed tunnel is carried by one of these, so it must be connected and advertising an endpoint a consumer can dial."
    >
      {del.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That server was not deleted</AlertTitle>
          <AlertDescription>{del.error.message}</AlertDescription>
        </Alert>
      )}

      {maintenance.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>The maintenance change did not apply</AlertTitle>
          <AlertDescription>{maintenance.error.message}</AlertDescription>
        </Alert>
      )}

      {zeroRating.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>The zero-rating change did not apply</AlertTitle>
          <AlertDescription>{zeroRating.error.message}</AlertDescription>
        </Alert>
      )}

      {maintenance.data?.maintenance && (
        <Alert>
          <WrenchIcon />
          <AlertTitle>Server {maintenance.data.server_id} is in maintenance</AlertTitle>
          <AlertDescription>
            Evicted {maintenance.data.evicted_clients} attached{" "}
            {maintenance.data.evicted_clients === 1 ? "client" : "clients"}.
          </AlertDescription>
        </Alert>
      )}

      {relayedCount > 0 && usable === 0 && all.length > 0 && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>No server here can carry a relayed tunnel</AlertTitle>
          <AlertDescription>
            {relayedCount} relayed {relayedCount === 1 ? "tunnel is" : "tunnels are"} waiting
            on a carrier. A server needs both a control connection and at least one
            advertised endpoint.
          </AlertDescription>
        </Alert>
      )}

      <Filters
        value={query}
        onChange={setQuery}
        placeholder="Search servers"
        label="Search servers by name"
      />

      <DataTable
        columns={columns}
        rows={all}
        rowKey={(s) => s.id}
        isLoading={servers.isLoading}
        error={servers.error}
        filtered={query.trim() !== ""}
        empty={
          <EmptyState
            title="No servers registered"
            body="Direct tunnels work without one. A relayed tunnel needs a server to carry its bytes, and registers when the server connects."
            hint={`mole-server server --tower ${towerURL(info.data?.external_url)}`}
          />
        }
      />
    </Page>
  );
}
