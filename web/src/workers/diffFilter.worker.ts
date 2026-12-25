import {
  computeDualColumnDiff,
  filterRowsToIndices,
  type DiffFilterWorkerRequest,
  type DiffFilterWorkerResponse,
} from "./diffFilterEngine";

export interface DedicatedWorkerScopeLike {
  postMessage(message: DiffFilterWorkerResponse, transfer?: Transferable[]): void;
  addEventListener?(
    type: "message",
    listener: (event: { readonly data: unknown }) => void,
  ): void;
}

export function processDiffFilterWorkerMessage(
  rawData: unknown,
  reply: (
    response: DiffFilterWorkerResponse,
    transfer?: Transferable[],
  ) => void,
): void {
  if (rawData === null || typeof rawData !== "object") {
    return;
  }

  const req = rawData as Partial<DiffFilterWorkerRequest>;
  if (typeof req.id !== "number") {
    return;
  }

  try {
    if (req.op === "filter" && req.payload && "rows" in req.payload) {
      const indices = filterRowsToIndices(req.payload.rows, req.payload.query);
      reply({ id: req.id, result: indices }, [indices.buffer]);
      return;
    }

    if (req.op === "diff" && req.payload && "beforeLines" in req.payload) {
      const diffResult = computeDualColumnDiff(
        req.payload.beforeLines,
        req.payload.afterLines,
      );
      reply({ id: req.id, result: diffResult }, [
        diffResult.hunkOffsets.buffer,
      ]);
      return;
    }

    reply({ id: req.id, error: `Unsupported worker op: ${String(req.op)}` });
  } catch (err) {
    reply({
      id: req.id,
      error: err instanceof Error ? err.message : String(err),
    });
  }
}

export function attachDiffFilterWorker(scope: DedicatedWorkerScopeLike): void {
  if (typeof scope.addEventListener !== "function") {
    return;
  }
  scope.addEventListener("message", (event: { readonly data: unknown }) => {
    processDiffFilterWorkerMessage(event.data, (response, transfer) => {
      if (transfer !== undefined && transfer.length > 0) {
        scope.postMessage(response, transfer);
      } else {
        scope.postMessage(response);
      }
    });
  });
}

const isDedicatedWorkerGlobal =
  typeof self !== "undefined" &&
  typeof (self as unknown as { document?: unknown }).document === "undefined" &&
  typeof (self as unknown as DedicatedWorkerScopeLike).postMessage ===
    "function";

if (isDedicatedWorkerGlobal) {
  attachDiffFilterWorker(self as unknown as DedicatedWorkerScopeLike);
}
