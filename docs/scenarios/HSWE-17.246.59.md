# HSWE-17.246.59: a stopped `mgit gc` loses nothing

**Situation.** `mgit gc` packs a project's objects. While it runs the program is stopped, the machine loses power, or the disk
is full.

**Behaviour.** `mgit gc` makes the new pack in the folder `.mgit/gc-new-pack`. It writes the pack and its index to the disk,
reads every object back and checks its content against its id, and moves both to the other packs. Only then does it delete the
single object files and the old packs. When it stops before that, everything is where it was. When it stops later, every object
is in the new pack. The next `mgit gc` removes what a stopped one left in its folder.

An object whose content does not match its id is not packed. `mgit gc` names the object and its file, ends with an error, and
deletes nothing. It also says what to do: when an old pack holds a good copy, move the damaged file out of `.mgit` and run
`mgit gc` again; when there is none, put the file back from a copy of `.mgit`.

**Tests** (`internal/store/git`). `TestGCStore_PackLooseObjects_StoppedAnywhere_LosesNothing` ends gc at each change it makes to
the disk, and also lets each single change fail, and then reads every object with a store opened anew.
`TestGCStore_PackLooseObjects_DamagedObject_DeletesNothing`, `TestGCStore_PackLooseObjects_DamagedObject_SaysWhatToDo`, `TestGCStore_Repack_PackDamagedOnDisk_DeletesNothing`,
`TestReadBack_OtherContentUnderTheID_IsAnError`, `TestGCStore_Repack_SyncsBeforeItDeletes` and
`TestGCStore_Repack_Twice_LeavesOnePackAndNoStage` hold the rest.
