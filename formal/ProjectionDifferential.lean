import Lean.Data.Json
import Searchlight

open Lean Searchlight.Projection

-- Each hit has one mandatory matching field. The other is absent, explicitly
-- empty, or populated with original text that would change on normalization.
def optionalField (name : String) (state version : Nat) : Fields :=
  match state with
  | 0 => []
  | 1 => [(name, "")]
  | _ => [(name, if version = 1 then "Ｃafé" else " 東京 ")]

def expectedHit (requested : List String) (version : Nat) (fields : Fields) : Json :=
  match project requested version (some ⟨version, fields⟩) with
  | none => .null
  | some result => Json.mkObj [
    ("version", toJson version),
    ("fields", Json.mkObj (result.map fun (k,v) => (k, toJson v)))]

def expectedPage (requested : List String) (state version : Nat) : Json :=
  let matching := if version = 1 then "go before" else "go after"
  let a := [("body", matching)] ++ optionalField "title" (state % 3) version
  let b := optionalField "body" (state / 3) version ++ [("title", matching)]
  Json.mkObj [("a", expectedHit requested version a), ("b", expectedHit requested version b)]

def main : IO Unit := do
  for initial in [:9] do
    for replacement in [:9] do
      for requested in [[], ["body"], ["title"], ["body","title"]] do
        let row := Json.mkObj [
          ("initial", toJson initial), ("replacement", toJson replacement),
          ("requested", toJson requested),
          ("before", expectedPage requested initial 1),
          ("after", expectedPage requested replacement 2)]
        IO.println row.compress
  -- A valid document and a valid posting can nevertheless be inconsistent.
  let stale := project ["body"] 1 (some ⟨2, [("body", "go")]⟩)
  IO.println (Json.mkObj [("versionMismatchRejected", toJson stale.isNone)]).compress
