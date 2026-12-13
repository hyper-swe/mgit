# `mgit doctor` on Windows says the sandbox is unavailable

1. In an initialized repository on Windows, run `mgit doctor`.
2. Each row that needs a sandbox reads `?` (not checked) with "the sandbox is
   not available on Windows yet", and says why. No row asks for
   `mgit-sandboxd`, which the Windows archive does not ship.
3. The rows are `guest/localhost`, `guest/sync-verify`, `guest/delivery`,
   `base/currency`, `base/release`, `base/boots`, `daemon/loads`, `daemon/vmm`,
   `daemon/response-cap` and `daemon/serving-version`. `host/kvm` reads "not
   needed" and the two `daemons/` rows read the host's daemon records, as on
   other platforms.
4. An unavailable sandbox does not change the exit code. The other rows run as
   before, and Linux and macOS behavior is unchanged.

Checked by `TestDoctor_OnWindows_SandboxRowsSayUnavailable`, with the host
platform set to Windows in the test. This is not a test on a Windows host.
