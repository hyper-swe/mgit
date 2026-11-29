# MGIT-9.2: A commit becomes unreadable during delivery

A delivery can read a commit when it first inspects local history and then fail to read the same object again. It must report that failure without moving the host branch or overwriting its tracked file. An unreadable history must not be reported as a verified divergence.

The tests inject a fault on the second lookup of the host tip. Once the fault is cleared, delivery of the current tip succeeds; an older target instead reports the verified divergence and common base.

This is a coverage change, not a production behavior change. The baseline [main CI run 46201338802](https://github.com/hyper-swe/mgit/actions/runs/46201338802) reported 89.6% statement coverage for the Git store. The Linux package profile at the same commit reported 89.5% and showed the two failure returns were untested. The [delivery tests](https://github.com/hyper-swe/mgit/actions/runs/46221402010) passed; the paired Linux profiles show delivery coverage rising from 69/75 to 71/75 statements.

## An interrupted sync-state write

When a short write interrupts a sync, the previous record must remain readable and no temporary file may remain. The Linux test limits file size in a child process so it does not affect the rest of the suite. Previously its assertions passed, but the package profile counted no executions of the three statements that handle the write error. The child now sends its counters to the same directory as the parent. This does not change the store or exercise a close or encoding error.

## The branch tip cannot be read

A store can hold a branch that points at a commit it no longer has, or at a commit whose tree is missing. An operation that needs the tip must report that it could not read it. It must not move the branch, change the staging area, overwrite a working file or write a partial copy elsewhere. Reading history by hash reports the missing commit or tree in the same way.

The tests build both states by adding references and objects, without deleting store files. This is a coverage change with no production behavior change. On Linux at the base commit `956e27a7`, the Git store package profile reported 2217 of 2472 statements covered (89.7%). With these tests it reported 90.4%. The 95% target is still open.
