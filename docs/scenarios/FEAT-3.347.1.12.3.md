# Refuse an unknown lease delivery mode

A delivery mode the guest does not know (including an empty one) is refused
with exit 2 and the message `unknown lease delivery`, after the digest check
and before anything is sealed. The guest never falls back to the launch-image
seal. The test `TestReviewSeal_UnknownDeliveryIsRefusedAndSealsNothing` holds
this.
