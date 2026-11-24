export const MAX_STREAM_HANDSHAKE_FRAME_LENGTH = 1 << 16;

export interface StreamHello {
  readonly session_id: string;
  readonly tunnel_id: string;
  readonly ticket: string;
}

export interface StreamHelloAck {
  readonly ok: boolean;
  readonly error?: string;
}

export interface ConsumedStreamHelloAck {
  readonly acknowledgement: StreamHelloAck;
  readonly readable: ReadableStream<Uint8Array>;
}

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder("utf-8", { fatal: true });

function encodeJSONFrame(value: unknown): Uint8Array {
  const payload = textEncoder.encode(JSON.stringify(value));
  if (payload.byteLength > MAX_STREAM_HANDSHAKE_FRAME_LENGTH) {
    throw new RangeError(`transport: frame too large (${payload.byteLength} bytes)`);
  }

  const frame = new Uint8Array(4 + payload.byteLength);
  new DataView(frame.buffer).setUint32(0, payload.byteLength, false);
  frame.set(payload, 4);
  return frame;
}

function parseStreamHelloAck(value: unknown): StreamHelloAck {
  if (typeof value !== "object" || value === null || !("ok" in value)) {
    throw new Error("transport: invalid stream acknowledgement");
  }

  const candidate = value as { ok: unknown; error?: unknown };
  if (typeof candidate.ok !== "boolean") {
    throw new Error("transport: invalid stream acknowledgement status");
  }
  if (candidate.error !== undefined && typeof candidate.error !== "string") {
    throw new Error("transport: invalid stream acknowledgement error");
  }

  return candidate.error === undefined
    ? { ok: candidate.ok }
    : { ok: candidate.ok, error: candidate.error };
}

function continuationStream(
  reader: ReadableStreamDefaultReader<Uint8Array>,
  initialChunk: Uint8Array,
): ReadableStream<Uint8Array> {
  let firstChunk: Uint8Array | undefined = initialChunk.byteLength > 0 ? initialChunk : undefined;

  return new ReadableStream<Uint8Array>({
    async pull(controller) {
      if (firstChunk !== undefined) {
        controller.enqueue(firstChunk);
        firstChunk = undefined;
        return;
      }

      const result = await reader.read();
      if (result.done) {
        reader.releaseLock();
        controller.close();
        return;
      }
      controller.enqueue(result.value);
    },
    async cancel(reason) {
      await reader.cancel(reason);
      reader.releaseLock();
    },
  });
}

export async function writeStreamHello(
  writable: WritableStream<Uint8Array>,
  hello: StreamHello,
): Promise<void> {
  const writer = writable.getWriter();
  try {
    await writer.write(encodeJSONFrame(hello));
  } finally {
    writer.releaseLock();
  }
}

export async function consumeStreamHelloAck(
  readable: ReadableStream<Uint8Array>,
): Promise<ConsumedStreamHelloAck> {
  const reader = readable.getReader();
  let buffered = new Uint8Array(0);

  try {
    for (;;) {
      if (buffered.byteLength >= 4) {
        const frameLength = new DataView(
          buffered.buffer,
          buffered.byteOffset,
          buffered.byteLength,
        ).getUint32(0, false);
        if (frameLength > MAX_STREAM_HANDSHAKE_FRAME_LENGTH) {
          throw new RangeError(`transport: frame too large (${frameLength} bytes)`);
        }

        const completeFrameLength = 4 + frameLength;
        if (buffered.byteLength >= completeFrameLength) {
          const jsonBytes = buffered.subarray(4, completeFrameLength);
          const remaining = buffered.slice(completeFrameLength);
          const decoded: unknown = JSON.parse(textDecoder.decode(jsonBytes));
          return {
            acknowledgement: parseStreamHelloAck(decoded),
            readable: continuationStream(reader, remaining),
          };
        }
      }

      const result = await reader.read();
      if (result.done) {
        throw new Error("transport: stream ended before acknowledgement");
      }

      const combined = new Uint8Array(buffered.byteLength + result.value.byteLength);
      combined.set(buffered);
      combined.set(result.value, buffered.byteLength);
      buffered = combined;
    }
  } catch (error) {
    reader.releaseLock();
    throw error;
  }
}

export async function performConsumeHandshake(
  readable: ReadableStream<Uint8Array>,
  writable: WritableStream<Uint8Array>,
  hello: StreamHello,
): Promise<ReadableStream<Uint8Array>> {
  await writeStreamHello(writable, hello);
  const result = await consumeStreamHelloAck(readable);
  if (!result.acknowledgement.ok) {
    await result.readable.cancel().catch(() => undefined);
    const detail = result.acknowledgement.error ?? "unknown error";
    throw new Error(`tunnel stream rejected: ${detail}`);
  }
  return result.readable;
}
