import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { PlugIcon, UnplugIcon } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import type { TunnelInfo } from "@/api/types";
import { Status } from "@/components/Status";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Spinner } from "@/components/ui/spinner";
import {
  BrowserTunnelAgent,
  type BrowserTunnelConnection,
} from "@/lib/browser-tunnel";

type ConnectionStatus = "disconnected" | "connecting" | "connected";

interface TerminalResources {
  disposed: boolean;
  readonly terminal: Terminal;
  readonly fitAddon: FitAddon;
  readonly resizeObserver: ResizeObserver;
  readonly inputSubscription: { dispose(): void };
  readonly reader: ReadableStreamDefaultReader<Uint8Array>;
  readonly writer: WritableStreamDefaultWriter<Uint8Array>;
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : "An unexpected browser tunnel error occurred.";
}

async function closeBestEffort(
  connection: BrowserTunnelConnection | null,
  agent: BrowserTunnelAgent | null,
): Promise<void> {
  await connection?.close().catch(() => undefined);
  await agent?.close().catch(() => undefined);
}

function disposeTerminalResources(resources: TerminalResources | null): void {
  if (!resources || resources.disposed) return;
  resources.disposed = true;
  resources.resizeObserver.disconnect();
  resources.inputSubscription.dispose();
  void resources.reader
    .cancel()
    .catch(() => undefined)
    .finally(() => resources.reader.releaseLock());
  void resources.writer
    .abort()
    .catch(() => undefined)
    .finally(() => resources.writer.releaseLock());
  resources.terminal.dispose();
}

/**
 * TunnelTerminal opens a raw-byte terminal into one tunnel from this browser.
 *
 * It registers a temporary consume-only client in the browser, brokers a session into
 * the tunnel, and pipes bytes both ways without interpreting a PTY protocol. That is
 * the quickest way to answer "does this tunnel actually carry traffic" from the page
 * that already names the tunnel, instead of a separate tool where it had to be picked
 * again from a list.
 *
 * Nothing connects on render: the session is a real consumer on the tower, so it only
 * starts on an explicit Connect, and it is torn down on Disconnect, on a remote close,
 * and when the page unmounts. It is a default export so the page can lazy-load it and
 * keep xterm out of the main bundle.
 */
export default function TunnelTerminal({ tunnel }: { tunnel: TunnelInfo }) {
  const [status, setStatus] = useState<ConnectionStatus>("disconnected");
  const [connectionError, setConnectionError] = useState<string | null>(null);
  const terminalContainerRef = useRef<HTMLDivElement>(null);
  const agentRef = useRef<BrowserTunnelAgent | null>(null);
  const connectionRef = useRef<BrowserTunnelConnection | null>(null);
  const terminalResourcesRef = useRef<TerminalResources | null>(null);
  const operationControllerRef = useRef<AbortController | null>(null);
  const lifecycleSequenceRef = useRef(0);
  const mountedRef = useRef(true);

  const releaseResources = useCallback(async (): Promise<void> => {
    lifecycleSequenceRef.current += 1;
    operationControllerRef.current?.abort();
    operationControllerRef.current = null;

    const terminalResources = terminalResourcesRef.current;
    const connection = connectionRef.current;
    const agent = agentRef.current;
    terminalResourcesRef.current = null;
    connectionRef.current = null;
    agentRef.current = null;

    disposeTerminalResources(terminalResources);
    await closeBestEffort(connection, agent);
  }, []);

  const disconnect = useCallback(async (): Promise<void> => {
    setStatus("disconnected");
    await releaseResources();
  }, [releaseResources]);

  const handleTerminalFailure = useCallback(
    async (message: string): Promise<void> => {
      if (!mountedRef.current) return;
      setStatus("disconnected");
      setConnectionError(message);
      await releaseResources();
    },
    [releaseResources],
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      void releaseResources();
    };
  }, [releaseResources]);

  // A different tunnel on the same mounted component (navigating between detail
  // pages) must not keep a session into the previous one.
  useEffect(() => {
    return () => {
      setStatus("disconnected");
      setConnectionError(null);
      void releaseResources();
    };
  }, [tunnel.id, releaseResources]);

  useEffect(() => {
    if (status !== "connected" || !connectionRef.current || !terminalContainerRef.current) {
      return;
    }

    const connection = connectionRef.current;
    const container = terminalContainerRef.current;
    const terminal = new Terminal({
      cursorBlink: true,
      cursorStyle: "block",
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", monospace',
      fontSize: 14,
      lineHeight: 1.25,
      scrollback: 5000,
      theme: {
        background: "#0b1020",
        foreground: "#f4f7ff",
        cursor: "#ffffff",
        cursorAccent: "#0b1020",
        selectionBackground: "#385a8c",
        black: "#111827",
        red: "#ff7b86",
        green: "#7ee2a8",
        yellow: "#f4d06f",
        blue: "#82aaff",
        magenta: "#c792ea",
        cyan: "#89ddff",
        white: "#d7deea",
        brightBlack: "#64748b",
        brightRed: "#ff9aa2",
        brightGreen: "#a7f3c4",
        brightYellow: "#ffe49a",
        brightBlue: "#a8c7ff",
        brightMagenta: "#ddb6f2",
        brightCyan: "#b8ecff",
        brightWhite: "#ffffff",
      },
    });
    const fitAddon = new FitAddon();
    const reader = connection.readable.getReader();
    const writer = connection.writable.getWriter();
    const textEncoder = new TextEncoder();
    let writeQueue = Promise.resolve();

    terminal.loadAddon(fitAddon);
    terminal.open(container);
    const fitTerminal = (): void => {
      try {
        fitAddon.fit();
      } catch {
        return;
      }
    };
    fitTerminal();

    const resizeObserver = new ResizeObserver(fitTerminal);
    resizeObserver.observe(container);
    const inputSubscription = terminal.onData((data) => {
      const encodedData = textEncoder.encode(data);
      writeQueue = writeQueue
        .then(() => writer.write(encodedData))
        .catch((error: unknown) => {
          if (terminalResourcesRef.current !== resources) return;
          void handleTerminalFailure(`Terminal input failed: ${errorMessage(error)}`);
        });
    });

    const resources: TerminalResources = {
      disposed: false,
      terminal,
      fitAddon,
      resizeObserver,
      inputSubscription,
      reader,
      writer,
    };
    terminalResourcesRef.current = resources;
    terminal.focus();

    void (async () => {
      try {
        while (true) {
          const result = await reader.read();
          if (result.done) {
            if (terminalResourcesRef.current === resources) {
              await handleTerminalFailure("The remote tunnel closed the connection.");
            }
            return;
          }
          if (terminalResourcesRef.current !== resources) return;
          terminal.write(result.value);
        }
      } catch (error) {
        if (
          terminalResourcesRef.current !== resources ||
          operationControllerRef.current?.signal.aborted ||
          !mountedRef.current
        ) {
          return;
        }
        await handleTerminalFailure(`Tunnel output failed: ${errorMessage(error)}`);
      }
    })();

    return () => {
      if (terminalResourcesRef.current === resources) {
        terminalResourcesRef.current = null;
      }
      disposeTerminalResources(resources);
    };
  }, [handleTerminalFailure, status]);

  const connect = async (): Promise<void> => {
    if (status !== "disconnected") return;

    await releaseResources();
    const sequence = ++lifecycleSequenceRef.current;
    const controller = new AbortController();
    operationControllerRef.current = controller;
    setConnectionError(null);
    setStatus("connecting");

    let agent: BrowserTunnelAgent | null = null;
    let connection: BrowserTunnelConnection | null = null;
    try {
      agent = await BrowserTunnelAgent.create({ signal: controller.signal });
      connection = await agent.broker(tunnel.id, controller.signal);

      const stale =
        controller.signal.aborted ||
        !mountedRef.current ||
        lifecycleSequenceRef.current !== sequence;
      if (stale) {
        await closeBestEffort(connection, agent);
        return;
      }

      agentRef.current = agent;
      connectionRef.current = connection;
      setStatus("connected");
    } catch (error) {
      await closeBestEffort(connection, agent);
      if (controller.signal.aborted || !mountedRef.current) return;
      setStatus("disconnected");
      setConnectionError(errorMessage(error));
    }
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        {status === "connected" ? (
          <Status tone="up">Session open</Status>
        ) : status === "connecting" ? (
          <Status tone="idle">Connecting</Status>
        ) : (
          <Status tone="idle">No session</Status>
        )}
        <span className="text-muted-foreground text-sm">
          A temporary consume-only client in this browser, removed when you disconnect.
        </span>
        <div className="ml-auto">
          {status === "connected" ? (
            <Button variant="outline" size="sm" onClick={() => void disconnect()}>
              <UnplugIcon data-icon="inline-start" />
              Disconnect
            </Button>
          ) : (
            <Button size="sm" onClick={() => void connect()} disabled={status === "connecting"}>
              {status === "connecting" ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <PlugIcon data-icon="inline-start" />
              )}
              {status === "connecting" ? "Connecting…" : "Connect"}
            </Button>
          )}
        </div>
      </div>

      {connectionError && (
        <Alert variant="destructive">
          <AlertTitle>Browser tunnel disconnected</AlertTitle>
          <AlertDescription>{connectionError}</AlertDescription>
        </Alert>
      )}

      {status === "connected" ? (
        <div
          className="bg-muted min-h-[20rem] flex-1 overflow-hidden rounded-lg border p-2 md:min-h-[28rem]"
          role="region"
          aria-label={`Raw byte terminal for ${tunnel.name}`}
        >
          <div ref={terminalContainerRef} className="h-full min-h-[19rem] w-full md:min-h-[27rem]" />
        </div>
      ) : (
        <Empty className="min-h-56 border">
          <EmptyHeader>
            <EmptyTitle>Raw byte terminal</EmptyTitle>
            <EmptyDescription>
              Bytes pass through without a PTY protocol, so this works best with shells,
              serial streams and other text protocols. Nothing connects until you press
              Connect.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      )}
    </div>
  );
}
