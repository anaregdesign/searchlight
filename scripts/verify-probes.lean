import ServiceOperations
open ServiceOperations

def main : IO Unit := do
  for (path, route) in [("/livez", Route.liveness), ("/readyz", .readiness),
      ("/metrics", .unknown), ("/readyz/", .unknown), ("/%72eadyz", .unknown)] do
    for (verb, method) in [("GET", Verb.get), ("HEAD", .head), ("POST", .other)] do
      for drain in [false, true] do
        for passed in [false, true] do
          IO.println s!"{verb} {path} {drain} {passed} {reply route method drain passed}"
