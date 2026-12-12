------------------------- MODULE DaemonLifecycle -------------------------
(***************************************************************************)
(* The sdf daemon slot: ~/.sdf/sdf.pid and the commands that read, claim, *)
(* replace and remove it (sdf start, sdf stop, sdf restart) and the        *)
(* detached daemon child (sdf __daemon).                                   *)
(*                                                                         *)
(* Code at sync commit 0cb53ff (see ../SKILL.md for the coverage record).   *)
(*   daemon.go       = internal/cli/daemon.go                               *)
(*   daemon_unix.go  = internal/cli/daemon_unix.go                          *)
(*                                                                         *)
(* One action = one step that is indivisible in the code:                  *)
(*   - one os.ReadFile of sdf.pid (the file only ever appears whole,       *)
(*     because stagePIDFile writes a temp file first and link/rename       *)
(*     publish it: daemon.go:331-370, daemon_unix.go:141-145),             *)
(*   - one os.Link, os.Rename or os.Remove of sdf.pid,                      *)
(*   - one look at the process table (processAlive and friends),           *)
(*   - a process starting or exiting.                                      *)
(* readDaemonState's classification (daemon.go:306-320) asks the process   *)
(* table up to five times. It is one action here. A process that dies     *)
(* between those looks makes the code answer "foreign", and every caller  *)
(* refuses and exits on "foreign" without writing, so merging the looks   *)
(* removes only refusals, never a write.                                   *)
(*                                                                         *)
(* Timing assumption, only when QuickRead = TRUE: a command reads sdf.pid *)
(* and looks at the process table for that pid as one step (SRead with    *)
(* SClassify, TRead with TClassify, RRead with RClassify, CRead with      *)
(* CCheck). In the code these are separate calls, microseconds apart. A   *)
(* command that stalls between them for as long as another start command  *)
(* lives (at least the 1.5 s wait in startDaemon) is played only with      *)
(* QuickRead = FALSE.                                                      *)
(*                                                                         *)
(* PIDs are strings. A CLI command's pid is its own name (os.Getpid() in    *)
(* claimPIDFile, daemon_unix.go:141). Pid reuse and foreign processes are  *)
(* outside the model.                                                      *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets, Sequences

CONSTANTS
    Starts,        \* names of concurrent "sdf start" commands
    Stops,         \* names of "sdf stop" commands
    Restarts,      \* names of "sdf restart" commands
    InitFiles,     \* subset of {"none", "stale", "live"}: sdf.pid before the commands
    DaemonMayDie,  \* TRUE: a daemon may exit on its own (port taken, crash)
    Serial,        \* TRUE: one command at a time (one user typing)
    QuickRead,     \* TRUE: no stall between reading sdf.pid and the process-table
                   \* look that follows it (see "Timing assumption" below)
    MaxTries,      \* claimPIDFile loop bound: "attempt < 8", daemon_unix.go:140
    Mutant         \* "none" on main. Other values are broken variants (see SKILL.md)

Cmds    == Starts \cup Stops \cup Restarts
NoFile  == "none"                 \* sdf.pid does not exist
OldPid  == "old"                  \* pid left in sdf.pid by a daemon that is gone
D0      == "d0"                   \* a daemon already running before the commands
Daemon(c) == "d_" \o c            \* the "sdf __daemon" child that command c spawns
Daemons == {D0} \cup {Daemon(c) : c \in Starts \cup Restarts}
Pids    == Cmds \cup Daemons \cup {OldPid}

VARIABLES
    pidfile,  \* contents of ~/.sdf/sdf.pid, or NoFile
    alive,    \* live processes (CLI commands and daemons)
    pc,       \* where each command is
    seen,     \* the pid a command last read from sdf.pid
    tries,    \* claimPIDFile attempt counter
    child,    \* "none" | "spawned" (before daemon_unix.go:297) | "serving"
    termed    \* daemons that got SIGTERM (daemon_unix.go:182)

vars == <<pidfile, alive, pc, seen, tries, child, termed>>

Labels == {"begin", "done", "exit",
           "s_read", "s_classify", "s_rmstale",
           "c_link", "c_read", "c_check", "c_rm",
           "spawn", "p_write", "wait", "fail_rm",
           "t_read", "t_classify", "t_signal", "t_wait", "t_rm", "t_rmstale",
           "r_read", "r_classify", "r_signal", "r_wait", "r_rm", "r_rmstale"}

TypeOK ==
    /\ pidfile \in Pids \cup {NoFile}
    /\ alive \subseteq Pids
    /\ pc \in [Cmds -> Labels]
    /\ seen \in [Cmds -> Pids \cup {NoFile}]
    /\ tries \in [Cmds -> 0..MaxTries]
    /\ child \in [Cmds -> {"none", "spawned", "serving"}]
    /\ termed \subseteq Daemons

Init ==
    /\ \E f \in InitFiles :
         \/ f = "none"  /\ pidfile = NoFile  /\ alive = Cmds
         \/ f = "stale" /\ pidfile = OldPid  /\ alive = Cmds
         \/ f = "live"  /\ pidfile = D0      /\ alive = Cmds \cup {D0}
    /\ pc = [c \in Cmds |-> "begin"]
    /\ seen = [c \in Cmds |-> NoFile]
    /\ tries = [c \in Cmds |-> 0]
    /\ child = [c \in Cmds |-> "none"]
    /\ termed = {}

Goto(c, l) == pc' = [pc EXCEPT ![c] = l]
Idle(o) == pc[o] \in {"begin", "done"}

(* readDaemonState, daemon.go:294-321, on a pid already read from the file. *)
(* processAlive (daemon_unix.go:27-37) -> stale; processIsOurDaemon         *)
(* (argv has __daemon, daemon_unix.go:86-110) -> running; processLooksLikeSDF *)
(* (daemon_unix.go:113-122) -> occupied.                                    *)
Classify(p) ==
    IF p = NoFile THEN "empty"
    ELSE IF p \notin alive \/ Mutant = "alive-always-false" THEN "stale"
    ELSE IF p \in Daemons THEN "running"
    ELSE "occupied"

(* A command starts. cmdStart/startAs daemon.go:18-48, cmdStop daemon.go:90-110, *)
(* cmdRestart daemon.go:192-218. Argument parsing, EnsureLayout and               *)
(* writeServeConfigBackedUp do not touch sdf.pid.                                 *)
Begin(c) ==
    /\ pc[c] = "begin"
    /\ Serial => \A o \in Cmds \ {c} : Idle(o)
    /\ Goto(c, IF c \in Starts THEN "s_read"
               ELSE IF c \in Stops THEN "t_read" ELSE "r_read")
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

ReadInto(c, l) ==
    /\ seen' = [seen EXCEPT ![c] = pidfile]
    /\ Goto(c, l)
    /\ UNCHANGED <<pidfile, alive, tries, child, termed>>

RemoveFile(c, l) ==   \* removePIDFile, daemon.go:323-329: os.Remove of whatever is there
    /\ pidfile' = NoFile
    /\ Goto(c, l)
    /\ UNCHANGED <<alive, seen, tries, child, termed>>

------------------------------------------------------------------------------
(* startDaemonFrom, daemon.go:50-88 (also the tail of restart, daemon.go:256) *)

SAfter(p) == LET k == Classify(p) IN                           \* daemon.go:56-66
    IF k \in {"running", "occupied"} THEN "exit"                   \* :56-63 refuse
    ELSE IF k = "stale" THEN "s_rmstale"                           \* :64
    ELSE "c_link"

SRead(c) ==                                                    \* daemon.go:51 -> 299
    /\ pc[c] = "s_read"
    /\ ReadInto(c, IF QuickRead THEN SAfter(pidfile) ELSE "s_classify")

SClassify(c) ==
    /\ pc[c] = "s_classify"
    /\ Goto(c, SAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

SRmStale(c) == pc[c] = "s_rmstale" /\ RemoveFile(c, "c_link")  \* daemon.go:65

(* claimPIDFile, daemon_unix.go:135-169 *)
CLink(c) ==                                                    \* :141-152 os.Link
    /\ pc[c] = "c_link"
    /\ IF Mutant = "no-claim"                                  \* daemon.go:70 removed
         THEN UNCHANGED pidfile /\ Goto(c, "spawn")
         ELSE IF pidfile = NoFile
         THEN pidfile' = c /\ Goto(c, "spawn")
         ELSE UNCHANGED pidfile /\ Goto(c, "c_read")
    /\ UNCHANGED <<alive, seen, tries, child, termed>>

NextTry(c) ==   \* "continue" / end of loop body: attempt++, "attempt < 8"
    /\ tries' = [tries EXCEPT ![c] = @ + 1]
    /\ Goto(c, IF tries[c] + 1 < MaxTries THEN "c_link" ELSE "exit")

CAfter(p) ==                                                   \* :160-163 processHoldsDaemonSlot
    IF p \in alive /\ Mutant /= "claim-ignores-holder" THEN "exit" ELSE "c_rm"

CRead(c) ==                                                    \* :153-159 os.ReadFile
    /\ pc[c] = "c_read"
    /\ IF pidfile = NoFile
         THEN NextTry(c) /\ UNCHANGED seen                     \* :155-156 continue
         ELSE /\ seen' = [seen EXCEPT ![c] = pidfile]
              /\ Goto(c, IF QuickRead THEN CAfter(pidfile) ELSE "c_check")
              /\ UNCHANGED tries
    /\ UNCHANGED <<pidfile, alive, child, termed>>

CCheck(c) ==
    /\ pc[c] = "c_check"
    /\ Goto(c, CAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

CRm(c) ==                                                      \* :164-166 os.Remove
    /\ pc[c] = "c_rm"
    /\ pidfile' = NoFile
    /\ NextTry(c)
    /\ UNCHANGED <<alive, seen, child, termed>>

(* startDaemon, daemon_unix.go:203-237 *)
Spawn(c) ==                                                    \* :220-224 cmd.Start
    /\ pc[c] = "spawn"
    /\ alive' = alive \cup {Daemon(c)}
    /\ child' = [child EXCEPT ![c] = "spawned"]
    /\ Goto(c, "p_write")
    /\ UNCHANGED <<pidfile, seen, tries, termed>>

PWrite(c) ==                                                   \* :225 writePIDFile (rename, daemon.go:340)
    /\ pc[c] = "p_write"
    /\ pidfile' = IF Mutant = "no-parent-write" THEN pidfile ELSE Daemon(c)
    /\ Goto(c, "wait")
    /\ UNCHANGED <<alive, seen, tries, child, termed>>

Wait(c) ==                                                     \* :229-235 processAlive loop
    /\ pc[c] = "wait"
    /\ Goto(c, IF Daemon(c) \notin alive THEN "fail_rm" ELSE "exit")
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

FailRm(c) == pc[c] = "fail_rm" /\ RemoveFile(c, "exit")        \* daemon.go:80

------------------------------------------------------------------------------
(* cmdStop, daemon.go:111-135 *)

TAfter(p) == LET k == Classify(p) IN                           \* daemon.go:116-128
    IF k = "stale" THEN "t_rmstale"                                \* :120-123
    ELSE IF k = "running" THEN "t_signal"
    ELSE "exit"                                                    \* :125-127 not running

TRead(c) ==                                                    \* daemon.go:111 -> 299
    /\ pc[c] = "t_read"
    /\ ReadInto(c, IF QuickRead THEN TAfter(pidfile) ELSE "t_classify")

TClassify(c) ==
    /\ pc[c] = "t_classify"
    /\ Goto(c, TAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

TRmStale(c) == pc[c] = "t_rmstale" /\ RemoveFile(c, "exit")    \* daemon.go:121

(* stopDaemon, daemon_unix.go:171-201: identity check, SIGTERM, then wait   *)
(* until the pid is gone (SIGKILL after 8 s, so the wait always ends).      *)
Signal(c, waitLabel, failLabel) ==
    /\ IF seen[c] \in alive /\ seen[c] \in Daemons                 \* :172-177
         THEN /\ termed' = termed \cup {seen[c]}                   \* :182
              /\ Goto(c, waitLabel)
         ELSE /\ UNCHANGED termed
              /\ Goto(c, failLabel)
    /\ UNCHANGED <<pidfile, alive, seen, tries, child>>

WaitGone(c, next) ==                                           \* :185-199
    /\ seen[c] \notin alive \/ Mutant = "stop-no-wait"
    /\ Goto(c, next)
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

TSignal(c) == pc[c] = "t_signal" /\ Signal(c, "t_wait", "exit")   \* daemon.go:129-132
TWait(c)   == pc[c] = "t_wait"   /\ WaitGone(c, "t_rm")
TRm(c)     == pc[c] = "t_rm"     /\ RemoveFile(c, "exit")         \* daemon.go:133

------------------------------------------------------------------------------
(* cmdRestart, daemon.go:221-256 *)

RAfter(p) == LET k == Classify(p) IN                           \* daemon.go:226-255
    IF k = "running" THEN "r_signal"                               \* :244
    ELSE IF k = "stale" THEN "r_rmstale"                           \* :253
    ELSE "s_read"                                                  \* :256

RRead(c) ==                                                    \* daemon.go:221 -> 299
    /\ pc[c] = "r_read"
    /\ ReadInto(c, IF QuickRead THEN RAfter(pidfile) ELSE "r_classify")

RClassify(c) ==
    /\ pc[c] = "r_classify"
    /\ Goto(c, RAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

RSignal(c) == pc[c] = "r_signal" /\ Signal(c, "r_wait", "exit")   \* daemon.go:245-248
RWait(c)   == pc[c] = "r_wait"   /\ WaitGone(c, "r_rm")
RRm(c)     == pc[c] = "r_rm"     /\ RemoveFile(c, "s_read")       \* daemon.go:249, then :256
RRmStale(c) == pc[c] = "r_rmstale" /\ RemoveFile(c, "s_read")     \* daemon.go:254, then :256

------------------------------------------------------------------------------
(* The CLI process returns from main and exits. *)
Exit(c) ==
    /\ pc[c] = "exit"
    /\ alive' = alive \ {c}
    /\ Goto(c, "done")
    /\ UNCHANGED <<pidfile, seen, tries, child, termed>>

(* cmdDaemon writes its own pid, daemon_unix.go:297. *)
ChildWrite(c) ==
    /\ child[c] = "spawned"
    /\ Daemon(c) \in alive
    /\ pidfile' = Daemon(c)
    /\ child' = [child EXCEPT ![c] = "serving"]
    /\ UNCHANGED <<alive, pc, seen, tries, termed>>

(* A daemon exits after SIGTERM, or on its own when DaemonMayDie. runServe *)
(* never removes sdf.pid on the way out.                                   *)
DaemonExit(d) ==
    /\ d \in alive
    /\ d \in termed \/ DaemonMayDie
    /\ alive' = alive \ {d}
    /\ UNCHANGED <<pidfile, pc, seen, tries, child, termed>>

Step(c) ==
    \/ Begin(c) \/ Exit(c)
    \/ SRead(c) \/ SClassify(c) \/ SRmStale(c)
    \/ CLink(c) \/ CRead(c) \/ CCheck(c) \/ CRm(c)
    \/ Spawn(c) \/ PWrite(c) \/ Wait(c) \/ FailRm(c)
    \/ TRead(c) \/ TClassify(c) \/ TRmStale(c) \/ TSignal(c) \/ TWait(c) \/ TRm(c)
    \/ RRead(c) \/ RClassify(c) \/ RSignal(c) \/ RWait(c) \/ RRm(c) \/ RRmStale(c)

Next ==
    \/ \E c \in Cmds : Step(c) \/ ChildWrite(c)
    \/ \E d \in Daemons : DaemonExit(d)

Spec == Init /\ [][Next]_vars

------------------------------------------------------------------------------
(* Properties *)

LiveDaemons == alive \cap Daemons

(* ONE-DAEMON: at most one sdf __daemon is alive at any moment.            *)
(* The promise in daemon.go:67-69: "concurrent starts cannot both pass the *)
(* alive check and both launch a child."                                   *)
AtMostOneDaemon == Cardinality(LiveDaemons) <= 1

(* No command is mid-flight and no spawned child still has its own pid    *)
(* write (daemon_unix.go:297) ahead of it.                                 *)
Quiescent ==
    /\ \A c \in Cmds : Idle(c)
    /\ \A c \in Cmds : child[c] = "spawned" => Daemon(c) \notin alive

(* NO-ORPHAN: once the commands are done, sdf.pid names every live daemon, *)
(* so sdf status sees it and sdf stop can stop it.                         *)
NoOrphan == Quiescent => \A d \in LiveDaemons : pidfile = d
=============================================================================
