# The database belongs to the Rust almanac

## What happened

`DATABASE_URL` points at a database the Rust almanac made. Almanac is now written in Go, and the Go binaries stopped without changing anything.

## Why it matters

The two versions use the same table names and can't share a database. Your Rust database is as it was, so the Rust binaries still run against it.

## What to do next

[Switch from the Rust almanac](https://almanac.stead.ing/docs/switching-from-rust/), or hand that page to your agent. To stay on Rust for now, put your Rust binaries back.
