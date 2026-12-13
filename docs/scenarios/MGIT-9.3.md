# MGIT-9.3: Service defaults and exec identity behave as documented

This page describes the cases the new service tests cover. It is a coverage change with no production behavior change.

## Configured values

A lock timeout that is unset or negative uses the default wait, and one longer than the limit is cut to the limit. A string setting is offered as a boolean or a number only when it can be read as one. The default land limits are four concurrent lands and a 4 GiB pool.

## Delivery and identity

A commit the index does not know has no delivery label. The identity wired for guest commands is returned as a copy, so a caller cannot change it. A request that names its own identity is refused, and a plain request runs as the wired identity when there is one.

## Measured

The acceptance is statement coverage of `internal/service`, measured by the CI Test job on main. This change is one step toward it, so the ticket stays open.
