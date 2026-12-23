# MGIT-265: a Stays-Open reason that holds commas

## What happens

1. A commit carries `Stays-Open:` trailers that say why its tickets stay open, and a reason holds a comma.
2. The board-drift workflow runs on main and reports each ticket with its reason.

Before this change the workflow joined one commit's trailers with a comma and the tool split on commas, so a reason was cut at its first comma and the fragment was printed as the whole reason. Nothing failed. Now the trailers are joined with the record separator (`%x1E`), which a reason is not written with, and the tool splits on that. `Refs:` stays comma-joined: it holds ticket ids only.

A report run by hand must use the new format, which is in the tool's header comment.

## How it is checked

- A test runs `git log` with the workflow's own format over a commit with two such trailers, one reason holding commas, and checks that both reasons arrive whole and both tickets count as acknowledged. It is skipped where git is not installed.
- The test of the workflow file requires the same separator.
