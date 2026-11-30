# MGIT-9.2: A commit becomes unreadable during delivery

A delivery can read a commit when it first inspects local history and then fail to read the same object again. It must report that failure without moving the host branch or overwriting its tracked file. An unreadable history must not be reported as a verified divergence.

The tests inject a fault on the second lookup of the host tip. Once the fault is cleared, delivery of the current tip succeeds; an older target instead reports the verified divergence and common base.

This is a coverage change, not a production behavior change. The baseline [main CI run 46201338802](https://github.com/hyper-swe/mgit/actions/runs/46201338802) reported 89.6% statement coverage for the Git store. The Linux package profile at the same commit reported 89.5% and showed the two failure returns were untested. The [delivery tests](https://github.com/hyper-swe/mgit/actions/runs/46221402010) passed; the paired Linux profiles show delivery coverage rising from 69/75 to 71/75 statements.

## An interrupted sync-state write

When a short write interrupts a sync, the previous record must remain readable and no temporary file may remain. The Linux test limits file size in a child process so it does not affect the rest of the suite. Previously its assertions passed, but the package profile counted no executions of the three statements that handle the write error. The child now sends its counters to the same directory as the parent. This does not change the store or exercise a close or encoding error.

## The branch tip cannot be read

A store can hold a branch that points at a commit it no longer has, or at a commit whose tree is missing. An operation that needs the tip must report that it could not read it. It must not move the branch, change the staging area, overwrite a working file or write a partial copy elsewhere. Reading history by hash reports the missing commit or tree in the same way.

The tests build both states by adding references and objects, without deleting store files. This is a coverage change with no production behavior change. On Linux at the base commit `956e27a7`, the Git store package profile reported 2217 of 2472 statements covered (89.7%). With these tests it reported 90.4%. The 95% target is still open.

## A bookkeeping record is damaged or cannot be written

The store keeps small records beside its objects: the staging area, the apply journal, the bound task, the list of generated files, and the records in a linked worktree. If the staging record is damaged, an operation that needs it must say so and leave the record as it was, so a staged selection is not silently replaced. If a record cannot be written or cleared, the caller must be told. Where an earlier journal, task or list exists, it must still read back.

The tests damage the staging record, or put a directory where a record or its temporary file belongs. They do not depend on file permissions. This is a coverage change with no production behavior change. On Linux, the Git store package profile went from 2235 of 2472 statements covered (90.4%) at `9735e2d7` to 2251 (91.1%) with these tests. The 95% target is still open.

## The file system refuses a read or a write

A working file or directory can be unreadable, a directory can refuse new files or removals, and an untracked file can stand where a branch needs a directory. The operation that meets this must return an error. An unreadable staged file must not be committed as a deletion, a tree that cannot be listed must not be reported as clean, and a snapshot that could not read every file must not be recorded. Cases that check what is left afterwards expect the branch to be unmoved and the user's file to keep its contents. After a delivery, reading it back must report a delivered file that is gone, or a delivered directory that became a link or cannot be searched.

The tests use permission bits, so they are skipped on Windows and when run as root. Further cases cover an unknown commit hash, paths outside the project, a link target that cannot be a path, and failures of the list of generated files. A checkout that fails part way may already have written other files; these tests do not claim otherwise. This is a coverage change with no production behavior change. On Linux, the Git store package profile went from 2290 of 2497 statements covered (91.7%) at `8776af0e` to 2322 (93.0%) with these tests. The 95% target is still open.

## History is incomplete during a merge or a query

A store can hold a commit whose tree is missing, or whose parent is missing. A merge or fast-forward that needs the missing object must report it and leave the branch and working files where they were. A question about history, such as ancestry, a common base, conflicting paths or the list of commits, must return an error. It must not answer "no" or return a partial list as though it were complete.

The tests build these states by adding commit objects, without deleting store files. This is a coverage change with no production behavior change. On Linux, the Git store package profile went from 2251 of 2472 statements covered (91.1%) at `a7fd386e` to 2263 (91.5%) with these tests. The 95% target is still open.

## A path that must not be written, missing file contents, and refused requests

A recorded tree can name a path outside the working tree, or inside the store's own directory. Checkout, fast-forward and materializing a branch must refuse the whole tree: no file is written and the branch stays. If a file's contents are not in the store, whatever has to read them reports it. A request that cannot be honored, such as one made while HEAD names a branch that does not exist, or a change set that deletes an absent file, is refused with the reason. Cleaning removes untracked files and keeps an edited tracked file.

The tests build these states by adding objects and references. Each unsafe tree also holds many good files, because files are written in no fixed order. This is a coverage change with no production behavior change. On Linux, the Git store package profile went from 2263 of 2472 statements covered (91.5%) to 2281 (92.3%) with these tests. The 95% target is still open.

## The store refuses one step, or a file in it cannot be used

A store can accept the files and folders of a change and then refuse the commit, or accept the commit and refuse the reference that would publish it. In the cases tested, the operation must report the refusal, and a refused save or reference change must leave every reference, HEAD included, as it was. The one exception tested is the first commit of a new store: HEAD is its last step, so `main` is already in place when HEAD is refused. A failure while opening, writing or closing a file's contents names the step that failed. History or a list of references that cannot be read is an error, not an empty result.

A file or folder in the store that exists but cannot be used is also an error. An unreadable objects folder is not counted as zero, an unreadable bound task is not read as no task, and an unreadable working file or folder is not left out of a comparison or a fingerprint.

Three further cases check the order of path checks. One bad path in a list of changes stops every change in it, including those listed before it. A missing file and a changed file are both conflicts and each says which it is. A delivered target path inside the store's directory is refused as a bad path, not reported as a host file to move out of the way.

The tests refuse steps with a stand-in store that passes everything else through, and use permission bits for unreadable files, so those cases are skipped on Windows and when run as root. This is a coverage change with no production behavior change. On Linux, the Git store package profile went from 2339 of 2497 statements covered (93.7%) at `aec4d8ee` to 2381 (95.4%) with these tests.
