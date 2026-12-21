import Searchlight

open Searchlight

-- Every four-step history of one ID. The five payloads are a deletion,
-- "home", "go", "go home", and "go go". The adapter translates payloads
-- to membership for W/go. The model supplies signed frequency and visibility.
def payload (trace step : Nat) : Nat := trace / 5 ^ step % 5

def main : IO Unit := do
  for trace in [:625] do
    let mut history := []
    for step in [:4] do
      let kind := payload trace step
      let present := decide (kind ≥ 2)
      let before := history.getLast?.getD false
      history := history ++ [present]
      let visible := resolve false (postings false history)
      let freq := net false history
      IO.println s!"{trace} {step+1} {kind} {delta before present} {freq} {visible}"
