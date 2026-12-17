import assert from "node:assert/strict";
import test from "node:test";

import { foldTraffic, formatBytes, trafficTotals } from "./traffic.ts";

const row = { streams_denied: 0 };
const answer = {
  from: "2026-12-08T08:21:05Z",
  to: "2026-12-09T08:21:05Z",
  type: "combined",
  group_by: ["type", "tunnel"],
  rows: [
    { ...row, bucket: "2026-12-09T07:00:00Z", tunnel_id: "a", type: "p2p", bytes_up: 300, bytes_down: 300, streams_opened: 1 },
    { ...row, bucket: "2026-12-09T07:00:00Z", tunnel_id: "b", type: "relayed", bytes_up: 70, bytes_down: 70, streams_opened: 1 },
    { ...row, bucket: "2026-12-09T08:00:00Z", tunnel_id: "b", type: "relayed", bytes_up: 5, bytes_down: 0, streams_opened: 0 },
  ],
};

test("keeps relayed apart from what clients report", () => {
  const s = foldTraffic(answer);
  assert.equal(s.countsP2P, true);
  assert.deepEqual(s.relayed, { up: 75, down: 70, streams: 1 });
  assert.deepEqual(s.p2p, { up: 300, down: 300, streams: 1 });
  assert.deepEqual(trafficTotals(s, "combined"), { up: 375, down: 370, streams: 2 });
  // 08:21 to 08:21 the next day touches 25 clock hours, empty ones included.
  assert.equal(s.buckets.length, 25);
  assert.deepEqual(s.buckets.slice(-2).map((b) => [b.relayed, b.p2p]), [[140, 600], [5, 0]]);
});

test("keeps zero-rated traffic out of the billed figure", () => {
  const zero = { ...answer.rows[1]!, rating: "zero", bytes_up: 1000, bytes_down: 0 };
  const s = foldTraffic({ ...answer, rows: [...answer.rows, zero] });
  assert.deepEqual(s.relayed, { up: 75, down: 70, streams: 1 });
  assert.deepEqual(s.zero, { up: 1000, down: 0, streams: 1 });
  assert.deepEqual(trafficTotals(s, "relayed"), { up: 1075, down: 70, streams: 2 });
  assert.equal(trafficTotals(s, "combined").up, 1375);
});

test("filters to the tunnels asked for", () => {
  const s = foldTraffic(answer, new Set(["a"]));
  assert.deepEqual(s.relayed, { up: 0, down: 0, streams: 0 });
  assert.equal(s.p2p.down, 300);
});

test("reads an older tower's answer as relayed only", () => {
  const { type: _, ...old } = answer;
  const rows = old.rows.slice(1).map(({ type: _t, ...r }) => r);
  const s = foldTraffic({ ...old, rows } as unknown as Parameters<typeof foldTraffic>[0]);
  assert.equal(s.countsP2P, false);
  assert.equal(s.relayed.up, 75);
  assert.equal(s.p2p.up, 0);
});

test("a range ending on the hour has no empty last bar", () => {
  const s = foldTraffic({ ...answer, from: "2026-12-09T06:00:00Z", to: "2026-12-09T08:00:00Z", rows: [] });
  assert.equal(s.buckets.length, 2);
});

test("formats bytes", () => {
  assert.equal(formatBytes(0), "0 B");
  assert.equal(formatBytes(999), "999 B");
  assert.equal(formatBytes(370000), "370 KB");
  assert.equal(formatBytes(1500000), "1.5 MB");
});
