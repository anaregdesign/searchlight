import {
  Client, ConnectError, Code, Mode, isCommitOutcomeUnknown,
  type ClientOptions, type Change, type SearchRequest, type SearchResponse,
} from "searchlight-sdk";

export async function query(options: ClientOptions, signal: AbortSignal) {
  const client = new Client(options);
  const index = "articles";
  const { epoch } = await client.describeIndex("main", index, { signal });
  const change: Change = {
    type: "put", id: "station", version: 1n, fields: [{ name: "body", text: "東京駅" }],
  };
  try {
    await client.write({ namespace: "main", index, epoch, changes: [change] }, { timeoutMs: 5000 });
  } catch (error) {
    if (error instanceof ConnectError && error.code === Code.Unavailable && isCommitOutcomeUnknown(error)) {
      const current = await client.get({ namespace: "main", index, epoch, id: change.id });
      if (current.type === "put") return current.fields;
    }
    throw error;
  }
  const request: SearchRequest = { namespace: "main", index, epoch, text: "東京駅", mode: Mode.PHRASE, returnFields: ["body"] };
  await client.analyze(request);
  const page: SearchResponse = await client.search(request);
  return page.hits.map(hit => hit.scoreNanos + 1n);
}

// @ts-expect-error A Number cannot express every uint64 exactly.
const invalid: Change = { type: "delete", id: "station", version: 1 };
