# FEAT-3.347.17: review runs on macOS (the current contract)

On macOS, `mgit sandbox review run` refuses before any guest starts. This page states that as the contract until the
read-only lease share is shown to refuse guest writes on macOS.

1. A review run on a macOS host exits 70 at the prepare phase with code `POLICY_UNENFORCEABLE`, `reviewer_started`
   false, and the detail "this backend does not deliver the bundle as a launch-time image". No reviewer, and no
   seal step, runs.
2. The refusal is deliberate and fails closed. A backend takes review runs only when its manager declares the
   `readonly-copy` lease delivery. The libkrun manager declares it on Linux only (`internal/sandboxd/backend/libkrun/manager.go`,
   the `runtime.GOOS == "linux"` test), and the delivery the launched guest reports is confirmed on Linux only
   (`internal/sandboxd/backend/libkrun/hypervisor.go`, `confirmedDelivery`). On macOS neither holds, so the daemon refuses.
3. Why it stays refused: the property a macOS run would rely on is that the host-served read-only share refuses every
   write by guest root. That is shown on Linux with KVM (EROFS on create, append, truncate, chmod, chown, rename,
   unlink and mkdir, and after a remount, with the guest mount reading `virtiofs,rw`). It has not been shown on macOS:
   a macOS run never reaches the seal step that would try the writes.
4. What this page does not claim: that macOS cannot deliver the bundle safely, or that the share would let a write
   through. It claims only that the proof does not exist yet, so the refusal is the behavior.
5. What changes it: lifting the two Linux-only tests is a separate change, taken after a live macOS receipt shows the
   same refusal of all writes on the share. Until that change merges, this page is the contract.
