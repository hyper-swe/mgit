# MGIT-9.7: The index store refuses what it cannot keep

The index store records branches, tasks, worktrees, sandboxes, audit entries and delivery rows in a local database. When the database cannot do what a call asks, the call must return an error. It must not report success or return a half-read record. This page describes the cases the new tests cover. It is a coverage change with no production behavior change.

## Functions that had no tests

Deleting a branch, listing land admissions, reading sandbox registrations and reading the store clock had no tests. The tests now cover the normal path and the not-found or error path for each of them. They also cover labelled task commits and looking up a worktree by its task.

## A table is gone

If a table the store needs is missing, every method that reads or writes it returns the database error that names the table. No method reports an empty result in its place, and a not-found answer does not count. A worktree that is bound to a task reads back with every field it was written with.

## Delivery rows

Only a pending land row can be marked as delivered. A host row is already delivered when it is written, so marking it again changes nothing. An older row whose origin is unknown is refused as ambiguous, and no origin is guessed for it. A sandbox land row keeps its sandbox id and is delivered once.

## Malformed or damaged records

A sandbox, event or egress write with a missing or unknown field is refused, and an empty list of task commits writes nothing. A stored timestamp that cannot be parsed is reported as index corruption. It is never read as year one. An unparsable branch lock expiry reads as no expiry. That is the existing behaviour, pinned on purpose so that any change to it is a decision; unlike the egress timestamp, it is not yet reported as corruption. If the event log cannot be read, the derived sandbox state is an error. A database whose tables cannot be created, or that cannot be migrated, is refused when it is opened.

## Nothing can be kept

If no audit id can be generated, both audit appenders refuse and write nothing. If a write's row count cannot be read, the write is an error and is not treated as one row. If the schema version cannot be written or checked, opening the database is refused.

## Measured

At the base, the CI Test job reported 83.5% statement coverage for this package. On Linux, the package profile at the branch head reports 95.1% of 717 statements. For each new test, the subject was removed and the test failed again: 24 removals, each failing a named test and none failing to compile. For the missing-table tests, the removal was the table drop itself, and every one of their cases failed. The 95% acceptance is measured by the CI Test job on main, so the ticket stays open until that run reports it.
