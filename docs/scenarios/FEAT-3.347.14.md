# FEAT-3.347.14: exec addressed to a review guest

A review guest takes no exec. Its attestation states `additional_exec=false`, and the guest is launched directly on the
backend manager, so it never registers with the sandbox service.

1. `mgit sandbox exec` against the task id of a review guest (the ids start with `REVIEW-`) is refused. The message says
   the task is a review guest, that review guests take no exec, and cites `additional_exec=false`.
2. The refusal keeps the "sandbox not found" sentinel and its wire code, so a client that matches on it is unchanged. Only the
   text is more specific.
3. Every other unknown task id keeps the plain "sandbox not found" message.
4. Nothing here lets exec reach a review guest, and `additional_exec=false` is untouched.
