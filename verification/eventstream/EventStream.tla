---------------------------- MODULE EventStream ----------------------------
EXTENDS Integers, Sequences
CONSTANT Mutation

VARIABLES history, pc, cursor, staged, bytes, queue, cause,
          offered, published, seen, faults, frozen, replies, canceledAt

input == <<offered, published>>
output == <<seen, faults, frozen, replies, canceledAt>>
stream == <<pc, cursor, staged, bytes, queue, cause>>
vars == <<history, stream, input, output>>

Init ==
    /\ history \in {<<>>, <<-1>>, <<-1, -2>>}
    /\ pc = "idle" /\ cursor = 1 /\ staged = <<>> /\ bytes = 0
    /\ queue = <<>> /\ cause = "none"
    /\ offered = <<>> /\ published = <<>> /\ seen = <<>>
    /\ faults = <<>> /\ frozen = <<>> /\ replies = <<>> /\ canceledAt = -1

Replaying == pc \in {"idle", "reading", "received"}
Batch(size) == [index \in 1..size |-> Len(published) + index]
Weights == {<<1>>, <<2>>, <<1,1>>, <<1,2>>, <<2,1>>, <<2,2>>, <<1,1,1>>}
RECURSIVE Sum(_)
Sum(weights) == IF weights = <<>> THEN 0 ELSE Head(weights) + Sum(Tail(weights))
OverCount(batch) ==
    IF Mutation = 5 THEN Len(batch) >= 2 - Len(staged)
                    ELSE Len(batch) > 2 - Len(staged)
OverBytes(total) == IF Mutation = 6 THEN total >= 3 ELSE total > 3
Reverse(batch) == [index \in 1..Len(batch) |-> batch[Len(batch) + 1 - index]]

Fail(reason) ==
    /\ pc' = "failed" /\ staged' = <<>>
    /\ cause' = IF cause = "none" \/ Mutation = 4 THEN reason ELSE cause
    /\ faults' = Append(faults, reason)
    /\ frozen' = IF faults = <<>> THEN seen ELSE frozen
    /\ UNCHANGED <<history, cursor, bytes, queue, published, seen, replies, canceledAt>>

Stage ==
    /\ Replaying
    /\ \E weights \in Weights :
        LET size == Len(weights)
            batch == Batch(size)
            total == bytes + Sum(weights)
        IN  /\ Len(published) + size <= 3
            /\ offered' = offered \o weights
            /\ IF OverCount(batch) \/ OverBytes(total)
               THEN Fail("overflow")
               ELSE /\ staged' = staged \o (IF Mutation = 3 THEN Reverse(batch) ELSE batch)
                    /\ bytes' = total
                    /\ published' = published \o batch
                    /\ UNCHANGED <<history, pc, cursor, queue, cause, output>>

ObserveEnd ==
    /\ Replaying /\ Fail("observer")
    /\ UNCHANGED offered

Close ==
    /\ Replaying /\ Fail("close")
    /\ UNCHANGED offered

SecondFault ==
    /\ pc = "failed" /\ Len(faults) = 1
    /\ Fail(IF cause = "close" THEN "observer" ELSE "close")
    /\ UNCHANGED offered

ReadError ==
    /\ pc = "failed" /\ Len(replies) < 2
    /\ replies' = Append(replies, cause)
    /\ UNCHANGED <<history, stream, input, seen, faults, frozen, canceledAt>>

StartOrAdvance ==
    /\ pc = "idle" /\ pc' = "reading"
    /\ UNCHANGED <<history, cursor, staged, bytes, queue, cause, input, output>>

ReadFailure ==
    /\ pc = "reading"
    /\ \E reason \in {"read", "convert"} : Fail(reason)
    /\ UNCHANGED offered

CancelRead ==
    /\ pc \in {"reading", "received"} /\ Fail("canceled")
    /\ UNCHANGED offered

Receive ==
    /\ pc = "reading" /\ pc' = "received"
    /\ UNCHANGED <<history, cursor, staged, bytes, queue, cause, input, output>>

DeliverHistory ==
    /\ pc = "received" /\ cursor <= Len(history)
    /\ seen' = Append(seen, history[cursor])
    /\ cursor' = cursor + 1 /\ pc' = "idle"
    /\ UNCHANGED <<history, staged, bytes, queue, cause, input, faults, frozen, replies, canceledAt>>

Handoff ==
    /\ pc = "received" /\ cursor > Len(history)
    /\ IF Mutation = 1 /\ staged # <<>>
       THEN /\ seen' = Append(seen, Head(staged))
            /\ staged' = Tail(staged) /\ pc' = "idle" /\ UNCHANGED queue
       ELSE /\ queue' = staged /\ staged' = <<>> /\ pc' = "live"
            /\ seen' = IF Mutation = 2 /\ cursor = 1 THEN seen ELSE Append(seen, 0)
    /\ UNCHANGED <<history, cursor, bytes, cause, input, faults, frozen, replies, canceledAt>>

PublishLive ==
    /\ pc \in {"live", "waiting"}
    /\ \E size \in 1..(3 - Len(published)) :
        /\ queue' = queue \o Batch(size)
        /\ published' = published \o Batch(size)
    /\ UNCHANGED <<history, pc, cursor, staged, bytes, cause, offered, output>>

WaitLive ==
    /\ pc = "live" /\ queue = <<>> /\ canceledAt = -1
    /\ pc' = "waiting"
    /\ UNCHANGED <<history, cursor, staged, bytes, queue, cause, input, output>>

CancelWait ==
    /\ pc = "waiting" /\ pc' = "live"
    /\ canceledAt' = Len(seen)
    /\ UNCHANGED <<history, cursor, staged, bytes, queue, cause, input, seen, faults, frozen, replies>>

Seal ==
    /\ pc \in {"live", "waiting"} /\ pc' = "sealed"
    /\ UNCHANGED <<history, cursor, staged, bytes, queue, cause, input, output>>

Pop ==
    /\ pc \in {"live", "waiting", "sealed"} /\ queue # <<>>
    /\ pc' = IF pc = "waiting" THEN "live" ELSE pc
    /\ seen' = Append(seen, Head(queue)) /\ queue' = Tail(queue)
    /\ UNCHANGED <<history, cursor, staged, bytes, cause, input, faults, frozen, replies, canceledAt>>

Finish ==
    /\ pc = "sealed" /\ queue = <<>> /\ pc' = "done"
    /\ replies' = <<"EOF">>
    /\ UNCHANGED <<history, cursor, staged, bytes, queue, cause, input, seen, faults, frozen, canceledAt>>

End ==
    /\ pc = "done" \/ (pc = "failed" /\ Len(replies) = 2)
    /\ UNCHANGED vars

Next ==
    \/ ObserveEnd \/ Close \/ SecondFault \/ ReadError
    \/ Stage \/ StartOrAdvance \/ ReadFailure \/ CancelRead
    \/ Receive \/ DeliverHistory \/ Handoff
    \/ WaitLive \/ CancelWait \/ PublishLive \/ Seal \/ Pop \/ Finish \/ End

Expected == history \o <<0>> \o published
Prefix(actual, target) == Len(actual) <= Len(target) /\ actual = SubSeq(target, 1, Len(actual))
OrderedPrefix ==
    /\ Prefix(seen, Expected)
    /\ (canceledAt # -1 => canceledAt > Len(history) /\ faults = <<>>)
    /\ (replies = <<"EOF">> => seen = Expected)
FirstError ==
    faults # <<>> =>
        /\ seen = frozen /\ Prefix(frozen, history)
        /\ \A index \in 1..Len(replies) : replies[index] = faults[1]
Capacity ==
    (offered \in {<<>>, <<1>>, <<2>>, <<1,1>>, <<1,2>>, <<2,1>>})
        <=> (faults = <<>> \/ faults[1] # "overflow")

NeverEmpty == ~(history = <<>> /\ seen = <<0>> /\ replies = <<"EOF">>)
NeverHandoff == ~(seen = <<-1,-2,0,1,2,3>> /\ offered = <<1,2>> /\ replies = <<"EOF">>)
NeverResumed == ~(canceledAt > 0 /\ Len(seen) > canceledAt)
NeverTwoErrors ==
    ~(faults = <<"read","close">> /\ Len(replies) = 2 /\ Len(frozen) = 1 /\ offered = <<1>>)
NeverCountOverflow == ~(offered = <<1,1,1>> /\ replies = <<"overflow", "overflow">>)
NeverByteOverflow == ~(offered = <<2,2>> /\ replies = <<"overflow", "overflow">>)
=============================================================================
