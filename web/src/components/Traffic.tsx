import { useMemo, useState } from "react";

import { useTraffic } from "@/api/hooks";
import {
  foldTraffic,
  formatBytes,
  TRAFFIC_STEP_MS,
  trafficParts,
  trafficTotals,
  type TrafficBucket,
  type TrafficType,
} from "@/api/traffic";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";

// Billed is solid, zero-rated is outlined and peer-to-peer is hatched, so they differ
// without colour.
const fill = {
  relayed: "bg-foreground/75",
  zero: "bg-foreground/15 ring-1 ring-inset ring-foreground/60",
  p2p: "bg-[repeating-linear-gradient(135deg,var(--color-muted-foreground)_0_2px,transparent_2px_5px)] ring-1 ring-inset ring-muted-foreground/60",
} as const;

const partName = {
  relayed: { bar: "relayed", legend: "Relayed, billed" },
  zero: { bar: "zero-rated", legend: "Relayed, zero-rated (not billed)" },
  p2p: { bar: "peer-to-peer (reported)", legend: "Peer-to-peer, as clients report" },
} as const;

/**
 * Traffic charts the last 24 hours for the whole tower, one tunnel (tunnelId) or a set of
 * tunnels (tunnelIds), with a switch between what servers relayed, what clients say they
 * served peer to peer, and both.
 */
export function Traffic({
  tunnelId,
  tunnelIds,
  scope,
}: {
  tunnelId?: string;
  tunnelIds?: string[];
  /** Whose traffic this is, to finish "…in the last 24 hours". */
  scope: string;
}) {
  const [type, setType] = useState<TrafficType>("combined");
  const traffic = useTraffic({ tunnelId, byTunnel: tunnelIds !== undefined });
  const series = useMemo(
    () => traffic.data && foldTraffic(traffic.data, tunnelIds && new Set(tunnelIds)),
    [traffic.data, tunnelIds],
  );

  // An older tower counts relayed traffic only, so there is nothing to switch between.
  const shown: TrafficType = series?.countsP2P === false ? "relayed" : type;
  const totals = series && trafficTotals(series, shown);
  const zeroRated = series && shown !== "p2p" ? series.zero.up + series.zero.down : 0;
  const quiet = totals !== undefined && totals.up + totals.down + totals.streams === 0;

  return (
    <section className="flex flex-col gap-3" aria-labelledby="traffic-heading">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="traffic-heading" className="text-base font-medium">
          Traffic
          <span className="text-muted-foreground font-normal"> · last 24 hours</span>
        </h2>
        {series?.countsP2P !== false && (
          <ToggleGroup
            type="single"
            size="sm"
            variant="outline"
            value={type}
            onValueChange={(next) => {
              if (next) setType(next as TrafficType);
            }}
            aria-label="Which traffic to show"
          >
            <ToggleGroupItem value="combined">Combined</ToggleGroupItem>
            <ToggleGroupItem value="relayed">Relayed</ToggleGroupItem>
            <ToggleGroupItem value="p2p">Peer-to-peer</ToggleGroupItem>
          </ToggleGroup>
        )}
      </div>

      <Card className="gap-4 p-4">
        {traffic.isLoading ? (
          <div aria-busy="true" className="flex flex-col gap-4">
            <Skeleton className="h-10 w-64 max-w-full" />
            <Skeleton className="h-28 w-full" />
            <span className="sr-only">Loading traffic…</span>
          </div>
        ) : traffic.error || !series || !totals ? (
          <p className="text-muted-foreground text-sm">
            Traffic could not be read: {traffic.error?.message ?? "the tower gave no answer"}.
          </p>
        ) : (
          <>
            <dl className="flex flex-wrap gap-x-8 gap-y-3">
              <Figure label="To consumers" value={formatBytes(totals.down)} />
              <Figure label="From consumers" value={formatBytes(totals.up)} />
              <Figure label="Streams opened" value={totals.streams.toLocaleString()} />
              {zeroRated > 0 && <Figure label="Of it zero-rated" value={formatBytes(zeroRated)} />}
            </dl>
            {quiet ? (
              <p className="text-muted-foreground text-sm">
                {shown === "p2p"
                  ? `No client reported peer-to-peer traffic for ${scope} in the last 24 hours.`
                  : shown === "relayed"
                    ? `No server relayed traffic for ${scope} in the last 24 hours.`
                    : `No traffic for ${scope} in the last 24 hours.`}
              </p>
            ) : (
              <Bars buckets={series.buckets} shown={shown} zeroRated={zeroRated > 0} />
            )}
          </>
        )}
        <p className="text-muted-foreground max-w-3xl text-xs">
          {series?.countsP2P === false
            ? "Relayed traffic is counted by the servers that carried it. This tower does not count peer-to-peer traffic."
            : note[shown]}
          {zeroRated > 0 && " Zero-rated traffic was relayed too, but an admin exempted it from billing."}
        </p>
      </Card>
    </section>
  );
}

const note: Record<TrafficType, string> = {
  combined:
    "Only relayed traffic is billed: the servers that carried it count it. Peer-to-peer traffic crosses no server, so its figures are what clients report, unchecked, and a client can be set not to report.",
  relayed: "Counted by the servers that carried it. Only relayed traffic is billed.",
  p2p: "Reported by the exporting clients and not checked by the tower: it crosses no server. A client can be set not to report. None of it is billed.",
};

function Figure({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex flex-col">
      <dt className="text-muted-foreground text-xs">{label}</dt>
      <dd className="text-xl font-semibold tabular-nums">{value}</dd>
    </div>
  );
}

/** Bars is one stacked bar per hour; the tallest hour sets the scale. */
function Bars({
  buckets,
  shown,
  zeroRated,
}: {
  buckets: TrafficBucket[];
  shown: TrafficType;
  /** Whether any of it is, so the legend explains only what the chart has. */
  zeroRated: boolean;
}) {
  const paths = trafficParts(shown).filter((p) => p !== "zero" || zeroRated);
  const height = (b: TrafficBucket) => paths.reduce((sum, p) => sum + b[p], 0);
  const max = Math.max(1, ...buckets.map(height));
  const hour = (at: number) =>
    new Date(at).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

  return (
    <div className="flex flex-col gap-2">
      <ol className="flex h-28 items-end gap-px sm:gap-0.5" aria-label="Bytes carried each hour">
        {buckets.map((b) => {
          const label = `${hour(b.at)} to ${hour(b.at + TRAFFIC_STEP_MS)}: ${paths
            .map((p) => `${formatBytes(b[p])} ${partName[p].bar}`)
            .join(", ")}`;
          return (
            <li
              key={b.at}
              title={label}
              aria-label={label}
              className="hover:bg-muted flex h-full min-w-0 flex-1 flex-col justify-end"
            >
              {/* What is not billed sits on top, so the billed part of every bar starts at zero. */}
              {[...paths].reverse().map(
                (p) =>
                  b[p] > 0 && (
                    <span
                      key={p}
                      className={cn("min-h-0.5 w-full", fill[p])}
                      style={{ height: `${(b[p] / max) * 100}%` }}
                    />
                  ),
              )}
            </li>
          );
        })}
      </ol>
      <div className="text-muted-foreground flex flex-wrap items-center justify-between gap-x-4 gap-y-1 border-t pt-2 text-xs">
        <span className="tabular-nums">
          {hour(buckets[0]?.at ?? 0)} – now · tallest hour {formatBytes(max === 1 ? 0 : max)}
        </span>
        <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
          {paths.map((p) => (
            <span key={p} className="flex items-center gap-1.5">
              <span aria-hidden className={cn("size-2.5", fill[p])} />
              {partName[p].legend}
            </span>
          ))}
        </span>
      </div>
    </div>
  );
}
