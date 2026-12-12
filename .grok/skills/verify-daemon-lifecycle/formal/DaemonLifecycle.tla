------------------------- MODULE DaemonLifecycle -------------------------
(***************************************************************************)
(* The sdf daemon slot: ~/.sdf/sdf.pid and the commands that read, claim, *)
(* replace and remove it (sdf start, sdf stop, sdf restart) and the        *)
(* detached daemon child (sdf __daemon).                                   *)
(*                                                                         *)
(* Code of the #518 fix (see ../SKILL.md for the coverage record).          *)
(*   daemon.go       = internal/cli/daemon.go                               *)
(*   daemon_unix.go  = internal/cli/daemon_unix.go                          *)
(*                                                                         *)
(* One action = one step that is indivisible in the code:                  *)
(*   - one os.ReadFile of sdf.pid (the file only ever appears whole,       *)
(*     because stagePIDFile writes a temp file first and link/rename       *)
(*     publish it: daemon.go:387-426, daemon_unix.go:142-146),             *)
(*   - one os.Link, os.Rename or os.Remove of sdf.pid,                      *)
(*   - one look at the process table (processAlive and friends),           *)
(*   - a process starting or exiting,                                      *)
(*   - taking or releasing the flock on ~/.sdf/sdf.pid.lock                *)
(*     (lockDaemonSlot, daemon_unix.go:178-212).                           *)
(* readDaemonState's classification (daemon.go:362-376) asks the process   *)
(* table up to five times. It is one action here. A process that dies     *)
(* between those looks makes the code answer "foreign", and every caller  *)
(* refuses and exits on "foreign" without writing, so merging the looks   *)
(* removes only refusals, never a write.                                   *)
(*                                                                         *)
(* The lock. sdf start (startDaemonFrom, daemon.go:74-82), sdf stop        *)
(* (daemon.go:147-157) and sdf restart (daemon.go:269-274) take the lock   *)
(* before their first read of sdf.pid and keep it until they return, so    *)
(* restart holds it across its stop and its start (startDaemonLocked,      *)
(* daemon.go:312). Nothing they do before the lock touches sdf.pid, so    *)
(* Begin takes the lock. A command that waits daemonLockWait (30 s) for    *)
(* it gives up without touching sdf.pid; that is a refusal and is not      *)
(* modelled. sdf stop with no ~/.sdf reports "not running" without the     *)
(* lock; it reads nothing and writes nothing, like a locked read of an     *)
(* absent file. The daemon child does not take the lock: its only step on *)
(* sdf.pid is ChildWrite of its own pid while it is alive.                 *)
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
(* claimPIDFile, daemon_unix.go:142). Pid reuse and foreign processes are  *)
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
    MaxTries,      \* claimPIDFile loop bound: "attempt < 8", daemon_unix.go:141
    Mutant         \* "none" on main. Other values are broken variants (see SKILL.md)

Cmds    == Starts \cup Stops \cup Restarts
NoFile  == "none"                 \* sdf.pid does not exist
OldPid  == "old"                  \* pid left in sdf.pid by a daemon that is gone
D0      == "d0"                   \* a daemon already running before the commands
Free    == "free"                 \* nobody holds ~/.sdf/sdf.pid.lock
Daemon(c) == "d_" \o c            \* the "sdf __daemon" child that command c spawns
Daemons == {D0} \cup {Daemon(c) : c \in Starts \cup Restarts}
Pids    == Cmds \cup Daemons \cup {OldPid}

(* Mutants that drop the lock. "no-lock+..." also drops a claimPIDFile     *)
(* guard: with the lock in place the claim is a second line of defence,    *)
(* so its teeth are checked with the lock gone.                            *)
NoLock    == Mutant \in {"no-lock", "no-lock+no-claim", "no-lock+claim-ignores-holder"}
NoClaim   == Mutant \in {"no-claim", "no-lock+no-claim"}
ClaimIgnoresHolder == Mutant \in {"claim-ignores-holder", "no-lock+claim-ignores-holder"}
TakesLock(c) ==
    /\ ~NoLock
    /\ c \in Stops => Mutant /= "stop-no-lock"
    /\ c \in Restarts => Mutant /= "restart-no-lock"

VARIABLES
    pidfile,  \* contents of ~/.sdf/sdf.pid, or NoFile
    alive,    \* live processes (CLI commands and daemons)
    pc,       \* where each command is
    seen,     \* the pid a command last read from sdf.pid
    tries,    \* claimPIDFile attempt counter
    child,    \* "none" | "spawned" (before daemon_unix.go:343) | "serving"
    termed,   \* daemons that got SIGTERM (daemon_unix.go:225)
    lock      \* holder of the flock on ~/.sdf/sdf.pid.lock, or Free

vars == <<pidfile, alive, pc, seen, tries, child, termed, lock>>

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
    /\ lock \in Cmds \cup {Free}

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
    /\ lock = Free

Goto(c, l) == pc' = [pc EXCEPT ![c] = l]
Idle(o) == pc[o] \in {"begin", "done"}

(* readDaemonState, daemon.go:350-377, on a pid already read from the file. *)
(* processAlive (daemon_unix.go:28-38) -> stale; processIsOurDaemon         *)
(* (argv has __daemon, daemon_unix.go:87-111) -> running; processLooksLikeSDF *)
(* (daemon_unix.go:114-123) -> occupied.                                    *)
Classify(p) ==
    IF p = NoFile THEN "empty"
    ELSE IF p \notin alive \/ Mutant = "alive-always-false" THEN "stale"
    ELSE IF p \in Daemons THEN "running"
    ELSE "occupied"

(* A command starts and takes the daemon slot lock: startDaemonFrom         *)
(* daemon.go:75-80 (after cmdStart/startAs daemon.go:41-72), cmdStop        *)
(* daemon.go:147-157, cmdRestart daemon.go:269-274. Argument parsing,       *)
(* EnsureLayout and writeServeConfigBackedUp do not touch sdf.pid. The      *)
(* flock waits while another command holds the lock.                        *)
Begin(c) ==
    /\ pc[c] = "begin"
    /\ Serial => \A o \in Cmds \ {c} : Idle(o)
    /\ IF TakesLock(c)
         THEN lock = Free /\ lock' = c
         ELSE UNCHANGED lock
    /\ Goto(c, IF c \in Starts THEN "s_read"
               ELSE IF c \in Stops THEN "t_read" ELSE "r_read")
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed>>

ReadInto(c, l) ==
    /\ seen' = [seen EXCEPT ![c] = pidfile]
    /\ Goto(c, l)
    /\ UNCHANGED <<pidfile, alive, tries, child, termed, lock>>

RemoveFile(c, l) ==   \* removePIDFile, daemon.go:379-385: os.Remove of whatever is there
    /\ pidfile' = NoFile
    /\ Goto(c, l)
    /\ UNCHANGED <<alive, seen, tries, child, termed, lock>>

------------------------------------------------------------------------------
(* startDaemonLocked, daemon.go:86-124 (also the tail of restart, daemon.go:312) *)

SAfter(p) == LET k == Classify(p) IN                           \* daemon.go:92-102
    IF k \in {"running", "occupied"} THEN "exit"                   \* :92-99 refuse
    ELSE IF k = "stale" THEN "s_rmstale"                           \* :100
    ELSE "c_link"

SRead(c) ==                                                    \* daemon.go:87 -> 355
    /\ pc[c] = "s_read"
    /\ ReadInto(c, IF QuickRead THEN SAfter(pidfile) ELSE "s_classify")

SClassify(c) ==
    /\ pc[c] = "s_classify"
    /\ Goto(c, SAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed, lock>>

SRmStale(c) == pc[c] = "s_rmstale" /\ RemoveFile(c, "c_link")  \* daemon.go:101

(* claimPIDFile, daemon_unix.go:136-170 *)
CLink(c) ==                                                    \* :142-153 os.Link
    /\ pc[c] = "c_link"
    /\ IF NoClaim                                              \* daemon.go:106 removed
         THEN UNCHANGED pidfile /\ Goto(c, "spawn")
         ELSE IF pidfile = NoFile
         THEN pidfile' = c /\ Goto(c, "spawn")
         ELSE UNCHANGED pidfile /\ Goto(c, "c_read")
    \* unlock-before-spawn: the lock covers only the read and the claim.
    /\ lock' = IF Mutant = "unlock-before-spawn" /\ lock = c /\ pc'[c] = "spawn"
                 THEN Free ELSE lock
    /\ UNCHANGED <<alive, seen, tries, child, termed>>

NextTry(c) ==   \* "continue" / end of loop body: attempt++, "attempt < 8"
    /\ tries' = [tries EXCEPT ![c] = @ + 1]
    /\ Goto(c, IF tries[c] + 1 < MaxTries THEN "c_link" ELSE "exit")

CAfter(p) ==                                                   \* :161-164 processHoldsDaemonSlot
    IF p \in alive /\ ~ClaimIgnoresHolder THEN "exit" ELSE "c_rm"

CRead(c) ==                                                    \* :154-160 os.ReadFile
    /\ pc[c] = "c_read"
    /\ IF pidfile = NoFile
         THEN NextTry(c) /\ UNCHANGED seen                     \* :156-157 continue
         ELSE /\ seen' = [seen EXCEPT ![c] = pidfile]
              /\ Goto(c, IF QuickRead THEN CAfter(pidfile) ELSE "c_check")
              /\ UNCHANGED tries
    /\ UNCHANGED <<pidfile, alive, child, termed, lock>>

CCheck(c) ==
    /\ pc[c] = "c_check"
    /\ Goto(c, CAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed, lock>>

CRm(c) ==                                                      \* :165-167 os.Remove
    /\ pc[c] = "c_rm"
    /\ pidfile' = NoFile
    /\ NextTry(c)
    /\ UNCHANGED <<alive, seen, child, termed, lock>>

(* startDaemon, daemon_unix.go:246-283 *)
Spawn(c) ==                                                    \* :263-265 cmd.Start
    /\ pc[c] = "spawn"
    /\ alive' = alive \cup {Daemon(c)}
    /\ child' = [child EXCEPT ![c] = "spawned"]
    /\ Goto(c, "p_write")
    /\ UNCHANGED <<pidfile, seen, tries, termed, lock>>

PWrite(c) ==                                                   \* :267 writePIDFile (rename, daemon.go:396)
    /\ pc[c] = "p_write"
    /\ pidfile' = IF Mutant = "no-parent-write" THEN pidfile ELSE Daemon(c)
    /\ Goto(c, "wait")
    /\ UNCHANGED <<alive, seen, tries, child, termed, lock>>

Wait(c) ==                                                     \* :275-281 processAlive loop
    /\ pc[c] = "wait"
    /\ Goto(c, IF Daemon(c) \notin alive THEN "fail_rm" ELSE "exit")
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed, lock>>

FailRm(c) == pc[c] = "fail_rm" /\ RemoveFile(c, "exit")        \* daemon.go:116

------------------------------------------------------------------------------
(* cmdStop, daemon.go:158-182 *)

TAfter(p) == LET k == Classify(p) IN                           \* daemon.go:163-175
    IF k = "stale" THEN "t_rmstale"                                \* :167-170
    ELSE IF k = "running" THEN "t_signal"
    ELSE "exit"                                                    \* :172-174 not running

TRead(c) ==                                                    \* daemon.go:158 -> 355
    /\ pc[c] = "t_read"
    /\ ReadInto(c, IF QuickRead THEN TAfter(pidfile) ELSE "t_classify")

TClassify(c) ==
    /\ pc[c] = "t_classify"
    /\ Goto(c, TAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed, lock>>

TRmStale(c) == pc[c] = "t_rmstale" /\ RemoveFile(c, "exit")    \* daemon.go:168

(* stopDaemon, daemon_unix.go:214-244: identity check, SIGTERM, then wait   *)
(* until the pid is gone (SIGKILL after 8 s, so the wait always ends).      *)
Signal(c, waitLabel, failLabel) ==
    /\ IF seen[c] \in alive /\ seen[c] \in Daemons                 \* :215-220
         THEN /\ termed' = termed \cup {seen[c]}                   \* :225
              /\ Goto(c, waitLabel)
         ELSE /\ UNCHANGED termed
              /\ Goto(c, failLabel)
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, lock>>

WaitGone(c, next) ==                                           \* :228-242
    /\ seen[c] \notin alive \/ Mutant = "stop-no-wait"
    /\ Goto(c, next)
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed, lock>>

TSignal(c) == pc[c] = "t_signal" /\ Signal(c, "t_wait", "exit")   \* daemon.go:176-179
TWait(c)   == pc[c] = "t_wait"   /\ WaitGone(c, "t_rm")
TRm(c)     == pc[c] = "t_rm"     /\ RemoveFile(c, "exit")         \* daemon.go:180

------------------------------------------------------------------------------
(* cmdRestart, daemon.go:277-312 *)

RAfter(p) == LET k == Classify(p) IN                           \* daemon.go:282-311
    IF k = "running" THEN "r_signal"                               \* :300
    ELSE IF k = "stale" THEN "r_rmstale"                           \* :309
    ELSE "s_read"                                                  \* :312

RRead(c) ==                                                    \* daemon.go:277 -> 355
    /\ pc[c] = "r_read"
    /\ ReadInto(c, IF QuickRead THEN RAfter(pidfile) ELSE "r_classify")

RClassify(c) ==
    /\ pc[c] = "r_classify"
    /\ Goto(c, RAfter(seen[c]))
    /\ UNCHANGED <<pidfile, alive, seen, tries, child, termed, lock>>

RSignal(c) == pc[c] = "r_signal" /\ Signal(c, "r_wait", "exit")   \* daemon.go:301-304
RWait(c)   == pc[c] = "r_wait"   /\ WaitGone(c, "r_rm")
RRm(c)     == pc[c] = "r_rm"     /\ RemoveFile(c, "s_read")       \* daemon.go:305, then :312
RRmStale(c) == pc[c] = "r_rmstale" /\ RemoveFile(c, "s_read")     \* daemon.go:310, then :312

------------------------------------------------------------------------------
(* The command returns: the deferred unlock releases the flock            *)
(* (daemon_unix.go:208-211). Only then does the CLI process exit.          *)
Unlock(c) ==
    /\ pc[c] = "exit"
    /\ lock = c
    /\ lock' = Free
    /\ UNCHANGED <<pidfile, alive, pc, seen, tries, child, termed>>

Exit(c) ==
    /\ pc[c] = "exit"
    /\ lock /= c
    /\ alive' = alive \ {c}
    /\ Goto(c, "done")
    /\ UNCHANGED <<pidfile, seen, tries, child, termed, lock>>

(* cmdDaemon writes its own pid, daemon_unix.go:343. It does not take the *)
(* lock (its parent may hold it for the 1.5 s wait).                       *)
ChildWrite(c) ==
    /\ child[c] = "spawned"
    /\ Daemon(c) \in alive
    /\ pidfile' = Daemon(c)
    /\ child' = [child EXCEPT ![c] = "serving"]
    /\ UNCHANGED <<alive, pc, seen, tries, termed, lock>>

(* A daemon exits after SIGTERM, or on its own when DaemonMayDie. runServe *)
(* never removes sdf.pid on the way out.                                   *)
DaemonExit(d) ==
    /\ d \in alive
    /\ d \in termed \/ DaemonMayDie
    /\ alive' = alive \ {d}
    /\ UNCHANGED <<pidfile, pc, seen, tries, child, termed, lock>>

Step(c) ==
    \/ Begin(c) \/ Unlock(c) \/ Exit(c)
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
(* The promise in daemon.go:103-105: "concurrent starts cannot both pass  *)
(* the alive check and both launch a child."                               *)
AtMostOneDaemon == Cardinality(LiveDaemons) <= 1

(* No command is mid-flight and no spawned child still has its own pid    *)
(* write (daemon_unix.go:343) ahead of it.                                 *)
Quiescent ==
    /\ \A c \in Cmds : Idle(c)
    /\ \A c \in Cmds : child[c] = "spawned" => Daemon(c) \notin alive

(* NO-ORPHAN: once the commands are done, sdf.pid names every live daemon, *)
(* so sdf status sees it and sdf stop can stop it.                         *)
NoOrphan == Quiescent => \A d \in LiveDaemons : pidfile = d

(* The lock is held only by a command that is running.                    *)
LockHeldByRunningCommand == lock /= Free => ~Idle(lock)
=============================================================================
