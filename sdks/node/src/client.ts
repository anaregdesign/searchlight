import type { MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient, type Client as RpcClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-node";
import * as pb from "./gen/searchlight/v1/searchlight_pb.js";

export interface ClientOptions {
  /** HTTPS origin of a Searchlight Server. */
  baseUrl: string;
  /** PEM server trust bundle, client certificate chain and private key. */
  ca: string | Uint8Array;
  cert: string | Uint8Array;
  key: string | Uint8Array;
}

export interface CallOptions {
  signal?: AbortSignal;
  /** Defaults to 20 seconds. */
  timeoutMs?: number;
}

export interface Index {
  namespace: string;
  index: string;
  /** Opaque 16-byte identifier returned by describeIndex. */
  epoch: Uint8Array;
}

export interface Field {
  name: string;
  text: string;
}

/** A complete replacement or a tombstone. Both require a positive uint64 version. */
export type Change =
  | { type: "put"; id: string; version: bigint; fields: readonly Field[] }
  | { type: "delete"; id: string; version: bigint };

export interface WriteRequest extends Index {
  changes: readonly Change[];
}

export interface GetRequest extends Index {
  id: string;
}

export interface AnalyzeRequest extends Index {
  text: string;
}

export interface SearchRequest extends AnalyzeRequest {
  /** Omit for Mode.ALL. */
  mode?: pb.Mode;
  /** Defaults to 20. Maximum 100, reduced to 64 for projected results. */
  pageSize?: number;
  cursor?: Uint8Array;
  /** Return the requested fields in order. Omit for metadata only. */
  returnFields?: readonly string[];
}

/** Detects an explicit Server detail. Losing a reply can also leave a write uncertain. */
export function isCommitOutcomeUnknown(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.Unavailable &&
    error.findDetails(pb.CommitOutcomeUnknownSchema).length !== 0;
}

function pem(value: string | Uint8Array) {
  if (!(typeof value === "string" || value instanceof Uint8Array) || !value.length) {
    throw new TypeError("a nonempty PEM credential is required");
  }
  return typeof value === "string" ? value : Buffer.from(value);
}

function route({ namespace, index, epoch }: Index): Index {
  if (!(epoch instanceof Uint8Array) || epoch.length !== 16) {
    throw new TypeError("a 16-byte index epoch is required");
  }
  return { namespace: checkedText(namespace), index: checkedText(index), epoch };
}

// UTF-8 encoding would silently turn a lone surrogate into a replacement character.
function checkedText(text: string) {
  if (typeof text !== "string" || !text.isWellFormed()) throw new TypeError("invalid Unicode text");
  return text;
}

function encodeChange(change: Change): MessageInitShape<typeof pb.ChangeSchema> {
  const id = checkedText(change.id);
  const { version } = change;
  if (typeof version !== "bigint" || version < 1n || version >= (1n << 64n)) {
    throw new TypeError("version must be a positive uint64 bigint");
  }
  switch (change.type) {
    case "put": {
      if (!Array.isArray(change.fields)) throw new TypeError("expected a list of fields");
      const fields = Array.from(change.fields, ({ name, text }) => ({
        name: checkedText(name), text: checkedText(text),
      }));
      return { id, version, operation: { case: "put", value: { fields } } };
    }
    case "delete":
      if ("fields" in change) throw new TypeError("a delete cannot carry fields");
      return { id, version, operation: { case: "delete", value: {} } };
    default:
      throw new TypeError("expected a put or delete");
  }
}

/** A reusable binary ConnectRPC client. Each request carries its own explicit Namespace and index. */
export class Client {
  readonly #rpc: RpcClient<typeof pb.SearchlightService>;

  constructor({ baseUrl, ca, cert, key }: ClientOptions) {
    // Check the original string too, before URL normalizes paths or drops empty delimiters.
    if (!/^https:\/\/[^\s/?#@\\]+\/?$/i.test(baseUrl) || /:\/?$/.test(baseUrl)) {
      throw new TypeError("baseUrl must be an HTTPS origin");
    }
    const url = new URL(baseUrl);
    if (url.port === "0") throw new TypeError("invalid endpoint port");
    this.#rpc = createClient(pb.SearchlightService, createConnectTransport({
      baseUrl: url.origin,
      httpVersion: "1.1",
      nodeOptions: {
        ca: pem(ca), cert: pem(cert), key: pem(key),
        minVersion: "TLSv1.3", rejectUnauthorized: true,
      },
      useBinaryFormat: true,
      readMaxBytes: 4 << 20,
      writeMaxBytes: 4 << 20,
      defaultTimeoutMs: 20_000,
    }));
  }

  async describeIndex(namespace: string, index: string, options?: CallOptions): Promise<pb.DescribeIndexResponse> {
    const info = await this.#rpc.describeIndex({ namespace: checkedText(namespace), index: checkedText(index) }, options);
    if (info.epoch.length !== 16) throw new Error("invalid index epoch from Server");
    return info;
  }

  /** Submit the entire batch once. Preserve it for reconciliation after an uncertain reply. */
  async write(request: WriteRequest, options?: CallOptions): Promise<void> {
    const { changes } = request;
    if (!Array.isArray(changes) || changes.length < 1 || changes.length > 32) {
      throw new TypeError("expected 1 to 32 changes");
    }
    await this.#rpc.write({ ...route(request), changes: Array.from(changes, encodeChange) }, options);
  }

  /** Return the latest put or delete. An unseen ID throws Code.NotFound. */
  async get(request: GetRequest, options?: CallOptions): Promise<Change> {
    const id = checkedText(request.id);
    const { document } = await this.#rpc.get({ ...route(request), id }, options);
    if (!document || document.id !== id || !document.version) throw new Error("invalid Get document");
    const { version, operation } = document;
    switch (operation.case) {
      case "delete":
        return { type: "delete", id, version };
      case "put": {
        const fields = operation.value.fields.map(({ name, text }) => ({ name, text }));
        return { type: "put", id, version, fields };
      }
      default:
        throw new Error("missing Get operation");
    }
  }

  async analyze(request: AnalyzeRequest, options?: CallOptions): Promise<pb.AnalyzeResponse> {
    return this.#rpc.analyze({ ...route(request), text: checkedText(request.text) }, options);
  }

  async search(request: SearchRequest, options?: CallOptions): Promise<pb.SearchResponse> {
    const { mode, pageSize, cursor, returnFields } = request;
    if (mode !== undefined && ![pb.Mode.UNSPECIFIED, pb.Mode.ALL, pb.Mode.ANY, pb.Mode.PHRASE].includes(mode)) {
      throw new TypeError("invalid search mode");
    }
    if (returnFields !== undefined && !Array.isArray(returnFields)) throw new TypeError("expected a list of field names");
    if (cursor !== undefined && !(cursor instanceof Uint8Array)) throw new TypeError("expected cursor bytes");
    if (pageSize !== undefined &&
        (!Number.isInteger(pageSize) || pageSize < 1 || pageSize > (returnFields?.length ? 64 : 100))) {
      throw new TypeError("invalid page size");
    }
    return this.#rpc.search({
      ...route(request), text: checkedText(request.text), mode, pageSize, cursor,
      returnFields: returnFields === undefined ? undefined : Array.from(returnFields, checkedText),
    }, options);
  }
}
