# 4. A module declares its own boundaries and tracker wrappers

## Status

Proposed.

## Context

`tools/hostilevet` keeps two lists in code: the packages that may import `hostile/reveal`, and the packages that may call a forge or a tracker ([ADR 3](0003-go-and-a-workflow-model.md)). Both name only this module's packages. An almanac in its own module can have good reasons to be on them. A tracker for a service Almanac does not know has to hand it the text of an issue, as `github` does. A tracker that routes work between two others, or refuses to file in a public repository, has to call the one it wraps. Neither could pass `hostilevet`, so such a module had to keep a list of findings to ignore.

## Decision

Two flags name a module's own packages:

```sh
go vet -vettool=bin/hostilevet \
  -hostilevet.boundaries=example.com/mine/pager \
  -hostilevet.wrappers=example.com/mine/routing,example.com/mine/wiring ./...
```

- A **boundary** may import `hostile/reveal`. Every other rule still applies to it.
- A **wrapper** holds an `effect.Tracker` that passes work on. Inside that tracker's own `File`, `Ask` and `Resolve`, it may call another tracker's. The type has to implement `effect.Tracker`, and it has to call the method, not keep it as a value. Only the runtime calls the outer method, so what it is given is what a run decided. The rest of the package may not write, and no declaration allows `Push` or `Attest`.

Packages match by whole import path, so a declaration does not cover the packages under it. Almanac's own packages are refused: the lists in `tools/hostilevet/taint` are still the only way to change what they may do. The flags belong in the script or CI job that runs the check, where adding a package is a reviewed change.

## Options rejected

- **A file at the module's root.** `go vet` caches a pass by its flags and the package's source. A package that passed would keep passing after its line was removed from the file.
- **A comment in the package it exempts.** It is easy to add beside the code it excuses, and no one place shows every exemption.
- **A module building its own `hostilevet` from an exported constructor.** Its lists would be Go code with a comment on each entry, like the ones here. It costs each module a command to maintain, for two lists of import paths.
- **Allowing every wrapper without a declaration.** A tracker's own method is only ever called by the runtime, so this would be close to safe. A wrapper can still change what it passes on, so a person should agree to each one.

## Consequences

`hostilevet` does not check what a wrapper passes on. One could file something other than what it was given, or file it somewhere else. Declaring a package accepts that, so its review should read those three methods. It also does not follow a function: a closure that writes, built in one of them and kept, can be called later by something other than the runtime. The same review covers that.
