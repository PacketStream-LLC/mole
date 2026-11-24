import { createClient } from "@stateforward/yamux.ts";

import { performConsumeHandshake } from "./handshake";
import type { BrokerResponsePayload } from "./protocol";
import { adaptWebSocket } from "./websocket-stream";

export interface BrowserTunnelConnection {
  readonly readable: ReadableStream<Uint8Array>;
  readonly writable: WritableStream<Uint8Array>;
  close(): Promise<void>;
}

export interface RelayedTunnelOptions {
  readonly signal?: AbortSignal;
}

export async function connectRelayedTunnel(
  response: BrokerResponsePayload,
  options: RelayedTunnelOptions = {},
): Promise<BrowserTunnelConnection> {
  if (response.mode !== "relayed") {
    throw new Error(`browser tunnel requires relayed mode, received ${response.mode}`);
  }
  if (response.endpoint.transport !== "websocket") {
    throw new Error(
      `browser tunnel requires a websocket endpoint, received ${response.endpoint.transport}`,
    );
  }

  const socket = new WebSocket(response.endpoint.address);
  const transport = adaptWebSocket(socket, { signal: options.signal });
  const session = createClient({ readable: transport.readable, writable: transport.writable });

  try {
    await transport.opened;
    const stream = await session.openStream({ signal: options.signal });
    const readable = await performConsumeHandshake(stream.readable, stream.writable, {
      session_id: response.session_id,
      tunnel_id: response.tunnel_id,
      ticket: response.ticket,
    });

    let closed = false;
    return {
      readable,
      writable: stream.writable,
      async close() {
        if (closed) return;
        closed = true;
        try {
          await stream.reset(new Error("browser tunnel connection closed"));
          await session.close();
        } finally {
          transport.close();
        }
      },
    };
  } catch (error) {
    await session.close().catch(() => undefined);
    transport.close(1000, "tunnel setup failed");
    throw error;
  }
}
