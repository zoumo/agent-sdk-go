namespace InteractionLedger

inductive Mutation where
  | baseline | retryUnknown | releaseResolved | duplicate | overwrite | cancelAll
  deriving DecidableEq

inductive Result where
  | cancelled (reason : Nat)
  | answered (reason : Nat)
  | unknown
  deriving DecidableEq

inductive Slot where
  | pending | answering | sent | terminal | resolved (value : Result)
  deriving DecidableEq

inductive Event where
  | claim | sent | unsent | unknown | resolve (reason : Nat)

structure State where
  slot : Slot := .pending
  flight : Nat := 0
  consumed : Bool := false
  first : Option Result := none
  last : Option Result := none

def publish (state : State) (value : Result) : State :=
  { state with slot := .resolved value, first := state.first.or (some value), last := some value }

def step (fault : Mutation) (state : State) (event : Event) : State :=
  match event, state.slot with
  | .claim, .pending => { state with slot := .answering, flight := state.flight + 1 }
  | .claim, .answering =>
      if fault = .duplicate then { state with flight := state.flight + 1 } else state
  | .sent, .answering => { state with slot := .sent, flight := state.flight - 1 }
  | .unsent, .answering => { state with slot := .pending, flight := state.flight - 1 }
  | .unsent, .resolved _ =>
      if fault = .releaseResolved then { state with slot := .pending } else state
  | .unknown, .answering =>
      { state with slot := if fault = .retryUnknown then .pending else .terminal,
                   consumed := true, flight := state.flight - 1 }
  | .resolve reason, .pending => publish state (.cancelled reason)
  | .resolve reason, .sent => publish state (.answered reason)
  | .resolve _, .terminal => publish state .unknown
  | .resolve reason, .resolved value =>
      publish state (if fault = .overwrite then .cancelled reason else value)
  | _, _ => state

def run (fault : Mutation) (events : List Event) : State :=
  events.foldl (step fault) {}

def Aligned (state : State) : Prop :=
  state.flight = (if state.slot = .answering then 1 else 0) ∧
  (state.consumed = true → state.slot = .terminal ∨ state.slot = .resolved .unknown) ∧
  state.first = (match state.slot with | .resolved value => some value | _ => none) ∧
  state.last = state.first

theorem preserved (state : State) (event : Event) (valid : Aligned state) :
    Aligned (step .baseline state event) := by
  obtain ⟨slot, flight, consumed, first, last⟩ := state
  cases slot <;> cases event <;> simp_all [Aligned, step, publish, Option.or]

theorem allTraces (events : List Event) : Aligned (run .baseline events) := by
  apply List.foldlRecOn (motive := Aligned) events (step .baseline)
  · exact ⟨rfl, by simp, rfl, rfl⟩
  · exact fun state valid event _ => preserved state event valid

theorem exclusive (events : List Event) : (run .baseline events).flight ≤ 1 := by
  rw [(allTraces events).1]
  split <;> decide

theorem unknownConsumed (prefixEvents suffix : List Event)
    (admitted : (run .baseline prefixEvents).slot = .answering) :
    let after := run .baseline (prefixEvents ++ [.unknown] ++ suffix)
    after.consumed = true ∧ after.flight = 0 ∧ step .baseline after .claim = after := by
  have marked : (run .baseline (prefixEvents ++ [.unknown] ++ suffix)).consumed = true := by
    unfold run at *
    rw [List.foldl_append, List.foldl_append]
    apply List.foldlRecOn (motive := fun state : State => state.consumed = true)
    · simp [step, admitted]
    · intro state prior event _
      cases event <;> cases phase : state.slot <;> simp [step, phase, publish, prior]
  have aligned := allTraces (prefixEvents ++ [.unknown] ++ suffix)
  dsimp only
  refine ⟨marked, ?_⟩
  rw [aligned.1]
  rcases aligned.2.1 marked with terminal | resolved <;> simp only [step, *] <;> simp

theorem stable (events suffix : List Event) (value : Result)
    (first : (run .baseline events).first = some value) :
    let after := run .baseline (events ++ suffix)
    after.last = some value ∧ after.flight = 0 ∧ step .baseline after .claim = after := by
  have resolved : (run .baseline events).slot = .resolved value := by
    rw [(allTraces events).2.2.1] at first
    split at first <;> simp_all
  have stays : (run .baseline (events ++ suffix)).slot = .resolved value := by
    unfold run
    rw [List.foldl_append]
    apply List.foldlRecOn (motive := fun state : State => state.slot = .resolved value)
    · exact resolved
    · intro state prior event _
      cases event <;> simp [step, prior, publish]
  have aligned := allTraces (events ++ suffix)
  simp [aligned.2.2.2, aligned.2.2.1, aligned.1, step, stays]

def cancel (fault : Mutation) (live : Nat → Bool) (target ref : Nat) : Bool :=
  if fault = .cancelAll ∨ ref = target then false else live ref

def registered (fault : Mutation) (targets : List Nat) : Nat → Bool :=
  targets.foldl (cancel fault) (fun _ => true)

theorem isolated (targets : List Nat) (ref : Nat) (untouched : ref ∉ targets) :
    registered .baseline targets ref = true := by
  apply List.foldlRecOn (motive := fun live : Nat → Bool => live ref = true)
    targets (cancel .baseline)
  · rfl
  · intro live prior target member
    have distinct : ref ≠ target := by
      intro same
      exact untouched (same ▸ member)
    simp [cancel, distinct, prior]

theorem witnessA1 :
    (run .retryUnknown [.claim, .unknown, .claim]).consumed = true ∧
    (run .retryUnknown [.claim, .unknown, .claim]).flight = 1 := by decide

theorem witnessA2 :
    (run .releaseResolved [.claim, .unsent, .resolve 1, .unsent, .claim]).first = some (.cancelled 1) ∧
    (run .releaseResolved [.claim, .unsent, .resolve 1, .unsent, .claim]).flight = 1 := by decide

theorem witnessA3 : (run .duplicate [.claim, .claim]).flight = 2 := by decide

theorem witnessA4 :
    (run .overwrite [.resolve 1, .resolve 2]).first = some (.cancelled 1) ∧
    (run .overwrite [.resolve 1, .resolve 2]).last = some (.cancelled 2) := by decide

theorem witnessA5 :
    registered .cancelAll [] 2 = true ∧ registered .cancelAll [1] 2 = false := by decide

end InteractionLedger
