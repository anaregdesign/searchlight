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

namespace Maintenance

-- SL-RECV-01. A configured workload has one aggregate reader even on
-- standby. Assigned indexes are a subset of the configured positions.
def slots (enabled : Nat) := if enabled = 0 then 0 else 1

theorem receiver_count (n : Nat) :
    slots n ≤ 1 ∧ (slots n = 0 ↔ n = 0) := by
  unfold slots
  split <;> omega

-- SL-RECV-02. The input IDs denote validated histories within one
-- namespace. Collect in first-occurrence order. Reject the whole range
-- before calling collect if any marker failed validation.
def collect (acc : List Nat) : List Nat → List Nat
  | [] => acc
  | x :: xs => collect (if x ∈ acc then acc else acc ++ [x]) xs

theorem coverage (a xs : List Nat) (x : Nat) :
    x ∈ collect a xs ↔ x ∈ a ∨ x ∈ xs := by
  induction xs generalizing a with
  | nil => simp [collect]
  | cons h t ih =>
    rw [collect, ih]
    by_cases m : h ∈ a
    · simp [m]
      grind
    · simp [m, or_assoc]

theorem unique_targets (xs a : List Nat) (h : a.Nodup) : (collect a xs).Nodup := by
  induction xs generalizing a with
  | nil => exact h
  | cons x xs ih =>
    rw [collect]
    apply ih
    split
    · exact h
    · simp [List.nodup_append, h]
      grind

-- One completion per distinct scheduled task is enforced by the host.
-- A false result makes this range ineligible even if every task returns.
def confirm (valid live : Bool) (needs : List Nat) (completed : List Nat) : Bool :=
  valid && live && !needs.isEmpty && needs.all (fun x => decide (x ∈ completed))

theorem confirm_exact (valid live : Bool) (needs completed : List Nat) :
    confirm valid live needs completed = true ↔ valid = true ∧ live = true ∧
      needs ≠ [] ∧ ∀ x ∈ needs, x ∈ completed := by
  simp [confirm, and_assoc]

theorem incomplete (xs done : List Nat) (x : Nat) (v l : Bool)
    (need : x ∈ xs) (missing : x ∉ done) :
    confirm v l (collect [] xs) done = false := by
  apply Bool.eq_false_iff.mpr
  intro h
  exact missing (((confirm_exact _ _ _ _).mp h).2.2.2 x ((coverage _ _ _).mpr (Or.inr need)))

-- SL-RECV-03. A replay gap schedules only members of the selected namespace.
def gap (ns : Nat) (settings : List (Nat × Nat)) :=
  settings.filter fun item => item.1 == ns

theorem gap_scope (ns : Nat) (targets : List (Nat × Nat)) (item : Nat × Nat) :
    item ∈ gap ns targets ↔ item ∈ targets ∧ item.1 = ns := by simp [gap]

theorem reader_examples :
    slots 0 = 0 ∧ slots 1000 = 1 ∧ collect [] [1,2,1] = [1,2] ∧
    confirm true true [1,2] [2,1] = true ∧ confirm true false [1] [1] = false ∧
    confirm false true [1] [1] = false ∧ confirm true true [1,2] [1] = false ∧
    gap 1 [(1,2),(2,2)] = [(1,2)] := by decide
end Maintenance
