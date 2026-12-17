import type { components } from "./schema";

type TrafficResponse = components["schemas"]["TrafficResponse"];

/** What a traffic view counts. Only relayed traffic is billed, and not all of it. */
export type TrafficType = "combined" | "relayed" | "p2p";

export interface TrafficTotals {
  /** Bytes from consumers to the exporter. */
  up: number;
  /** Bytes from the exporter to consumers. */
  down: number;
  streams: number;
}

export interface TrafficBucket {
  /** Start of the bucket, ms since the epoch. */
  at: number;
  /** Bytes in both directions. */
  relayed: number;
  zero: number;
  p2p: number;
}

export interface TrafficSeries {
  buckets: TrafficBucket[];
  /** Relayed and billed. */
  relayed: TrafficTotals;
  /** Relayed, but an admin exempted it from billing. */
  zero: TrafficTotals;
  p2p: TrafficTotals;
  /** False for a tower from before peer-to-peer was counted: its answer names no type. */
  countsP2P: boolean;
}

export const TRAFFIC_STEP_MS = 3_600_000;

/**
 * foldTraffic turns an answer grouped by type and bucketed by the hour into one bar per
 * hour of the range, empty hours included, keeping the paths and ratings apart so
 * the billed figure never has a client's claim or exempted traffic summed into it.
 */
export function foldTraffic(res: TrafficResponse, tunnelIds?: ReadonlySet<string>): TrafficSeries {
  const out: TrafficSeries = {
    buckets: [],
    relayed: { up: 0, down: 0, streams: 0 },
    zero: { up: 0, down: 0, streams: 0 },
    p2p: { up: 0, down: 0, streams: 0 },
    countsP2P: res.type !== undefined,
  };

  const floor = (iso: string) => Math.floor(Date.parse(iso) / TRAFFIC_STEP_MS) * TRAFFIC_STEP_MS;
  const byStart = new Map<number, TrafficBucket>();
  // `to` is exclusive, so a range ending on the hour does not get an empty last bar.
  const last = Math.floor((Date.parse(res.to) - 1) / TRAFFIC_STEP_MS) * TRAFFIC_STEP_MS;
  for (let at = floor(res.from); at <= last; at += TRAFFIC_STEP_MS) {
    const bucket = { at, relayed: 0, zero: 0, p2p: 0 };
    byStart.set(at, bucket);
    out.buckets.push(bucket);
  }

  for (const row of res.rows ?? []) {
    if (tunnelIds && !tunnelIds.has(row.tunnel_id ?? "")) continue;
    // A row with no type is from an older tower, where everything stored was relayed.
    const path = row.type === "p2p" ? "p2p" : row.rating === "zero" ? "zero" : "relayed";
    out[path].up += row.bytes_up;
    out[path].down += row.bytes_down;
    out[path].streams += row.streams_opened;
    const bucket = row.bucket ? byStart.get(floor(row.bucket)) : undefined;
    if (bucket) bucket[path] += row.bytes_up + row.bytes_down;
  }
  return out;
}

/** trafficParts are the separately counted parts of a view, the billed one first. */
export function trafficParts(type: TrafficType): ("relayed" | "zero" | "p2p")[] {
  if (type === "p2p") return ["p2p"];
  return type === "relayed" ? ["relayed", "zero"] : ["relayed", "zero", "p2p"];
}

/** trafficTotals is the total a view shows. */
export function trafficTotals(series: TrafficSeries, type: TrafficType): TrafficTotals {
  const sum = { up: 0, down: 0, streams: 0 };
  for (const part of trafficParts(type)) {
    sum.up += series[part].up;
    sum.down += series[part].down;
    sum.streams += series[part].streams;
  }
  return sum;
}

const UNITS = ["B", "KB", "MB", "GB", "TB", "PB"];

/** formatBytes renders a byte count in the largest unit that keeps it at 1 or more. */
export function formatBytes(n: number): string {
  let unit = 0;
  while (n >= 1000 && unit < UNITS.length - 1) {
    n /= 1000;
    unit++;
  }
  return `${unit === 0 || n >= 100 ? Math.round(n) : n.toFixed(1)} ${UNITS[unit]}`;
}
