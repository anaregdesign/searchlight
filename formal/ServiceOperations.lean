/- Shared application metric families and private HTTP probe responses. -/
namespace ServiceOperations

inductive Product where
  | flashlight | searchlight | whistle
  deriving DecidableEq

def namespaceOf : Product → String
  | .flashlight => "flashlight_"
  | .searchlight => "searchlight_"
  | .whistle => "whistle_"

inductive Family where
  | requests | duration | active | rejections | occupied | capacity
  deriving DecidableEq

def suffix : Family → String
  | .requests => "rpc_requests_total"
  | .duration => "rpc_duration_seconds"
  | .active => "rpc_in_flight"
  | .rejections => "rpc_admission_rejections_total"
  | .occupied => "rpc_admission_in_flight"
  | .capacity => "rpc_admission_capacity"

def kind : Family → String
  | .requests | .rejections => "COUNTER"
  | .duration => "HISTOGRAM"
  | _ => "GAUGE"

-- Label keys in lexical order. Scrape target labels belong to Prometheus.
def labels : Family → String
  | .requests => "code,method"
  | .duration | .active => "method"
  | .rejections => "pool,reason"
  | .occupied | .capacity => "pool"

def families := [Family.requests, .duration, .active, .rejections, .occupied, .capacity]

def name (p : Product) (f : Family) := namespaceOf p ++ suffix f

-- MET-01. Check the full names as well as the generated inventory.
theorem distinct :
    ([Product.flashlight, .searchlight, .whistle].flatMap
      (fun p => families.map (name p))).Nodup := by decide

theorem complete (f : Family) : f ∈ families := by cases f <;> decide

-- MET-02 and MET-03
theorem counters (f : Family) :
    kind f = "COUNTER" ↔ f = .requests ∨ f = .rejections := by
  cases f <;> decide

theorem histogram (f : Family) :
    kind f = "HISTOGRAM" ↔ f = .duration := by
  cases f <;> decide

theorem handler_labels (f : Family) :
    labels f = "method" ∨ labels f = "code,method" ↔
      f = .requests ∨ f = .duration ∨ f = .active := by
  cases f <;> decide

theorem admission_labels (f : Family) :
    labels f = "pool" ∨ labels f = "pool,reason" ↔
      f = .rejections ∨ f = .occupied ∨ f = .capacity := by
  cases f <;> decide

-- OPS-01. A failed readiness check affects traffic, never liveness.
inductive Probe where
  | live | ready
  deriving DecidableEq

def status (probe : Probe) (draining healthy : Bool) : Nat :=
  match probe with
  | .live => 204
  | .ready => if draining || !healthy then 503 else 204

theorem live (d h : Bool) : status .live d h = 204 := rfl

theorem ready (d h : Bool) :
    status .ready d h = (if d = false ∧ h = true then 204 else 503) := by
  cases d <;> cases h <;> decide


-- HP-01..03. Only a serving process can emit a response.
inductive Route where | liveness | readiness | unknown
inductive Verb where | get | head | other

def reply (r : Route) (v : Verb) (drained passed : Bool) : Nat :=
  match r, v with
  | .unknown, _ => 404
  | _, .other => 405
  | .liveness, _ => status .live drained passed
  | .readiness, _ => status .ready drained passed

theorem same_head (r : Route) (d p : Bool) : reply r .head d p = reply r .get d p := by
  cases r <;> rfl

theorem drain_overrides (p : Bool) :
    reply .readiness .get true p = 503 ∧ reply .liveness .get true p = 204 := by
  cases p <;> decide

inductive Event where | beginCheck | complete | drain
structure State where
  draining : Bool := false
  running : Bool := false

def mayStart (s : State) (ageMs : Nat) (cached : Bool) : Bool :=
  !s.draining && !s.running && !(cached && ageMs < 1000)

def step (s : State) (e : Event) : State :=
  match e with
  | .beginCheck => {s with running := s.running || mayStart s 0 false}
  | .complete => {s with running := false}
  | .drain => {s with draining := true}

theorem no_overlap (s : State) (t : Nat) (c : Bool) (h : s.running = true) :
    mayStart s t c = false := by simp [mayStart, h]

theorem expiry (t : Nat) : mayStart {} t true = true ↔ 1000 ≤ t := by simp [mayStart]

theorem drain_sticky (s : State) (events : List Event) (h : s.draining = true) :
    (events.foldl step s).draining = true := by
  induction events generalizing s with
  | nil => exact h
  | cons e es ih =>
    apply ih
    cases e <;> simp [step, h]

example : (step {} .beginCheck).running = true := by decide
example : reply .readiness .head false true = 204 := by decide

end ServiceOperations
