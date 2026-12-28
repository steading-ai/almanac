# A name cannot be used

## What happened

`almanac new` or `almanac generate` was given a name that is not lowercase words joined by hyphens or underscores, such as `watch-things`.

## Why it matters

The name becomes a file, part of a Go identifier, a workflow's name and an event's kind. A name that cannot be all of them would make an almanac that does not build. Nothing was written.

## What to do next

Use lowercase letters and digits, starting with a letter, with hyphens between words. `new` takes a name, not a path: run it in the directory the almanac should go in.
