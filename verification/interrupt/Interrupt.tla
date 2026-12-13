---------------------------- MODULE Interrupt ----------------------------
EXTENDS Naturals, Sequences, FiniteSets
CONSTANT Mutation

VARIABLES profile, work, link, input, slot, calls, frames, waiters, abort, read, published
vars == <<profile, work, link, input, slot, calls, frames, waiters, abort, read, published>>

Init ==
  /\ profile \in {"codex", "claude", "wait", "link", "default"}
  /\ work = IF profile = "link" THEN 0 ELSE 1
  /\ link = "open"
  /\ input = IF profile = "link" THEN "starting" ELSE "running"
  /\ slot = 0
  /\ calls = <<>>
  /\ frames = <<>>
  /\ published = <<>>
  /\ waiters = <<"free", "free">>
  /\ abort = FALSE
  /\ read = [kind |-> "none", once |-> FALSE, ref |-> 0, answer |-> "none"]

Target(gen) == IF gen = 0 THEN "" ELSE IF gen = 2 /\ profile = "claude" THEN "B" ELSE "A"
IDs == DOMAIN calls
Shared == {idx \in IDs : calls[idx].once}
Settled(idx) == calls[idx].phase = "published"
Receipt(idx) ==
  LET match == {pos \in DOMAIN published : published[pos].request = idx}
  IN IF match = {} THEN "pending" ELSE published[CHOOSE pos \in match : TRUE].answer
Unsent == {idx \in IDs : calls[idx].answer = "unsent"}
Possible == {"uncertain", "written", "rejected", "ack"}
Ready == link \in {"open", "restored"} /\ work # 0
Running == read.kind = "none"

Reusable ==
  IF slot = 0 THEN FALSE
  ELSE IF ~Settled(slot) THEN TRUE
  ELSE CASE calls[slot].answer = "uncertain" -> Mutation # 1
         [] calls[slot].answer = "unsent" -> Mutation = 5
         [] OTHER -> TRUE

Budget(once) ==
  CASE profile = "default" -> IF once THEN Shared = {} ELSE Cardinality(IDs \ Shared) < 2
    [] profile \in {"link", "wait"} -> once /\ Len(calls) = 0
    [] OTHER -> once /\ Len(calls) < 2 + Cardinality({idx \in Unsent : Settled(idx) /\ calls[idx].gen = work})

Register(once) ==
  /\ Running /\ Ready /\ Budget(once)
  /\ ~(once /\ Reusable)
  /\ calls' = Append(calls, [gen |-> work, target |-> Target(work), once |-> once,
                            phase |-> "registered", answer |-> "pending", link |-> link, approvedAt |-> 0])
  /\ slot' = IF once THEN Len(calls') ELSE slot
  /\ UNCHANGED <<profile, work, link, input, frames, waiters, abort, read, published>>

Read(once) ==
  /\ Running
  /\ IF once /\ Reusable
     THEN read' = [kind |-> "reuse", once |-> once, ref |-> slot, answer |-> Receipt(slot)]
     ELSE /\ ~Ready
          /\ read' = [kind |-> IF link \in {"closed", "recovering"} THEN "blocked" ELSE "idle",
                      once |-> once, ref |-> 0, answer |-> "unsent"]
  /\ UNCHANGED <<profile, work, link, input, slot, calls, frames, waiters, abort, published>>

Retired(idx) == profile = "claude" /\ calls[idx].gen # work
Authorize(idx) ==
  /\ Running /\ idx \in IDs /\ calls[idx].phase = "registered"
  /\ ~Retired(idx)
  /\ calls' = [calls EXCEPT ![idx].phase = "writing", ![idx].approvedAt = work]
  /\ UNCHANGED <<profile, work, link, input, slot, frames, waiters, abort, read, published>>

NotSent(idx) ==
  /\ Running /\ idx \in IDs /\ calls[idx].phase = "registered"
  /\ (Unsent = {} \/ Retired(idx)) /\ profile # "default"
  /\ calls' = [calls EXCEPT ![idx].phase = IF Retired(idx) THEN "retired" ELSE "returned", ![idx].answer = "unsent"]
  /\ UNCHANGED <<profile, work, link, input, slot, frames, waiters, abort, read, published>>

Receive(idx) ==
  /\ Running /\ idx \in IDs /\ calls[idx].phase = "writing"
  /\ frames' = Append(frames, idx)
  /\ calls' = [calls EXCEPT ![idx].phase = "received"]
  /\ UNCHANGED <<profile, work, link, input, slot, waiters, abort, read, published>>

Respond(idx, result) ==
  /\ Running /\ idx \in IDs /\ calls[idx].phase = "received"
  /\ ~abort /\ (profile # "default" \/ result = "ack")
  /\ calls' = [calls EXCEPT ![idx].phase = "returned", ![idx].answer = result]
  /\ UNCHANGED <<profile, work, link, input, slot, frames, waiters, abort, read, published>>

Finish(idx) ==
  /\ Running /\ idx \in IDs /\ calls[idx].phase \in {"returned", "retired"}
  /\ published' = Append(published, [request |-> idx, answer |-> calls[idx].answer])
  /\ calls' = [calls EXCEPT ![idx].phase = "published"]
  /\ slot' = IF Mutation = 4 /\ profile = "codex" /\ slot # 0 THEN idx ELSE slot
  /\ UNCHANGED <<profile, work, link, input, frames, waiters, abort, read>>

Join(who) ==
  /\ Running /\ profile = "wait" /\ waiters[who] = "free"
  /\ Reusable /\ ~Settled(slot)
  /\ waiters' = [waiters EXCEPT ![who] = "waiting"]
  /\ UNCHANGED <<profile, work, link, input, slot, calls, frames, abort, read, published>>

Cancel ==
  /\ Running /\ waiters[1] = "waiting" /\ ~Settled(1)
  /\ waiters' = [waiters EXCEPT ![1] = "canceledUnknown"]
  /\ abort' = (Mutation = 2 /\ calls[1].phase = "received")
  /\ UNCHANGED <<profile, work, link, input, slot, calls, frames, read, published>>

Deliver(who) ==
  /\ Running /\ waiters[who] = "waiting" /\ (Settled(1) \/ abort)
  /\ waiters' = [waiters EXCEPT ![who] = IF abort THEN "written" ELSE Receipt(1)]
  /\ UNCHANGED <<profile, work, link, input, slot, calls, frames, abort, read, published>>

Retire ==
  /\ Running /\ profile \in {"codex", "claude"} /\ work = 1
  /\ work' = 0 /\ slot' = 0
  /\ UNCHANGED <<profile, link, input, calls, frames, waiters, abort, read, published>>

Replace ==
  /\ Running /\ profile \in {"codex", "claude"} /\ work = 0
  /\ work' = 2
  /\ slot' = IF Mutation = 3 /\ calls # <<>> /\ Target(2) = Target(1) THEN Len(calls) ELSE 0
  /\ UNCHANGED <<profile, link, input, calls, frames, waiters, abort, read, published>>

Approval ==
  /\ Running /\ profile = "link" /\ input = "starting"
  /\ work' = 1 /\ input' = "approval"
  /\ UNCHANGED <<profile, link, slot, calls, frames, waiters, abort, read, published>>

InputReceipt ==
  /\ Running /\ input = "approval" /\ link = "open"
  /\ input' = "running"
  /\ UNCHANGED <<profile, work, link, slot, calls, frames, waiters, abort, read, published>>

Steer ==
  /\ Running /\ profile = "link" /\ input = "running" /\ Ready
  /\ input' = "steered"
  /\ UNCHANGED <<profile, work, link, slot, calls, frames, waiters, abort, read, published>>

Disconnect ==
  /\ Running /\ profile = "link" /\ link = "open" /\ work # 0
  /\ link' = "recovering"
  /\ UNCHANGED <<profile, work, input, slot, calls, frames, waiters, abort, read, published>>

ResumeSameTurn ==
  /\ Running /\ link = "recovering"
  /\ link' = "restored"
  /\ UNCHANGED <<profile, work, input, slot, calls, frames, waiters, abort, read, published>>

Close ==
  /\ Running /\ profile = "link" /\ link # "closed" /\ work # 0
  /\ link' = "closed"
  /\ UNCHANGED <<profile, work, input, slot, calls, frames, waiters, abort, read, published>>

End ==
  /\ (~Running \/ (~Budget(TRUE) /\ (\A idx \in IDs : Settled(idx)) /\
                   (\A who \in 1..2 : waiters[who] # "waiting")))
  /\ UNCHANGED vars

Next ==
  \/ \E once \in BOOLEAN : Register(once)
  \/ \E once \in BOOLEAN : Read(once)
  \/ \E idx \in 1..3 : Authorize(idx)
  \/ \E idx \in 1..3 : NotSent(idx)
  \/ \E idx \in 1..3 : Receive(idx)
  \/ \E idx \in 1..3 : Finish(idx)
  \/ Retire \/ Replace
  \/ \E idx \in 1..3 : Respond(idx, "ack")
  \/ \E idx \in 1..3, result \in Possible \ {"ack"} : Respond(idx, result)
  \/ \E who \in 1..2 : Join(who)
  \/ \E who \in 1..2 : Deliver(who)
  \/ Cancel \/ Approval \/ InputReceipt \/ Steer
  \/ Disconnect \/ ResumeSameTurn \/ Close \/ End

Received == {frames[pos] : pos \in DOMAIN frames}
Current == {idx \in Shared : calls[idx].gen = work}
Held == {idx \in Current : ~Settled(idx) \/ calls[idx].answer \in Possible}
DispatchOnce ==
  \A gen \in 1..2 :
    LET batch == {idx \in Shared : calls[idx].gen = gen}
    IN /\ Cardinality(batch \cap Received) <= 1
       /\ Cardinality({idx \in batch : calls[idx].phase = "writing" \/ idx \in Received}) <= 1
WaiterIsolation ==
  /\ waiters[2] # "canceledUnknown"
  /\ \A who \in 1..2 : IF waiters[who] \in {"free", "waiting", "canceledUnknown"} THEN TRUE
                        ELSE Settled(1) /\ waiters[who] = calls[1].answer
GenerationIsolation ==
  IF Running THEN TRUE ELSE read.kind = "reuse" => read.ref \in Current
RetryUnsent ==
  IF Running THEN TRUE ELSE read.kind = "reuse" => read.answer # "unsent"
ControlEvidence ==
  /\ \A idx \in IDs : calls[idx].target = Target(calls[idx].gen)
       /\ calls[idx].gen # 0 /\ calls[idx].link \in {"open", "restored"}
       /\ (profile = "claude" /\ idx \in Received => calls[idx].approvedAt = calls[idx].gen)
       /\ (calls[idx].answer \in Possible => idx \in Received)
       /\ (idx \in Unsent => idx \notin Received)
  /\ IF Running THEN TRUE
     ELSE CASE read.kind = "reuse" -> read.once /\ read.answer =
                   (IF Settled(read.ref) THEN calls[read.ref].answer ELSE "pending")
            [] read.kind = "blocked" -> link \in {"recovering", "closed"} /\ read.answer = "unsent"
                                          /\ (~read.once \/ Held = {})
            [] OTHER -> work = 0 /\ read.answer = "unsent"

NeverShared == ~(waiters = <<"canceledUnknown", "ack">> /\ Len(frames) = 1)
NeverRetried == ~(Len(calls) >= 2 /\ calls[1].answer = "unsent" /\ calls[2].gen = 1 /\ 2 \in Received)
NeverReplaced == ~(profile = "codex" /\ Len(calls) = 2 /\ calls[1].gen = 1 /\ calls[2].gen = 2
                    /\ frames = <<1, 2>> /\ Settled(1) /\ Settled(2) /\ published[2].request = 1 /\ calls[1].answer = "ack"
                    /\ calls[2].answer = "rejected" /\ ~Running /\ read.ref = 2)
NeverIndependent == ~(profile = "default" /\ Len(frames) = 3 /\ Len(published) = 3 /\ read.answer = "ack")
NeverRetired == ~(\E idx \in IDs : calls[idx].phase = "retired" /\ idx \in Unsent)
NeverRecovered == ~(link = "restored" /\ input = "steered" /\ ~Running /\ read.answer = "written")
NeverClosed == ~(link = "closed" /\ ~Running /\ read.answer = "uncertain")
NeverBlocked == ~(link = "recovering" /\ Held # {} /\ read.kind = "blocked" /\ ~read.once)
=============================================================================
