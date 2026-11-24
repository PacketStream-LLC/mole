import { api, unwrap, unwrapEmpty } from "@/api/client";

import { connectRelayedTunnel, type BrowserTunnelConnection } from "./relay";
import {
  type BrokerRequestPayload,
  type HelloPayload,
  type Lease,
  type RPCEnvelope,
  PROTOCOL_VERSION,
  parseBrokerResponsePayload,
  parseLease,
  parseRenewedPayload,
  parseRPCEnvelope,
  parseRPCError,
} from "./protocol";

export interface BrowserTunnelAgentOptions {
  readonly name?: string;
  readonly signal?: AbortSignal;
}

interface PendingRequest {
  readonly expectedType: string;
  readonly resolve: (envelope: RPCEnvelope) => void;
  readonly reject: (reason: unknown) => void;
  readonly removeAbortListener: () => void;
}

function rpcURL(clientID: string, ticket: string): string {
  const configuredTowerURL = import.meta.env.VITE_TOWER_URL?.trim();
  const base = new URL(configuredTowerURL || window.location.origin);
  base.protocol = base.protocol === "https:" ? "wss:" : "ws:";
  base.pathname = `${base.pathname.replace(/\/$/, "")}/v1/clients/${encodeURIComponent(clientID)}/rpc`;
  base.search = new URLSearchParams({ ticket }).toString();
  base.hash = "";
  return base.toString();
}

function defaultAgentName(): string {
  return `Mole browser (${window.location.host})`;
}

function abortReason(signal: AbortSignal): unknown {
  return signal.reason ?? new DOMException("The operation was aborted", "AbortError");
}

export class BrowserTunnelAgent {
  readonly id: string;

  private readonly socket: WebSocket;
  private readonly pendingRequests = new Map<string, PendingRequest>();
  private lease: Lease;
  private renewalTimer: number | undefined;
  private closed = false;
  private nextRequestSequence = 0;

  private constructor(id: string, socket: WebSocket, lease: Lease) {
    this.id = id;
    this.socket = socket;
    this.lease = lease;
  }

  static async create(options: BrowserTunnelAgentOptions = {}): Promise<BrowserTunnelAgent> {
    if (options.signal?.aborted) throw abortReason(options.signal);

    const registered = unwrap(
      await api.POST("/v1/clients", {
        body: { name: options.name?.trim() || defaultAgentName(), ephemeral: true },
      }),
    );
    if (!registered.rpc_ticket || !registered.lease) {
      await api
        .DELETE("/v1/clients/{id}", { params: { path: { id: registered.id } } })
        .catch(() => undefined);
      const missingField = registered.rpc_ticket ? "lease" : "RPC ticket";
      throw new Error(`ephemeral client registration returned no ${missingField}`);
    }

    const socket = new WebSocket(rpcURL(registered.id, registered.rpc_ticket));
    const agent = new BrowserTunnelAgent(registered.id, socket, parseLease(registered.lease));
    try {
      await agent.open(options.signal);
      return agent;
    } catch (error) {
      await agent.close().catch(() => undefined);
      throw error;
    }
  }

  async broker(tunnelID: string, signal?: AbortSignal): Promise<BrowserTunnelConnection> {
    const payload: BrokerRequestPayload = { tunnel_id: tunnelID, force_relay: true };
    const envelope = await this.request("broker_request", "broker_response", payload, signal);
    const response = parseBrokerResponsePayload(envelope.payload);
    return connectRelayedTunnel(response, { signal });
  }

  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    window.clearTimeout(this.renewalTimer);
    this.socket.removeEventListener("message", this.handleMessage);
    this.socket.removeEventListener("close", this.handleSocketClose);
    this.socket.removeEventListener("error", this.handleSocketError);
    this.lifecycleSignal?.removeEventListener("abort", this.handleLifecycleAbort);
    this.rejectPending(new Error("browser tunnel agent closed"));
    if (this.socket.readyState === WebSocket.OPEN) {
      this.socket.close(1000, "agent closed");
    } else if (this.socket.readyState === WebSocket.CONNECTING) {
      this.socket.close();
    }
    unwrapEmpty(
      await api.DELETE("/v1/clients/{id}", { params: { path: { id: this.id } } }),
    );
  }

  private lifecycleSignal: AbortSignal | undefined;

  private async open(signal?: AbortSignal): Promise<void> {
    this.lifecycleSignal = signal;
    this.socket.addEventListener("message", this.handleMessage);
    this.socket.addEventListener("close", this.handleSocketClose);
    this.socket.addEventListener("error", this.handleSocketError);

    await new Promise<void>((resolve, reject) => {
      const handleOpen = (): void => {
        cleanup();
        resolve();
      };
      const handleFailure = (): void => {
        cleanup();
        reject(new Error("browser tunnel RPC websocket failed to open"));
      };
      const handleAbort = (): void => {
        cleanup();
        reject(abortReason(signal as AbortSignal));
      };
      const cleanup = (): void => {
        this.socket.removeEventListener("open", handleOpen);
        this.socket.removeEventListener("error", handleFailure);
        this.socket.removeEventListener("close", handleFailure);
        signal?.removeEventListener("abort", handleAbort);
      };

      this.socket.addEventListener("open", handleOpen, { once: true });
      this.socket.addEventListener("error", handleFailure, { once: true });
      this.socket.addEventListener("close", handleFailure, { once: true });
      signal?.addEventListener("abort", handleAbort, { once: true });
    });

    signal?.addEventListener("abort", this.handleLifecycleAbort, { once: true });
    const hello: HelloPayload = {
      role: "client",
      id: this.id,
      protocol_version: PROTOCOL_VERSION,
      endpoints: [],
      transports: ["websocket"],
      peer_to_peer: false,
    };
    await this.request("hello", "hello_ack", hello, signal);
    this.scheduleRenewal();
  }

  private request(
    type: string,
    expectedType: string,
    payload: unknown,
    signal?: AbortSignal,
  ): Promise<RPCEnvelope> {
    if (this.closed || this.socket.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error("browser tunnel RPC connection is closed"));
    }
    if (signal?.aborted) return Promise.reject(abortReason(signal));

    const id = `${crypto.randomUUID()}-${this.nextRequestSequence++}`;
    return new Promise<RPCEnvelope>((resolve, reject) => {
      const handleAbort = (): void => {
        this.pendingRequests.delete(id);
        reject(abortReason(signal as AbortSignal));
      };
      signal?.addEventListener("abort", handleAbort, { once: true });

      this.pendingRequests.set(id, {
        expectedType,
        resolve,
        reject,
        removeAbortListener: () => signal?.removeEventListener("abort", handleAbort),
      });

      try {
        this.send({ type, id, payload });
      } catch (error) {
        const pending = this.pendingRequests.get(id);
        this.pendingRequests.delete(id);
        pending?.removeAbortListener();
        reject(error);
      }
    });
  }

  private send(envelope: RPCEnvelope): void {
    if (this.closed || this.socket.readyState !== WebSocket.OPEN) {
      throw new Error("browser tunnel RPC connection is closed");
    }
    this.socket.send(JSON.stringify(envelope));
  }

  private readonly handleMessage = (event: MessageEvent<unknown>): void => {
    if (typeof event.data !== "string") {
      void this.fail(new Error("browser tunnel RPC received a non-text frame"));
      return;
    }

    let envelope: RPCEnvelope;
    try {
      envelope = parseRPCEnvelope(JSON.parse(event.data) as unknown);
    } catch (error) {
      void this.fail(error);
      return;
    }

    if (envelope.type === "ping") {
      this.send({ type: "pong", ...(envelope.id === undefined ? {} : { id: envelope.id }) });
      return;
    }
    if (envelope.id === undefined) return;

    const pending = this.pendingRequests.get(envelope.id);
    if (!pending) return;
    this.pendingRequests.delete(envelope.id);
    pending.removeAbortListener();

    if (envelope.type === "error") {
      pending.reject(parseRPCError(envelope.payload));
      return;
    }
    if (envelope.type !== pending.expectedType) {
      pending.reject(
        new Error(
          `browser tunnel RPC expected ${pending.expectedType}, received ${envelope.type}`,
        ),
      );
      return;
    }
    pending.resolve(envelope);
  };

  private readonly handleSocketClose = (): void => {
    if (this.closed) return;
    void this.fail(new Error("browser tunnel RPC connection closed"));
  };

  private readonly handleSocketError = (): void => {
    if (this.closed) return;
    void this.fail(new Error("browser tunnel RPC connection failed"));
  };

  private readonly handleLifecycleAbort = (): void => {
    void this.close().catch(() => undefined);
  };

  private scheduleRenewal(): void {
    window.clearTimeout(this.renewalTimer);
    if (this.lease.renew_after_seconds <= 0 || this.closed) return;
    this.renewalTimer = window.setTimeout(() => {
      void this.renewLease().catch((error: unknown) => this.fail(error));
    }, this.lease.renew_after_seconds * 1000);
  }

  private async renewLease(): Promise<void> {
    const envelope = await this.request("renew", "renewed", {});
    this.lease = parseRenewedPayload(envelope.payload).lease;
    this.scheduleRenewal();
  }

  private async fail(reason: unknown): Promise<void> {
    this.rejectPending(reason);
    try {
      await this.close();
    } catch {
      return;
    }
  }

  private rejectPending(reason: unknown): void {
    for (const pending of this.pendingRequests.values()) {
      pending.removeAbortListener();
      pending.reject(reason);
    }
    this.pendingRequests.clear();
  }
}
