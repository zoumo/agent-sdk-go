------------------------ MODULE InteractionLedger ------------------------
EXTENDS Naturals, Sequences
CONSTANT Mutation
VARIABLES layer, slots, registered, owners, history, notified, closed,
          invalid, contested, late, reread
vars == <<layer, slots, registered, owners, history, notified, closed,
          invalid, contested, late, reread>>

Refs == IF layer = "Slot" THEN {"main"} ELSE {"main", "other"}
Native == IF layer = "Claude" THEN "native_cancel" ELSE "native_resolved"
Empty == [phase |-> "pending", terminal |-> "none", cache |-> <<>>]
Start == [calls |-> 0, flight |-> {}, wire |-> "idle", received |-> 0,
          last |-> "none", released |-> FALSE, events |-> <<>>,
          afterUnknown |-> FALSE, afterClose |-> FALSE, early |-> FALSE,
          neighbour |-> FALSE, denied |-> FALSE, refused |-> FALSE]
Init ==
    /\ layer \in {"Codex", "Claude", "Slot"}
    /\ slots = [ref \in Refs |-> Empty]
    /\ registered = Refs
    /\ owners = {}
    /\ history = [ref \in Refs |-> Start]
    /\ notified = FALSE /\ closed = FALSE
    /\ invalid = FALSE /\ contested = FALSE /\ late = FALSE /\ reread = <<>>

Validate ==
    /\ layer # "Slot" /\ ~invalid /\ "main" \in registered
    /\ slots["main"].phase = "pending"
    /\ invalid' = TRUE
    /\ UNCHANGED <<layer, slots, registered, owners, history, notified, closed,
                   contested, late, reread>>

Free == {"alice","bob"} \ UNION {history[ref].flight : ref \in Refs}
Claim(ref, actor) ==
    LET seen == history[ref]
        state == slots[ref].phase
        admitted == (layer = "Slot" \/ (ref \in registered /\ state = "pending"))
                    /\ (state = "pending" \/ (Mutation = 3 /\ state = "answering"))
        eligible == seen.flight = {} /\ seen.last \in {"none","unsent"}
                    /\ seen.events = <<>> /\ ~closed /\ ~(ref = "main" /\ notified)
    IN
    /\ actor \in Free
    /\ IF admitted THEN seen.calls < (IF ref = "main" THEN 2 ELSE 1)
       ELSE IF seen.flight # {} THEN ref = "main" /\ ~contested ELSE ~seen.refused
    /\ slots' = IF admitted THEN [slots EXCEPT ![ref].phase = "answering"] ELSE slots
    /\ history' = IF admitted THEN [history EXCEPT
          ![ref].calls = @ + 1, ![ref].flight = @ \cup {actor}, ![ref].wire = "claimed",
          ![ref].afterUnknown = (seen.last = "unknown"),
          ![ref].afterClose = (seen.events # <<>> \/ closed \/ (ref = "main" /\ notified)),
          ![ref].neighbour = ref = "other" /\ history["main"].events # <<>>]
          ELSE [history EXCEPT ![ref].denied = eligible, ![ref].refused = seen.flight = {}]
    /\ contested' = (contested \/ (~admitted /\ seen.flight # {}))
    /\ UNCHANGED <<layer, registered, owners, notified, closed, invalid, late, reread>>

Dispatch(ref) ==
    /\ history[ref].wire = "claimed"
    /\ \E result \in (IF ref \notin registered THEN {"unsent"}
                     ELSE IF ref = "other" THEN {"sent"}
                     ELSE {"sent", "unsent", "unknown"}) :
          \E delivered \in (CASE result = "sent" -> {1}
                              [] result = "unknown" -> {0, 1}
                              [] OTHER -> {0}) :
            history' = [history EXCEPT ![ref].wire = result,
                         ![ref].received = @ + delivered]
    /\ UNCHANGED <<layer, slots, registered, owners, notified, closed,
                   invalid, contested, late, reread>>

Receipt(ref) ==
    LET result == history[ref].wire
        cancelled == result = "unsent" /\ layer = "Claude" /\ notified /\ ref = "main"
        next == CASE result = "sent" -> "sent"
                  [] result = "unknown" -> IF Mutation = 1 THEN "pending" ELSE "failed"
                  [] cancelled -> "cancelled"
                  [] OTHER -> "pending"
        take == result = "unknown" /\ layer # "Slot" /\ ref \in registered
    IN
    /\ result \in {"sent", "unsent", "unknown"}
    /\ slots' = [slots EXCEPT ![ref].phase = next,
          ![ref].terminal = IF result = "unknown" THEN "failed" ELSE IF cancelled THEN "cancelled" ELSE @]
    /\ registered' = IF take THEN registered \ {ref} ELSE registered
    /\ owners' = IF take THEN owners \cup {<<ref,"unknown">>} ELSE owners
    /\ history' = [history EXCEPT ![ref].last = IF cancelled THEN "cancelled" ELSE result,
          ![ref].flight = {}, ![ref].wire = "idle",
          ![ref].released = @ \/ (result = "unsent" /\ ~cancelled),
          ![ref].early = ref = "main" /\ notified]
    /\ UNCHANGED <<layer, notified, closed, invalid, contested, late, reread>>

Take(targets, reason) ==
    /\ registered' = registered \ targets
    /\ owners' = owners \cup {<<ref,reason>> : ref \in targets \cap registered}
    /\ UNCHANGED <<layer, slots, history, invalid, contested, late, reread>>

Notify ==
    /\ layer # "Slot" /\ ~notified /\ ~closed
    /\ notified' = TRUE /\ UNCHANGED closed
    /\ Take(IF Mutation = 5 /\ layer = "Claude" /\ "main" \in registered
            THEN Refs ELSE {"main"}, Native)

Close ==
    /\ layer # "Slot" /\ ~closed
    /\ closed' = TRUE /\ UNCHANGED notified
    /\ Take(Refs, "session_closed")

Result(slot, reason) ==
    CASE slot.cache # <<>> /\ Mutation # 4 -> slot.cache
      [] slot.terminal = "failed" -> <<"failed","answer_outcome_unknown">>
      [] slot.terminal = "cancelled" -> <<"cancelled","native_request_ended">>
      [] slot.phase = "sent" -> <<"answered",reason>>
      [] OTHER -> <<"cancelled",reason>>

Resolve(ref, reason) ==
    LET result == Result(slots[ref], reason)
    IN
    /\ slots[ref].phase # "answering"
    /\ slots' = [slots EXCEPT ![ref].phase = "settled", ![ref].cache = result]
    /\ owners' = owners \ {<<ref,reason>>}
    /\ history' = [history EXCEPT ![ref].events = Append(@, result)]
    /\ UNCHANGED <<layer, registered, notified, closed, invalid, contested, late, reread>>

ComponentResolve ==
    /\ layer = "Slot" /\ slots["main"].cache = <<>>
    /\ Resolve("main", Native)

Publish ==
    /\ \E entry \in owners :
         /\ entry[1] = "main" \/ <<"main",entry[2]>> \notin owners
         /\ Resolve(entry[1],entry[2])

Repeat ==
    /\ slots["main"].cache # <<>> /\ reread = <<>>
    /\ reread' = Result(slots["main"], "turn_completed")
    /\ UNCHANGED <<layer, slots, registered, owners, history, notified,
                   closed, invalid, contested, late>>

LateRelease ==
    /\ layer = "Slot" /\ history["main"].last = "unsent"
    /\ slots["main"].cache # <<>> /\ ~late
    /\ late' = TRUE
    /\ slots' = IF Mutation = 2 THEN [slots EXCEPT !["main"].phase = "pending"] ELSE slots
    /\ UNCHANGED <<layer, registered, owners, history, notified, closed,
                   invalid, contested, reread>>

Done ==
    /\ (closed \/ layer = "Slot") /\ owners = {} /\ reread # <<>>
    /\ \A ref \in Refs : history[ref].flight = {}
    /\ UNCHANGED vars
ClaimOther == layer # "Slot" /\ \E actor \in Free : Claim("other",actor)
DispatchOther == layer # "Slot" /\ Dispatch("other")
ReceiptOther == layer # "Slot" /\ Receipt("other")
Next ==
    \/ Validate \/ Notify \/ Close \/ Publish \/ ComponentResolve \/ Repeat \/ LateRelease
    \/ Claim("main","alice") \/ Claim("main","bob") \/ Dispatch("main") \/ Receipt("main")
    \/ ClaimOther \/ DispatchOther \/ ReceiptOther
    \/ Done

Exclusive == \A ref \in Refs : history[ref].flight # {"alice","bob"}
UnknownConsumed == \A ref \in Refs : ~history[ref].afterUnknown
NoReopen == \A ref \in Refs : ~history[ref].afterClose
StableResult == reread = <<>> \/ reread = history["main"].events[1]
Isolation ==
    /\ \A ref \in Refs : ~history[ref].denied
    /\ layer # "Slot" /\ history["other"].events # <<>> =>
       history["other"].events[1][2] # Native
Delivery == \A ref \in Refs : history[ref].received <= 1
Settlement ==
    \A ref \in Refs :
        LET seen == history[ref]
            reason == IF layer = "Slot" \/ (ref = "main" /\ notified) THEN Native ELSE "session_closed"
        IN
        /\ Len(seen.events) <= 1
        /\ seen.events # <<>> =>
           /\ seen.flight = {}
           /\ layer = "Slot" \/ closed \/ (ref = "main" /\ notified) \/ seen.last = "unknown"
           /\ CASE seen.last = "unknown" -> seen.events[1] = <<"failed","answer_outcome_unknown">>
                [] seen.last = "sent" -> seen.events[1] = <<"answered",reason>>
                [] seen.last = "cancelled" -> seen.events[1] = <<"cancelled","native_request_ended">>
                [] OTHER -> seen.events[1] = <<"cancelled",reason>>

Main == history["main"]
NoContention == ~(layer = "Codex" /\ contested /\ Main.last = "sent")
NoRetry == ~(layer = "Codex" /\ invalid /\ Main.released /\ Main.last = "sent"
             /\ Main.events = << <<"answered",Native>> >> /\ ~Main.early)
NoEarly == ~(layer = "Codex" /\ Main.early /\ Main.received = 1 /\ Main.last = "unknown"
             /\ Main.events # <<>> /\ Main.refused)
NoRemoved == ~(layer = "Codex" /\ Main.early /\ Main.last = "unsent" /\ Main.refused
               /\ Main.events = << <<"cancelled",Native>> >>)
NoClose == ~(layer = "Codex" /\ closed /\ Main.last = "sent" /\
             Main.events = << <<"answered","session_closed">> >> /\ reread # <<>>)
NoNeighbour == ~(layer = "Claude" /\ Main.events = << <<"cancelled",Native>> >> /\
                 history["other"].neighbour /\ history["other"].received = 1 /\ history["other"].last = "sent")
NoLate == ~(late /\ reread # <<>> /\ Main.refused)
=========================================================================
