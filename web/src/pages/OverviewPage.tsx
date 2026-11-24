import { ArrowRightIcon, CheckIcon, MinusIcon, TriangleAlertIcon } from "lucide-react";
import { Link } from "react-router-dom";

import { displayName, resolveAll, summarize, type TunnelHealth } from "@/api/health";
import { useClients, useServers, useTunnels } from "@/api/hooks";
import { Page } from "@/components/Page";
import { Status } from "@/components/Status";
import { GlyphDown, GlyphIdle } from "@/components/icons";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Separator } from "@/components/ui/separator";
import { cn } from "@/lib/utils";

/**
 * OverviewPage answers the two questions an operator opens this console with:
 * "is everything up?" and, when it isn't, "why can't it reach?".
 *
 * Neither is a field the tower publishes. Both are derived by joining tunnels to the
 * clients that export them and the servers that relay them (see api/health.ts). The
 * page is ordered by how urgently each part is needed: one verdict sentence, the
 * counts behind it, then the specific paths that are broken and what is blocking
 * each one.
 */
export function OverviewPage() {
  const tunnels = useTunnels();
  const clients = useClients();
  const servers = useServers();

  const loading = tunnels.isLoading || clients.isLoading || servers.isLoading;
  const error = tunnels.error ?? clients.error ?? servers.error;

  const clientList = clients.data?.clients ?? [];
  const serverList = servers.data?.servers ?? [];
  // Tunnels can arrive before clients and servers do. Until all three are in, the
  // join has nothing to conclude from, so it must not name a cause.
  const joined = !clients.isPending && !servers.isPending;
  const health = resolveAll(tunnels.data?.tunnels ?? [], clientList, serverList, joined);
  const mesh = summarize(health, clientList, serverList);

  const blocked = health.filter((h) => h.reach !== "reachable");

  return (
    <Page
      description="Reachability is derived from client and server state: the tower brokers connections, so a tunnel is only as reachable as the hops that carry it."
    >
      {error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That request failed</AlertTitle>
          <AlertDescription>{error.message}</AlertDescription>
        </Alert>
      )}

      <Verdict loading={loading} mesh={mesh} />

      {!mesh.empty && <MeshCards mesh={mesh} />}

      {/* Withheld until the join is complete: a partial snapshot lists tunnels that
          are not actually blocked, which is worse than showing nothing yet. */}
      {joined && blocked.length > 0 && (
        <section className="flex flex-col gap-3">
          <div className="flex items-baseline justify-between gap-2">
            <h3 className="text-base font-medium">Needs attention</h3>
            <span className="text-muted-foreground text-sm">
              {blocked.length} of {mesh.tunnels} {mesh.tunnels === 1 ? "tunnel" : "tunnels"}
            </span>
          </div>
          <Card className="gap-0 py-0">
            <ul>
              {blocked.map((h, i) => (
                <li key={h.tunnel.id}>
                  {i > 0 && <Separator />}
                  <BlockedRow health={h} />
                </li>
              ))}
            </ul>
          </Card>
        </section>
      )}
    </Page>
  );
}

/**
 * MeshCards is the arithmetic behind the verdict: three ratios, each with a footer
 * stating what the shortfall means rather than repeating the number.
 */
function MeshCards({ mesh }: { mesh: ReturnType<typeof summarize> }) {
  const clientsDown = mesh.clientsTotal - mesh.clientsOnline;

  return (
    <div className="grid grid-cols-1 gap-4 @xl/main:grid-cols-3">
      <Metric
        label="Tunnels reachable"
        value={mesh.reachable}
        of={mesh.tunnels}
        tone={mesh.unreachable > 0 ? "down" : mesh.unknown > 0 ? "warn" : "up"}
        note={
          mesh.unreachable > 0
            ? `${mesh.unreachable} blocked`
            : mesh.unknown > 0
              ? `${mesh.unknown} unverifiable`
              : "all paths open"
        }
        // The footer says what the shortfall means; the badge already has the count.
        foot={
          mesh.unreachable > 0
            ? "a hop on the path is down"
            : mesh.unknown > 0
              ? "some clients are outside your scope"
              : "every path can carry traffic"
        }
      />
      <Metric
        label="Clients online"
        value={mesh.clientsOnline}
        of={mesh.clientsTotal}
        tone={clientsDown > 0 ? "down" : "up"}
        note={clientsDown > 0 ? `${clientsDown} offline` : "all connected"}
        foot={
          clientsDown > 0
            ? "an offline client takes its tunnels with it"
            : "all holding a control connection"
        }
      />
      <Metric
        label="Servers usable"
        value={mesh.serversUsable}
        of={mesh.serversTotal}
        tone={
          mesh.serversTotal === 0 ? "idle" : mesh.serversUsable === 0 ? "down" : "up"
        }
        note={
          mesh.serversTotal === 0
            ? "none registered"
            : mesh.serversUsable === 0
              ? "none usable"
              : "ready"
        }
        foot={
          mesh.serversTotal === 0
            ? "relayed tunnels need one"
            : mesh.serversUsable === 0
              ? "no server can carry one"
              : "connected and advertising an endpoint"
        }
      />
    </div>
  );
}

/**
 * Verdict is the sentence the page exists for. It states the conclusion first and the
 * arithmetic second, because an operator mid-incident reads the first line and acts.
 */
function Verdict({
  loading,
  mesh,
}: {
  loading: boolean;
  mesh: ReturnType<typeof summarize>;
}) {
  const { tone, headline, detail } = read(loading, mesh);
  const Mark = tone === "up" ? CheckIcon : tone === "idle" ? MinusIcon : TriangleAlertIcon;

  return (
    <Card className="py-4">
      <CardHeader className="grid-cols-[auto_1fr] items-start gap-3">
        {/* The glyph shape carries the state and the tone agrees with it, so the
            verdict survives greyscale without needing a coloured card. */}
        <span
          className={cn(
            "flex size-8 items-center justify-center rounded-full [&>svg]:size-4",
            verdictMark[tone],
          )}
        >
          <Mark aria-hidden />
        </span>
        <div className="flex flex-col gap-1">
          <CardTitle className="text-base leading-snug">{headline}</CardTitle>
          <CardDescription>{detail}</CardDescription>
        </div>
      </CardHeader>
    </Card>
  );
}

const verdictMark = {
  up: "bg-up-muted text-up",
  down: "bg-down-muted text-down",
  warn: "bg-warn-muted text-warn",
  idle: "bg-idle-muted text-idle",
} as const;

/**
 * read turns the summary into the one sentence worth leading with.
 *
 * The order of these branches is the priority order an operator cares about: a
 * pending read is not a verdict, an empty tower is not an outage, and something
 * unreachable outranks something merely unverifiable.
 */
function read(
  loading: boolean,
  mesh: ReturnType<typeof summarize>,
): { tone: "up" | "down" | "warn" | "idle"; headline: string; detail: string } {
  const plural = mesh.tunnels === 1 ? "tunnel" : "tunnels";

  if (loading) {
    return {
      tone: "idle",
      headline: "Reading the mesh…",
      detail: "Collecting tunnel, client and server state.",
    };
  }

  if (mesh.empty) {
    return {
      tone: "idle",
      headline: "Nothing registered yet",
      detail:
        "This tower has no clients, tunnels or servers. Connect a client to get started.",
    };
  }

  if (mesh.tunnels === 0) {
    const are = mesh.clientsTotal === 1 ? "client is" : "clients are";
    return {
      tone: "idle",
      headline: "No tunnels exported",
      detail: `${mesh.clientsOnline} of ${mesh.clientsTotal} ${are} connected, but none is exporting a tunnel yet.`,
    };
  }

  if (mesh.unreachable > 0) {
    return {
      tone: "down",
      headline: `${mesh.unreachable} of ${mesh.tunnels} ${plural} cannot be reached`,
      detail: "Each one is listed below with the hop that is blocking it.",
    };
  }

  if (mesh.unknown > 0) {
    return {
      tone: "warn",
      headline: `${mesh.reachable} of ${mesh.tunnels} reachable, ${mesh.unknown} unverifiable`,
      detail:
        "Every path this account can see is up. The rest belong to clients outside your scope.",
    };
  }

  const carriers =
    mesh.serversTotal > 0
      ? `, ${mesh.serversUsable} of ${mesh.serversTotal} ${
          mesh.serversTotal === 1 ? "server" : "servers"
        } able to carry a tunnel`
      : "";

  return {
    tone: "up",
    headline: `Everything is up: ${mesh.tunnels} ${plural} reachable`,
    detail: `${mesh.clientsOnline} of ${mesh.clientsTotal} ${
      mesh.clientsTotal === 1 ? "client" : "clients"
    } connected${carriers}.`,
  };
}

// The metric note is now a reUI semantic Badge rather than an outline chip tinted by
// hand. Each tone maps to the `-light` variant whose hue the console aliases to the
// same status colour, so the badge agrees with the glyph without a manual `text-*`.
const noteVariant = {
  up: "success-light",
  down: "destructive-light",
  warn: "warning-light",
  idle: "secondary",
} as const;

function Metric({
  label,
  value,
  of,
  foot,
  note,
  tone,
}: {
  label: string;
  value: number;
  of: number;
  foot: string;
  note: string;
  tone: "up" | "down" | "warn" | "idle";
}) {
  return (
    <Card className="@container/card">
      <CardHeader>
        <CardDescription>{label}</CardDescription>
        <CardTitle className="text-2xl font-semibold tabular-nums @[250px]/card:text-3xl">
          {value}
          <span className="text-muted-foreground text-lg font-normal"> / {of}</span>
        </CardTitle>
        <CardAction>
          {/* The word carries the state; the tone only agrees with it. */}
          <Badge variant={noteVariant[tone]} className={tone === "idle" ? "text-muted-foreground" : undefined}>
            {note}
          </Badge>
        </CardAction>
      </CardHeader>
      <CardFooter>
        <span className="text-muted-foreground text-sm">{foot}</span>
      </CardFooter>
    </Card>
  );
}

/**
 * BlockedRow names the tunnel, states the blocking condition as a sentence, and links
 * to the hop to go look at. The link is the point: a status page that tells you
 * something is broken without telling you where to go has moved the problem, not
 * helped with it.
 */
function BlockedRow({ health }: { health: TunnelHealth }) {
  const unknown = health.reach === "unknown";

  return (
    <div className="flex flex-wrap items-start gap-3 px-4 py-3">
      <span className={cn("mt-1 shrink-0", unknown ? "text-idle" : "text-down")}>
        {unknown ? <GlyphIdle size={9} /> : <GlyphDown size={10} />}
      </span>
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <div className="flex items-center gap-2">
          <span className="truncate font-medium">{health.tunnel.name}</span>
          <Badge variant="secondary" size="sm" className="font-mono">
            {health.tunnel.mode}
          </Badge>
        </div>
        <p className="text-muted-foreground text-sm">
          {health.reason ?? "Checking the path…"}
        </p>
      </div>
      {/* Straight to the machine that is blocking, not to the list of all of them:
          the join already identified it, so making the operator find it again would
          throw away the answer this page just computed. */}
      {health.blockedAt === "client" && health.client && (
        <Button asChild variant="outline" size="sm">
          <Link to={`/clients/${health.client.id}`}>
            <span className="truncate">{displayName(health.client)}</span>
            <ArrowRightIcon data-icon="inline-end" />
          </Link>
        </Button>
      )}
      {health.blockedAt === "server" && (
        <Button asChild variant="outline" size="sm">
          <Link to="/servers">
            Servers
            <ArrowRightIcon data-icon="inline-end" />
          </Link>
        </Button>
      )}
    </div>
  );
}

/** Status for one derived reachability value, used by the tunnels table. */
export function ReachStatus({ health }: { health: TunnelHealth }) {
  if (health.reach === "reachable") return <Status tone="up">Reachable</Status>;
  if (health.reach === "unknown") return <Status tone="idle">Unverifiable</Status>;
  return <Status tone="down">Unreachable</Status>;
}
