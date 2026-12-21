import Lean
import Authentication
import Hosting
import ServiceOperations
import Configuration
import Searchlight

open Lean Searchlight

-- Keep the claims independent of the proof bodies and check their signatures.
example (start : Bool) (changes : List Bool) :
    (start.toNat : Int) + net start changes = (changes.getLast?.getD start).toNat :=
  frequency start changes

example (start : Bool) (changes : List Bool) :
    resolve start (postings start changes) = changes.getLast?.getD start :=
  membership start changes

example (b : Nat) (h : b ≤ 48) : 2 * b + 2 ≤ 98 ∧ 98 ≤ 128 :=
  stagingBudget b h

example (p c : Nat) (hc : c ≤ p) (hp : p ≤ 16) :
    p + 3 * c ≤ 2 * p + 2 * c ∧ 2 * p + 2 * c ≤ 64 ∧ 64 ≤ 128 :=
  publicationBudget p c hc hp

open Searchlight.Boundary

example (xs : List G) :
    graphemeJoin xs .consonant = true ↔
      (xs.dropWhile bridge).head? = some .consonant ∧ G.linker ∈ xs.takeWhile bridge :=
  consonantJoin xs

example (xs : List G) :
    graphemeJoin (.zwj :: xs) .pict = true ↔
      (xs.dropWhile (fun x => decide (x = .extend ∨ x = .linker))).head? = some .pict :=
  pictographSpec xs

example (xs : List G) :
    graphemeJoin xs .ri = true ↔ (xs.takeWhile (fun x => decide (x = .ri))).length % 2 = 1 :=
  regionalPairing xs

example (left right : List W) (x : W) (h : significant x = false) :
    wordJoin left x right = true :=
  joinMark left right x h

example (left right before after : List W) (x : W)
    (hb : ∀ y ∈ before, significant y = false)
    (ha : ∀ y ∈ after, significant y = false) :
    wordJoin (before ++ left) x (after ++ right) = wordJoin left x right :=
  ignoreMarks left right before after x hb ha

example (a b p : W) (ha : alnum a) (hb : alnum b) (hp : mid p) :
    (wordJoin [a] p [b] = true ↔ a = b) ∧
    (wordJoin [p,a] b [] = true ↔ a = b) :=
  punctuation a b p ha hb hp

open Searchlight.Projection

example (requested : List String) (fields : Fields) (key : String) :
    lookup key (selected requested fields) =
      if key ∈ requested then lookup key fields else none :=
  selectedLookup requested fields key

example (requested : List String) (fields : Fields) :
    (selected requested fields).map Prod.fst =
      requested.filter (fun key => (lookup key fields).isSome) :=
  requestedOrder requested fields

example (requested : List String) (version : Nat) (source : Option Document) (result : Fields) :
    project requested version source = some result ↔
      ∃ d, source = some d ∧ d.version = version ∧ selected requested d.fields = result :=
  snapshotResult requested version source result

example (requested : List String) (key : String) (old newer : Document)
    (hk : key ∈ requested) (hv : old.version < newer.version)
    (changed : lookup key old.fields ≠ lookup key newer.fields) :
    (project requested old.version (some old)).bind (lookup key) ≠
      (project requested newer.version (some newer)).bind (lookup key) ∧
    project requested old.version (some newer) = none :=
  replacement requested key old newer hk hv changed

open Searchlight.ReadGroup

example (cut : Nat) (calls : List Call) (c : Call) :
    (c ∈ (closeGroup cut calls).1 ↔ c ∈ calls ∧ c.registered < cut) ∧
    (c ∈ (closeGroup cut calls).2 ↔ c ∈ calls ∧ cut ≤ c.registered) :=
  admission cut calls c

example (cut start point reply : Nat) (calls : List Call)
    (fresh : cut < start) (linear : start ≤ point ∧ point ≤ reply) :
    ∀ c ∈ (closeGroup cut calls).1, c.arrived ≤ c.registered → reply ≤ c.returned →
      c.arrived < point ∧ point ≤ c.returned ∧
      ∀ publication, publication ≤ c.arrived → publication < point :=
  readPoint cut start point reply calls fresh linear

-- Inspect all declarations in the model, including private dependencies.
run_cmd do
  let env ← getEnv
  let some idx := env.getModuleIdx? `Searchlight
    | throwError "Missing Searchlight module"
  let required := #[`Searchlight.frequency, `Searchlight.membership,
                    `Searchlight.stagingBudget, `Searchlight.publicationBudget,
                    `Searchlight.Boundary.consonantJoin, `Searchlight.Boundary.pictographSpec,
                    `Searchlight.Boundary.regionalPairing, `Searchlight.Boundary.joinMark,
                    `Searchlight.Boundary.ignoreMarks, `Searchlight.Boundary.punctuation,
                    `Searchlight.Projection.selectedLookup, `Searchlight.Projection.snapshotResult,
                    `Searchlight.Projection.replacement, `Searchlight.Projection.requestedOrder,
                    `Searchlight.ReadGroup.admission, `Searchlight.ReadGroup.readPoint]
  let allowed := #[`propext, `Classical.choice, `Quot.sound]
  let mut checked := #[]
  for decl in env.header.moduleData[idx]!.constants do
    if decl.isTheorem then
      checked := checked.push decl.name
    for ax in ← collectAxioms decl.name do
      unless allowed.contains ax do
        throwError "{decl.name} depends on {ax}"
  for name in required do
    unless checked.contains name do
      throwError "Missing required theorem {name}"
    logInfo m!"{name} uses {← collectAxioms name}"
  logInfo m!"{required.size} required theorems, {checked.size} theorem declarations checked"
