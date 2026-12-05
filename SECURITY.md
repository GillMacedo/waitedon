# Security

Report vulnerabilities through [GitHub's private vulnerability reporting](https://github.com/GillMacedo/waitedon/security/advisories/new), not in a public issue.

A case where `waitedon` reads a trace wrong is a normal bug, unless it could make someone trust a broken trace, or a crafted trace file could make it crash, hang or use unbounded memory. If so, report it privately. `waitedon` is a diagnostic aid: it reads one file, doesn't run or connect to anything, and doesn't change code.
