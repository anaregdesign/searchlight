import Lean
import Maintenance
open Maintenance

example (t : Nat) : ready initial t = true := startup t
example (t : Nat) (events ok : Bool) :
    safe (finish t events ok) ∧ (finish t events ok).due ≤ t + 30000 ∧
      (ok = false → (finish t events ok).earliest = t + 1000) := recovery t events ok
example (p : Plan) (i j : Nat) (h : i ≠ j) : wake p i j = p := isolated p i j h
example (p : Plan) (i : Nat) :
    wake (wake p i i) i i = wake p i i ∧ (wake p i i).due = p.earliest := coalesced p i
example (p : Plan) (i : Nat) (xs : List Nat) (h : safe p) :
    let q := xs.foldl (fun a j => wake a i j) p
    safe q ∧ q.earliest = p.earliest ∧ q.due ≤ p.due := bounded p i xs h
example (f ok : Bool) : acknowledge f ok = true ↔ f = true ∧ ok = true := after_pass f ok
example (same : Bool) (age : Nat) :
    expired same age = true ↔ same = true ∧ 600000 ≤ age := guarded same age
example (p c : Nat) (hc : c ≤ p) (hp : p ≤ 16) : p + 3*c + 1 ≤ 65 := budget p c hc hp

open Lean in
run_cmd do
  let env ← getEnv
  let some idx := env.getModuleIdx? `Maintenance | throwError "Missing Maintenance module"
  let required := #[`Maintenance.startup, `Maintenance.recovery, `Maintenance.isolated,
    `Maintenance.coalesced, `Maintenance.bounded, `Maintenance.after_pass,
    `Maintenance.guarded, `Maintenance.budget, `Maintenance.receiver_count,
    `Maintenance.coverage, `Maintenance.unique_targets, `Maintenance.confirm_exact,
    `Maintenance.incomplete, `Maintenance.gap_scope, `Maintenance.reader_examples]
  let mut checked := #[]
  for decl in env.header.moduleData[idx]!.constants do
    if decl.isAxiom then throwError "Unexpected assumption {decl.name}"
    if decl.isTheorem then checked := checked.push decl.name
    for ax in ← collectAxioms decl.name do
      unless #[`propext, `Classical.choice, `Quot.sound].contains ax do
        throwError "{decl.name} depends on {ax}"
  for name in required do
    unless checked.contains name do throwError "Missing theorem {name}"

def main : IO Unit := do
  for enabled in [false, true] do
    for ok in [false, true] do
      for sources in [[],[0],[1],[0,0],[1,0],[1,1,1]] do
        let p := sources.foldl (fun a j => wake a 0 j) (finish 17 enabled ok)
        let trace := sources.foldl (fun s i => s ++ toString i) "s"
        for t in [17,266,267,1016,1017,30016,30017] do
          IO.println s!"{enabled} {ok} {trace} {t} {p.earliest} {p.due} {ready p t}"
  for same in [true,false] do
    for age in [0,599999,600000,600001,3600000] do
      IO.println s!"stage {same} {age} {expired same age}"
