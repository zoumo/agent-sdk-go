import Lean
import InteractionLedger

open InteractionLedger

example (state : State) : Aligned state ↔
    state.flight = (if state.slot = .answering then 1 else 0) ∧
    (state.consumed = true → state.slot = .terminal ∨ state.slot = .resolved .unknown) ∧
    state.first = (match state.slot with | .resolved value => some value | _ => none) ∧
    state.last = state.first := Iff.rfl

example : ∀ (state : State) (event : Event), Aligned state →
    Aligned (step .baseline state event) := preserved
example : ∀ events : List Event, Aligned (run .baseline events) := allTraces
example : ∀ events : List Event, (run .baseline events).flight ≤ 1 := exclusive
example : ∀ prefixEvents suffix : List Event,
    (run .baseline prefixEvents).slot = .answering →
    let after := run .baseline (prefixEvents ++ [.unknown] ++ suffix)
    after.consumed = true ∧ after.flight = 0 ∧ step .baseline after .claim = after := unknownConsumed
example : ∀ (events suffix : List Event) (value : Result),
    (run .baseline events).first = some value →
    let after := run .baseline (events ++ suffix)
    after.last = some value ∧ after.flight = 0 ∧ step .baseline after .claim = after := stable
example : ∀ (targets : List Nat) (ref : Nat), ref ∉ targets →
    registered .baseline targets ref = true := isolated

example : (run .retryUnknown [.claim, .unknown, .claim]).consumed = true ∧
    (run .retryUnknown [.claim, .unknown, .claim]).flight = 1 := witnessA1
example : (run .releaseResolved [.claim, .unsent, .resolve 1, .unsent, .claim]).first = some (.cancelled 1) ∧
    (run .releaseResolved [.claim, .unsent, .resolve 1, .unsent, .claim]).flight = 1 := witnessA2
example : (run .duplicate [.claim, .claim]).flight = 2 := witnessA3
example : (run .overwrite [.resolve 1, .resolve 2]).first = some (.cancelled 1) ∧
    (run .overwrite [.resolve 1, .resolve 2]).last = some (.cancelled 2) := witnessA4
example : registered .cancelAll [] 2 = true ∧ registered .cancelAll [1] 2 = false := witnessA5

#print axioms InteractionLedger.preserved
#print axioms InteractionLedger.allTraces
#print axioms InteractionLedger.exclusive
#print axioms InteractionLedger.unknownConsumed
#print axioms InteractionLedger.stable
#print axioms InteractionLedger.isolated
#print axioms InteractionLedger.witnessA1
#print axioms InteractionLedger.witnessA2
#print axioms InteractionLedger.witnessA3
#print axioms InteractionLedger.witnessA4
#print axioms InteractionLedger.witnessA5

open Lean in
run_cmd do
  let env ← getEnv
  let some idx := env.getModuleIdx? `InteractionLedger | throwError "Missing InteractionLedger module"
  for target in [``preserved, ``allTraces, ``exclusive, ``unknownConsumed, ``stable, ``isolated,
                 ``witnessA1, ``witnessA2, ``witnessA3, ``witnessA4, ``witnessA5] do
    unless env.getModuleIdxFor? target == some idx && (← getConstInfo target).isTheorem do
      throwError "Expected an InteractionLedger theorem at {target}"
  for name in env.header.moduleData[idx.toNat]!.constNames do
    for dependency in ← collectAxioms name do
      unless [``propext, ``Classical.choice, ``Quot.sound].contains dependency do
        throwError "{name} depends on forbidden axiom {dependency}"
  IO.println "Axiom audit passed"
