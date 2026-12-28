# There is no clone to build against

## What happened

`almanac new` could not find the clone of Almanac that the new almanac should build against. The clone it was built from has moved, or it was built without recording the path, or `--library` names something else.

## Why it matters

Almanac is not published as a versioned module yet, so a new almanac's `go.mod` points at a clone. Without one it would not build. Nothing was written.

## What to do next

Pass the root of a clone, the directory that holds its `go.mod`, with `--library`.
