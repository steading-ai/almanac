# The repository scope is not valid

## What happened

`ALMANAC_REPOS` is not a non-empty comma-separated list of `owner/repo` names.

## Why it matters

Almanac refuses to start rather than ignore an invalid scope and process repositories you did not select.

## What to do next

Set `ALMANAC_REPOS` to names such as `example/api,example/web`. Remove empty entries and include both the owner and repository in each name. Unset the variable to use `repos` from the config file, or the default scope if the file has no `repos` setting.
