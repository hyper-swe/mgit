# The name check and dotted ticket ids

The pull-request text check compares whole tokens against a hashed list of
names. A dotted ticket id splits at its first dot, so its prefix and first
number form one token with the hyphen removed. When that token matched a
listed digest, text that named only a ticket failed the check.

## A ticket id with a listed prefix

Given `scripts/prtext/ticket-prefixes.txt` lists a prefix, when a title,
description, comment, review or board field carries that prefix, a hyphen and
a number with at least one dot, then the name check does not read the id.

The same token written on its own is still a hit, and so is a listed name
beside the id.

## What is still read

Given text in any other shape, the name check reads it as before:

- an id with no dot;
- an id whose prefix is not in the file, dotted or not;
- an id that is part of a longer token, such as one followed by a hyphen and
  a word.

So a name written as a word, a hyphen and a number is still a hit unless the
word is a listed prefix and the number has a dot.

## The prefix file

The file holds one prefix of 2 to 8 letters per line, and is read when the
check runs. A line of any other form makes the run report that nothing was
checked. A missing file, or one with no prefix, skips nothing.

## What does not change

The check for listed terms and the check for private addresses do not use the
prefix file.
