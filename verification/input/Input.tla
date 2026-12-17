------------------------------- MODULE Input --------------------------------
EXTENDS Naturals, Sequences, FiniteSets
CONSTANT Mutation

Writers == 1..2
Kinds == <<"submit", "inject">>
Results == <<"success", "notSent", "unknown", "rejected">>
Local(kind) == [status |-> IF kind = "submit" THEN "not_applied" ELSE "failed_precondition",
                sent |-> FALSE, accepted |-> "?", ref |-> ""]

VARIABLES adapter, kind, phase, busy, target, claims,
          evidence, early, outcome, frames, receipt, reason, prior, control

vars == <<adapter, kind, phase, busy, target, claims,
          evidence, early, outcome, frames, receipt, reason, prior, control>>

RangeOfFrames == {frames[index] : index \in DOMAIN frames}

Init ==
    /\ adapter \in {"codex", "claude"}
    /\ \E first, second \in DOMAIN Kinds : kind = <<Kinds[first], Kinds[second]>>
    /\ phase = [writer \in Writers |-> "ready"]
    /\ busy = FALSE /\ claims = 0
    /\ target \in {"", "A"}
    /\ evidence = "none" /\ early = FALSE
    /\ outcome = [writer \in Writers |-> "none"]
    /\ frames = <<>>
    /\ receipt = [writer \in Writers |-> "none"]
    /\ reason = "open"
    /\ prior = "" /\ control = "unobserved"

ExpectedAtCall ==
    CASE phase[1] \in {"held", "rpc", "writing"} -> "overlap"
      [] kind[1] = "submit" /\ receipt[1].status = "outcome_unknown"
         -> "unknown"
      [] OTHER -> "open"

Admit(writer) ==
    LET inject == kind[writer] = "inject"
        uncertain == writer = 2 /\ kind[1] = "submit" /\ outcome[1] = "unknown"
        refuse == uncertain /\ CASE adapter = "codex" -> evidence = "none" /\
                                      ((Mutation = 2 /\ ~inject) \/ (Mutation = 3 /\ inject))
                                  [] OTHER -> Mutation = 5 /\ evidence # "idle"
        allowed == ~busy /\ ~refuse
    IN  /\ phase[writer] = "ready"
        /\ writer = 1 \/ phase[1] # "ready"
        /\ phase' = [phase EXCEPT ![writer] = IF allowed THEN "held" ELSE "local"]
        /\ busy' = IF allowed THEN ~(Mutation = 1 /\ adapter = "codex" /\ inject) ELSE busy
        /\ receipt' = IF allowed THEN receipt
                      ELSE [receipt EXCEPT ![writer] = Local(kind[writer])]
        /\ reason' = IF writer = 2 THEN ExpectedAtCall ELSE reason
        /\ prior' = IF allowed /\ inject THEN target ELSE prior
        /\ UNCHANGED <<adapter, kind, target, claims, evidence, early, outcome, frames, control>>

Dispatch(writer) ==
    /\ phase[writer] = "held"
    /\ \E index \in DOMAIN Results :
         /\ adapter = "codex" \/ Results[index] # "rejected"
         /\ outcome' = [outcome EXCEPT ![writer] = Results[index]]
         /\ frames' = IF Results[index] = "notSent" THEN frames ELSE Append(frames, writer)
    /\ claims' = IF adapter = "codex" /\ kind[writer] = "submit" /\ outcome'[writer] = "unknown"
                 THEN claims + 1 ELSE claims
    /\ phase' = [phase EXCEPT ![writer] = "rpc"]
    /\ UNCHANGED <<adapter, kind, busy, target,
                   evidence, early, receipt, reason, prior, control>>

Notify ==
    /\ kind[1] = "submit" /\ phase[2] = "ready"
    /\ phase[1] \in {"rpc", "done"} /\ outcome[1] = "unknown"
    /\ evidence' \in IF adapter = "codex" THEN {"started"} ELSE {"running", "idle"}
    /\ evidence \in {"none", "staleIdle"} \/ (evidence = "running" /\ evidence' = "idle")
    /\ ~(adapter = "claude" /\ evidence = "staleIdle" /\ evidence' = "idle" /\ phase[1] = "rpc")
    /\ early' = (phase[1] = "rpc")
    /\ claims' = 0
    /\ target' = CASE evidence' = "started" -> "A"
                   [] evidence' = "idle" -> ""
                   [] OTHER -> target
    /\ UNCHANGED <<adapter, kind, phase, busy, outcome, frames,
                   receipt, reason, prior, control>>

IdleObservation ==
    /\ kind[1] = "submit" /\ outcome[1] = "unknown"
    /\ phase[2] = "ready" /\ evidence = "none" /\ target = ""
    /\ phase[1] = IF adapter = "claude" THEN "rpc" ELSE "done"
    /\ evidence' = IF adapter = "codex" THEN "idle"
                   ELSE IF Mutation = 6 THEN "prematureIdle" ELSE "staleIdle"
    /\ early' = (phase[1] = "rpc")
    /\ UNCHANGED <<adapter, kind, phase, busy, target, claims, outcome,
                   frames, receipt, reason, prior, control>>

LateStart ==
    /\ adapter = "codex" /\ kind[1] = "submit" /\ outcome[1] = "unknown"
    /\ phase[2] = "done" /\ kind[2] = "submit" /\ outcome[2] = "success"
    /\ evidence = "none"
    /\ evidence' = "late"
    /\ target' = IF Mutation = 7 THEN "A" ELSE target
    /\ UNCHANGED <<adapter, kind, phase, busy, claims, outcome, early,
                   frames, receipt, reason, prior, control>>

Delivered(writer) ==
    CASE outcome[writer] = "notSent" ->
            [status |-> IF kind[writer] = "submit" THEN "not_applied" ELSE "error",
             sent |-> FALSE, accepted |-> "?", ref |-> ""]
      [] outcome[writer] = "rejected" ->
            [status |-> IF kind[writer] = "submit" THEN "not_applied" ELSE "native_rejected",
             sent |-> TRUE, accepted |-> FALSE, ref |-> ""]
      [] outcome[writer] = "unknown" ->
            [status |-> "outcome_unknown", sent |-> TRUE, accepted |-> "?",
             ref |-> IF adapter = "claude" /\ kind[writer] = "submit"
                     THEN <<"first", "second">>[writer] ELSE ""]
      [] OTHER ->
            [status |-> "ok", sent |-> TRUE, accepted |-> IF adapter = "codex" THEN TRUE ELSE "?",
             ref |-> IF kind[writer] = "submit" THEN <<"first", "second">>[writer] ELSE ""]

Settle(writer) ==
    LET submit == kind[writer] = "submit"
        work == IF writer = 1 THEN "A" ELSE "B"
    IN  /\ phase[writer] = "rpc"
        /\ phase' = [phase EXCEPT ![writer] = "done"]
        /\ claims' = IF submit /\ outcome[writer] = "success" THEN 0 ELSE claims
        /\ busy' = FALSE
        /\ target' = CASE ~submit /\ adapter = "codex" /\ Mutation = 4 -> ""
                       [] submit /\ outcome[writer] = "success" ->
                            IF adapter = "claude" /\ target # "" THEN target ELSE work
                       [] OTHER -> target
        /\ receipt' = [receipt EXCEPT ![writer] = Delivered(writer)]
        /\ UNCHANGED <<adapter, kind, evidence, early, outcome, frames, reason, prior, control>>

EarlyReply ==
    /\ adapter = "codex" /\ kind[1] = "submit" /\ outcome[1] = "unknown"
    /\ phase = <<"rpc", "ready">> /\ evidence = "none"
    /\ receipt' = [receipt EXCEPT ![1] = Delivered(1)]
    /\ phase' = <<"writing", "ready">>
    /\ busy' = (Mutation # 9)
    /\ UNCHANGED <<adapter, kind, target, claims, evidence, early, outcome, frames, reason, prior, control>>

FinishWrite ==
    /\ phase[1] = "writing"
    /\ phase' = [phase EXCEPT ![1] = "done"]
    /\ busy' = FALSE
    /\ UNCHANGED <<adapter, kind, target, claims, evidence, early, outcome, frames, receipt, reason, prior, control>>

CompleteA ==
    /\ adapter = "codex" /\ kind = <<"submit", "submit">>
    /\ outcome = <<"unknown", "unknown">> /\ phase[2] \in {"rpc", "done"}
    /\ evidence = "none" /\ target = ""
    /\ evidence' = "completedA" /\ early' = (phase[2] = "rpc")
    /\ claims' = IF Mutation = 8 THEN 0 ELSE claims - 1
    /\ UNCHANGED <<adapter, kind, phase, busy, target, outcome, frames, receipt, reason, prior, control>>

ApprovalB ==
    /\ evidence = "completedA" /\ phase[2] = "done"
    /\ evidence' = "approvalB"
    /\ target' = IF claims > 0 THEN "B" ELSE ""
    /\ claims' = 0
    /\ UNCHANGED <<adapter, kind, phase, busy, early, outcome, frames, receipt, reason, prior, control>>

ProbeInterrupt ==
    /\ phase[2] = "done" /\ kind[2] = "inject"
    /\ control = "unobserved"
    /\ control' = target
    /\ UNCHANGED <<adapter, kind, phase, busy, target, claims,
                   evidence, early, outcome, frames, receipt, reason, prior>>

Finished ==
    /\ \A writer \in Writers : phase[writer] \in {"done", "local"}
    /\ phase[2] = "local" \/ kind[2] = "submit" \/ control # "unobserved"
    /\ UNCHANGED vars

Next ==
    \/ \E writer \in Writers : Admit(writer) \/ Dispatch(writer) \/ Settle(writer)
    \/ EarlyReply \/ FinishWrite \/ CompleteA \/ ApprovalB
    \/ Notify \/ IdleObservation \/ LateStart \/ ProbeInterrupt \/ Finished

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
Independent == reason = "unknown" => phase[2] # "local"
Ordered ==
    /\ evidence = "approvalB" => target = "B"
    /\ evidence # "prematureIdle"
    /\ evidence = "late" => target = "B"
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
              /\ receipt[writer].ref = IF adapter = "claude" /\ kind[writer] = "submit"
                                      THEN <<"first", "second">>[writer] ELSE ""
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
NeverDuringB == ~(evidence = "approvalB" /\ early /\ target = "B")
NeverAfterB == ~(evidence = "approvalB" /\ ~early /\ target = "B")
NeverWritingSubmit == ~(phase[1] = "writing" /\ kind[2] = "submit" /\ Refused)
NeverWritingInject == ~(phase[1] = "writing" /\ kind[2] = "inject" /\ Refused)
NeverSS == ~Overlap("submit", "submit")
NeverSI == ~Overlap("submit", "inject")
NeverIS == ~Overlap("inject", "submit")
NeverII == ~Overlap("inject", "inject")
Submitted == phase[2] = "done" /\ outcome[2] = "success" /\ kind[2] = "submit"
NeverStartedFirst == ~(Submitted /\ evidence = "started" /\ early /\ target = "B")
NeverStartedLater == ~(Submitted /\ evidence = "started" /\ ~early /\ target = "B")
NeverIdleRecovery == ~(Submitted /\ evidence = "idle" /\ target = "B")
NeverRunningSubmit == ~(evidence = "running" /\ reason = "unknown" /\ Submitted)
NeverUnknownInject == ~(Submitted /\ kind[1] = "inject" /\ outcome[1] = "unknown")
NeverRejected == ~(Submitted /\ outcome[1] = "rejected" /\ frames = <<1, 2>>)
NeverNotSent == ~(Submitted /\ outcome[1] = "notSent" /\ frames = <<2>>)
NeverPreserved == ~(outcome[1] = "success" /\ kind[1] = "submit"
                    /\ outcome[2] = "success" /\ control = "A")
NeverClaudeStaleIdle == ~(adapter = "claude" /\ evidence = "staleIdle" /\ early /\ Submitted)
NeverCodexIdle == ~(adapter = "codex" /\ evidence = "idle" /\ ~early /\ Submitted)
IndependentSuccess(op) ==
    /\ reason = "unknown" /\ evidence = "none" /\ kind[2] = op
    /\ phase[2] = "done" /\ outcome[2] = "success" /\ frames = <<1, 2>>
NeverIndependentSubmit == ~IndependentSuccess("submit")
NeverIndependentInject == ~IndependentSuccess("inject")
NeverLate == ~(evidence = "late" /\ target = "B")
=============================================================================
