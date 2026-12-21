import Lean
import Hosting

open Hosting ServerConfig

example (c g : Slot) (l : Bool) :
    settings c g l = (if c ≠ .valid then .reject else
      match g with | .missing => .skip | .valid => .explicit | _ => .reject) :=
  Hosting.scope c g l
example (t v p : Bool) (names : List (Option String)) (id : String) :
    authenticate t v p names = some id ↔
      t = true ∧ v = true ∧ p = true ∧ names = [some id] :=
  product_only t v p names id
example (n : Nat) (c d : Bool) (xs : List Bool) :
    ready n c d xs = true ↔ n < 2 ∧ c = false ∧ d = false ∧ ∀ x ∈ xs, x = true :=
  all_indexes n c d xs
example (b : Budget) (s : Hosting.State) :
    (step b s .request).used = s.used + 1 ↔
      s.draining = false ∧ s.used < b.slots ∧ (s.used + 1) * b.cost ≤ b.bytes := admitted b s
example (b : Budget) (s : Hosting.State) (e : Event) (ok : safe b s) :
    safe b (step b s e) := preserves b s e ok
example (b : Budget) (es : List Event) :
    safe b (es.foldl (step b) initial) := bounded b es
example (b : Budget) (s : Hosting.State) (e : Event) (h : s.draining = true) :
    (step b s e).draining = true ∧ step b s .request = s := stopped b s e h
example (b : Budget) (s : Hosting.State) (h : available b s = true) :
    step b (step b s .request) .finish = s := release b s h

open Lean in
run_cmd do
  let env ← getEnv
  let some idx := env.getModuleIdx? `Hosting | throwError "Missing Hosting module"
  let required := #[`Hosting.scope, `Hosting.product_only, `Hosting.all_indexes,
    `Hosting.admitted, `Hosting.preserves, `Hosting.bounded, `Hosting.stopped, `Hosting.release]
  let mut checked := #[]
  for decl in env.header.moduleData[idx]!.constants do
    if decl.isAxiom then throwError "Unexpected assumption {decl.name}"
    if decl.isTheorem then checked := checked.push decl.name
    for ax in ← collectAxioms decl.name do
      unless #[`propext, `Classical.choice, `Quot.sound].contains ax do
        throwError "{decl.name} depends on {ax}"
  for name in required do
    unless checked.contains name do throwError "Missing theorem {name}"

def sequences : Nat → List (List Event)
  | 0 => [[]]
  | n+1 => (sequences n).flatMap fun es =>
      [Event.request, .finish, .drain].map fun e => es ++ [e]

def main : IO Unit := do
  let slots := [("missing", Slot.missing), ("empty", .empty), ("valid", .valid)]
  for (name, ca) in slots do
    for (grant, g) in ("invalid", Slot.invalid) :: slots do
      for listener in [false, true] do
        let value := match settings ca g listener with
          | .explicit => "grant" | .skip => "deny" | _ => "reject"
        IO.println s!"config {name} {grant} {listener} {value}"
  for t in [false, true] do
    for v in [false, true] do
      for p in [false, true] do
        let same := (authenticate t v p [some "reader"]).isSome
        IO.println s!"trust {t} {v} {p} {same}"
  for n in [0, 1, 2] do
    for c in [false, true] do
      for d in [false, true] do
        for ok in [false, true] do
          IO.println s!"probe {n} {c} {d} {ok} {ready n c d [true,ok]}"
  for b in [Budget.mk 1 768 384, Budget.mk 9 384 384] do
    for events in sequences 4 do
      let mut s := initial
      let mut line := s!"steps {b.slots}"
      for e in events do
        let code := match e with | .request => "r" | .finish => "f" | .drain => "d"
        s := step b s e
        line := line ++ s!" {code}{s.used}{s.draining.toNat}"
      IO.println line
