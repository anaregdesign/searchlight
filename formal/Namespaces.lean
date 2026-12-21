import Std

namespace Namespaces

def lower (c : Char) : Bool := 'a' ≤ c && c ≤ 'z'

def allowed (s : String) : Bool :=
  match s.toList with
  | [] => false
  | c :: cs => lower c && cs.all (fun x => lower x || x.isDigit || x == '-') &&
      decide (("searchlight." ++ s).utf8ByteSize ≤ 64)

def resolve (name : String) : Option String :=
  if allowed name then some ("searchlight." ++ name) else none

theorem exact (s k : String) :
    resolve s = some k ↔ allowed s = true ∧ "searchlight." ++ s = k := by
  unfold resolve
  split <;> simp_all

theorem bounded (s k : String) (h : resolve s = some k) : k.utf8ByteSize ≤ 64 := by
  obtain ⟨a, rfl⟩ := (exact s k).mp h
  unfold allowed at a
  split at a <;> simp_all

theorem unique (s t k : String) (a : resolve s = some k) (b : resolve t = some k) :
    s = t := by
  have h := ((exact s k).mp a).2.trans ((exact t k).mp b).2.symm
  simpa using h

-- One fixed-width handle is a byte prefix. The allocator never wraps.
def allocate (last : Nat) : Option Nat :=
  if last < 4294967294 then some (last + 1) else none

theorem fresh (last next : Nat) (h : allocate last = some next) :
    last < next ∧ next < 4294967295 := by
  unfold allocate at h
  split at h <;> simp_all <;> omega

def inside (p key : List UInt8) : Bool := key.take 4 == p

theorem isolated (p q suffixBytes : List UInt8) (size : p.length = 4) :
    inside q (p ++ suffixBytes) = true ↔ p = q := by
  simp [inside, ← size]

def ack (owner : Bool) (events : List (Bool × Bool)) : Bool :=
  owner && !events.isEmpty && events.all (fun e => e.1 && e.2)

theorem complete (owner : Bool) (events : List (Bool × Bool)) :
    ack owner events = true ↔ owner = true ∧ events ≠ [] ∧
      ∀ e ∈ events, e.1 = true ∧ e.2 = true := by
  simp [ack, and_assoc]

def advance (start : Nat) (owner : Bool) (events : List (Bool × Bool)) : Nat :=
  if ack owner events then start + events.length else start

theorem retry (start : Nat) (owner : Bool) (events : List (Bool × Bool))
    (h : owner = false ∨ ∃ e ∈ events, e.1 = false ∨ e.2 = false) :
    advance start owner events = start := by
  unfold advance
  split
  · rename_i accepted
    obtain ⟨ho, _, all⟩ := (complete owner events).mp accepted
    rcases h with no | ⟨e,he,fail⟩
    · simp_all
    · obtain ⟨a,b⟩ := all e he
      simp_all
  · rfl

example : resolve "flint" = some "searchlight.flint" := by decide
example : resolve "a.b" = none := by decide
example : advance 5 true [(true,true),(true,true)] = 7 := by decide
example : advance 5 true [(true,true),(true,false)] = 5 := by decide
end Namespaces
