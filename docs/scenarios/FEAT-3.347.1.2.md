# FEAT-3.347.1.2: a security fix

## What the run result states

The run result carries `guest_ptrace_scope`: `0`, `1`, `2`, `3` or `unknown`. It is the guest kernel's `ptrace_scope`, stated before the reviewer is started. The reviewer's own output cannot set or change it. A guest that states nothing, including one built before this change, or that states anything else, is reported as `unknown`.

The value is recorded and not enforced: a run is not refused because of it. It is not part of the signed attestation, which is made before a guest exists.

## How it is checked

Unit tests cover the stated value from the guest to the run result, including a guest that states nothing or something malformed. A Linux test covers the rest of the fix. It is skipped as root, and on a system where its own control cannot succeed, and it says why.

Not checked: a boot of a guest whose `ptrace_scope` is `0`.
