import Authentication
import Configuration

namespace Hosting

open ServerConfig

-- With other product inputs valid, neither the address nor the serving key
-- has any bearing on reading the client CA and metrics grants.
def settings (ca grants : Slot) (_listener : Bool) : Result :=
  if resolve .required ca = .explicit then resolve .optional grants else .reject

theorem scope (ca grants : Slot) (listener : Bool) :
    settings ca grants listener =
      (if ca ≠ .valid then .reject else
        match grants with
        | .missing => .skip
        | .valid => .explicit
        | _ => .reject) := by
  cases ca <;> cases grants <;> decide +revert

-- Product verification takes the checked transport and clientAuth root
-- classifications as inputs. URI parsing remains in Authentication.
def authenticate (tls verified trusted : Bool) (names : List (Option String)) :=
  Authentication.identity (if tls && verified && trusted then .verified else .unverified) names ""

theorem product_only (t v p : Bool) (names : List (Option String)) (id : String) :
    authenticate t v p names = some id ↔
    t = true ∧ v = true ∧ p = true ∧ names = [some id] := by
  rw [authenticate, Authentication.exact]
  cases t <;> cases v <;> cases p <;> simp

-- Completion observes cancellation and drain again after the final read.
def ready (busy : Nat) (cancelled draining : Bool) (checks : List Bool) :=
  decide (busy < 2) && !cancelled && !draining && checks.all id

theorem all_indexes (n : Nat) (c d : Bool) (xs : List Bool) :
    ready n c d xs = true ↔
      n < 2 ∧ c = false ∧ d = false ∧ ∀ x ∈ xs, x = true := by
  simp [ready, and_assoc]

-- Project a single pool while holding other pools' usage fixed.
-- Model actual slot occupancy and reserved bytes for a fixed operation.
structure Budget where
  slots : Nat
  bytes : Nat
  cost : Nat

structure State where
  used : Nat
  draining : Bool
  deriving DecidableEq

inductive Event where
  | request | finish | drain
  deriving DecidableEq

def initial : State := ⟨0, false⟩

def safe (b : Budget) (s : State) :=
  s.used ≤ b.slots ∧ s.used * b.cost ≤ b.bytes

def available (b : Budget) (s : State) :=
  !s.draining && decide (s.used < b.slots) && decide (s.used * b.cost + b.cost ≤ b.bytes)

def step (b : Budget) (s : State) : Event → State
  | .drain => { s with draining := true }
  | .finish => { s with used := s.used - 1 }
  | .request => if available b s then { s with used := s.used + 1 } else s

theorem admitted (b : Budget) (s : State) :
    (step b s .request).used = s.used + 1 ↔
      s.draining = false ∧ s.used < b.slots ∧ (s.used + 1) * b.cost ≤ b.bytes := by
  simp [step, available, Nat.add_mul, and_assoc]
  split <;> simp_all

theorem preserves (b : Budget) (s : State) (e : Event) (ok : safe b s) :
    safe b (step b s e) := by
  cases e with
  | drain => exact ok
  | finish =>
    exact ⟨Nat.le_trans (Nat.sub_le _ _) ok.1,
      Nat.le_trans (Nat.mul_le_mul_right _ (Nat.sub_le _ _)) ok.2⟩
  | request =>
    simp only [step]
    split
    · rename_i yes
      simp [available] at yes
      exact ⟨yes.1.2, by simpa [Nat.add_mul] using yes.2⟩
    · exact ok

theorem bounded (b : Budget) (es : List Event) :
    safe b (es.foldl (step b) initial) := by
  suffices ∀ s, safe b s → safe b (es.foldl (step b) s) from
    this initial (by simp [safe, initial])
  induction es with
  | nil => exact fun _ ok => ok
  | cons e es ih => exact fun s ok => ih _ (preserves b s e ok)

theorem stopped (b : Budget) (s : State) (e : Event) (h : s.draining = true) :
    (step b s e).draining = true ∧ (step b s .request) = s := by
  cases e <;> simp [step, available, h]

theorem release (b : Budget) (s : State) (h : available b s = true) :
    step b (step b s .request) .finish = s := by
  simp [step, h]

example : (step ⟨1,48,48⟩ initial .request).used = 1 := by decide
example : (step ⟨1,47,48⟩ initial .request).used = 0 := by decide
end Hosting
