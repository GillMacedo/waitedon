# 0002: Unknown is never clean

**Decision:** a file that can't be trusted exits 3 with nothing on stdout, whatever `--fail-on` says. Any parse error refuses the whole trace, so there is never a result from part of a file.

**Why:** the tool's value is the claim that a trace shows no lock contention, starvation or pauses. A wrong "no findings" is worse than no answer, and earlier tools from this account reported failed builds and unreadable reports as all clear. A trace file is often left behind by a command that failed (`go test` that panicked, `curl` that got an error page), so those cases are tested one by one.
