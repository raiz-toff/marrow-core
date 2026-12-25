export type DiffLineKind = "equal" | "add" | "del" | "mod";

export interface DualColumnDiffLine {
  readonly kind: DiffLineKind;
  readonly beforeIdx: number;
  readonly afterIdx: number;
  readonly beforeLine: string;
  readonly afterLine: string;
}

export interface DualColumnDiffHunk {
  readonly rowOffset: number;
  readonly rowCount: number;
  readonly kind: Exclude<DiffLineKind, "equal">;
  readonly beforeIdx: number;
  readonly afterIdx: number;
}

export interface DualColumnDiffResult {
  readonly lines: ReadonlyArray<DualColumnDiffLine>;
  readonly hunks: ReadonlyArray<DualColumnDiffHunk>;
  readonly hunkOffsets: Uint32Array;
  readonly addedCount: number;
  readonly deletedCount: number;
  readonly modifiedCount: number;
}

export type DiffFilterWorkerRequest =
  | {
      readonly id: number;
      readonly op: "diff";
      readonly payload: {
        readonly beforeLines: ReadonlyArray<string>;
        readonly afterLines: ReadonlyArray<string>;
      };
    }
  | {
      readonly id: number;
      readonly op: "filter";
      readonly payload: {
        readonly rows: ReadonlyArray<Record<string, unknown>>;
        readonly query: string;
      };
    };

export interface DiffFilterWorkerResponse {
  readonly id: number;
  readonly result?: DualColumnDiffResult | Uint32Array;
  readonly error?: string;
}

export interface WorkerPortLike {
  postMessage(message: unknown, transfer?: Transferable[]): void;
  addEventListener(
    type: "message",
    listener: (event: { readonly data: unknown }) => void,
  ): void;
  removeEventListener(
    type: "message",
    listener: (event: { readonly data: unknown }) => void,
  ): void;
  terminate(): void;
}

export interface DiffFilterClientOptions {
  readonly createWorker?: () => WorkerPortLike | null;
}

type RawEditOp =
  | { readonly op: "equal"; readonly beforeIdx: number; readonly afterIdx: number }
  | { readonly op: "del"; readonly beforeIdx: number }
  | { readonly op: "add"; readonly afterIdx: number };

function computeMyersEditOps(
  beforeSlice: ReadonlyArray<string>,
  beforeOffset: number,
  afterSlice: ReadonlyArray<string>,
  afterOffset: number,
): RawEditOp[] {
  const n = beforeSlice.length;
  const m = afterSlice.length;

  if (n === 0 && m === 0) {
    return [];
  }
  if (n === 0) {
    const adds: RawEditOp[] = [];
    for (let j = 0; j < m; j += 1) {
      adds.push({ op: "add", afterIdx: afterOffset + j });
    }
    return adds;
  }
  if (m === 0) {
    const dels: RawEditOp[] = [];
    for (let i = 0; i < n; i += 1) {
      dels.push({ op: "del", beforeIdx: beforeOffset + i });
    }
    return dels;
  }

  const maxD = n + m;
  const vOffset = maxD;
  const v = new Int32Array(2 * maxD + 1);
  const trace: Int32Array[] = [];
  let reachedD = maxD;

  outer: for (let d = 0; d <= maxD; d += 1) {
    trace.push(v.slice());
    for (let k = -d; k <= d; k += 2) {
      const leftVal = v[vOffset + k - 1] ?? 0;
      const rightVal = v[vOffset + k + 1] ?? 0;
      let x: number;
      if (k === -d || (k !== d && leftVal < rightVal)) {
        x = rightVal;
      } else {
        x = leftVal + 1;
      }
      let y = x - k;
      while (x < n && y < m && beforeSlice[x] === afterSlice[y]) {
        x += 1;
        y += 1;
      }
      v[vOffset + k] = x;
      if (x >= n && y >= m) {
        reachedD = d;
        break outer;
      }
    }
  }

  const reversed: RawEditOp[] = [];
  let x = n;
  let y = m;

  for (let d = reachedD; d > 0; d -= 1) {
    const vPrev = trace[d];
    if (vPrev === undefined) {
      break;
    }
    const k = x - y;
    const leftVal = vPrev[vOffset + k - 1] ?? 0;
    const rightVal = vPrev[vOffset + k + 1] ?? 0;
    const inserted = k === -d || (k !== d && leftVal < rightVal);
    const prevK = inserted ? k + 1 : k - 1;
    const prevX = vPrev[vOffset + prevK] ?? 0;
    const prevY = prevX - prevK;
    const snakeStartX = inserted ? prevX : prevX + 1;
    const snakeStartY = inserted ? prevY + 1 : prevY;

    while (x > snakeStartX && y > snakeStartY) {
      x -= 1;
      y -= 1;
      reversed.push({
        op: "equal",
        beforeIdx: beforeOffset + x,
        afterIdx: afterOffset + y,
      });
    }

    if (inserted) {
      reversed.push({ op: "add", afterIdx: afterOffset + prevY });
    } else {
      reversed.push({ op: "del", beforeIdx: beforeOffset + prevX });
    }

    x = prevX;
    y = prevY;
  }

  while (x > 0 && y > 0) {
    x -= 1;
    y -= 1;
    reversed.push({
      op: "equal",
      beforeIdx: beforeOffset + x,
      afterIdx: afterOffset + y,
    });
  }

  reversed.reverse();
  return reversed;
}

export function computeDualColumnDiff(
  beforeLines: ReadonlyArray<string>,
  afterLines: ReadonlyArray<string>,
): DualColumnDiffResult {
  const n = beforeLines.length;
  const m = afterLines.length;

  let prefixLen = 0;
  while (
    prefixLen < n &&
    prefixLen < m &&
    beforeLines[prefixLen] === afterLines[prefixLen]
  ) {
    prefixLen += 1;
  }

  let suffixLen = 0;
  while (
    suffixLen < n - prefixLen &&
    suffixLen < m - prefixLen &&
    beforeLines[n - 1 - suffixLen] === afterLines[m - 1 - suffixLen]
  ) {
    suffixLen += 1;
  }

  const lines: DualColumnDiffLine[] = [];
  const hunks: DualColumnDiffHunk[] = [];
  let addedCount = 0;
  let deletedCount = 0;
  let modifiedCount = 0;

  for (let i = 0; i < prefixLen; i += 1) {
    const text = beforeLines[i] ?? "";
    lines.push({
      kind: "equal",
      beforeIdx: i,
      afterIdx: i,
      beforeLine: text,
      afterLine: text,
    });
  }

  const midBefore = beforeLines.slice(prefixLen, n - suffixLen);
  const midAfter = afterLines.slice(prefixLen, m - suffixLen);
  const ops = computeMyersEditOps(midBefore, prefixLen, midAfter, prefixLen);

  let opIdx = 0;
  while (opIdx < ops.length) {
    const current = ops[opIdx];
    if (current === undefined) {
      break;
    }

    if (current.op === "equal") {
      lines.push({
        kind: "equal",
        beforeIdx: current.beforeIdx,
        afterIdx: current.afterIdx,
        beforeLine: beforeLines[current.beforeIdx] ?? "",
        afterLine: afterLines[current.afterIdx] ?? "",
      });
      opIdx += 1;
      continue;
    }

    const pendingDels: number[] = [];
    const pendingAdds: number[] = [];

    while (opIdx < ops.length) {
      const step = ops[opIdx];
      if (step === undefined || step.op === "equal") {
        break;
      }
      if (step.op === "del") {
        pendingDels.push(step.beforeIdx);
      } else {
        pendingAdds.push(step.afterIdx);
      }
      opIdx += 1;
    }

    const hunkStartRow = lines.length;
    const pairedCount = Math.min(pendingDels.length, pendingAdds.length);

    for (let p = 0; p < pairedCount; p += 1) {
      const bIdx = pendingDels[p] ?? 0;
      const aIdx = pendingAdds[p] ?? 0;
      lines.push({
        kind: "mod",
        beforeIdx: bIdx,
        afterIdx: aIdx,
        beforeLine: beforeLines[bIdx] ?? "",
        afterLine: afterLines[aIdx] ?? "",
      });
      modifiedCount += 1;
    }

    for (let d = pairedCount; d < pendingDels.length; d += 1) {
      const bIdx = pendingDels[d] ?? 0;
      lines.push({
        kind: "del",
        beforeIdx: bIdx,
        afterIdx: -1,
        beforeLine: beforeLines[bIdx] ?? "",
        afterLine: "",
      });
      deletedCount += 1;
    }

    for (let a = pairedCount; a < pendingAdds.length; a += 1) {
      const aIdx = pendingAdds[a] ?? 0;
      lines.push({
        kind: "add",
        beforeIdx: -1,
        afterIdx: aIdx,
        beforeLine: "",
        afterLine: afterLines[aIdx] ?? "",
      });
      addedCount += 1;
    }

    const firstChanged = lines[hunkStartRow];
    if (firstChanged !== undefined && firstChanged.kind !== "equal") {
      hunks.push({
        rowOffset: hunkStartRow,
        rowCount: lines.length - hunkStartRow,
        kind: firstChanged.kind,
        beforeIdx: firstChanged.beforeIdx,
        afterIdx: firstChanged.afterIdx,
      });
    }
  }

  for (let s = 0; s < suffixLen; s += 1) {
    const bIdx = n - suffixLen + s;
    const aIdx = m - suffixLen + s;
    const text = beforeLines[bIdx] ?? "";
    lines.push({
      kind: "equal",
      beforeIdx: bIdx,
      afterIdx: aIdx,
      beforeLine: text,
      afterLine: text,
    });
  }

  const hunkOffsets = new Uint32Array(hunks.length);
  for (let h = 0; h < hunks.length; h += 1) {
    const hunk = hunks[h];
    hunkOffsets[h] = hunk !== undefined ? hunk.rowOffset : 0;
  }

  return {
    lines,
    hunks,
    hunkOffsets,
    addedCount,
    deletedCount,
    modifiedCount,
  };
}

export function stepDiffHunkOffset(
  hunkOffsets: Uint32Array,
  currentRowOffset: number,
  direction: "next" | "prev",
): number {
  const count = hunkOffsets.length;
  if (count === 0) {
    return -1;
  }

  if (direction === "next") {
    let lo = 0;
    let hi = count;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if ((hunkOffsets[mid] ?? 0) <= currentRowOffset) {
        lo = mid + 1;
      } else {
        hi = mid;
      }
    }
    const targetIdx = lo < count ? lo : count - 1;
    return hunkOffsets[targetIdx] ?? -1;
  }

  let lo = 0;
  let hi = count;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if ((hunkOffsets[mid] ?? 0) < currentRowOffset) {
      lo = mid + 1;
    } else {
      hi = mid;
    }
  }
  const targetIdx = lo > 0 ? lo - 1 : 0;
  return hunkOffsets[targetIdx] ?? -1;
}

interface ParsedFilterClause {
  readonly key: string | null;
  readonly keyParts: ReadonlyArray<string>;
  readonly needle: string;
}

function parseFilterClauses(query: string): ParsedFilterClause[] {
  const trimmed = query.trim();
  if (trimmed.length === 0) {
    return [];
  }

  const tokens: string[] = [];
  let current = "";
  let inQuotes = false;

  for (let i = 0; i < trimmed.length; i += 1) {
    const ch = trimmed[i] ?? "";
    if (ch === '"') {
      inQuotes = !inQuotes;
      continue;
    }
    if (!inQuotes && /\s/.test(ch)) {
      if (current.length > 0) {
        tokens.push(current);
        current = "";
      }
      continue;
    }
    current += ch;
  }
  if (current.length > 0) {
    tokens.push(current);
  }

  const clauses: ParsedFilterClause[] = [];
  for (const raw of tokens) {
    const colonIdx = raw.indexOf(":");
    if (colonIdx > 0 && colonIdx < raw.length - 1) {
      const key = raw.slice(0, colonIdx).toLowerCase();
      const needle = raw.slice(colonIdx + 1).toLowerCase();
      clauses.push({
        key,
        keyParts: key.split("."),
        needle,
      });
    } else {
      clauses.push({
        key: null,
        keyParts: [],
        needle: raw.toLowerCase(),
      });
    }
  }
  return clauses;
}

function valueContainsNeedle(value: unknown, needle: string, depth: number): boolean {
  if (value === null || value === undefined) {
    return false;
  }
  if (typeof value === "string") {
    return value.toLowerCase().includes(needle);
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value).toLowerCase().includes(needle);
  }
  if (depth >= 2) {
    return false;
  }
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i += 1) {
      if (valueContainsNeedle(value[i], needle, depth + 1)) {
        return true;
      }
    }
    return false;
  }
  if (typeof value === "object") {
    const record = value as Record<string, unknown>;
    for (const val of Object.values(record)) {
      if (valueContainsNeedle(val, needle, depth + 1)) {
        return true;
      }
    }
  }
  return false;
}

function lookupCaseInsensitivePath(
  row: Record<string, unknown>,
  keyParts: ReadonlyArray<string>,
): unknown {
  let cursor: unknown = row;
  for (let i = 0; i < keyParts.length; i += 1) {
    if (cursor === null || cursor === undefined || typeof cursor !== "object") {
      return undefined;
    }
    const targetKey = keyParts[i] ?? "";
    const rec = cursor as Record<string, unknown>;
    if (Object.prototype.hasOwnProperty.call(rec, targetKey)) {
      cursor = rec[targetKey];
      continue;
    }
    let matchedKey: string | undefined;
    for (const candidate of Object.keys(rec)) {
      if (candidate.toLowerCase() === targetKey) {
        matchedKey = candidate;
        break;
      }
    }
    if (matchedKey === undefined) {
      return undefined;
    }
    cursor = rec[matchedKey];
  }
  return cursor;
}

function rowMatchesClause(
  row: Record<string, unknown>,
  clause: ParsedFilterClause,
): boolean {
  if (clause.key !== null) {
    const fieldVal = lookupCaseInsensitivePath(row, clause.keyParts);
    return valueContainsNeedle(fieldVal, clause.needle, 0);
  }
  return valueContainsNeedle(row, clause.needle, 0);
}

export function filterRowsToIndices<TRow extends object>(
  rows: ReadonlyArray<TRow>,
  query: string,
): Uint32Array {
  const rowCount = rows.length;
  const clauses = parseFilterClauses(query);

  if (clauses.length === 0) {
    const all = new Uint32Array(rowCount);
    for (let i = 0; i < rowCount; i += 1) {
      all[i] = i;
    }
    return all;
  }

  const scratch = new Uint32Array(rowCount);
  let matchCount = 0;

  for (let i = 0; i < rowCount; i += 1) {
    const row = rows[i] as unknown as Record<string, unknown> | undefined;
    if (row === undefined) {
      continue;
    }
    let allMatched = true;
    for (let c = 0; c < clauses.length; c += 1) {
      const clause = clauses[c];
      if (clause !== undefined && !rowMatchesClause(row, clause)) {
        allMatched = false;
        break;
      }
    }
    if (allMatched) {
      scratch[matchCount] = i;
      matchCount += 1;
    }
  }

  return scratch.slice(0, matchCount);
}

function tryCreateDefaultWorker(): WorkerPortLike | null {
  if (typeof Worker !== "function") {
    return null;
  }
  try {
    const workerUrl = new URL("./diffFilter.worker.ts", import.meta.url);
    return new Worker(workerUrl, { type: "module" }) as unknown as WorkerPortLike;
  } catch {
    return null;
  }
}

interface PendingJob {
  readonly resolve: (value: unknown) => void;
  readonly reject: (reason: Error) => void;
}

export class DiffFilterClient {
  private readonly worker: WorkerPortLike | null;
  private readonly pending = new Map<number, PendingJob>();
  private readonly handleMessage: (event: { readonly data: unknown }) => void;
  private nextId = 1;
  private disposed = false;

  constructor(options?: DiffFilterClientOptions) {
    this.worker =
      options?.createWorker !== undefined
        ? options.createWorker()
        : tryCreateDefaultWorker();

    this.handleMessage = (event: { readonly data: unknown }): void => {
      const payload = event.data as DiffFilterWorkerResponse | null | undefined;
      if (!payload || typeof payload.id !== "number") {
        return;
      }
      const job = this.pending.get(payload.id);
      if (job === undefined) {
        return;
      }
      this.pending.delete(payload.id);
      if (typeof payload.error === "string" && payload.error.length > 0) {
        job.reject(new Error(payload.error));
      } else {
        job.resolve(payload.result);
      }
    };

    if (this.worker !== null) {
      this.worker.addEventListener("message", this.handleMessage);
    }
  }

  public isUsingWorker(): boolean {
    return this.worker !== null && !this.disposed;
  }

  public async diff(
    beforeLines: ReadonlyArray<string>,
    afterLines: ReadonlyArray<string>,
  ): Promise<DualColumnDiffResult> {
    if (this.disposed) {
      throw new Error("DiffFilterClient is disposed");
    }
    if (this.worker === null) {
      return computeDualColumnDiff(beforeLines, afterLines);
    }
    const id = this.nextId;
    this.nextId += 1;
    const req: DiffFilterWorkerRequest = {
      id,
      op: "diff",
      payload: { beforeLines, afterLines },
    };
    return (await this.dispatchRequest(id, req)) as DualColumnDiffResult;
  }

  public async filter<TRow extends object>(
    rows: ReadonlyArray<TRow>,
    query: string,
  ): Promise<Uint32Array> {
    if (this.disposed) {
      throw new Error("DiffFilterClient is disposed");
    }
    if (this.worker === null) {
      return filterRowsToIndices(rows, query);
    }
    const id = this.nextId;
    this.nextId += 1;
    const req: DiffFilterWorkerRequest = {
      id,
      op: "filter",
      payload: {
        rows: rows as unknown as ReadonlyArray<Record<string, unknown>>,
        query,
      },
    };
    return (await this.dispatchRequest(id, req)) as Uint32Array;
  }

  public dispose(): void {
    if (this.disposed) {
      return;
    }
    this.disposed = true;
    if (this.worker !== null) {
      this.worker.removeEventListener("message", this.handleMessage);
      this.worker.terminate();
    }
    for (const job of Array.from(this.pending.values())) {
      job.reject(new Error("DiffFilterClient disposed"));
    }
    this.pending.clear();
  }

  private dispatchRequest(
    id: number,
    request: DiffFilterWorkerRequest,
  ): Promise<unknown> {
    const activeWorker = this.worker;
    if (activeWorker === null) {
      return Promise.reject(new Error("Worker unavailable"));
    }
    return new Promise<unknown>((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      try {
        activeWorker.postMessage(request);
      } catch (err) {
        this.pending.delete(id);
        reject(err instanceof Error ? err : new Error(String(err)));
      }
    });
  }
}
