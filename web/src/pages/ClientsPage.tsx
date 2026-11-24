import { TrashIcon, TriangleAlertIcon } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router-dom";

import { useClients, useDeleteClient, useTowerInfo } from "@/api/hooks";
import { towerURL } from "@/api/tower";
import type { ClientInfo as Client } from "@/api/types";
import { ConfirmButton } from "@/components/ConfirmButton";
import { DataTable, EmptyState, type Column } from "@/components/DataTable";
import { Filters, Segments } from "@/components/Filters";
import { Page } from "@/components/Page";
import { Status } from "@/components/Status";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { relativeTime } from "@/lib/time";

/**
 * ClientsPage lists the edge machines that export tunnels.
 *
 * The connection state is the load-bearing column: an offline client takes every
 * tunnel it exports down with it, so the row says how many that is rather than
 * leaving the operator to count them on another page.
 */
export function ClientsPage() {
  const [query, setQuery] = useState("");
  const [scope, setScope] = useState<"all" | "offline">("all");

  const clients = useClients(query);
  const info = useTowerInfo();
  const del = useDeleteClient();

  // The owner column is only meaningful for a caller who can see across owners; the
  // API omits it otherwise, so showing it would render an empty column.
  const showOwner = info.data?.admin === true;

  const all = clients.data?.clients ?? [];
  const rows = scope === "offline" ? all.filter((c) => !c.connected) : all;
  const offline = all.filter((c) => !c.connected).length;

  const columns: Column<Client>[] = [
    {
      key: "name",
      header: "Client",
      render: (c) => (
        <div className="flex flex-col gap-0.5">
          {/* The name is the link: it is the widest target in the row and the thing an
              operator is already reading, so it does not need a separate affordance. */}
          <Link
            to={`/clients/${c.id}`}
            className="font-medium underline-offset-4 hover:underline focus-visible:ring-ring/50 focus-visible:ring-[3px] focus-visible:outline-none rounded-sm"
          >
            {c.name?.trim() || "unnamed"}
          </Link>
          <span className="text-muted-foreground font-mono text-xs">{c.id}</span>
          {/* The tunnel consequence folds under the name on a phone. It states a
              state, not context, so it is folded rather than dropped. */}
          <span className="text-muted-foreground mt-0.5 text-sm md:hidden">
            {tunnelConsequence(c)}
          </span>
        </div>
      ),
    },
    {
      key: "status",
      header: "Connection",
      nowrap: true,
      render: (c) =>
        c.connected ? (
          <Status tone="up">Connected</Status>
        ) : (
          <Status tone="down">Offline</Status>
        ),
    },
    {
      key: "tunnels",
      header: "Tunnels",
      optional: true,
      nowrap: true,
      // An offline client's tunnels are all unreachable, so the count is stated as
      // consequence rather than as a bare number.
      render: (c) =>
        c.tunnel_count === 0 ? (
          <span className="text-muted-foreground">none</span>
        ) : c.connected ? (
          <span>{c.tunnel_count}</span>
        ) : (
          <span className="text-down">{c.tunnel_count} unreachable</span>
        ),
    },
    ...(showOwner
      ? [
          {
            key: "owner",
            header: "Owner",
            optional: true,
            render: (c: Client) => (
              <span className="text-muted-foreground font-mono text-xs">
                {c.owner_id ?? "—"}
              </span>
            ),
          },
        ]
      : []),
    {
      key: "seen",
      header: "Updated",
      optional: true,
      secondary: true,
      nowrap: true,
      render: (c) => (
        <span className="text-muted-foreground text-sm">{relativeTime(c.updated_at)}</span>
      ),
    },
    {
      key: "actions",
      header: "",
      align: "end",
      render: (c) => (
        <div className="flex justify-end">
          <ConfirmButton
            label="Delete"
            icon={<TrashIcon data-icon="inline-start" />}
            title={`Delete client ${c.name || c.id}?`}
            // Deleting a client also removes its tunnels, so the confirmation says so.
            description={
              c.tunnel_count > 0
                ? `This also removes the ${c.tunnel_count} ${
                    c.tunnel_count === 1 ? "tunnel" : "tunnels"
                  } it exports, so consumers can no longer reach them.`
                : "It registers again the next time it connects."
            }
            confirmLabel="Delete client"
            disabled={del.isPending}
            onConfirm={() => del.mutate(c.id)}
          />
        </div>
      ),
    },
  ];

  return (
    <Page
      description="Edge machines that export tunnels. A client must hold a control connection for anything it exports to be reachable."
    >
      {del.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That client was not deleted</AlertTitle>
          <AlertDescription>{del.error.message}</AlertDescription>
        </Alert>
      )}

      <Filters
        value={query}
        onChange={setQuery}
        placeholder="Search clients"
        label="Search clients by name"
      >
        {offline > 0 && (
          <Segments
            value={scope}
            onChange={setScope}
            label="Filter by connection"
            options={[
              { value: "all", label: "All", count: all.length },
              { value: "offline", label: "Offline", count: offline },
            ]}
          />
        )}
      </Filters>

      <DataTable
        columns={columns}
        rows={rows}
        rowKey={(c) => c.id}
        isLoading={clients.isLoading}
        error={clients.error}
        filtered={query.trim() !== "" || scope === "offline"}
        empty={
          <EmptyState
            title="No clients registered"
            body="A client registers with this tower the first time it connects."
            hint={`mole login --tower ${towerURL(info.data?.external_url)}`}
          />
        }
      />
    </Page>
  );
}

/** tunnelConsequence phrases the tunnel count as its effect, for the folded line. */
function tunnelConsequence(c: Client): string {
  if (c.tunnel_count === 0) return "Exports no tunnels.";
  const plural = c.tunnel_count === 1 ? "tunnel" : "tunnels";
  return c.connected
    ? `Exports ${c.tunnel_count} ${plural}.`
    : `${c.tunnel_count} ${plural} unreachable while it is offline.`;
}
