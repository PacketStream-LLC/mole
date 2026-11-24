export interface WebSocketByteStream {
  readonly readable: ReadableStream<Uint8Array>;
  readonly writable: WritableStream<Uint8Array>;
  readonly opened: Promise<void>;
  close(code?: number, reason?: string): void;
}

export interface WebSocketByteStreamOptions {
  readonly signal?: AbortSignal;
}

function abortError(signal: AbortSignal): DOMException {
  if (signal.reason instanceof DOMException) return signal.reason;
  return new DOMException("The operation was aborted", "AbortError");
}

function socketError(message: string): Error {
  return new Error(`browser tunnel websocket: ${message}`);
}

export function adaptWebSocket(
  socket: WebSocket,
  options: WebSocketByteStreamOptions = {},
): WebSocketByteStream {
  socket.binaryType = "arraybuffer";

  let readableController: ReadableStreamDefaultController<Uint8Array> | undefined;
  let readableFinished = false;
  let writableFinished = false;

  let resolveOpened: () => void = () => undefined;
  let rejectOpened: (reason: unknown) => void = () => undefined;
  const opened = new Promise<void>((resolve, reject) => {
    resolveOpened = resolve;
    rejectOpened = reject;
  });

  const cleanup = (): void => {
    socket.removeEventListener("open", handleOpen);
    socket.removeEventListener("message", handleMessage);
    socket.removeEventListener("error", handleError);
    socket.removeEventListener("close", handleClose);
    options.signal?.removeEventListener("abort", handleAbort);
  };

  const failReadable = (reason: unknown): void => {
    if (readableFinished) return;
    readableFinished = true;
    readableController?.error(reason);
  };

  const closeReadable = (): void => {
    if (readableFinished) return;
    readableFinished = true;
    readableController?.close();
  };

  const closeSocket = (code = 1000, reason = ""): void => {
    if (socket.readyState === WebSocket.CLOSING || socket.readyState === WebSocket.CLOSED) {
      return;
    }
    socket.close(code, reason);
  };

  const handleOpen = (): void => {
    resolveOpened();
  };

  const handleMessage = (event: MessageEvent<unknown>): void => {
    if (!(event.data instanceof ArrayBuffer)) {
      const reason = socketError("received a non-binary data frame");
      failReadable(reason);
      closeSocket(1003, "binary frames required");
      return;
    }
    readableController?.enqueue(new Uint8Array(event.data));
  };

  const handleError = (): void => {
    const reason = socketError("connection failed");
    rejectOpened(reason);
    failReadable(reason);
    closeSocket(1011, "connection failed");
  };

  const handleClose = (event: CloseEvent): void => {
    cleanup();
    if (event.wasClean || event.code === 1000) {
      closeReadable();
      rejectOpened(socketError("closed before opening"));
      return;
    }
    const suffix = event.reason ? `: ${event.reason}` : "";
    const reason = socketError(`closed with code ${event.code}${suffix}`);
    rejectOpened(reason);
    failReadable(reason);
  };

  const handleAbort = (): void => {
    const signal = options.signal;
    if (!signal) return;
    const reason = abortError(signal);
    rejectOpened(reason);
    failReadable(reason);
    closeSocket(1000, "aborted");
  };

  const readable = new ReadableStream<Uint8Array>({
    start(controller) {
      readableController = controller;
    },
    cancel() {
      closeSocket(1000, "readable cancelled");
    },
  });

  const writable = new WritableStream<Uint8Array>({
    async write(chunk) {
      if (!(chunk instanceof Uint8Array)) {
        throw new TypeError("browser tunnel websocket only accepts Uint8Array chunks");
      }
      await opened;
      if (writableFinished || socket.readyState !== WebSocket.OPEN) {
        throw socketError("cannot write to a closed connection");
      }
      socket.send(chunk);
    },
    close() {
      writableFinished = true;
      closeSocket();
    },
    abort() {
      writableFinished = true;
      closeSocket(1000, "writable aborted");
    },
  });

  socket.addEventListener("open", handleOpen);
  socket.addEventListener("message", handleMessage);
  socket.addEventListener("error", handleError);
  socket.addEventListener("close", handleClose);

  if (socket.readyState === WebSocket.OPEN) {
    resolveOpened();
  } else if (socket.readyState === WebSocket.CLOSING || socket.readyState === WebSocket.CLOSED) {
    const reason = socketError("is already closed");
    rejectOpened(reason);
    failReadable(reason);
  }

  if (options.signal?.aborted) {
    handleAbort();
  } else {
    options.signal?.addEventListener("abort", handleAbort, { once: true });
  }

  return {
    readable,
    writable,
    opened,
    close: closeSocket,
  };
}
