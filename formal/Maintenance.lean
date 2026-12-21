namespace Maintenance

-- Time is monotonic milliseconds from worker start. One state per index.
structure Plan where
  earliest : Nat
  due : Nat
  deriving DecidableEq

def initial : Plan := ⟨0, 0⟩

def finish (t : Nat) (events ok : Bool) : Plan :=
  if ok && events then ⟨t + 250, t + 30000⟩ else ⟨t + 1000, t + 1000⟩

def wake (p : Plan) (target source : Nat) : Plan :=
  if target = source then {p with due := p.earliest} else p

def ready (p : Plan) (now : Nat) := decide (p.due ≤ now)

def safe (p : Plan) := p.earliest ≤ p.due

theorem startup (t : Nat) : ready initial t = true := by simp [ready, initial]

theorem recovery (t : Nat) (events ok : Bool) :
    safe (finish t events ok) ∧ (finish t events ok).due ≤ t + 30000 ∧
      (ok = false → (finish t events ok).earliest = t + 1000) := by
  cases events <;> cases ok <;> simp [safe, finish] <;> omega

theorem isolated (p : Plan) (i j : Nat) (h : i ≠ j) : wake p i j = p := by
  simp [wake, h]

theorem coalesced (p : Plan) (i : Nat) :
    wake (wake p i i) i i = wake p i i ∧ (wake p i i).due = p.earliest := by
  simp [wake]

theorem bounded (p : Plan) (i : Nat) (sources : List Nat) (h : safe p) :
    let q := sources.foldl (fun a j => wake a i j) p
    safe q ∧ q.earliest = p.earliest ∧ q.due ≤ p.due := by
  induction sources generalizing p with
  | nil => exact ⟨h, rfl, Nat.le_refl _⟩
  | cons j js ih =>
    have inv : safe (wake p i j) ∧ (wake p i j).earliest = p.earliest ∧
        (wake p i j).due ≤ p.due := by
      by_cases eq : i = j <;> simp [wake, eq, safe] <;> exact h
    obtain ⟨a,b,c⟩ := ih _ inv.1
    exact ⟨a, b.trans inv.2.1, Nat.le_trans c inv.2.2⟩

def acknowledge (nonempty success : Bool) := nonempty && success

theorem after_pass (frame ok : Bool) :
    acknowledge frame ok = true ↔ frame = true ∧ ok = true := by simp [acknowledge]

def expired (unchanged : Bool) (age : Nat) := unchanged && decide (age ≥ 600000)

theorem guarded (same : Bool) (age : Nat) :
    expired same age = true ↔ same = true ∧ 600000 ≤ age := by simp [expired]

theorem budget (p c : Nat) (hc : c ≤ p) (hp : p ≤ 16) : p + 3*c + 1 ≤ 65 := by omega

example : ready (wake (finish 5 true true) 1 1) 255 = true := by decide
example : ready (wake (finish 5 true false) 1 1) 255 = false := by decide
end Maintenance
