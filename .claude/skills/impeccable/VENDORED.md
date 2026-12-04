# Vendored copy of the Impeccable skill

Source: https://github.com/pbakaus/impeccable (commit 63469aab280ac4e0829ef97f85f7a224c85569ca, skill version 4.13.1), Apache License 2.0 — see LICENSE and NOTICE.md here.

This copy holds the guidance only: `SKILL.md` and `reference/`. The `scripts/` directory is
deliberately left out. Its launcher downloads and runs a binary on first use, and Kalfa's
builder works unattended with permissions bypassed, so nothing in this repository should
be able to fetch and execute code on its behalf.

For an agent reading this skill here, that means the launcher is unavailable: follow the
"Launcher unavailable" path in SKILL.md, read the references directly, and do not try to
download or run `scripts/impeccable`.
