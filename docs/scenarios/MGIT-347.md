# MGIT-347: two more cases for the merge conflict scan

## What happens

The scan that looks for conflicting paths reads three commits: the base and the two sides. Each one must be read in full, or the scan reports an error.

Until now a test pinned this for one side only. Two more cases pin it for the base and for the right side.

## How it is checked

With the check for one of the three commits removed, the case for that commit fails.

This change adds tests only.
