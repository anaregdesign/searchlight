// Run after the Go integration test in scripts/check-hitch.sh.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { Client, Code, Mode } from "searchlight-sdk";

function connect(baseUrl, role) {
  const pem = name => readFileSync(join(process.env.SEARCHLIGHT_TEST_DIR, role, name + ".pem"));
  return new Client({ baseUrl, ca: pem("ca"), cert: pem("cert"), key: pem("key") });
}

const writer = connect(process.env.SEARCHLIGHT_TEST_URL, "writer");
const reader = connect(process.env.SEARCHLIGHT_TEST_PEER_URL, "reader");

// Read a document written by the Go SDK through the other Server.
const { epoch } = await reader.describeIndex("main", "articles");
const { hits } = await reader.search({
  namespace: "main", index: "articles", epoch, text: "東京駅 go", mode: Mode.PHRASE, returnFields: ["body"],
});
assert.equal(hits.length, 1);
assert.equal(hits[0].id, "station");
assert.equal(hits[0].fields[0].text, "東京駅, GO");

// Keep writes isolated from the scoring and rebuild assertions on articles.
const index = "secondary";
const route = { namespace: "main", index, epoch: (await writer.describeIndex("main", index)).epoch };
const id = "node";
const version = 2n ** 53n + 1n;
const text = "Ｇｏ東京駅";
const { atoms } = await reader.analyze({ ...route, text });
assert.deepEqual(atoms[1].terms, ["B東京", "B京駅"]);
const put = { type: "put", id, version, fields: [{ name: "body", text }] };
await assert.rejects(reader.write({ ...route, changes: [put] }), { code: Code.PermissionDenied });
await writer.write({ ...route, changes: [put] });
assert.deepEqual(await reader.get({ ...route, id }), put);
const remove = { type: "delete", id, version: version + 1n };
await writer.write({ ...route, changes: [remove] });
assert.deepEqual(await reader.get({ ...route, id }), remove);
console.log("Verified all five Node.js RPCs across two Searchlight Servers.");
