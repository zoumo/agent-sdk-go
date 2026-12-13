import Std

namespace CoreLease

inductive Event where
  | start | reserve | failed | useDone | discard | cleaned | register | close
  | disconnect | candidate | giveUp | stop | cancelRecovery

inductive Phase where
  | active | recovering | failed | stopping | stopped
  deriving DecidableEq

structure State where
  phase : Phase := .active
  opening : Nat := 0
  registered : Nat := 0
  pending : Nat := 0
  cleaning : Nat := 0
  live : Nat := 0
  releases : Nat := 0
  deriving DecidableEq

inductive Fault where
  | baseline | earlyReturn | resetCount | ignoreOpening | ignoreSessions | releaseAgain | revive
  deriving DecidableEq

def release (state : State) : State :=
  { state with phase := .stopped, releases := state.releases + 1 }

def step (fault : Fault) (state : State) (event : Event) : State :=
  match event with
  | .start => state
  | .reserve =>
    if state.phase = .active then
      { state with opening := state.opening + 1, pending := state.pending + 1 }
    else state
  | .failed =>
    if 0 < state.pending then
      { state with opening := if fault = .resetCount then 0 else state.opening - 1,
                   pending := state.pending - 1 }
    else state
  | .useDone =>
    if 0 < state.pending then
      { state with opening := state.opening - 1, pending := state.pending - 1 }
    else state
  | .discard =>
    if 0 < state.pending then
      { state with pending := state.pending - 1, cleaning := state.cleaning + 1,
                   opening := if fault = .earlyReturn then state.opening - 1 else state.opening }
    else state
  | .cleaned =>
    if 0 < state.cleaning then
      { state with cleaning := state.cleaning - 1,
                   opening := if fault = .earlyReturn then state.opening
                              else if fault = .resetCount then 0 else state.opening - 1 }
    else state
  | .register =>
    if 0 < state.pending ∧ state.phase = .active then
      { state with opening := if fault = .resetCount then 0 else state.opening - 1,
                   pending := state.pending - 1, registered := state.registered + 1,
                   live := state.live + 1 }
    else state
  | .close =>
    { state with registered := state.registered - 1, live := state.live - 1 }
  | .disconnect =>
    if state.phase = .active then { state with phase := .recovering } else state
  | .candidate =>
    if state.phase = .recovering then { state with phase := .active }
    else if state.phase = .stopping then
      if fault = .revive then { release state with phase := .active } else release state
    else state
  | .giveUp =>
    if state.phase = .recovering then { state with phase := .failed } else state
  | .stop =>
    if state.phase = .stopped then
      if fault = .releaseAgain then release state else state
    else if state.phase = .stopping then state
    else if (state.opening = 0 ∨ fault = .ignoreOpening) ∧
            (state.registered = 0 ∨ fault = .ignoreSessions) then
      if state.phase = .recovering then { state with phase := .stopping } else release state
    else state
  | .cancelRecovery =>
    if state.phase = .stopping then release state else state

def run (fault : Fault) (events : List Event) := events.foldl (step fault) ({} : State)

def Admitted (state : State) : Prop :=
  state.phase = .stopping ∨ state.phase = .stopped

def Safe (state : State) : Prop :=
  state.opening = state.pending + state.cleaning ∧
  state.registered = state.live ∧
  state.releases ≤ 1 ∧
  (state.phase = .stopped ↔ state.releases = 1) ∧
  (Admitted state → state.pending = 0 ∧ state.cleaning = 0 ∧ state.live = 0)

set_option maxHeartbeats 1600000 in
theorem preserved (state : State) (event : Event) (prior : Safe state) :
    Safe (step .baseline state event) := by
  unfold Safe Admitted at *
  cases phaseEq : state.phase <;> cases event <;>
    simp [step, release, phaseEq] at prior ⊢ <;> (try split) <;> grind

theorem allTraces (events : List Event) : Safe (run .baseline events) := by
  suffices ∀ (trace : List Event) (state : State), Safe state →
      Safe (trace.foldl (step .baseline) state) from this events {} (by simp [Safe, Admitted])
  intro trace
  induction trace with
  | nil => exact fun _ prior => prior
  | cons event rest inductionHypothesis =>
    exact fun state prior => inductionHypothesis _ (preserved state event prior)

theorem refuseBusy (state : State) (prior : Safe state)
    (busy : 0 < state.pending + state.cleaning + state.live) :
    step .baseline state .stop = state ∧ ¬ Admitted state := by
  unfold Safe Admitted at *
  simp [step]
  grind

theorem admitIdle (state : State) (prior : Safe state)
    (idle : state.pending + state.cleaning + state.live = 0) :
    Admitted (step .baseline state .stop) := by
  unfold Safe Admitted at *
  simp [step, release]
  grind

theorem terminal (state : State) (events : List Event) (admitted : Admitted state) :
    Admitted (events.foldl (step .baseline) state) := by
  induction events generalizing state with
  | nil => exact admitted
  | cons event rest inductionHypothesis =>
    apply inductionHypothesis
    unfold Admitted at *
    cases event <;> simp [step, release] <;> grind

theorem witnesses :
    (run .earlyReturn [.reserve, .disconnect, .discard, .stop]).phase = .stopping ∧
    (run .earlyReturn [.reserve, .disconnect, .discard, .stop, .cancelRecovery]).cleaning = 1 ∧
    (run .earlyReturn [.reserve, .disconnect, .discard, .stop, .cancelRecovery]).releases = 1 ∧
    (run .resetCount [.reserve, .reserve, .failed, .stop]).pending = 1 ∧
    (run .resetCount [.reserve, .reserve, .failed, .stop]).releases = 1 ∧
    (run .ignoreOpening [.reserve, .stop]).pending = 1 ∧
    (run .ignoreOpening [.reserve, .stop]).releases = 1 ∧
    (run .ignoreSessions [.reserve, .register, .stop]).live = 1 ∧
    (run .ignoreSessions [.reserve, .register, .stop]).releases = 1 ∧
    (run .releaseAgain [.stop, .stop]).releases = 2 ∧
    (run .revive [.disconnect, .stop, .candidate]).releases = 1 ∧
    (run .revive [.disconnect, .stop, .candidate]).phase = .active := by
  decide

end CoreLease
