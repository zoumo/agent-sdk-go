namespace Interrupt

inductive Fault where
  | baseline | retryUnknown | cancelAll | byId | overwrite | cacheUnsent
  deriving DecidableEq

inductive Reply where
  | unsent | uncertain | written | rejected | ack
  deriving DecidableEq

inductive Phase where
  | vacant | pending | done (reply : Reply)
  deriving DecidableEq

structure Entry where
  issued : Nat := 0
  negatives : Nat := 0
  phase : Phase := .vacant

structure State where
  current : Nat := 0
  book : Nat → Entry := fun _ => {}
  canceled : Nat → Bool := fun _ => false

inductive Event where
  | select
  | finish (generation request : Nat) (reply : Reply)
  | cancel (waiter : Nat)
  | replace

def setEntry (state : State) (generation : Nat) (entry : Entry) : State :=
  { state with book := fun key => if key = generation then entry else state.book key }

def reserve (fault : Fault) (entry : Entry) : Entry :=
  let issue := { entry with issued := entry.issued + 1, phase := Phase.pending }
  match entry.phase with
  | .vacant => issue
  | .pending => entry
  | .done .unsent => if fault = .cacheUnsent then entry else issue
  | .done .uncertain => if fault = .retryUnknown then issue else entry
  | .done _ => entry

def settle (entry : Entry) (request : Nat) (reply : Reply) : Entry :=
  if entry.phase = .pending ∧ entry.issued = request then
    { entry with negatives := entry.negatives + (if reply = .unsent then 1 else 0),
                 phase := .done reply }
  else entry

def step (fault : Fault) (state : State) : Event → State
  | .select => setEntry state state.current (reserve fault (state.book state.current))
  | .finish generation request reply =>
    let old := state.book generation
    let updated := settle old request reply
    let next := setEntry state generation updated
    if fault = .overwrite ∧ old.phase = .pending ∧ old.issued = request ∧
        (state.book state.current).phase ≠ .vacant then
      setEntry next state.current { next.book state.current with phase := updated.phase }
    else next
  | .cancel waiter =>
    let next := { state with canceled := fun key => if key = waiter then true else state.canceled key }
    let active := state.book state.current
    if fault = .cancelAll then setEntry next state.current (settle active active.issued .written)
    else next
  | .replace =>
    let next := { state with current := state.current + 1 }
    if fault = .byId then setEntry next next.current { phase := (state.book state.current).phase } else next

def run (fault : Fault) (events : List Event) : State := events.foldl (step fault) {}

def exposure : Phase → Nat
  | .vacant | .done .unsent => 0
  | _ => 1

def Balanced (entry : Entry) : Prop :=
  entry.issued = entry.negatives + exposure entry.phase

def Safe (state : State) : Prop :=
  (∀ gen, Balanced (state.book gen)) ∧ (∀ gen, state.current < gen → state.book gen = {})

theorem reserveBalanced (entry : Entry) (valid : Balanced entry) :
    Balanced (reserve .baseline entry) := by
  unfold Balanced at *
  cases phase : entry.phase with
  | done reply => cases reply <;> simp [phase, reserve, exposure] at * <;> omega
  | _ => simp [phase, reserve, exposure] at * <;> omega

theorem settleBalanced (entry : Entry) (request : Nat) (reply : Reply) (valid : Balanced entry) :
    Balanced (settle entry request reply) := by
  unfold settle
  split
  · rename_i pending
    unfold Balanced at *
    cases reply <;> simp [pending.1, exposure] at * <;> omega
  · exact valid

theorem preserved (state : State) (event : Event) (safe : Safe state) :
    Safe (step .baseline state event) := by
  obtain ⟨valid, future⟩ := safe
  cases event with
  | select =>
    constructor
    · intro gen
      simp only [step, setEntry]
      split
      · exact reserveBalanced _ (valid _)
      · exact valid _
    · intro gen later
      change state.current < gen at later
      simp [step, setEntry, Nat.ne_of_gt later, future gen later]
  | finish generation request reply =>
    simp [step, Safe, setEntry]
    constructor
    · intro gen
      split
      · exact settleBalanced _ _ _ (valid _)
      · exact valid _
    · intro gen later
      by_cases same : gen = generation
      · subst generation
        simp [future gen later, settle]
      · simp [same, future gen later]
  | cancel waiter => simpa [step, Safe] using And.intro valid future
  | replace =>
    simp only [step, Safe]
    exact ⟨valid, fun gen later => future gen (Nat.lt_trans (Nat.lt_succ_self _) later)⟩

theorem allTraces (events : List Event) : Safe (run .baseline events) := by
  suffices ∀ state : State, Safe state → Safe (events.foldl (step .baseline) state) from
    this {} ⟨fun _ => rfl, fun _ _ => rfl⟩
  induction events with
  | nil => exact fun _ valid => valid
  | cons event tail ih => exact fun state valid => ih _ (preserved state event valid)

theorem dispatchOnce (events : List Event) (generation : Nat) :
    let entry := (run .baseline events).book generation
    entry.issued ≤ entry.negatives + 1 := by
  have valid := (allTraces events).1 generation
  unfold Balanced at valid
  have bound : ∀ phase : Phase, exposure phase ≤ 1 := by
    intro phase
    cases phase with
    | done reply => cases reply <;> decide
    | _ => decide
  have := bound ((run .baseline events).book generation).phase
  dsimp
  omega

theorem waiterIsolation (state : State) (waiter other : Nat) (different : other ≠ waiter) :
    let next := step .baseline state (.cancel waiter)
    next.book = state.book ∧ next.current = state.current ∧ next.canceled waiter = true ∧
      next.canceled other = state.canceled other := by
  simp [step, different]

theorem freshWork (events : List Event) :
    let state := run .baseline events
    let next := step .baseline state .replace
    next.current = state.current + 1 ∧ next.book state.current = state.book state.current ∧
      next.book next.current = {} ∧ (step .baseline next .select).book next.current =
        { issued := 1, phase := .pending } ∧
      (step .baseline next .select).book state.current = state.book state.current := by
  have fresh := (allTraces events).2 _ (Nat.lt_succ_self _)
  simp [step, setEntry, fresh, reserve]

theorem lateFinish (state : State) (gen other request : Nat) (reply : Reply) (different : other ≠ gen) :
    (step .baseline state (.finish gen request reply)).book other = state.book other := by
  simp [step, setEntry, different]

theorem retryUnsent (state : State) (unsent : (state.book state.current).phase = .done .unsent) :
    let next := step .baseline state .select
    (next.book state.current).issued = (state.book state.current).issued + 1 ∧
      (next.book state.current).phase = .pending := by
  simp [step, setEntry, reserve, unsent]

theorem witnessT1 :
    let entry := (run .retryUnknown [.select, .finish 0 1 .uncertain, .select]).book 0
    entry.issued = 2 ∧ entry.negatives = 0 := by decide

theorem witnessT2 :
    let next := run .cancelAll [.select, .cancel 1]
    next.canceled 1 = true ∧ next.canceled 2 = false ∧ (next.book 0).phase = .done .written := by decide

theorem witnessT3 :
    let state := run .byId [.select, .replace, .select]
    state.current = 1 ∧ (state.book 1).phase = .pending ∧
      (state.book 1).issued = 0 := by decide

theorem witnessT4 :
    let prior := [.select, .replace, .select, .finish 1 1 .rejected]
    ((run .overwrite prior).book 1).phase = .done .rejected ∧
      ((run .overwrite (prior ++ [.finish 0 1 .ack])).book 1).phase = .done .ack := by decide

theorem witnessT5 :
    let entry := (run .cacheUnsent [.select, .finish 0 1 .unsent, .select]).book 0
    entry.issued = 1 ∧ entry.negatives = 1 ∧ entry.phase = .done .unsent := by decide

end Interrupt
