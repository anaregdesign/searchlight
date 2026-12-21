import Std

namespace Searchlight

-- SL-14. One term and one document ID, in publication order, oldest first.
inductive Entry where
  | full
  | removal
  deriving DecidableEq

def emit : Bool → Bool → List Entry
  | _, true      => [.full]
  | true, false  => [.removal]
  | false, false => []

def postings (before : Bool) : List Bool → List Entry
  | [] => []
  | after :: rest => emit before after ++ postings after rest

def resolve (initial : Bool) (entries : List Entry) : Bool :=
  entries.foldl (fun _ e => decide (e = .full)) initial

def delta : Bool → Bool → Int
  | false, true => 1
  | true, false => -1
  | _, _ => 0

def net (before : Bool) : List Bool → Int
  | [] => 0
  | after :: rest => delta before after + net after rest

theorem frequency (initial : Bool) (history : List Bool) :
    (initial.toNat : Int) + net initial history = (history.getLast?.getD initial).toNat := by
  induction history generalizing initial with
  | nil => simp [net]
  | cons next rest ih =>
    have step : (initial.toNat : Int) + delta initial next = next.toNat := by
      cases initial <;> cases next <;> decide
    rw [net, ← Int.add_assoc, step, ih]
    cases rest <;> rfl

theorem membership (initial : Bool) (history : List Bool) :
    resolve initial (postings initial history) = history.getLast?.getD initial := by
  induction history generalizing initial with
  | nil => rfl
  | cons next rest ih =>
    specialize ih next
    cases rest <;> cases initial <;> cases next <;> exact ih

example : emit true true = [.full] ∧ net true [true] = 0 := by decide
example : postings false [true, true, false] = [.full, .full, .removal] := by decide
example : resolve false (postings false [true, true, false]) = false := by decide

-- SL-15. Counts only. Encoded byte limits are an independent obligation.
theorem stagingBudget (blocks : Nat) (h : blocks ≤ 48) :
    2 * blocks + 2 ≤ 98 ∧ 98 ≤ 128 := by omega

theorem publicationBudget (observed changed : Nat) (hc : changed ≤ observed)
    (ho : observed ≤ 16) :
    observed + 3 * changed ≤ 2 * observed + 2 * changed ∧
    2 * observed + 2 * changed ≤ 64 ∧ 64 ≤ 128 := by omega

end Searchlight
