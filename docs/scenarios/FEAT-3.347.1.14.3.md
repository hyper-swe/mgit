# Running a review with a supported lease delivery

A review should run when the configured manager declares a supported delivery
and the launched guest confirms it. Without both, the review should not start.

The service test prepares a lease and submits a review through the normal
request path with a test manager. It checks the program result for a matching
delivery, and refusal and guest cleanup when evidence is missing or differs.
This test does not launch a real guest or enable any backend.

Verification on Linux with Go 1.26.11: the supported case failed at f849fe3 and all four cases passed at c1fd4f1. Both affected packages passed. Restoring the two original files made the supported case fail again.
