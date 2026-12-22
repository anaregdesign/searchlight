import Maintenance
open Maintenance

def main : IO Unit := do
  for n in [0,1,2,24,1000] do
    IO.println s!"slots {n} {slots n}"
  for (trace, xs, valid) in [("-", [], true), ("a",[1],true), ("aba",[1,2,1],true),
      ("aa",[1,1],true), ("ba",[2,1],true), ("a!",[1,2],false), ("!",[2],false)] do
    for owner in [false,true] do
      for cancelled in [false,true] do
        for done in [[],[1],[2],[1,2]] do
          let targets := if valid then collect [] xs else []
          let mask := done.foldl (· + ·) 0
          let names := targets.foldl (fun a x => a * 10 + x) 0
          IO.println s!"range {trace} {owner} {cancelled} {mask} {names} {confirm valid (owner && !cancelled) targets done}"
  for ns in [1,2] do
    let targets := gap ns [(1,1),(1,2),(2,1)]
    IO.println s!"gap {ns} {targets.foldl (fun a i => a * 100 + i.1 * 10 + i.2) 0}"
