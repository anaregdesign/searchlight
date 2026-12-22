"""Position nine disposable Hitch Topic partitions on distinct leaders."""
import argparse
import base64
import http.client
import json
from pathlib import Path
import re
import secrets
import socket
import ssl
import subprocess
import time


def encode(raw):
    return base64.b64encode(raw).decode("ascii")


def positions(args):
    anchors = {}
    for name in args:
        keyspace, topic, number = name.split("/")
        anchor = b"\x00" + topic.encode() + int(number).to_bytes(4, "big")
        anchors[keyspace.encode() + b"\x00" + anchor] = (name, keyspace + ":" + anchor.hex())
    if len(args) != 9 or len(anchors) != 9:
        raise ValueError("expected nine distinct keyspace/topic/partition positions")
    return dict(sorted(anchors.items()))


class Local(http.client.HTTPSConnection):
    def connect(self):
        raw = socket.create_connection(("127.0.0.1", self.port), self.timeout)
        self.sock = self._context.wrap_socket(raw, server_hostname=self.host)


class Operator:
    def __init__(self, name, tls):
        self.ctx = ssl.create_default_context(cafile=tls / "ca.pem")
        self.ctx.load_cert_chain(tls / "cert.pem", tls / "key.pem")
        self.ends = {}
        for i in range(1, 4):
            host = f"store-{i}"
            port = subprocess.check_output(["docker", "port", f"{name}-{host}", "8443/tcp"], text=True).strip()
            if not re.fullmatch(r"127\.0\.0\.1:\d+", port):
                raise ValueError("expected loopback port on disposable Store")
            self.ends[host] = int(port.split(":")[1])
        self.deadline = time.monotonic() + 180

    def call(self, path, body):
        until = min(self.deadline, time.monotonic() + 35)
        last = "deadline"
        while time.monotonic() < until:
            for host, port in self.ends.items():
                c = Local(host, port, timeout=10, context=self.ctx)
                try:
                    c.request("POST", path, json.dumps(body), {
                        "Content-Type": "application/json", "Connect-Protocol-Version": "1"})
                    result = c.getresponse()
                    data = result.read()
                    if result.status == 200:
                        return json.loads(data)
                    last = f"{result.status} {data[:160]!r}"
                    if result.status in (401, 403, 404, 415):
                        raise ValueError(last)
                except (OSError, http.client.HTTPException) as err:
                    last = str(err)
                finally:
                    c.close()
            time.sleep(0.1)
        raise TimeoutError(f"{path} {last}")

    def lookup(self, key):
        return self.call("/hitch.cluster.v1.PlacementService/LookupShard",
                         {"physicalKey": encode(key)})["route"]

    def change(self, incarnation, **operation):
        base = "/hitch.cluster.v1.TopologyAdminService/"
        ident = {"clusterIncarnation": incarnation, "requestId": encode(secrets.token_bytes(16))}
        result = self.call(base + "SubmitTopologyChange", {"id": ident, **operation})
        while True:
            op = result["operation"]
            if op["id"] != ident or op["state"].endswith("FAILED"):
                raise RuntimeError(f"topology failed {op.get('detail', '')}")
            if op["state"].endswith("SUCCEEDED"):
                return
            time.sleep(0.075)
            result = self.call(base + "GetTopologyChange", {"id": ident})

    def spread(self, anchors):
        routes = [self.lookup(key) for key in anchors]
        if len({r["target"]["shardId"] for r in routes}) != 9:
            raise RuntimeError("split boundaries did not separate the nine positions")
        incarnation = routes[0]["target"]["clusterIncarnation"]
        for store, route in enumerate(routes[3:], 4):
            self.change(incarnation, registerStore={"storeId": store, "origin": f"https://store-{store}:8443"})
            voter = next(v for v in route["replicas"] if int(v["store"]["storeId"]) == 2)
            self.change(incarnation, moveReplica={"target": route["target"], "sourceReplicaId": voter["replicaId"],
                                                "destinationStoreId": store})

    def layout(self, anchors, move):
        layout = self.call("/operator/topology/balance-leaders",
                           {"timeout_ms": 8000} if move else {"dry_run": True})
        leaders = {int(g["group_id"]): int(g["leader_store_id"]) for g in layout["groups"] if not g["is_catalog"]}
        actual = {}
        for key, (name, _) in anchors.items():
            route = self.lookup(key)
            leader = leaders[int(route["target"]["shardId"])]
            if not any(int(v["store"]["storeId"]) == leader and not v.get("learner") for v in route["replicas"]):
                raise RuntimeError("leader outside current voter membership")
            actual[name] = leader
        if (set(actual.values()) != set(range(1, 10)) or not layout["data_shards_balanced"]
                or not layout["joint_leaders_balanced"]):
            raise RuntimeError(f"expected nine distinct data leaders, got {actual}")
        return actual


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["splits", "ready", "spread", "check"])
    parser.add_argument("--name")
    parser.add_argument("--tls", type=Path)
    parser.add_argument("positions", nargs=9)
    args = parser.parse_args()
    anchors = positions(args.positions)
    if args.action == "splits":
        print(",".join(v[1] for v in list(anchors.values())[1:]))
        return
    if not args.name or not args.tls:
        parser.error("--name and --tls required for topology operations")
    op = Operator(args.name, args.tls)
    if args.action == "ready":
        op.lookup(next(iter(anchors)))
        return
    if args.action == "spread":
        op.spread(anchors)
    print(json.dumps(op.layout(anchors, args.action == "spread"), sort_keys=True))


if __name__ == "__main__":
    main()
