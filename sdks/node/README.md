# Searchlight SDK for Node.js and Bun

Search multilingual text, write versioned documents and inspect the terms produced by Searchlight's analyzer. This ESM package includes TypeScript declarations. It targets Node.js 22+ and Bun 1.3.14.

```sh
npm install --save-exact searchlight-sdk@0.2.0
```

To install from a checkout, run `npm ci --ignore-scripts && npm pack` in `sdks/node`. In your application directory run `npm install /path/to/searchlight/sdks/node/searchlight-sdk-0.2.0.tgz`.

## Write and search

Use a writer identity with access to the `articles` index in Namespace `main`. The certificate must have one URI SAN. Pass the HTTPS origin and PEM credentials to a reusable `Client`. For a disposable deployment, run `scripts/check-hitch.sh direct --serve` from the [repository](https://github.com/anaregdesign/searchlight) and keep that terminal open.

Save this as `search.mjs` in your application and run `node search.mjs HTTPS_URL WRITER_DIRECTORY` with the two values printed by the script.

```js
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { Client, Mode } from "searchlight-sdk";

const [baseUrl, dir] = process.argv.slice(2);
const pem = name => readFileSync(join(dir, name + ".pem"));
const client = new Client({
  baseUrl, ca: pem("ca"), cert: pem("cert"), key: pem("key"),
});

const namespace = "main";
const index = "articles";
const { epoch } = await client.describeIndex(namespace, index);
const route = { namespace, index, epoch };
const changes = [{
  type: "put", id: "station", version: 1n,
  fields: [{ name: "body", text: "東京駅, Go" }],
}];
await client.write({ ...route, changes });

const query = {
  ...route, text: "東京駅 GO", mode: Mode.PHRASE, returnFields: ["body"],
};
const { hits } = await client.search(query);
for (const hit of hits) {
  console.log(hit.id, hit.version, hit.scoreNanos, hit.fields[0]?.text);
}
```

On an empty index the example prints `station 1n 863046216n 東京駅, Go`. Versions and scores are `bigint`. The epoch and cursors are opaque `Uint8Array` values. Pass the epoch from `describeIndex` to every other call.

## Read, analyze and paginate

- `await client.get({ ...route, id: "station" })` returns the most recent change, including tombstones. Check `change.type === "put"` before reading `change.fields`. An unseen ID raises `Code.NotFound`.
- `await client.analyze({ ...route, text: "Ｇｏ東京駅" })` returns `atoms` with ordered terms and widths. The second atom has width 3 and terms `["B東京", "B京駅"]`.
- `search` defaults to `Mode.ALL` and 20 hits. Use `Mode.ANY` to match any complete atom or `Mode.PHRASE` for a sequence in one field. Omit `returnFields` for metadata only and a maximum `pageSize` of 100. Request up to 64 projected hits per page. Each hit includes present fields in request order, including empty strings.

For another page, keep the query, projection, page size and identity unchanged. Stop when `nextCursor.length` is zero.

```js
let page = await client.search(query);
while (page.nextCursor.length) {
  page = await client.search({ ...query, cursor: page.nextCursor });
  console.log(page.hits);
}
```

If the index changed, a cursor can fail with `Code.FailedPrecondition`. Describe the index again and restart the search from the first page.

## Replace, delete and reconcile

A write accepts 1–32 changes to distinct IDs as a single atomic batch. A put replaces all fields. Use positive `bigint` versions up to 2⁶⁴−1. Increase the version on each change, including deletion and recreation.

```js
await client.write({
  ...route, changes: [{ type: "delete", id: "station", version: 2n }],
});
```

Every method accepts an optional second argument with `signal` and `timeoutMs`. The default timeout is 20 seconds. Import `ConnectError`, `Code` and `isCommitOutcomeUnknown` from `searchlight-sdk` to handle RPC failures. The helper detects an explicit unknown outcome from the Server. A timeout, lost reply or cancellation after submission may also leave a write uncertain.

The SDK never retries writes automatically. Preserve the original epoch and entire batch. Check each ID with `get` before acknowledging work. A missing or older version can still change while the write settles. If retrying, send the exact same batch and epoch. See [the service contract](https://github.com/anaregdesign/searchlight/blob/main/docs/specification.md) for version conflicts, reconciliation and cutovers.

## Develop from a checkout

From `sdks/node`, run the following with Node.js, Bun, Go and Buf installed.

```sh
npm ci --ignore-scripts
npm run generate
npm run build
npm test
npm run test:bun
npm run test:package
```

Generation reads the shared Protobuf schema in `pb/`. The package check installs the packed archive in a fresh application, type-checks the consumer and exercises all five RPCs against a Go Connect fixture over mTLS on both runtimes. For a live test against two Servers and disposable Hitch Stores, run `SEARCHLIGHT_TEST_NODE=1 scripts/check-hitch.sh direct` from the repository root after building the SDK.
