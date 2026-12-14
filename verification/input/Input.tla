------------------------------- MODULE Input --------------------------------
EXTENDS Naturals, Sequences, FiniteSets
CONSTANT Mutation

Writers == 1..2
Kinds == <<"submit", "inject">>
Results == <<"success", "notSent", "unknown", "rejected">>
Local(kind) == [status |-> IF kind = "submit" THEN "not_applied" ELSE "failed_precondition",
                sent |-> FALSE, accepted |-> "?", ref |-> ""]

VARIABLES adapter, kind, phase, busy, blocked, version, snapshot, target,
          evidence, early, outcome, frames, receipt, reason, prior, control

vars == <<adapter, kind, phase, busy, blocked, version, snapshot, target,
          evidence, early, outcome, frames, receipt, reason, prior, control>>

RangeOfFrames == {frames[index] : index \in DOMAIN frames}

Init ==
    /\ adapter \in {"codex", "claude"}
    /\ \E first, second \in DOMAIN Kinds : kind = <<Kinds[first], Kinds[second]>>
    /\ phase = [writer \in Writers |-> "ready"]
    /\ busy = FALSE /\ blocked = FALSE
    /\ version = 0 /\ snapshot = 0
    /\ target \in {"", "A"}
    /\ evidence = "none" /\ early = FALSE
    /\ outcome = [writer \in Writers |-> "none"]
    /\ frames = <<>>
    /\ receipt = [writer \in Writers |-> "none"]
    /\ reason = "open"
    /\ prior = "" /\ control = "unobserved"

ExpectedAtCall ==
    CASE phase[1] \in {"held", "rpc"} -> "overlap"
      [] kind[1] = "submit" /\ receipt[1].status = "outcome_unknown"
         /\ evidence \notin {"started", "idle"} -> "unknown"
      [] OTHER -> "open"

Admit(writer) ==
    LET allowed == ~busy /\ (~blocked \/ (Mutation = 2 /\ adapter = "codex" /\ target # ""))
        inject == kind[writer] = "inject"
    IN  /\ phase[writer] = "ready"
        /\ writer = 1 \/ phase[1] # "ready"
        /\ phase' = [phase EXCEPT ![writer] = IF allowed THEN "held" ELSE "local"]
        /\ busy' = IF allowed THEN ~(Mutation = 1 /\ adapter = "codex" /\ inject) ELSE busy
        /\ snapshot' = IF allowed /\ ~inject THEN version ELSE snapshot
        /\ receipt' = IF allowed THEN receipt
                      ELSE [receipt EXCEPT ![writer] = Local(kind[writer])]
        /\ reason' = IF writer = 2 THEN ExpectedAtCall ELSE reason
        /\ prior' = IF allowed /\ inject THEN target ELSE prior
        /\ UNCHANGED <<adapter, kind, blocked, version, target, evidence, early, outcome, frames, control>>

Dispatch(writer) ==
    /\ phase[writer] = "held"
    /\ \E index \in DOMAIN Results :
         /\ adapter = "codex" \/ Results[index] # "rejected"
         /\ outcome' = [outcome EXCEPT ![writer] = Results[index]]
         /\ frames' = IF Results[index] = "notSent" THEN frames ELSE Append(frames, writer)
    /\ phase' = [phase EXCEPT ![writer] = "rpc"]
    /\ UNCHANGED <<adapter, kind, busy, blocked, version, snapshot, target,
                   evidence, early, receipt, reason, prior, control>>

Notify ==
    /\ kind[1] = "submit" /\ phase[2] = "ready"
    /\ phase[1] \in {"rpc", "done"} /\ outcome[1] = "unknown"
    /\ evidence' \in IF adapter = "codex" THEN {"started"} ELSE {"running", "idle"}
    /\ evidence \in {"none", "staleIdle"} \/ (evidence = "running" /\ evidence' = "idle")
    /\ ~(adapter = "claude" /\ evidence = "staleIdle" /\ evidence' = "idle" /\ phase[1] = "rpc")
    /\ early' = (phase[1] = "rpc")
    /\ version' = version + 1
    /\ blocked' = IF evidence' = "running" THEN blocked ELSE FALSE
    /\ target' = CASE evidence' = "started" -> "A"
                   [] evidence' = "idle" -> ""
                   [] OTHER -> target
    /\ UNCHANGED <<adapter, kind, phase, busy, snapshot, outcome, frames,
                   receipt, reason, prior, control>>

StaleIdle ==
    LET ignored == IF adapter = "claude" THEN Mutation # 6 ELSE Mutation # 7
    IN  /\ kind[1] = "submit" /\ outcome[1] = "unknown"
        /\ phase[2] = "ready" /\ evidence = "none" /\ target = ""
        /\ phase[1] = IF adapter = "claude" THEN "rpc" ELSE "done"
        /\ evidence' = "staleIdle"
        /\ early' = (phase[1] = "rpc")
        /\ version' = IF ignored THEN version ELSE version + 1
        /\ blocked' = IF ignored THEN blocked ELSE FALSE
        /\ UNCHANGED <<adapter, kind, phase, busy, snapshot, target, outcome,
                       frames, receipt, reason, prior, control>>

LatchUnknown ==
    IF adapter = "codex" THEN Mutation = 3 \/ version = snapshot
    ELSE version = snapshot \/ (evidence = "running" /\ Mutation # 5)

Delivered(writer) ==
    CASE outcome[writer] = "notSent" ->
            [status |-> IF kind[writer] = "submit" THEN "not_applied" ELSE "error",
             sent |-> FALSE, accepted |-> "?", ref |-> ""]
      [] outcome[writer] = "rejected" ->
            [status |-> IF kind[writer] = "submit" THEN "not_applied" ELSE "native_rejected",
             sent |-> TRUE, accepted |-> FALSE, ref |-> ""]
      [] outcome[writer] = "unknown" ->
            [status |-> "outcome_unknown", sent |-> TRUE, accepted |-> "?", ref |-> ""]
      [] OTHER ->
            [status |-> "ok", sent |-> TRUE, accepted |-> IF adapter = "codex" THEN TRUE ELSE "?",
             ref |-> IF kind[writer] = "submit" THEN <<"first", "second">>[writer] ELSE ""]

Settle(writer) ==
    LET submit == kind[writer] = "submit"
        work == IF writer = 1 THEN "A" ELSE "B"
    IN  /\ phase[writer] = "rpc"
        /\ phase' = [phase EXCEPT ![writer] = "done"]
        /\ busy' = FALSE
        /\ blocked' = IF submit /\ outcome[writer] = "unknown" THEN LatchUnknown ELSE blocked
        /\ target' = CASE ~submit /\ adapter = "codex" /\ Mutation = 4 -> ""
                       [] submit /\ outcome[writer] = "success" ->
                            IF adapter = "claude" /\ target # "" THEN target ELSE work
                       [] OTHER -> target
        /\ receipt' = [receipt EXCEPT ![writer] = Delivered(writer)]
        /\ UNCHANGED <<adapter, kind, version, snapshot, evidence, early, outcome, frames, reason, prior, control>>

ProbeInterrupt ==
    /\ phase[2] = "done" /\ kind[2] = "inject"
    /\ control = "unobserved"
    /\ control' = target
    /\ UNCHANGED <<adapter, kind, phase, busy, blocked, version, snapshot, target,
                   evidence, early, outcome, frames, receipt, reason, prior>>

Finished ==
    /\ \A writer \in Writers : phase[writer] \in {"done", "local"}
    /\ phase[2] = "local" \/ kind[2] = "submit" \/ control # "unobserved"
    /\ UNCHANGED vars

Next ==
    \/ \E writer \in Writers : Admit(writer) \/ Dispatch(writer) \/ Settle(writer)
    \/ Notify \/ StaleIdle \/ ProbeInterrupt \/ Finished

Refused ==
    /\ phase[2] = "local"
    /\ 2 \notin RangeOfFrames
    /\ receipt[2].sent = FALSE /\ receipt[2].accepted = "?"
    /\ receipt[2].ref = ""
    /\ IF kind[2] = "submit" THEN receipt[2].status = "not_applied"
       ELSE receipt[2].status = "failed_precondition"

Exclusive ==
    /\ Len(frames) = Cardinality(RangeOfFrames)
    /\ reason = "overlap" =>
         /\ Len(frames) <= 1
         /\ phase[2] \in {"local", "done"} => Refused
UnknownBlocked == reason = "unknown" /\ phase[2] # "held" => Refused
Available ==
    /\ phase[1] # "local"
    /\ reason = "open" => phase[2] # "local"
    /\ \A writer \in Writers : phase[writer] = "done" =>
         /\ receipt[writer].sent = (writer \in RangeOfFrames)
         /\ outcome[writer] = "success" =>
              /\ receipt[writer].status = "ok" /\ receipt[writer].sent
              /\ (receipt[writer].ref # "") = (kind[writer] = "submit")
         /\ outcome[writer] = "unknown" =>
              /\ receipt[writer].status = "outcome_unknown"
              /\ receipt[writer].sent /\ receipt[writer].accepted = "?"
         /\ outcome[writer] = "notSent" =>
              /\ ~receipt[writer].sent /\ receipt[writer].accepted = "?"
              /\ receipt[writer].ref = ""
         /\ outcome[writer] = "rejected" =>
              /\ receipt[writer].accepted = FALSE /\ receipt[writer].sent
              /\ receipt[writer].ref = ""
         /\ kind[writer] = "submit" /\ outcome[writer] \in {"notSent", "rejected"} =>
              receipt[writer].status = "not_applied"
InjectPreservesTarget == control # "unobserved" => control = prior

Overlap(first, second) ==
    /\ kind[1] = first /\ kind[2] = second /\ reason = "overlap" /\ Refused
    /\ phase[1] = "rpc" /\ frames = <<1>>
NeverSS == ~Overlap("submit", "submit")
NeverSI == ~Overlap("submit", "inject")
NeverIS == ~Overlap("inject", "submit")
NeverII == ~Overlap("inject", "inject")
Retried == phase[2] = "done" /\ outcome[2] = "success" /\ kind[2] = "submit"
NeverStartedFirst == ~(Retried /\ evidence = "started" /\ early /\ target = "B")
NeverStartedLater == ~(Retried /\ evidence = "started" /\ ~early /\ target = "B")
NeverIdleRecovery == ~(Retried /\ evidence = "idle" /\ target = "B")
NeverRunningBlock == ~(evidence = "running" /\ reason = "unknown" /\ Refused)
NeverUnknownInject == ~(Retried /\ kind[1] = "inject" /\ outcome[1] = "unknown")
NeverRejected == ~(Retried /\ outcome[1] = "rejected" /\ frames = <<1, 2>>)
NeverNotSent == ~(Retried /\ outcome[1] = "notSent" /\ frames = <<2>>)
NeverPreserved == ~(outcome[1] = "success" /\ kind[1] = "submit"
                    /\ outcome[2] = "success" /\ control = "A")
NeverClaudeStaleIdle == ~(adapter = "claude" /\ evidence = "staleIdle" /\ early
                        /\ reason = "unknown" /\ Refused)
NeverCodexStaleIdle == ~(adapter = "codex" /\ evidence = "staleIdle" /\ ~early
                       /\ reason = "unknown" /\ Refused)
=============================================================================
