---------------------- MODULE OpenCodeLifecycle ----------------------
EXTENDS Integers
CONSTANT Mutation

Modes == {"local", "remote"}
VARIABLES phase, mode, ownerCount, resources, transportOK,
          generation, sessionGeneration, requestGeneration, replyGeneration,
          bound

vars == <<phase, mode, ownerCount, resources, transportOK,
          generation, sessionGeneration, requestGeneration, replyGeneration,
          bound>>

Init ==
  /\ phase = "idle" /\ mode = "none" /\ ownerCount = 0 /\ resources = 0
  /\ transportOK = TRUE /\ generation = 0 /\ sessionGeneration = 0
  /\ requestGeneration = 0 /\ replyGeneration = -1 /\ bound = FALSE

Start(m) ==
  /\ phase = "idle" /\ m \in Modes
  /\ phase' = "starting" /\ mode' = m /\ ownerCount' = 1
  /\ resources' = 0 /\ transportOK' = TRUE
  /\ UNCHANGED <<generation, sessionGeneration, requestGeneration, replyGeneration, bound>>

AcquireControl ==
  /\ phase = "starting" /\ phase' = "starting" /\ resources' = 1
  /\ UNCHANGED <<mode, ownerCount, transportOK, generation, sessionGeneration,
                 requestGeneration, replyGeneration, bound>>

SubscribeEvents ==
  /\ phase = "starting" /\ phase' = "starting" /\ resources' = 2
  /\ transportOK' = (Mutation # 3)
  /\ UNCHANGED <<mode, ownerCount, generation, sessionGeneration,
                 requestGeneration, replyGeneration, bound>>

FinishStart ==
  /\ phase = "starting" /\ resources = 2 /\ phase' = "active" /\ resources' = 3
  /\ transportOK' = IF (Mutation = 5 /\ mode = "remote") THEN FALSE ELSE transportOK
  /\ UNCHANGED <<mode, ownerCount, generation, sessionGeneration,
                 requestGeneration, replyGeneration, bound>>

CancelStart ==
  /\ phase = "starting" /\ phase' = "idle" /\ ownerCount' = 0
  /\ resources' = IF Mutation = 2 THEN resources ELSE 0
  /\ transportOK' = TRUE
  /\ generation' = IF generation = 0 THEN 1 ELSE generation
  /\ UNCHANGED <<mode, sessionGeneration, requestGeneration,
                 replyGeneration, bound>>

RepeatStart ==
  /\ phase = "active"
  /\ ownerCount' = IF Mutation = 1 THEN 2 ELSE ownerCount
  /\ UNCHANGED <<phase, mode, resources, transportOK, generation,
                 sessionGeneration, requestGeneration, replyGeneration, bound>>

Attach ==
  /\ phase = "active" /\ bound' = TRUE /\ sessionGeneration' = generation
  /\ UNCHANGED <<phase, mode, ownerCount, resources, transportOK, generation,
                 requestGeneration, replyGeneration>>

Disconnect ==
  /\ phase = "active" /\ generation < 2
  /\ phase' = "disconnected" /\ generation' = generation + 1
  /\ bound' = FALSE
  /\ UNCHANGED <<mode, ownerCount, resources, transportOK, sessionGeneration,
                 requestGeneration, replyGeneration>>

Resume ==
  /\ phase = "disconnected" /\ generation < 2 /\ phase' = "active"
  /\ UNCHANGED generation
  /\ sessionGeneration' = generation
  /\ resources' = 3 /\ ownerCount' = 1 /\ bound' = TRUE /\ transportOK' = TRUE
  /\ UNCHANGED <<mode, requestGeneration, replyGeneration>>

SendRequest ==
  /\ phase = "active" /\ bound /\ requestGeneration' = sessionGeneration
  /\ UNCHANGED <<phase, mode, ownerCount, resources, transportOK, generation,
                 sessionGeneration, replyGeneration, bound>>

DeliverLateReply ==
  /\ requestGeneration # sessionGeneration \/ phase # "active"
  /\ replyGeneration' = IF Mutation = 4 THEN requestGeneration ELSE replyGeneration
  /\ UNCHANGED <<phase, mode, ownerCount, resources, transportOK, generation,
                 sessionGeneration, requestGeneration, bound>>

Close ==
  /\ bound \/ phase = "disconnected" \/ phase = "active"
  /\ phase' = "closed" /\ bound' = FALSE /\ ownerCount' = 0
  /\ resources' = IF Mutation = 6 THEN resources ELSE 0
  /\ UNCHANGED <<mode, transportOK, generation, sessionGeneration,
                 requestGeneration, replyGeneration>>

Stop ==
  /\ phase \in {"idle", "active", "disconnected", "closed"}
  /\ phase' = "stopped" /\ resources' = 0 /\ ownerCount' = 0 /\ bound' = FALSE
  /\ UNCHANGED <<mode, transportOK, generation, sessionGeneration,
                 requestGeneration, replyGeneration>>

Reset ==
  /\ phase = "stopped" /\ phase' = "idle" /\ mode' = "none"
  /\ resources' = 0 /\ ownerCount' = 0 /\ bound' = FALSE
  /\ UNCHANGED <<transportOK, generation, sessionGeneration,
                 requestGeneration, replyGeneration>>

Next ==
  \/ \E m \in Modes : Start(m)
  \/ AcquireControl \/ SubscribeEvents \/ FinishStart \/ CancelStart
  \/ RepeatStart \/ Attach \/ Disconnect \/ Resume \/ SendRequest
  \/ DeliverLateReply \/ Close \/ Stop \/ Reset

SingleOwner == ownerCount <= 1
StartCleans == phase = "idle" => resources = 0
CloseReleases == phase \in {"closed", "stopped"} => resources = 0
Isolated == transportOK
ModeSeparated == mode \in {"none", "local", "remote"} /\ ownerCount <= 1
LateResponseIsolated == replyGeneration = -1 \/ replyGeneration = sessionGeneration
ReachableIdle == phase = "idle"
=============================================================================
