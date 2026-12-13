import Lean
import Interrupt

open Interrupt

example (state : State) : Safe state ↔
    (∀ gen, (state.book gen).issued = (state.book gen).negatives + exposure (state.book gen).phase) ∧
      (∀ gen, state.current < gen → state.book gen = {}) := Iff.rfl

example : ∀ events : List Event, Safe (run .baseline events) := allTraces

example : ∀ (events : List Event) (generation : Nat),
    let entry := (run .baseline events).book generation
    entry.issued ≤ entry.negatives + 1 := dispatchOnce

example : ∀ (state : State) (waiter other : Nat), other ≠ waiter →
    let next := step .baseline state (.cancel waiter)
    next.book = state.book ∧ next.current = state.current ∧ next.canceled waiter = true ∧
      next.canceled other = state.canceled other := waiterIsolation

example : ∀ events : List Event,
    let state := run .baseline events
    let next := step .baseline state .replace
    next.current = state.current + 1 ∧ next.book state.current = state.book state.current ∧
      next.book next.current = {} ∧ (step .baseline next .select).book next.current =
        { issued := 1, phase := .pending } ∧
      (step .baseline next .select).book state.current = state.book state.current := freshWork

example : ∀ (state : State) (gen other request : Nat) (reply : Reply), other ≠ gen →
    (step .baseline state (.finish gen request reply)).book other = state.book other := lateFinish

example : ∀ state : State, (state.book state.current).phase = .done .unsent →
    let next := step .baseline state .select
    (next.book state.current).issued = (state.book state.current).issued + 1 ∧
      (next.book state.current).phase = .pending := retryUnsent

example :
    let entry := (run .retryUnknown [.select, .finish 0 1 .uncertain, .select]).book 0
    entry.issued = 2 ∧ entry.negatives = 0 := witnessT1

example :
    let next := run .cancelAll [.select, .cancel 1]
    next.canceled 1 = true ∧ next.canceled 2 = false ∧ (next.book 0).phase = .done .written := witnessT2

example :
    let state := run .byId [.select, .replace, .select]
    state.current = 1 ∧ (state.book 1).phase = .pending ∧ (state.book 1).issued = 0 := witnessT3

example :
    let prior := [.select, .replace, .select, .finish 1 1 .rejected]
    ((run .overwrite prior).book 1).phase = .done .rejected ∧
      ((run .overwrite (prior ++ [.finish 0 1 .ack])).book 1).phase = .done .ack := witnessT4

example :
    let entry := (run .cacheUnsent [.select, .finish 0 1 .unsent, .select]).book 0
    entry.issued = 1 ∧ entry.negatives = 1 ∧ entry.phase = .done .unsent := witnessT5

#print axioms Interrupt.allTraces
#print axioms Interrupt.dispatchOnce
#print axioms Interrupt.waiterIsolation
#print axioms Interrupt.freshWork
#print axioms Interrupt.lateFinish
#print axioms Interrupt.retryUnsent
#print axioms Interrupt.witnessT1
#print axioms Interrupt.witnessT2
#print axioms Interrupt.witnessT3
#print axioms Interrupt.witnessT4
#print axioms Interrupt.witnessT5

open Lean in
run_cmd do
  let env ← getEnv
  let some idx := env.getModuleIdx? `Interrupt | throwError "Missing Interrupt module"
  for target in [``allTraces, ``dispatchOnce, ``waiterIsolation, ``freshWork, ``lateFinish,
                 ``retryUnsent, ``witnessT1, ``witnessT2, ``witnessT3, ``witnessT4, ``witnessT5] do
    unless env.getModuleIdxFor? target == some idx && (← getConstInfo target).isTheorem do
      throwError "Expected an Interrupt theorem at {target}"
  for name in env.header.moduleData[idx.toNat]!.constNames do
    for dependency in ← collectAxioms name do
      unless [``propext, ``Classical.choice, ``Quot.sound].contains dependency do
        throwError "{name} depends on forbidden axiom {dependency}"
  IO.println "Axiom audit passed"
