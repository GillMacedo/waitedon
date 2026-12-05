# 0001: A skill with Go source

**Decision:** ship a Claude Code skill whose script builds a Go program from bundled source, with no MCP server and no npm package.

**Why:** an agent needs one command that turns a trace file into text. A skill with a script gives it that, and every user who has a Go trace has Go. An MCP server would add a process and a package to install for a tool that reads one file per call.
