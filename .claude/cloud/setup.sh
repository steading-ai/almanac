#!/usr/bin/env bash
# Prepares a Claude Code cloud session to work in this repo: podman, then the
# tools mise.toml pins. The Steading cloud environment's setup script runs this
# as root in a fresh microVM. Safe to rerun.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

if ! command -v podman > /dev/null; then
  apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq podman
fi

# Stand alone: bootstrap mise when nothing else (the dotfiles install, say) has.
export PATH="$HOME/.local/bin:$PATH"
if ! command -v mise > /dev/null; then
  installer="$(mktemp)"
  curl -fsSL https://mise.run -o "$installer"
  (
    export MISE_VERSION=v2026.12.13 MISE_INSTALL_FROM_GITHUB=1
    sh "$installer"
  )
  rm -f "$installer"
fi

# Neither this install nor any later mise command in the session may rewrite the
# committed mise.lock (mise adds platform notes to it), so turn that off for good.
mise settings set lockfile false
mise trust --quiet
mise install

# Docker Hub answers anonymous pulls from a cloud machine's shared address with
# 429 now and then. Fetch what the tests need from Google's mirror of Hub's
# images and tag it as the Hub name, so the tests find it locally. Best effort:
# a miss falls back to pulling from Hub.
if command -v dockerd > /dev/null; then
  if ! docker info > /dev/null 2>&1; then
    setsid nohup dockerd > /dev/null 2>&1 &
    dockerd_pid=$!
    for _ in $(seq 30); do
      docker info > /dev/null 2>&1 && break
      sleep 1
    done
  fi
  mirror_pull() { # <name the tests use> <mirror reference>
    docker pull -q "$2" > /dev/null && docker tag "$2" "$1" || echo "setup: could not mirror $1"
  }
  # The tag testcontainers-modules' Postgres module starts.
  mirror_pull postgres:11-alpine mirror.gcr.io/library/postgres:11-alpine
  # Stop only the daemon started above, and wait for it, so the session's hook
  # does not find it half shut down.
  if [ -n "${dockerd_pid:-}" ]; then
    kill "$dockerd_pid"
    wait "$dockerd_pid" || true
  fi
fi
