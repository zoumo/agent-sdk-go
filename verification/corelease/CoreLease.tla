---------------------------- MODULE CoreLease ----------------------------
EXTENDS Integers
CONSTANT Mutation

VARIABLES phase, generation, opening, registry,
          unused, opens, uses, stale, cleaning, live,
          attempts, admitted, refused, repeated, release, releases

operations == <<unused, opens, uses, stale, cleaning>>
stop == <<attempts, admitted, refused, repeated, release, releases>>
vars == <<phase, generation, opening, registry, operations, live, stop>>

Init ==
    /\ phase = "Active" /\ generation = 1 /\ opening = 0 /\ registry = {}
    /\ unused = {"A", "B"} /\ opens = {} /\ uses = {} /\ stale = {}
    /\ cleaning = {} /\ live = {}
    /\ attempts = 0 /\ admitted = FALSE /\ refused = "None" /\ repeated = FALSE
    /\ release = "Idle" /\ releases = 0

MutexFree == release # "Locked"
StartSucceeds == phase \in {"Active", "Recovering"}
ReserveSucceeds == phase = "Active"

ReserveOpen ==
    /\ MutexFree /\ ReserveSucceeds
    /\ \E op \in unused : unused' = unused \ {op} /\ opens' = opens \cup {op}
    /\ opening' = opening + 1
    /\ UNCHANGED <<phase, generation, registry, uses, stale, cleaning, live, stop>>

ReserveUse ==
    /\ MutexFree /\ ReserveSucceeds
    /\ \E op \in unused : unused' = unused \ {op} /\ uses' = uses \cup {op}
    /\ opening' = opening + 1
    /\ UNCHANGED <<phase, generation, registry, opens, stale, cleaning, live, stop>>

UseDone ==
    /\ MutexFree /\ \E op \in uses : uses' = uses \ {op}
    /\ opening' = opening - 1
    /\ UNCHANGED <<phase, generation, registry, unused, opens, stale, cleaning, live, stop>>

SettleOpen == IF Mutation = 2 THEN 0 ELSE opening - 1

OpenFailed ==
    /\ MutexFree
    /\ \E op \in opens : opens' = opens \ {op} /\ stale' = stale \ {op}
    /\ opening' = SettleOpen
    /\ UNCHANGED <<phase, generation, registry, unused, uses, cleaning, live, stop>>

Register ==
    /\ MutexFree /\ phase = "Active"
    /\ \E op \in opens \ stale :
        /\ opens' = opens \ {op}
        /\ registry' = registry \cup {op} /\ live' = live \cup {op}
    /\ opening' = SettleOpen
    /\ UNCHANGED <<phase, generation, unused, uses, stale, cleaning, stop>>

SessionClosed ==
    /\ MutexFree
    /\ \E op \in live : registry' = registry \ {op} /\ live' = live \ {op}
    /\ UNCHANGED <<phase, generation, opening, operations, stop>>

Disconnect ==
    /\ MutexFree /\ phase = "Active" /\ generation = 1
    /\ phase' = "Recovering" /\ stale' = opens
    /\ UNCHANGED <<generation, opening, registry, unused, opens, uses, cleaning, live, stop>>

BeginDiscard ==
    /\ MutexFree
    /\ \E op \in stale :
        /\ opens' = opens \ {op} /\ stale' = stale \ {op}
        /\ cleaning' = cleaning \cup {op}
    /\ opening' = IF Mutation = 1 THEN opening - 1 ELSE opening
    /\ UNCHANGED <<phase, generation, registry, unused, uses, live, stop>>

EndDiscard ==
    /\ MutexFree /\ \E op \in cleaning : cleaning' = cleaning \ {op}
    /\ opening' = IF Mutation = 1 THEN opening ELSE SettleOpen
    /\ UNCHANGED <<phase, generation, registry, unused, opens, uses, stale, live, stop>>

Blocked == (opening # 0 /\ Mutation # 3) \/ (registry # {} /\ Mutation # 4)

RefuseStop ==
    /\ MutexFree /\ attempts < 2 /\ phase # "Stopped" /\ Blocked
    /\ attempts' = attempts + 1
    /\ refused' = CASE cleaning # {} -> "Discard"
                    [] live # {} -> "Session"
                    [] uses # {} -> "Use"
                    [] OTHER -> "Open"
    /\ UNCHANGED <<phase, generation, opening, registry, operations, live,
                   admitted, repeated, release, releases>>

AdmitStop ==
    /\ MutexFree /\ attempts < 2 /\ phase # "Stopped" /\ ~Blocked
    /\ attempts' = attempts + 1 /\ admitted' = TRUE /\ phase' = "Stopped"
    /\ release' = IF phase = "Recovering" THEN "Waiting" ELSE "Locked"
    /\ UNCHANGED <<generation, opening, registry, operations, live,
                   refused, repeated, releases>>

RepeatStop ==
    /\ release \in {"OK", "Error"} /\ attempts < 2 /\ phase = "Stopped"
    /\ attempts' = attempts + 1 /\ repeated' = TRUE
    /\ releases' = IF Mutation = 5 THEN releases + 1 ELSE releases
    /\ UNCHANGED <<phase, generation, opening, registry, operations, live,
                   admitted, refused, release>>

CandidateReady ==
    /\ phase = "Recovering" \/ release = "Waiting"
    /\ IF phase = "Recovering" \/ Mutation = 6
       THEN phase' = "Active" /\ generation' = 2
       ELSE UNCHANGED <<phase, generation>>
    /\ release' = IF release = "Waiting" THEN "LateCandidate" ELSE release
    /\ UNCHANGED <<opening, registry, operations, live, attempts,
                   admitted, refused, repeated, releases>>

RecoveryFailure ==
    /\ phase = "Recovering" \/ release = "Waiting"
    /\ phase' = IF phase = "Recovering" THEN "Failed" ELSE phase
    /\ release' = IF release = "Waiting" THEN "Cancelled" ELSE release
    /\ UNCHANGED <<generation, opening, registry, operations, live, attempts,
                   admitted, refused, repeated, releases>>

Release ==
    /\ release \in {"Locked", "LateCandidate", "Cancelled"}
    /\ releases' = releases + 1 /\ release' \in {"OK", "Error"}
    /\ UNCHANGED <<phase, generation, opening, registry, operations, live,
                   attempts, admitted, refused, repeated>>

Done ==
    /\ attempts = 2 /\ phase # "Recovering" /\ release \in {"Idle", "OK", "Error"}
    /\ opens = {} /\ uses = {} /\ cleaning = {} /\ live = {}
    /\ UNCHANGED vars

Next ==
    \/ ReserveOpen \/ ReserveUse \/ UseDone \/ OpenFailed \/ Register \/ SessionClosed
    \/ Disconnect \/ BeginDiscard \/ EndDiscard
    \/ RefuseStop \/ AdmitStop \/ RepeatStop
    \/ CandidateReady \/ RecoveryFailure \/ Release \/ Done

NoEarlyStop == (admitted \/ releases > 0) => (opens = {} /\ uses = {} /\ cleaning = {})
NoLiveStop == (admitted \/ releases > 0) => live = {}
ReleaseOnce == releases <= 1
Terminal == admitted => (phase = "Stopped" /\ ~StartSucceeds /\ ~ReserveSucceeds)

NeverReleased == ~(releases = 1 /\ release = "OK")
NeverRetriedDiscard == ~(refused = "Discard" /\ releases = 1 /\ release = "OK")
NeverRepeatedError == ~(repeated /\ release = "Error")
NeverRefusedUse == refused # "Use"
NeverRefusedSession == refused # "Session"
NeverReconnected == generation # 2
NeverDiscardedCandidate == ~(release = "LateCandidate" /\ phase = "Stopped")
=============================================================================
