import Lean
import CoreLease

open CoreLease

example (state : State) : Admitted state ↔
    state.phase = .stopping ∨ state.phase = .stopped := Iff.rfl

example (state : State) : Safe state ↔
    state.opening = state.pending + state.cleaning ∧
    state.registered = state.live ∧
    state.releases ≤ 1 ∧
    (state.phase = .stopped ↔ state.releases = 1) ∧
    (Admitted state → state.pending = 0 ∧ state.cleaning = 0 ∧ state.live = 0) := Iff.rfl

example : ∀ (state : State) (event : Event), Safe state →
    Safe (step .baseline state event) := preserved

example : ∀ events : List Event, Safe (events.foldl (step .baseline) {}) := allTraces

example : ∀ state : State, Safe state → 0 < state.pending + state.cleaning + state.live →
    step .baseline state .stop = state ∧ ¬ Admitted state := refuseBusy

example : ∀ state : State, Safe state → state.pending + state.cleaning + state.live = 0 →
    Admitted (step .baseline state .stop) := admitIdle

example : ∀ (state : State) (events : List Event), Admitted state →
    Admitted (events.foldl (step .baseline) state) := terminal

example :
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
    (run .revive [.disconnect, .stop, .candidate]).phase = .active := witnesses

#print axioms CoreLease.preserved
#print axioms CoreLease.allTraces
#print axioms CoreLease.refuseBusy
#print axioms CoreLease.admitIdle
#print axioms CoreLease.terminal
#print axioms CoreLease.witnesses

open Lean in
run_cmd do
  let env ← getEnv
  let some idx := env.getModuleIdx? `CoreLease | throwError "Missing CoreLease module"
  for target in [``preserved, ``allTraces, ``refuseBusy, ``admitIdle, ``terminal, ``witnesses] do
    unless env.getModuleIdxFor? target == some idx && (← getConstInfo target).isTheorem do
      throwError "Expected a CoreLease theorem at {target}"
  for name in env.header.moduleData[idx.toNat]!.constNames do
    for dependency in ← collectAxioms name do
      unless [``propext, ``Classical.choice, ``Quot.sound].contains dependency do
        throwError "{name} depends on forbidden axiom {dependency}"
  IO.println "Axiom audit passed"
