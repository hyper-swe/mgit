# When read-only review delivery is not declared

A reviewer relies on the Linux libkrun backend to report read-only delivery only for a review launch whose two read-only shares were set up as asked. Every other launch, backend configuration and platform must report none.

The tests cover:

- a launch that is not a review, an empty staged directory, an empty lease tag, a lease tag that reuses the root tag, and a root share from the wrong source;
- a Linux backend built without a store provisioner (FEAT-3.347.1.14.2.1);
- the macOS backend (FEAT-3.347.1.14.2.2).

These pass with the guards in place. Each was shown failing with its guard removed:

- Share checks removed, commit 7260efc, [CI run 48136410556](https://github.com/hyper-swe/mgit/actions/runs/48136410556): the four launch cases and the wrong root source reported delivery, as did the Linux backend without a provisioner.
- Factory guard removed, commit c358509, [CI run 48139303224](https://github.com/hyper-swe/mgit/actions/runs/48139303224): the macOS backend and the Linux backend without a provisioner both declared `readonly-copy`.

The two commits removed code only for these checks and are not part of any branch.

The tests check what is declared and reported. They do not start a guest.
