# MGIT-323.6: task rows say whether they were delivered

## What happens

1. A task's ledger holds a host commit, a row from a sandbox land that was not delivered, and a row imported from a bundle.
2. The user lists the task, exports it as JSON, reads its log, or verifies it.

Before this change the three rows looked the same, and a passing verification could be read as delivery. Content commands already refused the rows that were not delivered. Now each listed row carries `delivery`: `delivered`, `undelivered` or `unknown`. Verification still checks integrity only, and says how many rows are not delivered.

A bundle is written as version 2 and carries the labels under its manifest checksum. Importing a version 1 or version 2 bundle records no delivery, so imported rows read `unknown` and content export refuses them, whatever the file says.

## How it is checked

- CLI tests list one task with all three kinds of row through `show --task-id`, `log --task-id` and `export --format json`, in JSON and text, and read `show <hash>` and `verify --task-id`.
- Tests of the HTTP task-commits endpoint and the MCP log, export and verify tools read the same labels.
- Bundle tests check version 2, a changed label failing the checksum, a version 1 bundle still importing, a later version being refused, and imported rows having no delivery.
- A source check fails when a function listed as printing ledger rows reads them without the label.

## Not changed

No command can mark a row as delivered by hand, and the ledger schema is the same. The HTTP and MCP reads of a single commit have no label. `export --format history` still lists delivered steps only. `export --format audit-log` prints audit events, not task rows.
