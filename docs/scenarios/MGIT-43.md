# MGIT-43: A database error while creating a branch is reported as itself

A user creates a branch and the local index cannot store it, for a reason other than the name being taken. Before this change `mgit` answered "branch already exists", which sent the user looking for a branch that was not there. It now returns the database's own error. A name that is taken still answers "branch already exists".

This covers one of the branch follow-ups on the ticket, so the ticket stays open.
