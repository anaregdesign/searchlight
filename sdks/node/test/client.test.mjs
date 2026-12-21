import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createInterface } from "node:readline";
import { after, before, test } from "node:test";
import { Client, Code, ConnectError, Mode, isCommitOutcomeUnknown } from "searchlight-sdk";

const index = "articles";
const station = {
  type: "put", id: "station", version: (1n << 53n) + 1n,
  fields: [{ name: "body", text: "東京駅, Go" }],
};
const removed = { type: "delete", id: "removed", version: (1n << 64n) - 1n };
const text = "東京駅 GO";
let server, done, credentials, client, route;

before(async () => {
  server = spawn("go", ["run", "./test/fixture.go"], { stdio: ["pipe", "pipe", "inherit"] });
  done = once(server, "close");
  const input = createInterface({ input: server.stdout });
  const { value } = await input[Symbol.asyncIterator]().next();
  assert.ok(value, "missing mTLS fixture endpoint");
  credentials = JSON.parse(value);
  client = new Client({ ...credentials, ca: Buffer.from(credentials.ca) });
  const { epoch } = await client.describeIndex("main", index);
  route = { namespace: "main", index, epoch };
}, { timeout: 120_000 });

after(async () => {
  server.stdin.end();
  const [code] = await done;
  assert.equal(code, 0);
});

test("only HTTPS origins with mTLS credentials are accepted", async () => {
  for (const baseUrl of [
    "http://host", "https://host:0", "https://host:", "https://host:65536",
    "https://user@host", "https://host/?", "https://host#", "https://host/a/..",
    "https://host/rpc", "https:///host",
  ]) {
    assert.throws(() => new Client({ ...credentials, baseUrl }), TypeError);
  }
  for (const key of ["ca", "cert", "key"]) {
    assert.throws(() => new Client({ ...credentials, [key]: "" }), TypeError);
  }
  const untrusted = new Client({ ...credentials, ca: credentials.cert });
  await assert.rejects(untrusted.describeIndex("main", index), /certificate/i);
});

test("DescribeIndex exposes discovery metadata and preserves access failures", async () => {
  const info = await client.describeIndex("main", index);
  assert.equal(info.analyzer, "mixed-1");
  assert.deepEqual(info.fields, ["body", "title"]);
  assert.equal(info.limits.pageSize, 100);
  assert.equal(info.limits.projectedPageSize, 64);
  assert.equal(info.epoch.length, 16);
  await assert.rejects(client.describeIndex("main", "private"), { code: Code.PermissionDenied });
  await assert.rejects(client.describeIndex("main", index, { signal: AbortSignal.abort() }), { code: Code.Canceled });
});

test("Write sends an atomic mixed batch with exact uint64 versions", async () => {
  await client.write({ ...route, changes: [station, removed] });
  assert.deepEqual(await client.get({ ...route, id: station.id }), station);
  assert.deepEqual(await client.get({ ...route, id: removed.id }), removed);
  await assert.rejects(client.get({ ...route, id: "unseen" }), { code: Code.NotFound });
  const stale = { ...route, id: station.id, epoch: new Uint8Array(16) };
  await assert.rejects(client.get(stale), { code: Code.FailedPrecondition });
});

test("invalid writes cannot silently change the submitted text, version or operation", async () => {
  const write = changes => client.write({ ...route, changes });
  await assert.rejects(write([]), TypeError);
  await assert.rejects(write(Array(33).fill(removed)), TypeError);
  for (const version of [1, "1", 0n, -1n, 1n << 64n]) {
    await assert.rejects(write([{ ...station, version }]), TypeError);
  }
  await assert.rejects(write([{ ...station, type: "patch" }]), TypeError);
  await assert.rejects(write([{ ...station, id: 1 }]), TypeError);
  await assert.rejects(write([{ ...removed, fields: [] }]), TypeError);
  await assert.rejects(write([{ ...station, fields: [{ name: "body", text: "\ud800" }] }]), TypeError);
});

test("a commit with unknown outcome returns the detail without an automatic retry", async () => {
  assert.equal(isCommitOutcomeUnknown(new ConnectError("transport", Code.Unavailable)), false);
  await assert.rejects(client.write({ ...route, changes: [removed] }), error =>
    error instanceof ConnectError && error.code === Code.Unavailable && isCommitOutcomeUnknown(error));
});

test("Analyze returns the Server's ordered terms and widths", async () => {
  const { atoms } = await client.analyze({ ...route, text: "Ｇｏ東京駅" });
  assert.deepEqual(atoms.map(a => [a.width, a.terms]), [[1, ["Wgo"]], [3, ["B東京", "B京駅"]]]);
});

test("Search preserves page defaults, ordered projection, score and opaque cursor", async () => {
  const plain = await client.search({ ...route, text });
  assert.equal(plain.hits[0].fields.length, 0);
  const query = { ...route, text, mode: Mode.PHRASE, pageSize: 1, returnFields: ["title", "body"] };
  const first = await client.search(query);
  assert.equal(first.hits[0].id, station.id);
  assert.equal(first.hits[0].version, station.version);
  assert.equal(first.hits[0].scoreNanos, 863046216n);
  const fields = hit => hit.fields.map(f => [f.name, f.text]);
  assert.deepEqual(fields(first.hits[0]), [["title", ""], ["body", "東京駅, Go"]]);
  assert.deepEqual([...first.nextCursor], [0, 255, 254, 0, 13]);
  const last = await client.search({ ...query, cursor: first.nextCursor });
  assert.equal(last.hits[0].id, "city");
  assert.deepEqual(fields(last.hits[0]), [["body", "東京駅, Go"]]);
  assert.equal(last.nextCursor.length, 0);
  await assert.rejects(client.search({ ...query, cursor: new Uint8Array([1]) }), { code: Code.InvalidArgument });
});

test("Search rejects invalid paging and routing parameters", async () => {
  for (const options of [
    { mode: "PHRASE" }, { returnFields: "body" }, { returnFields: [false] },
    { pageSize: 0 }, { pageSize: 1.1 }, { pageSize: 101 }, { pageSize: 65, returnFields: ["body"] },
    { cursor: "opaque" }, { epoch: new Uint8Array(15) }, { text: "\udfff" },
  ]) {
    await assert.rejects(client.search({ ...route, text, ...options }), TypeError);
  }
});
