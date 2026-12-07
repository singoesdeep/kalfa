# 0073. Model the file symlink in the ADR HTTP test when Windows denies creation

- **Status:** accepted
- **Task:** P1.9
- **Reversal cost:** trivial

## Context
The ADR read regression needs a link whose external target is readable Markdown. Windows can deny creation of file symlinks to an unattended worker while permitting directory junctions. The junction-only fixture pointed at a directory and could miss code that follows links to regular files.

## Decision
Create a real file symlink when possible. On Windows, if that operation returns EPERM or EACCES, create a junction at the candidate path to retain link metadata and redirect resolution, stat, and read operations for that path to the external Markdown file. Confirm that the fixture presents as a readable linked file before making the real panel HTTP requests. Check that the endpoints exclude the candidate and that neither path is opened.

## Consequences
The HTTP regression runs on workers with and without file-symlink privileges. The fallback covers the panel logic against modeled file operations. A privileged Windows worker or POSIX worker is needed to exercise a native file symlink end to end.

## Alternatives considered
Skipping on Windows permission errors would leave this case untested on the unattended worker. Requiring Developer Mode or elevated privileges would make suite execution depend on host settings. Using the existing junction alone would leave the directory-target gap.
