------------------------------ MODULE SessionRecovery ------------------------------
EXTENDS Naturals

CONSTANT Mutation

VARIABLES phase, owner, lease, releases, archived, identity, confirmed, replay, replayGeneration,
          generation, accepted, written, blocked, stale, conflict, stopped

vars == <<phase, owner, lease, releases, archived, identity, confirmed, replay, replayGeneration,
           generation, accepted, written, blocked, stale, conflict, stopped>>

Init ==
  /\ phase = "Idle" /\ owner = 0 /\ lease = 0 /\ releases = 0
  /\ archived = FALSE /\ identity = FALSE /\ confirmed = FALSE /\ replay = "None" /\ replayGeneration = 0
  /\ generation = 0 /\ accepted = 0 /\ written = 0 /\ blocked = 0
  /\ stale = FALSE /\ conflict = FALSE /\ stopped = FALSE

Read ==
  /\ phase = "Idle" /\ phase' = "Read" /\ lease' = 1
  /\ UNCHANGED <<owner, releases, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

ArchiveFail ==
  /\ phase = "Read" /\ archived /\ phase' = "Failed" /\ lease' = 0 /\ releases' = releases + 1
  /\ UNCHANGED <<owner, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

ArchiveMark ==
  /\ phase = "Read" /\ ~archived /\ archived' = TRUE
  /\ UNCHANGED <<phase, owner, lease, releases, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

Attach ==
  /\ phase = "Read" /\ ~archived /\ owner = 0 /\ phase' = "Attached" /\ owner' = 1 /\ lease' = 0
  /\ UNCHANGED <<releases, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

Conflict ==
  /\ phase = "Attached" /\ owner = 1 /\ phase' = "Failed" /\ lease' = 0 /\ releases' = releases + 1 /\ conflict' = TRUE
  /\ UNCHANGED <<owner, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, stopped>>

Confirm ==
  /\ phase = "Attached" /\ phase' = "Rechecked" /\ identity' = TRUE /\ confirmed' = TRUE
  /\ UNCHANGED <<owner, lease, releases, archived, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

Mismatch ==
  /\ phase = "Attached" /\ phase' = "Failed" /\ lease' = 0 /\ releases' = releases + 1 /\ identity' = FALSE
  /\ UNCHANGED <<owner, archived, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

EnableReplay ==
  /\ phase = "Rechecked" /\ identity /\ confirmed /\ phase' = "Ready" /\ replay' = "T" /\ replayGeneration' = generation
  /\ UNCHANGED <<owner, lease, releases, archived, identity, confirmed, generation, accepted, written, blocked, stale, conflict, stopped>>

EarlyReplay ==
  /\ Mutation = 1 /\ phase = "Attached" /\ phase' = "Ready" /\ replay' = "T" /\ replayGeneration' = generation /\ confirmed' = TRUE
  /\ UNCHANGED <<owner, lease, releases, archived, identity, generation, accepted, written, blocked, stale, conflict, stopped>>

DropRecheck ==
  /\ Mutation = 2 /\ phase = "Attached" /\ phase' = "Ready" /\ identity' = TRUE /\ replay' = "T" /\ replayGeneration' = generation
  /\ UNCHANGED <<owner, lease, releases, archived, confirmed, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

DuplicateRelease ==
  /\ Mutation = 3 /\ phase = "Ready" /\ releases < 1 /\ releases' = releases + 2
  /\ UNCHANGED <<phase, owner, lease, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

Accept ==
  /\ phase = "Ready" /\ accepted < 1 /\ accepted' = accepted + 1 /\ written' = written + 1
  /\ UNCHANGED <<phase, owner, lease, releases, archived, identity, confirmed, replay, replayGeneration, generation, blocked, stale, conflict, stopped>>

Block ==
  /\ phase # "Ready" /\ blocked < 1 /\ blocked' = blocked + 1
  /\ UNCHANGED <<phase, owner, lease, releases, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, stale, conflict, stopped>>

WrongInput ==
  /\ Mutation = 4 /\ phase # "Ready" /\ accepted < 1 /\ accepted' = accepted + 1
  /\ UNCHANGED <<phase, owner, lease, releases, archived, identity, confirmed, replay, replayGeneration, generation, written, blocked, stale, conflict, stopped>>

BypassArchive ==
  /\ Mutation = 5 /\ phase = "Read" /\ archived /\ phase' = "Ready" /\ lease' = 1 /\ confirmed' = TRUE
  /\ UNCHANGED <<owner, releases, archived, identity, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict, stopped>>

Handoff ==
  /\ phase = "Ready" /\ generation < 1 /\ phase' = "Handoff" /\ generation' = generation + 1
  /\ UNCHANGED <<owner, lease, releases, archived, identity, confirmed, replay, replayGeneration, accepted, written, blocked, stale, conflict, stopped>>

LateResponse ==
  /\ phase = "Handoff" /\ phase' = "Ready" /\ stale' = (Mutation = 6)
  /\ UNCHANGED <<owner, lease, releases, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, conflict, stopped>>

Stop ==
  /\ (phase = "Failed" \/ (phase = "Ready" /\ owner = 0))
  /\ phase' = "Closed" /\ stopped' = TRUE
  /\ UNCHANGED <<owner, lease, releases, archived, identity, confirmed, replay, replayGeneration, generation, accepted, written, blocked, stale, conflict>>

Stutter == UNCHANGED vars
Next == Read \/ ArchiveMark \/ ArchiveFail \/ Attach \/ Conflict \/ Confirm \/ Mismatch \/ EnableReplay \/ EarlyReplay \/ DropRecheck \/ DuplicateRelease \/ Accept \/ Block \/ WrongInput \/ BypassArchive \/ Handoff \/ LateResponse \/ Stop \/ Stutter

SingleOwner == owner <= 1
LeaseClean == (phase = "Failed" => lease = 0)
IdentityBound == (phase = "Ready" \/ phase = "Handoff") => confirmed
ReplayBound == replay = "None" \/ (identity /\ replayGeneration <= generation)
ControlGate == accepted = written
NoImplicitInput == written = accepted
GenerationIsolation == ~stale
ReleaseOnce == releases <= 1
ArchiveGate == ~(phase = "Ready" /\ archived)

witnessOwnerConflict == ~conflict
witnessArchive == ~(archived /\ phase = "Read")
witnessReplay == (replay # "T")
witnessControl == (blocked = 0)
witnessGeneration == (generation = 0)
witnessRelease == (releases = 0)

=============================================================================
