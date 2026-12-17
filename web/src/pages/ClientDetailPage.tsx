import { ArrowLeftIcon, PencilIcon, PlusIcon, TrashIcon, TriangleAlertIcon } from "lucide-react";
import { useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";

import { modeLabel, resolveAll, type TunnelHealth } from "@/api/health";
import {
  useClients,
  useCreateTunnel,
  useDeleteClient,
  useDeleteTunnel,
  useRenameClient,
  useServers,
  useSetZeroRating,
  useTowerInfo,
  useTunnels,
} from "@/api/hooks";
import type { ClientInfo } from "@/api/types";
import { ConfirmButton } from "@/components/ConfirmButton";
import { DataTable, EmptyState, type Column } from "@/components/DataTable";
import { Page } from "@/components/Page";
import { Status } from "@/components/Status";
import { Traffic } from "@/components/Traffic";
import { ZeroRatingButton } from "@/components/ZeroRatingButton";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { absoluteTime, hasLapsed, relativeTime, untilTime } from "@/lib/time";
import { ReachStatus } from "./OverviewPage";
import { RenameClientDialog } from "./RenameClientDialog";
import { TunnelDialog } from "./TunnelDialog";

/**
 * ClientDetailPage shows what one client carries and what is unreachable while it is
 * down. The tower has no GET /v1/clients/{id}, and the lists are needed anyway to derive
 * reachability, so this reads them and selects.
 */
export function ClientDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const [adding, setAdding] = useState(false);
  const [renaming, setRenaming] = useState(false);

  const clients = useClients();
  const tunnels = useTunnels();
  const servers = useServers();
  const info = useTowerInfo();
  const delClient = useDeleteClient();
  const delTunnel = useDeleteTunnel();
  const create = useCreateTunnel();
  const rename = useRenameClient();
  const zeroRating = useSetZeroRating();

  const client = clients.data?.clients?.find((c) => c.id === id);

  const joined = !clients.isPending && !servers.isPending;
  // Derived against the whole mesh first: a relayed tunnel here can be blocked by a
  // server, not by this client.
  const mine = useMemo(
    () =>
      resolveAll(
        (tunnels.data?.tunnels ?? []).filter((t) => t.client_id === id),
        clients.data?.clients ?? [],
        servers.data?.servers ?? [],
        joined,
      ),
    [tunnels.data, clients.data, servers.data, joined, id],
  );
  const tunnelIds = useMemo(() => mine.map((h) => h.tunnel.id), [mine]);

  if (clients.error) {
    return (
      <Page>
        <Alert variant="destructive">
          <AlertTitle>That request failed</AlertTitle>
          <AlertDescription>{clients.error.message}</AlertDescription>
        </Alert>
      </Page>
    );
  }

  if (clients.isLoading) return <LoadingDetail />;

  // Deleted, reaped after its lease lapsed, or owned by someone else: the list cannot
  // say which.
  if (!client) return <NotFound id={id} />;

  const blocked = mine.filter((h) => h.reach !== "reachable").length;
  // The Blocking column appears only when some row's cause lies outside this client.
  const showBlocking = mine.some(elsewhere);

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
              {modeLabel(h.tunnel)}
            </Badge>
          </span>
          <span className="text-muted-foreground font-mono text-xs">{h.tunnel.id}</span>
          {elsewhere(h) && (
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
    ...(showBlocking
      ? [
          {
            key: "why",
            header: "Blocking",
            optional: true,
            render: (h: TunnelHealth) =>
              elsewhere(h) ? (
                <span className="text-muted-foreground text-sm">{h.reason}</span>
              ) : (
                <span className="text-muted-foreground">—</span>
              ),
          },
        ]
      : []),
    {
      key: "mode",
      header: "Mode",
      optional: true,
      nowrap: true,
      render: (h) => <span className="font-mono text-xs">{modeLabel(h.tunnel)}</span>,
    },
    {
      key: "actions",
      header: "",
      align: "end",
      render: (h) => (
        <div className="flex justify-end">
          <ConfirmButton
            label="Delete"
            icon={<TrashIcon data-icon="inline-start" />}
            title={`Delete tunnel ${h.tunnel.name}?`}
            description="The tower drops the record and stops pushing it to the client, so consumers can no longer reach it."
            confirmLabel="Delete tunnel"
            disabled={delTunnel.isPending}
            onConfirm={() => delTunnel.mutate(h.tunnel.id)}
          />
        </div>
      ),
    },
  ];

  return (
    <Page>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Button asChild variant="ghost" size="sm" className="w-fit">
          <Link to="/clients">
            <ArrowLeftIcon data-icon="inline-start" />
            Back to clients
          </Link>
        </Button>
        <div className="flex flex-wrap items-center gap-2">
          {info.data?.admin === true && (
            <ZeroRatingButton
              subject={`client ${client.name || client.id}`}
              covers="this client consumes or exports"
              zeroRated={client.zero_rated === true}
              disabled={zeroRating.isPending}
              onChange={(on) => zeroRating.mutate({ on, kind: "client", id: client.id })}
            />
          )}
          <Button variant="outline" size="sm" onClick={() => setRenaming(true)}>
            <PencilIcon data-icon="inline-start" />
            Rename
          </Button>
          <ConfirmButton
            label="Delete client"
            icon={<TrashIcon data-icon="inline-start" />}
            title={`Delete client ${client.name || client.id}?`}
            description={
              client.tunnel_count > 0
                ? `This also removes the ${client.tunnel_count} ${
                    client.tunnel_count === 1 ? "tunnel" : "tunnels"
                  } it exports, so consumers can no longer reach them.`
                : "It registers again the next time it connects."
            }
            confirmLabel="Delete client"
            disabled={delClient.isPending}
            // Back to the list: this page would have nothing left to describe.
            onConfirm={() =>
              delClient.mutate(client.id, { onSuccess: () => navigate("/clients") })
            }
          />
        </div>
      </div>
      {delClient.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That client was not deleted</AlertTitle>
          <AlertDescription>{delClient.error.message}</AlertDescription>
        </Alert>
      )}
      {zeroRating.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>The zero-rating change did not apply</AlertTitle>
          <AlertDescription>{zeroRating.error.message}</AlertDescription>
        </Alert>
      )}
      {delTunnel.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That tunnel was not deleted</AlertTitle>
          <AlertDescription>{delTunnel.error.message}</AlertDescription>
        </Alert>
      )}

      <RenameClientDialog
        client={client}
        open={renaming}
        busy={rename.isPending}
        error={rename.error?.message}
        onSubmit={(name) =>
          rename.mutate({ id: client.id, name }, { onSuccess: () => setRenaming(false) })
        }
        onClose={() => {
          rename.reset();
          setRenaming(false);
        }}
      />

      <ClientSummary client={client} blocked={blocked} admin={info.data?.admin === true} />

      {/* The route already pins creation to this client. */}
      <TunnelDialog
        open={adding}
        clients={[client]}
        pinnedClient={client}
        busy={create.isPending}
        error={create.error?.message}
        onSubmit={(values) => create.mutate(values, { onSuccess: () => setAdding(false) })}
        onClose={() => {
          create.reset();
          setAdding(false);
        }}
      />

      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h2 className="text-base font-medium">
            {client.ephemeral ? "Tunnels" : "Tunnels it exports"}
          </h2>
          {!client.ephemeral && (
            <Button size="sm" onClick={() => setAdding(true)}>
              <PlusIcon data-icon="inline-start" />
              Add tunnel
            </Button>
          )}
        </div>

        {client.ephemeral ? (
          // An ephemeral client exports nothing, so an empty table would read as "none yet".
          <Empty className="border">
            <EmptyHeader>
              <EmptyTitle>Ephemeral clients cannot export</EmptyTitle>
              <EmptyDescription>
                This client consumes tunnels only. It carries no target to publish,
                which is what makes its credential safe to hand to a browser.
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <DataTable
            columns={columns}
            rows={mine}
            rowKey={(h) => h.tunnel.id}
            isLoading={tunnels.isLoading || servers.isLoading}
            error={tunnels.error}
            empty={
              <EmptyState
                title="No tunnels exported"
                body="Define one here, or let this client report the tunnels it exports. Either way the tower holds the record and the client serves it."
                action={
                  <Button size="sm" onClick={() => setAdding(true)}>
                    <PlusIcon data-icon="inline-start" />
                    Add tunnel
                  </Button>
                }
              />
            }
          />
        )}
      </section>

      {/* An ephemeral client exports nothing, so no traffic is counted under it. Until the
          tunnel list is in, "its tunnels" is unknown and would read as no traffic. */}
      {!client.ephemeral && tunnels.data && <Traffic tunnelIds={tunnelIds} scope="the tunnels it exports" />}
    </Page>
  );
}

/**
 * ClientSummary leads with the connection state, the one field that changes what an
 * operator does next.
 */
function ClientSummary({
  client,
  blocked,
  admin,
}: {
  client: ClientInfo;
  blocked: number;
  admin: boolean;
}) {
  const leaseHasLapsed = client.expires_at ? hasLapsed(client.expires_at) : false;

  return (
    <section aria-labelledby="client-summary-heading" className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h2 id="client-summary-heading" className="text-xl font-semibold tracking-tight">
            {client.name?.trim() || "unnamed"}
          </h2>
          {client.connected ? (
            <Status tone="up">Connected</Status>
          ) : (
            <Status tone="down">Offline</Status>
          )}
          {/* An ephemeral client that vanished is a closed browser tab, not an outage. */}
          {client.ephemeral && <Badge variant="secondary">ephemeral</Badge>}
          {client.zero_rated && <Badge variant="secondary">zero-rated</Badge>}
        </div>
        <p className="text-muted-foreground max-w-3xl text-sm">
          {consequence(client, blocked)}
        </p>
      </div>

      <dl className="text-muted-foreground flex flex-wrap items-baseline gap-x-5 gap-y-2 text-sm">
        <div className="flex min-w-0 items-baseline gap-1.5">
          <dt>Client ID</dt>
          <dd className="text-foreground min-w-0 font-mono text-xs break-all">{client.id}</dd>
        </div>

        {/* The API omits owner_id for callers who cannot see across owners. */}
        {admin && client.owner_id && (
          <div className="flex min-w-0 items-baseline gap-1.5">
            <dt>Owner</dt>
            <dd className="text-foreground min-w-0 font-mono text-xs break-all">
              {client.owner_id}
            </dd>
          </div>
        )}

        {/* The account a zero rating of kind "user" names. */}
        {client.user_id && (
          <div className="flex min-w-0 items-baseline gap-1.5">
            <dt>Signed in as</dt>
            <dd className="text-foreground min-w-0 font-mono text-xs break-all">{client.user_id}</dd>
          </div>
        )}

        {client.ephemeral && client.expires_at && (
          <div className="flex items-baseline gap-1.5">
            <dt>Lease</dt>
            <dd
              className={leaseHasLapsed ? "text-down" : "text-foreground"}
              title={absoluteTime(client.expires_at)}
            >
              {leaseHasLapsed ? "Expired" : `Renews ${untilTime(client.expires_at)}`}
            </dd>
          </div>
        )}

        {!client.connected && (
          <div className="flex items-baseline gap-1.5">
            <dt>Last seen</dt>
            <dd className="text-foreground" title={absoluteTime(client.updated_at)}>
              {relativeTime(client.updated_at)}
            </dd>
          </div>
        )}
      </dl>

      <Separator />
    </section>
  );
}

/** elsewhere reports whether a tunnel's blocking cause lies outside this client. */
function elsewhere(h: TunnelHealth): boolean {
  return h.reason !== null && h.blockedAt !== "client";
}

/**
 * consequence states the impact of the client's state. `blocked` can include relayed
 * tunnels blocked by a server, so the connected case does not blame this client.
 */
function consequence(client: ClientInfo, blocked: number): string {
  const n = client.tunnel_count;
  const plural = n === 1 ? "tunnel" : "tunnels";

  if (client.ephemeral) {
    return client.connected
      ? "Consuming tunnels on a live lease. Nothing depends on it staying up."
      : "Its lease has lapsed or it stopped renewing. Nothing was exported, so nothing broke.";
  }

  if (!client.connected) {
    if (n === 0) return "Offline, but it exports nothing, so no path depends on it.";
    return n === 1
      ? "Offline, so the single tunnel it exports is unreachable until it reconnects."
      : `Offline, so all ${n} tunnels it exports are unreachable until it reconnects.`;
  }

  if (n === 0) return "Connected, but exporting nothing yet.";
  if (blocked === 0) return `Connected, carrying ${n} ${plural} with every path open.`;
  return `Connected, but ${blocked} of its ${n} ${plural} cannot carry traffic. The blocking hop is named below.`;
}

/** LoadingDetail holds the real layout so the page does not reflow when data lands. */
function LoadingDetail() {
  return (
    <Page>
      <div className="flex items-center justify-between gap-3">
        <Button asChild variant="ghost" size="sm" className="w-fit">
          <Link to="/clients">
            <ArrowLeftIcon data-icon="inline-start" />
            Back to clients
          </Link>
        </Button>
        <Skeleton className="h-8 w-28" />
      </div>

      <section aria-busy="true" className="flex flex-col gap-4">
        <div className="flex flex-col gap-2">
          <div className="flex items-center gap-2">
            <Skeleton className="h-7 w-48" />
            <Skeleton className="h-5 w-20" />
          </div>
          <Skeleton className="h-4 w-full max-w-xl" />
        </div>
        <div className="flex flex-wrap gap-x-5 gap-y-2">
          <Skeleton className="h-4 w-72 max-w-full" />
          <Skeleton className="h-4 w-36" />
        </div>
        <Separator />
      </section>

      <section className="flex flex-col gap-3">
        <div className="flex items-center justify-between gap-2">
          <Skeleton className="h-5 w-32" />
          <Skeleton className="h-8 w-28" />
        </div>
        <Skeleton className="h-48 w-full" />
      </section>
      <span className="sr-only">Loading client…</span>
    </Page>
  );
}

/**
 * NotFound covers a client that was deleted, reaped, or is owned by someone else; the
 * list cannot say which.
 */
function NotFound({ id }: { id: string }) {
  return (
    <Page>
      <Card>
        <Empty className="border-0">
          <EmptyHeader>
            <EmptyTitle>No such client here</EmptyTitle>
            <EmptyDescription>
              Nothing with this id is visible to your account. It may have been deleted,
              it may have been an ephemeral client whose lease lapsed, or it may belong
              to another owner.
            </EmptyDescription>
          </EmptyHeader>
          <div className="flex flex-col items-center gap-4">
            <code className="bg-muted text-muted-foreground rounded-md px-2 py-1 font-mono text-xs break-all">
              {id}
            </code>
            <Button asChild variant="outline" size="sm">
              <Link to="/clients">
                <ArrowLeftIcon data-icon="inline-start" />
                Back to clients
              </Link>
            </Button>
          </div>
        </Empty>
      </Card>
    </Page>
  );
}
