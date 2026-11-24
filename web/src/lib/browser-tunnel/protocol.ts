export const PROTOCOL_VERSION = 1;

export type RPCMessageType =
  | "hello"
  | "hello_ack"
  | "ping"
  | "pong"
  | "broker_request"
  | "broker_response"
  | "renew"
  | "renewed"
  | "error";

export interface RPCEnvelope {
  readonly type: string;
  readonly id?: string;
  readonly payload?: unknown;
}

export interface HelloPayload {
  readonly role: "client";
  readonly id: string;
  readonly protocol_version: number;
  readonly endpoints: readonly [];
  readonly transports: readonly ["websocket"];
  readonly peer_to_peer: false;
}

export interface HelloAckPayload {
  readonly protocol_version: number;
}

export interface Lease {
  readonly expires_at: string;
  readonly renew_after_seconds: number;
}

export interface RenewedPayload {
  readonly lease: Lease;
}

export interface BrokerRequestPayload {
  readonly tunnel_id: string;
  readonly force_relay: true;
}

export interface TunnelEndpoint {
  readonly transport: string;
  readonly address: string;
}

export interface BrokerResponsePayload {
  readonly session_id: string;
  readonly tunnel_id: string;
  readonly mode: string;
  readonly endpoint: TunnelEndpoint;
  readonly ticket: string;
}

export interface RPCErrorPayload {
  readonly message: string;
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

export function parseRPCEnvelope(value: unknown): RPCEnvelope {
  if (!isRecord(value) || typeof value.type !== "string") {
    throw new Error("browser tunnel RPC received an invalid envelope");
  }
  if (value.id !== undefined && typeof value.id !== "string") {
    throw new Error("browser tunnel RPC received an invalid correlation ID");
  }

  return {
    type: value.type,
    ...(value.id === undefined ? {} : { id: value.id }),
    ...(value.payload === undefined ? {} : { payload: value.payload }),
  };
}

export function parseLease(value: unknown): Lease {
  if (
    !isRecord(value) ||
    typeof value.expires_at !== "string" ||
    typeof value.renew_after_seconds !== "number" ||
    !Number.isFinite(value.renew_after_seconds) ||
    value.renew_after_seconds < 0
  ) {
    throw new Error("browser tunnel RPC received an invalid lease");
  }
  return {
    expires_at: value.expires_at,
    renew_after_seconds: value.renew_after_seconds,
  };
}

export function parseRenewedPayload(value: unknown): RenewedPayload {
  if (!isRecord(value) || !("lease" in value)) {
    throw new Error("browser tunnel RPC received an invalid renewal response");
  }
  return { lease: parseLease(value.lease) };
}

export function parseBrokerResponsePayload(value: unknown): BrokerResponsePayload {
  if (
    !isRecord(value) ||
    typeof value.session_id !== "string" ||
    typeof value.tunnel_id !== "string" ||
    typeof value.mode !== "string" ||
    typeof value.ticket !== "string" ||
    !isRecord(value.endpoint) ||
    typeof value.endpoint.transport !== "string" ||
    typeof value.endpoint.address !== "string"
  ) {
    throw new Error("browser tunnel RPC received an invalid broker response");
  }

  return {
    session_id: value.session_id,
    tunnel_id: value.tunnel_id,
    mode: value.mode,
    ticket: value.ticket,
    endpoint: {
      transport: value.endpoint.transport,
      address: value.endpoint.address,
    },
  };
}

export function parseRPCError(value: unknown): Error {
  if (isRecord(value) && typeof value.message === "string") {
    return new Error(value.message);
  }
  return new Error("browser tunnel RPC request failed");
}
