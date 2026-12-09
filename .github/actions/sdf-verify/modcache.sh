#!/usr/bin/env bash
# Fills a module cache from one commit's go.mod, go.sum and go.work files.
#
# The commit is the protected base. Nothing here reads the working tree, so
# a head that adds a require is not downloaded into this cache. The caller
# passes the directory to sdf verify --go-mod-cache, and a check with no
# network gets it bound read-only. A go.sum that does not match the
# download is an error: go refuses the bits.
set -euo pipefail

repo="" commit="" cache=""
while [ $# -gt 0 ]; do
  case "$1" in
    --repo) repo="${2:-}"; shift 2 ;;
    --commit) commit="${2:-}"; shift 2 ;;
    --cache) cache="${2:-}"; shift 2 ;;
    *) echo "usage: modcache.sh --repo DIR --commit SHA --cache DIR" >&2; exit 2 ;;
  esac
done
if [ -z "$repo" ] || [ -z "$commit" ] || [ -z "$cache" ]; then
  echo "usage: modcache.sh --repo DIR --commit SHA --cache DIR" >&2
  exit 2
fi
case "$commit" in
  *[!0-9a-f]*) echo "modcache: commit is not a full id" >&2; exit 1 ;;
esac

parent_of() { # repo-relative path -> its directory, "." at the root
  case "$1" in
    */*) dirname "$1" ;;
    *) printf '.\n' ;;
  esac
}

has_blob() { # commit:path exists
  git -C "$repo" cat-file -e "$commit:$1" 2>/dev/null
}

# git ls-tree quotes a name that needs quoting. Such a path is not a module
# file a check builds, and writing it here would follow the quotes.
mods="$(git -C "$repo" ls-tree -r -z --name-only "$commit" | tr '\0' '\n' | grep -E '(^|/)go\.mod$' || true)"
[ -n "$mods" ] || exit 0

work="$(mktemp -d)"
# go mod download extracts into the cache, not here, but a failed download
# can still leave a file we cannot unlink. Make the snapshot writable first.
trap 'chmod -R u+w "$work" 2>/dev/null || true; rm -rf "$work"' EXIT
mkdir -p "$cache"

# Snapshot every module, then download. A directory that also has go.work is
# downloaded once, through the workspace, which fetches every module it uses.
while IFS= read -r rel; do
  [ -n "$rel" ] || continue
  parent="$(parent_of "$rel")"
  dir="$work/$parent"
  mkdir -p "$dir"
  git -C "$repo" show "$commit:$rel" >"$dir/go.mod"
  if [ "$parent" = "." ]; then
    sumrel="go.sum"
  else
    sumrel="$parent/go.sum"
  fi
  if has_blob "$sumrel"; then
    git -C "$repo" show "$commit:$sumrel" >"$dir/go.sum"
  fi
done <<<"$mods"

works="$(git -C "$repo" ls-tree -r -z --name-only "$commit" | tr '\0' '\n' | grep -E '(^|/)go\.work$' || true)"
if [ -n "$works" ]; then
  while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    parent="$(parent_of "$rel")"
    dir="$work/$parent"
    mkdir -p "$dir"
    git -C "$repo" show "$commit:$rel" >"$dir/go.work"
  done <<<"$works"
fi

find "$work" -name go.mod -print | while IFS= read -r gomod; do
  dir="$(dirname "$gomod")"
  if [ -f "$dir/go.work" ]; then
    continue
  fi
  (cd "$dir" && GOMODCACHE="$cache" GOFLAGS=-mod=readonly GOTOOLCHAIN=local go mod download)
done
if [ -n "$works" ]; then
  find "$work" -name go.work -print | while IFS= read -r gowork; do
    dir="$(dirname "$gowork")"
    (cd "$dir" && GOMODCACHE="$cache" GOFLAGS=-mod=readonly GOTOOLCHAIN=local go mod download)
  done
fi
