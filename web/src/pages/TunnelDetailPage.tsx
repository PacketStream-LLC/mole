import { ArrowLeftIcon, PencilIcon, TrashIcon, TriangleAlertIcon } from "lucide-react";
import { lazy, Suspense, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";

import { displayName, modeLabel, resolveAll, type TunnelHealth } from "@/api/health";
import {
  useClients,
  useDeleteTunnel,
  useServers,
  useTunnelConfig,
  useTunnels,
  useUpdateTunnel,
} from "@/api/hooks";
import { ConfirmButton } from "@/components/ConfirmButton";
import { Page } from "@/components/Page";
import { Status } from "@/components/Status";
import { Traffic } from "@/components/Traffic";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { absoluteTime, relativeTime } from "@/lib/time";
import { ReachStatus } from "./OverviewPage";
import { TunnelDialog } from "./TunnelDialog";

// xterm is the heaviest dependency and only matters once a session opens, so it loads lazily.
const TunnelTerminal = lazy(() => import("@/components/TunnelTerminal"));

/**
 * TunnelDetailPage shows one tunnel's verdict, the path behind it, its configuration, and
 * a terminal that sends real bytes through it. Like ClientDetailPage it reads the lists
 * and selects, since reachability needs them anyway.
 */
export function TunnelDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const [editing, setEditing] = useState(false);

  const tunnels = useTunnels();
  const clients = useClients();
  const servers = useServers();
  const config = useTunnelConfig(id);
  const del = useDeleteTunnel();
  const update = useUpdateTunnel();

  const tunnel = tunnels.data?.tunnels?.find((t) => t.id === id);

  const joined = !clients.isPending && !servers.isPending;
  const health = useMemo(
    () =>
      tunnel
        ? resolveAll(
            [tunnel],
            clients.data?.clients ?? [],
            servers.data?.servers ?? [],
            joined,
          )[0]
        : undefined,
    [tunnel, clients.data, servers.data, joined],
  );

  if (tunnels.error) {
    return (
      <Page>
        <Alert variant="destructive">
          <AlertTitle>That request failed</AlertTitle>
          <AlertDescription>{tunnels.error.message}</AlertDescription>
        </Alert>
      </Page>
    );
  }

  if (tunnels.isLoading) return <LoadingDetail />;

  // Deleted, or not reachable by this account: the list cannot tell which.
  if (!tunnel || !health) return <NotFound id={id} />;

  return (
    <Page>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Button asChild variant="ghost" size="sm" className="w-fit">
          <Link to="/tunnels">
            <ArrowLeftIcon data-icon="inline-start" />
            Back to tunnels
          </Link>
        </Button>
        <div className="flex items-center gap-2">
          {/* Only a caller allowed to manage the tunnel can read the target to prefill. */}
          {config.data && (
            <Button variant="outline" size="sm" onClick={() => setEditing(true)}>
              <PencilIcon data-icon="inline-start" />
              Edit
            </Button>
          )}
          {config.data && (
            <ConfirmButton
              label="Delete tunnel"
              icon={<TrashIcon data-icon="inline-start" />}
              title={`Delete tunnel ${tunnel.name}?`}
              description="The tower drops the record and stops pushing it to the client, so consumers can no longer reach it."
              confirmLabel="Delete tunnel"
              disabled={del.isPending}
              // Back to the list: this page would have nothing left to describe.
              onConfirm={() => del.mutate(tunnel.id, { onSuccess: () => navigate("/tunnels") })}
            />
          )}
        </div>
      </div>
      {del.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That tunnel was not deleted</AlertTitle>
          <AlertDescription>{del.error.message}</AlertDescription>
        </Alert>
      )}

      <TunnelDialog
        open={editing}
        clients={clients.data?.clients ?? []}
        initial={
          config.data && {
            id: config.data.id,
            name: config.data.name,
            target: config.data.target,
            mode: config.data.mode,
            protocol: config.data.protocol === "udp" ? "udp" : "tcp",
            direct_only: config.data.direct_only ?? false,
            client_id: config.data.client_id,
          }
        }
        busy={update.isPending}
        error={update.error?.message}
        onSubmit={(values) =>
          update.mutate(
            { id: tunnel.id, name: values.name, target: values.target, mode: values.mode, direct_only: values.direct_only },
            { onSuccess: () => setEditing(false) },
          )
        }
        onClose={() => {
          update.reset();
          setEditing(false);
        }}
      />

      <TunnelSummary health={health} />

      <section className="grid gap-4 lg:grid-cols-2">
        <PathCard health={health} />
        <ConfigCard
          isLoading={config.isLoading}
          error={config.error}
          target={config.data?.target}
          mode={modeLabel(config.data ?? tunnel)}
          udp={tunnel.protocol === "udp"}
        />
      </section>

      <Traffic tunnelId={tunnel.id} scope="this tunnel" />

      {/* The terminal is a byte stream, which a UDP tunnel is not. */}
      {tunnel.protocol !== "udp" && (
        <section className="flex min-h-0 flex-1 flex-col gap-3" aria-labelledby="terminal-heading">
          <div className="flex flex-col gap-1">
            <h2 id="terminal-heading" className="text-base font-medium">
              Terminal
            </h2>
            <p className="text-muted-foreground text-sm">
              Send raw bytes through this tunnel from your browser, the same path any other
              consumer takes.
            </p>
          </div>
          <Suspense
            fallback={
              <div role="status" className="flex min-h-56 items-center justify-center gap-2 border">
                <Spinner aria-hidden="true" />
                <span className="sr-only">Loading terminal…</span>
              </div>
            }
          >
            <TunnelTerminal tunnel={tunnel} />
          </Suspense>
        </section>
      )}
    </Page>
  );
}

/** TunnelSummary leads with the verdict, then the reason when there is one. */
function TunnelSummary({ health }: { health: TunnelHealth }) {
  const { tunnel } = health;
  return (
    <section aria-labelledby="tunnel-summary-heading" className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h2 id="tunnel-summary-heading" className="text-xl font-semibold tracking-tight">
            {tunnel.name}
          </h2>
          <ReachStatus health={health} />
          <Badge variant="secondary" className="font-mono">
            {modeLabel(tunnel)}
          </Badge>
        </div>
        <p className="text-muted-foreground max-w-3xl text-sm">
          {health.reason ??
            (health.reach === "reachable"
              ? "Every hop is up, so consumers can reach it now."
              : "Its state cannot be established yet.")}
        </p>
      </div>
      <dl className="text-muted-foreground flex flex-wrap items-baseline gap-x-5 gap-y-2 text-sm">
        <div className="flex min-w-0 items-baseline gap-1.5">
          <dt>Tunnel ID</dt>
          <dd className="text-foreground min-w-0 font-mono text-xs break-all">{tunnel.id}</dd>
        </div>
      </dl>
      <Separator />
    </section>
  );
}

/** PathCard names each hop the verdict depends on, so a blocked tunnel says where to look. */
function PathCard({ health }: { health: TunnelHealth }) {
  const { tunnel, client } = health;
  return (
    <Card className="flex flex-col gap-4 p-4">
      <h3 className="text-sm font-medium">Path</h3>
      <dl className="flex flex-col gap-3 text-sm">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <dt className="text-muted-foreground">Exporting client</dt>
          <dd className="flex min-w-0 flex-wrap items-center justify-end gap-2">
            {client ? (
              <>
                <Link
                  to={`/clients/${client.id}`}
                  className="underline-offset-4 hover:underline focus-visible:ring-ring/50 rounded-sm focus-visible:ring-[3px] focus-visible:outline-none"
                >
                  {displayName(client)}
                </Link>
                {client.connected ? (
                  <Status tone="up">Connected</Status>
                ) : (
                  <Status tone="down">Offline</Status>
                )}
              </>
            ) : (
              <span className="text-muted-foreground">Not visible to your account</span>
            )}
          </dd>
        </div>
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <dt className="text-muted-foreground">Client ID</dt>
          <dd className="font-mono text-xs break-all">{tunnel.client_id}</dd>
        </div>
        {client && !client.connected && (
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <dt className="text-muted-foreground">Client last seen</dt>
            <dd title={absoluteTime(client.updated_at)}>{relativeTime(client.updated_at)}</dd>
          </div>
        )}
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <dt className="text-muted-foreground">Carried by</dt>
          <dd>
            {tunnel.mode === "relayed"
              ? "A mesh server relays it"
              : tunnel.direct_only
                ? "Consumers dial the client directly, with no relayed fallback"
                : "Consumers dial the client directly"}
          </dd>
        </div>
        {health.blockedAt === "server" && health.reason && (
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <dt className="text-muted-foreground">Blocking</dt>
            <dd>
              <Link
                to="/servers"
                className="underline-offset-4 hover:underline focus-visible:ring-ring/50 rounded-sm focus-visible:ring-[3px] focus-visible:outline-none"
              >
                Check servers
              </Link>
            </dd>
          </div>
        )}
      </dl>
    </Card>
  );
}

/**
 * ConfigCard shows where the tunnel points. The tower withholds the target from
 * consumers, so they get a statement of that instead of an error.
 */
function ConfigCard({
  isLoading,
  error,
  target,
  mode,
  udp,
}: {
  isLoading: boolean;
  error: Error | null;
  target: string | undefined;
  mode: string;
  udp: boolean;
}) {
  return (
    <Card className="flex flex-col gap-4 p-4">
      <h3 className="text-sm font-medium">Configuration</h3>
      {isLoading ? (
        <div className="flex flex-col gap-3">
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-2/3" />
        </div>
      ) : error || target === undefined ? (
        <p className="text-muted-foreground text-sm">
          The target is only shown to callers who may manage this tunnel. You can still{" "}
          {udp ? "reach it with mole export --udp." : "consume it below."}
        </p>
      ) : (
        <dl className="flex flex-col gap-3 text-sm">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <dt className="text-muted-foreground">Target</dt>
            <dd className="font-mono text-xs break-all">{target}</dd>
          </div>
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <dt className="text-muted-foreground">Mode</dt>
            <dd className="font-mono text-xs">{mode}</dd>
          </div>
        </dl>
      )}
    </Card>
  );
}

/** LoadingDetail holds the real layout so the page does not reflow when data lands. */
function LoadingDetail() {
  return (
    <Page>
      <div className="flex items-center justify-between gap-3">
        <Button asChild variant="ghost" size="sm" className="w-fit">
          <Link to="/tunnels">
            <ArrowLeftIcon data-icon="inline-start" />
            Back to tunnels
          </Link>
        </Button>
        <Skeleton className="h-8 w-28" />
      </div>
      <section aria-busy="true" className="flex flex-col gap-4">
        <div className="flex items-center gap-2">
          <Skeleton className="h-7 w-48" />
          <Skeleton className="h-5 w-20" />
        </div>
        <Skeleton className="h-4 w-full max-w-xl" />
        <Separator />
      </section>
      <section className="grid gap-4 lg:grid-cols-2">
        <Skeleton className="h-40 w-full" />
        <Skeleton className="h-40 w-full" />
      </section>
      <Skeleton className="h-56 w-full" />
      <span className="sr-only">Loading tunnel…</span>
    </Page>
  );
}

/** NotFound explains a missing tunnel without guessing why it is missing. */
function NotFound({ id }: { id: string }) {
  return (
    <Page>
      <Card>
        <Empty className="border-0">
          <EmptyHeader>
            <EmptyTitle>No such tunnel here</EmptyTitle>
            <EmptyDescription>
              Nothing with this id is visible to your account. It may have been deleted,
              or it may belong to another owner.
            </EmptyDescription>
          </EmptyHeader>
          <div className="flex flex-col items-center gap-4">
            <code className="bg-muted text-muted-foreground rounded-md px-2 py-1 font-mono text-xs break-all">
              {id}
            </code>
            <Button asChild variant="outline" size="sm">
              <Link to="/tunnels">
                <ArrowLeftIcon data-icon="inline-start" />
                Back to tunnels
              </Link>
            </Button>
          </div>
        </Empty>
      </Card>
    </Page>
  );
}
