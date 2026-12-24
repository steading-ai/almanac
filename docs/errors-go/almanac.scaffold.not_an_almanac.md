# Not inside an almanac

## What happened

`almanac generate` was run in a directory without `workflows/workflows.go`, or that file no longer has the `// almanac:register` line that new workflows go above.

## Why it matters

`generate` adds to an almanac that exists, and a workflow it could not register would never run. Nothing was written.

## What to do next

Run it in the directory `almanac new` made. If the marker line is gone, put `// almanac:register` back on a line of its own at the end of the list of models.
