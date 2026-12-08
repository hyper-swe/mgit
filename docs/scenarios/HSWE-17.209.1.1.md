# HSWE-17.209.1.1: the dependency scan carries no exception

## Before

The scan policy held two dated exceptions, both expiring at the end of
2026-12-09 (UTC). From the next day the check would fail every run, whatever
the scan found. Neither entry is still needed with the version the module
already pins. The policy also refused an empty list, so removing the entries
was not enough.

## After

1. The repository's exception list is empty. —
   `test_repository_holds_no_exception`
2. An empty list accepts a clean scan on any date, and refuses every called
   finding, the two formerly excepted ones included. —
   `test_empty_list_passes_a_clean_scan_and_refuses_every_called_finding`
3. A missing or wrongly typed list is still refused. —
   `test_missing_or_wrongly_typed_list_is_red`
4. The rules for any future exception (every field present, an expiry date, an
   exact module and version) are unchanged. — the other policy tests

## Runs

These policy tests run with `python3 -m unittest
scripts/ci/test_check_vulnerabilities.py`; CI does not run them.

- Tests alone (commit `7e97f08`): 13 run, 2 fail (scenarios 1 and 2).
- With the change: 13 run, all pass.
- With the former checker restored: scenario 2 fails again.
- The live scan: the "Run vulnerability check" step of the checks on the head.
