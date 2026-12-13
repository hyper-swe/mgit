# FEAT-3.347.9: a review guest reaches the addresses its policy host resolves to

A review mapping can name one host in its egress policy, as `host:<name>`. The daemon resolves that name on the host side and admits each address on port 443 for that one review. This page describes the end-to-end proof of that path on a real Firecracker guest. It is a test change with no production behavior change.

## What the run shows

The name resolves to two public addresses and one address in a denied range.

- The reviewer reaches both public addresses on port 443.
- It does not reach the denied address, although the name resolved to it.
- It does not reach an address the name did not resolve to.
- It does not reach a resolved address on another port.
- Each refused flow arrives at the host stack and is recorded as denied.
- When each run ends, the guest's egress stack and tap are gone, and the grants end with them.

## What is real and what stands in

The guest, the tap, the host firewall rules, the egress stack, the run service and the binder are the real ones. The name lookup is supplied by the test, and every admitted flow is dialed to a local server, so the run needs no outside network.

## Where it runs

The root-gated half of the Firecracker end-to-end job runs it, and the job fails unless the log shows it passed by name.

## Receipts

- Removal control (the binder grants only the first resolved address): end-to-end run 49179730584 failed. The second address was not reached and was never dialed.
- The test as committed: end-to-end run 49179716096 passed it by name in the root-gated half.
