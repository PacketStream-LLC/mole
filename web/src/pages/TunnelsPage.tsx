import { PencilIcon, PlusIcon, TrashIcon, TriangleAlertIcon } from "lucide-react";
import { useMemo, useState } from "react";
import { Link } from "react-router-dom";

import { displayName, resolveAll, type Reach, type TunnelHealth } from "@/api/health";
import {
  useClients,
  useCreateTunnel,
  useDeleteTunnel,
  useServers,
  useTunnelConfig,
  useTunnels,
  useUpdateTunnel,
} from "@/api/hooks";
import { ConfirmButton } from "@/components/ConfirmButton";
import { DataTable, EmptyState, type Column } from "@/components/DataTable";
import { Filters, Segments, type SegmentOption } from "@/components/Filters";
import { Page } from "@/components/Page";
import { RowActions } from "@/components/RowActions";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { ReachStatus } from "./OverviewPage";
import { TunnelDialog } from "./TunnelDialog";

type Filter = "all" | Reach;

/**
 * TunnelsPage lists tunnels with their DERIVED reachability rather than the raw record.
 *
 * The tower stores a tunnel as a name, a mode and a client id; it publishes no health.
 * Showing those three fields as-is left the operator to look up the client id in a
 * different table to learn whether the tunnel worked. This page does that join and
 * shows the outcome, with the blocking reason on the row that has one.
 */
export function TunnelsPage() {
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<Filter>("all");

  // form is null when closed, "new" when adding, or the id of the tunnel being edited.
  const [form, setForm] = useState<string | "new" | null>(null);

  const tunnels = useTunnels(query);
  // Unfiltered on purpose: a tunnel's health depends on its own client, which the
  // operator's text filter should not be able to hide.
  const clients = useClients();
  const servers = useServers();
  const del = useDeleteTunnel();
  const create = useCreateTunnel();
  const update = useUpdateTunnel();
  // The target is not in the list response, so editing reads the tunnel's config.
  const editing = useTunnelConfig(form !== null && form !== "new" ? form : null);

  // Until clients and servers land, the join cannot attribute a cause; passing that
  // through keeps a first paint from blaming the wrong hop.
  const joined = !clients.isPending && !servers.isPending;

  const health = useMemo(
    () =>
      resolveAll(
        tunnels.data?.tunnels ?? [],
        clients.data?.clients ?? [],
        servers.data?.servers ?? [],
        joined,
      ),
    [tunnels.data, clients.data, servers.data, joined],
  );

  const counts = {
    all: health.length,
    reachable: health.filter((h) => h.reach === "reachable").length,
    unreachable: health.filter((h) => h.reach === "unreachable").length,
    unknown: health.filter((h) => h.reach === "unknown").length,
  };

  const rows = filter === "all" ? health : health.filter((h) => h.reach === filter);

  const segments: SegmentOption<Filter>[] = [
    { value: "all", label: "All", count: counts.all },
    { value: "unreachable", label: "Unreachable", count: counts.unreachable },
    { value: "reachable", label: "Reachable", count: counts.reachable },
  ];
  if (counts.unknown > 0) {
    segments.push({ value: "unknown", label: "Unverifiable", count: counts.unknown });
  }

  const columns: Column<TunnelHealth>[] = [
    {
      key: "name",
      header: "Tunnel",
      render: (h) => (
        <div className="flex flex-col gap-0.5">
          <span className="flex items-center gap-2 font-medium">
            <Link
              to={`/tunnels/${h.tunnel.id}`}
              className="underline-offset-4 hover:underline focus-visible:ring-ring/50 rounded-sm focus-visible:ring-[3px] focus-visible:outline-none"
            >
              {h.tunnel.name}
            </Link>
            <Badge variant="secondary" size="sm" className="font-mono md:hidden">
              {h.tunnel.mode}
            </Badge>
          </span>
          <span className="text-muted-foreground font-mono text-xs">{h.tunnel.id}</span>
          {/* The reason follows the name on a narrow viewport, where its own column
              cannot fit. Hidden on wide screens, which show the Blocking column. */}
          {h.reason && (
            <span className="text-muted-foreground mt-0.5 text-sm md:hidden">
              {h.reason}
            </span>
          )}
        </div>
      ),
    },
    {
      key: "reach",
      header: "Reachability",
      nowrap: true,
      render: (h) => <ReachStatus health={h} />,
    },
    {
      // A full sentence is too wide to keep as its own column on a phone, but it is
      // also the answer this page exists to give -- so it is not dropped, it moves
      // into the tunnel cell above. Here it is the wide-screen view.
      key: "why",
      header: "Blocking",
      optional: true,
      render: (h) =>
        h.reason ? (
          <span className="text-muted-foreground text-sm">{h.reason}</span>
        ) : (
          <span className="text-muted-foreground">—</span>
        ),
    },
    {
      key: "mode",
      header: "Mode",
      optional: true,
      nowrap: true,
      render: (h) => <span className="font-mono text-xs">{h.tunnel.mode}</span>,
    },
    {
      key: "client",
      header: "Client",
      optional: true,
      render: (h) => (
        <div className="flex flex-col gap-0.5">
          {/* Only linked when the client is visible to this caller. An `unknown` row's
              client is absent from the list, so the detail page would only be able to
              repeat that it cannot be seen. */}
          {h.client ? (
            <Link
              to={`/clients/${h.client.id}`}
              className="underline-offset-4 hover:underline focus-visible:ring-ring/50 rounded-sm focus-visible:ring-[3px] focus-visible:outline-none"
            >
              {displayName(h.client)}
            </Link>
          ) : null}
          <span className="text-muted-foreground font-mono text-xs">
            {h.tunnel.client_id}
          </span>
        </div>
      ),
    },
    {
      key: "actions",
      header: "",
      align: "end",
      render: (h) => (
        <RowActions
          secondary={[
            {
              label: "Edit",
              icon: <PencilIcon />,
              onSelect: () => setForm(h.tunnel.id),
            },
          ]}
          primary={
            <ConfirmButton
              label="Delete"
              icon={<TrashIcon data-icon="inline-start" />}
              title={`Delete tunnel ${h.tunnel.name}?`}
              description="The tower drops the record and stops pushing it to the client, so consumers can no longer reach it."
              confirmLabel="Delete tunnel"
              disabled={del.isPending}
              onConfirm={() => del.mutate(h.tunnel.id)}
            />
          }
        />
      ),
    },
  ];

  return (
    <Page description="Reachability is derived: a tunnel needs its client connected, and a relayed tunnel also needs a server able to carry it.">
      {del.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That tunnel was not deleted</AlertTitle>
          <AlertDescription>{del.error.message}</AlertDescription>
        </Alert>
      )}

      <TunnelDialog
        open={form === "new"}
        clients={clients.data?.clients ?? []}
        busy={create.isPending}
        error={create.error?.message}
        onSubmit={(values) => create.mutate(values, { onSuccess: () => setForm(null) })}
        onClose={() => {
          create.reset();
          setForm(null);
        }}
      />

      {/* The target is not in the list response, so the dialog opens on the click and
          shows its own loading state rather than waiting to appear. */}
      <TunnelDialog
        open={form !== null && form !== "new"}
        clients={clients.data?.clients ?? []}
        loading={editing.isPending && editing.error === null}
        loadError={editing.error?.message}
        initial={
          editing.data && {
            id: editing.data.id,
            name: editing.data.name,
            target: editing.data.target,
            mode: editing.data.mode,
            client_id: editing.data.client_id,
          }
        }
        busy={update.isPending}
        error={update.error?.message}
        onSubmit={(values) =>
          update.mutate(
            { id: form as string, name: values.name, target: values.target, mode: values.mode },
            { onSuccess: () => setForm(null) },
          )
        }
        onClose={() => {
          update.reset();
          setForm(null);
        }}
      />

      <Filters
        value={query}
        onChange={setQuery}
        placeholder="Search tunnels"
        label="Search tunnels by name"
        action={
          <Button onClick={() => setForm("new")}>
            <PlusIcon data-icon="inline-start" />
            Add tunnel
          </Button>
        }
      >
        <Segments
          value={filter}
          onChange={setFilter}
          options={segments}
          label="Filter by reachability"
        />
      </Filters>

      {/* The tower never exposes a tunnel's client-local target, so it is absent
          here by design rather than omitted for space. */}
      <DataTable
        columns={columns}
        rows={rows}
        rowKey={(h) => h.tunnel.id}
        isLoading={tunnels.isLoading || clients.isLoading || servers.isLoading}
        error={tunnels.error}
        filtered={query.trim() !== "" || filter !== "all"}
        empty={
          <EmptyState
            title="No tunnels exported"
            body="Add one here, or let a client report the tunnels it exports. Either way the tower holds the record and the client serves it."
          />
        }
      />
    </Page>
  );
}
