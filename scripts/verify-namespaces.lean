import Lean
import Namespaces
open Namespaces

example (s k : String) :
    resolve s = some k ↔ allowed s = true ∧ "searchlight." ++ s = k := Namespaces.exact s k
example (s k : String) (h : resolve s = some k) : k.utf8ByteSize ≤ 64 := bounded s k h
example (s t k : String) (a : resolve s = some k) (b : resolve t = some k) :
    s = t := unique s t k a b
example (last next : Nat) (h : allocate last = some next) :
    last < next ∧ next < 4294967295 := fresh last next h
example (p q xs : List UInt8) (h : p.length = 4) :
    inside q (p ++ xs) = true ↔ p = q := isolated p q xs h
example (owner : Bool) (es : List (Bool × Bool)) :
    ack owner es = true ↔ owner = true ∧ es ≠ [] ∧
      ∀ e ∈ es, e.1 = true ∧ e.2 = true := complete owner es
example (n : Nat) (owner : Bool) (es : List (Bool × Bool))
    (h : owner = false ∨ ∃ e ∈ es, e.1 = false ∨ e.2 = false) :
    advance n owner es = n := retry n owner es h

open Lean in
run_cmd do
  let env ← getEnv
  let some idx := env.getModuleIdx? `Namespaces | throwError "Missing Namespaces module"
  let required := #[`Namespaces.exact, `Namespaces.bounded, `Namespaces.unique, `Namespaces.fresh,
    `Namespaces.isolated, `Namespaces.complete, `Namespaces.retry]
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
  for n in ["", "flint", "a.b", "item_v2", "A", "-a", "a ", "0", "日本", "a0-z"] ++
      ([1, 51, 52, 53, 64].map (fun n => String.ofList (List.replicate n 'a'))) do
    IO.println s!"name\t{n}\t{(resolve n).getD ""}"
  for n in [0, 1, 254, 65535, 4294967293, 4294967294, 4294967295] do
    IO.println s!"next\t{n}\t{(allocate n).getD 0}"
  for own in [false,true] do
    for events in ["","a","b","ab","aba","a!","!a","a?","?ab"] do
      let es := events.toList.map fun c => (c != '!', c != '?')
      IO.println s!"ack\t{own}\t{events}\t{advance 5 own es}"
