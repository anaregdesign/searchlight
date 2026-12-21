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

-- SL-06. UAX #29 revision 47 restricted to two representative alphabets.
-- Both predicates decide internal joins. Lists to the left are newest first.
namespace Searchlight.Boundary

inductive G where
  | consonant | linker | extend | zwj | pict | ri | other
  deriving DecidableEq, Repr

def bridge (x : G) : Bool := decide (x = .linker ∨ x = .extend ∨ x = .zwj)

def conjunct : List G → Bool → Bool
  | [], _ => false
  | .linker :: xs, _ => conjunct xs true
  | .extend :: xs, seen | .zwj :: xs, seen => conjunct xs seen
  | .consonant :: _, seen => seen
  | _, _ => false

def pictograph : List G → Bool
  | .extend :: xs | .linker :: xs => pictograph xs
  | .pict :: _ => true
  | _ => false

def oddRI : List G → Bool
  | .ri :: xs => !oddRI xs
  | _ => false

def graphemeJoin (left : List G) : G → Bool
  | .extend | .linker | .zwj => true
  | .consonant => conjunct left false
  | .pict => match left with
    | .zwj :: xs => pictograph xs
    | _ => false
  | .ri => oddRI left
  | .other => false

-- GB9c requires a linker and a consonant at the far side of the maximal run.
theorem conjunctSpec (xs : List G) (seen : Bool) :
    conjunct xs seen = true ↔
      (xs.dropWhile bridge).head? = some .consonant ∧
      (seen = true ∨ G.linker ∈ xs.takeWhile bridge) := by
  induction xs generalizing seen with
  | nil => simp [conjunct]
  | cons x xs ih =>
    cases x <;> simp [conjunct, bridge, ih, List.takeWhile, List.dropWhile]

theorem consonantJoin (xs : List G) :
    graphemeJoin xs .consonant = true ↔
      (xs.dropWhile bridge).head? = some .consonant ∧ G.linker ∈ xs.takeWhile bridge := by
  simp [graphemeJoin, conjunctSpec]

-- GB11 skips GCB Extend (including a linker here), but not another ZWJ.
theorem pictographSpec (xs : List G) :
    graphemeJoin (.zwj :: xs) .pict = true ↔
      (xs.dropWhile (fun x => decide (x = .extend ∨ x = .linker))).head? = some .pict := by
  simp only [graphemeJoin]
  induction xs with
  | nil => simp [pictograph]
  | cons x xs ih => cases x <;> simp [pictograph, List.dropWhile, ih]

-- GB12/13 count only the immediate run, for every possible left context.
theorem regionalPairing (xs : List G) :
    graphemeJoin xs .ri = true ↔ (xs.takeWhile (fun x => decide (x = .ri))).length % 2 = 1 := by
  simp only [graphemeJoin]
  induction xs with
  | nil => simp [oddRI]
  | cons x xs ih =>
    cases x <;> simp [oddRI, List.takeWhile]
    cases h : oddRI xs <;> simp [h] at ih ⊢ <;> omega

inductive W where
  | letter | digit | quote | dot | extend | format | zwj | other
  deriving DecidableEq, Repr

def significant (x : W) : Bool := !(x == .extend || x == .format || x == .zwj)
def alnum (x : W) : Bool := x == .letter || x == .digit
def mid (x : W) : Bool := x == .quote || x == .dot

-- WB4, WB5–7 and WB8–12 on this alphabet. Both kinds of punctuation
-- require equal letter/digit classes on their two sides.
def wordJoin (left : List W) (x : W) (right : List W) : Bool :=
  !significant x ||
    match left.filter significant with
    | [] => false
    | p :: ps =>
      (alnum p && alnum x) ||
      (alnum p && mid x && (right.filter significant).head? == some p) ||
      (mid p && alnum x && ps.head? == some x)

theorem joinMark (left right : List W) (x : W) (h : significant x = false) :
    wordJoin left x right = true := by
  simp [wordJoin, h]

theorem ignoreMarks (left right before after : List W) (x : W)
    (hb : ∀ y ∈ before, significant y = false)
    (ha : ∀ y ∈ after, significant y = false) :
    wordJoin (before ++ left) x (after ++ right) = wordJoin left x right := by
  have h₁ : before.filter significant = [] := by simpa [List.filter_eq_nil_iff] using hb
  have h₂ : after.filter significant = [] := by simpa [List.filter_eq_nil_iff] using ha
  simp [wordJoin, List.filter_append, h₁, h₂]

theorem punctuation (a b p : W) (ha : alnum a) (hb : alnum b) (hp : mid p) :
    (wordJoin [a] p [b] = true ↔ a = b) ∧
    (wordJoin [p,a] b [] = true ↔ a = b) := by
  cases a <;> simp [alnum] at ha
  all_goals cases b <;> simp [alnum] at hb
  all_goals cases p <;> simp [mid] at hp
  all_goals decide

end Searchlight.Boundary
