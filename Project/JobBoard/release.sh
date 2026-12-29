#!/usr/bin/env bash
set -euo pipefail

module_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$module_dir/../.." && pwd)"
cd "$repo_root"

goreleaser_version="2.20.6"
syft_version="1.57.2"
cosign_version="3.1.6"
goreleaser_install="go install github.com/goreleaser/goreleaser/v2@v$goreleaser_version"
syft_install="go install github.com/anchore/syft/cmd/syft@v$syft_version"
cosign_install="go install github.com/sigstore/cosign/v3/cmd/cosign@v$cosign_version"
status_context="ci/local"
config_script="$repo_root/.claude/skills/git-workflow/scripts/workflow-config.sh"
public_key="Project/JobBoard/release/jobboard.pub"
out_dir="Build/JobBoard/release"
install_scripts=(Project/JobBoard/install/install.ps1 Project/JobBoard/install/install.sh)

usage() {
  echo "usage: release.sh --snapshot"
  echo "       release.sh <version>"
  echo "  --snapshot  build the archives, the SBOM and SHA256SUMS in $out_dir, with the install scripts;"
  echo "              no tag, signature or upload"
  echo "  <version>   build, sign and upload tag v<version> as a draft GitHub release, e.g. release.sh 1.2.0;"
  echo "              COSIGN_KEY names the private key file (Document/Releasing.md)"
}

refuse() {
  echo "release.sh: $1" >&2
  shift
  if [ "$#" -gt 0 ]; then printf '  %s\n' "$@" >&2; fi
  exit 1
}

if [ "$#" -ne 1 ]; then
  usage >&2
  exit 2
fi
snapshot=0
version=""
case "$1" in
  --snapshot) snapshot=1 ;;
  -h | --help) usage; exit 0 ;;
  -*) echo "release.sh: unknown argument: $1" >&2; usage >&2; exit 2 ;;
  *) version="$1" ;;
esac
number='(0|[1-9][0-9]*)'
if [ "$snapshot" = 0 ] && ! [[ "$version" =~ ^$number\.$number\.$number(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]]; then
  echo "release.sh: '$version' is not a version such as 1.2.0 or 1.2.0-rc.1 (without a leading v)" >&2
  exit 2
fi
tag="v$version"

require_tool() {
  local name="$1" program="$2" version_argument="$3" wanted="$4" install="$5" path found
  path="$(command -v "$program" || true)"
  if [ -z "$path" ]; then
    refuse "$name is not installed. Install v$wanted:" "$install"
  fi
  found="$("$program" "$version_argument" 2>/dev/null | tr -d '\r' | sed -nE 's/^(Git)?Version: *v?([0-9]+\.[0-9]+\.[0-9]+[^ ]*).*/\2/p' | head -n 1 || true)"
  if [ -z "$found" ]; then
    found="$(go version -m "$path" 2>/dev/null | tr -d '\r' | sed -nE 's/^[[:space:]]+mod[[:space:]]+[^[:space:]]+[[:space:]]+v([^[:space:]]+).*/\1/p' | head -n 1 || true)"
  fi
  if [ "$found" != "$wanted" ]; then
    refuse "$name is ${found:-an unknown version}, but v$wanted is required. Install it:" "$install"
  fi
}

check_build_tools() {
  require_tool goreleaser goreleaser --version "$goreleaser_version" "$goreleaser_install"
  require_tool syft syft version "$syft_version" "$syft_install"
}

cosign="cosign"
check_release_tools() {
  if ! command -v cosign >/dev/null 2>&1 && command -v cosign-windows-amd64 >/dev/null 2>&1; then
    cosign="cosign-windows-amd64"
  fi
  require_tool cosign "$cosign" version "$cosign_version" "$cosign_install"
  if ! command -v gh >/dev/null 2>&1; then
    refuse "the GitHub CLI (gh) is not installed. Get it from https://cli.github.com and sign in with: gh auth login"
  fi
}

check_keys() {
  local key_dir key_repo
  if ! git cat-file -e "HEAD:$public_key" 2>/dev/null; then
    refuse "the public key $public_key is not committed; see Document/Releasing.md"
  fi
  if [ -z "${COSIGN_KEY:-}" ]; then
    refuse "COSIGN_KEY is not set; it must name the file with the private signing key"
  fi
  if [ ! -f "$COSIGN_KEY" ] || [ ! -r "$COSIGN_KEY" ]; then
    refuse "COSIGN_KEY does not name a readable file"
  fi
  key_dir="$(cd "$(dirname "$COSIGN_KEY")" && pwd)"
  key_repo="$(git -C "$key_dir" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)"
  if [ -n "$key_repo" ] && [ "$key_repo" = "$(git rev-parse --path-format=absolute --git-common-dir)" ]; then
    refuse "the private key is inside this repository; move it to a folder outside it"
  fi
}

sha=""
check_tag() {
  local local_commit remote_refs remote_commit
  if [ -n "$(git status --porcelain)" ]; then
    refuse "the working tree has uncommitted changes"
  fi
  sha="$(git rev-parse HEAD)"
  local_commit="$(git rev-parse --verify --quiet "refs/tags/$tag^{commit}" || true)"
  if [ -z "$local_commit" ]; then
    refuse "there is no tag $tag; see Document/Releasing.md"
  fi
  if [ "$local_commit" != "$sha" ]; then
    refuse "HEAD $sha is not the tag $tag ($local_commit); check out the tag"
  fi
  if ! remote_refs="$(git ls-remote origin "refs/tags/$tag" "refs/tags/$tag^{}")"; then
    refuse "could not read the tags of origin"
  fi
  remote_commit="$(printf '%s\n' "$remote_refs" | sed -nE 's/^([0-9a-f]+)[[:space:]].*\^\{\}$/\1/p')"
  if [ -z "$remote_commit" ]; then
    remote_commit="$(printf '%s\n' "$remote_refs" | cut -f1)"
  fi
  if [ -z "$remote_commit" ]; then
    refuse "the tag $tag is not on origin; push it with: git push origin $tag"
  fi
  if [ "$remote_commit" != "$sha" ]; then
    refuse "the tag $tag on origin is $remote_commit, not HEAD $sha"
  fi
}

repo=""
check_github() {
  local state answer
  repo="$(bash "$config_script" get REPO 2>/dev/null || true)"
  if [ -z "$repo" ]; then
    refuse "REPO is not set in .claude/workflow.conf"
  fi
  if ! state="$(gh api "repos/$repo/commits/$sha/status?per_page=100" \
    --jq "[.statuses[] | select(.context == \"$status_context\") | .state][0] // \"\"")"; then
    refuse "could not read the $status_context status of $sha from GitHub"
  fi
  state="$(printf '%s' "$state" | tr -d '\r')"
  if [ "$state" != "success" ]; then
    refuse "HEAD $sha has no $status_context success (it is ${state:-missing}); on the pushed branch, run: Project/JobBoard/ci.sh --post-status"
  fi
  if answer="$(gh release view "$tag" --repo "$repo" --json url --jq .url 2>&1)"; then
    refuse "there already is a release or draft for $tag: $answer" "Delete a draft you want to replace: gh release delete $tag --repo $repo"
  fi
  case "$answer" in
    *"release not found"*) ;;
    *) refuse "could not check whether $tag already has a release: $answer" ;;
  esac
}

add_install_scripts() {
  cp "${install_scripts[@]}" "$out_dir/"
}

verify_signature() {
  "$cosign" verify-blob --key "$public_key" --signature "$out_dir/SHA256SUMS.sig" \
    --insecure-ignore-tlog=true "$out_dir/SHA256SUMS"
}

sign_checksums() {
  echo "Signing SHA256SUMS; cosign asks for the password of the private key."
  "$cosign" sign-blob --key "$COSIGN_KEY" --output-signature "$out_dir/SHA256SUMS.sig" --yes \
    --tlog-upload=false --use-signing-config=false --new-bundle-format=false "$out_dir/SHA256SUMS" ||
    refuse "signing SHA256SUMS failed; nothing was uploaded"
  verify_signature ||
    refuse "the signature does not match $public_key; nothing was uploaded"
}

upload_draft() {
  local files=() options=() name
  while read -r _ name; do
    if [ ! -f "$out_dir/$name" ]; then
      refuse "SHA256SUMS names $name, which is not in $out_dir; nothing was uploaded"
    fi
    files+=("$out_dir/$name")
  done < <(tr -d '\r' <"$out_dir/SHA256SUMS")
  files+=("$out_dir/SHA256SUMS" "$out_dir/SHA256SUMS.sig")
  case "$version" in *-*) options+=(--prerelease) ;; esac
  gh release create "$tag" --repo "$repo" --draft --verify-tag --title "$tag" --generate-notes \
    ${options[@]+"${options[@]}"} "${files[@]}" ||
    refuse "the upload failed; if a draft for $tag was left on GitHub, delete it before you run this again"
}

if [ "$snapshot" = 1 ]; then
  check_build_tools
  goreleaser release --snapshot --clean
  add_install_scripts
  echo "Snapshot in $out_dir"
  exit 0
fi

check_build_tools
check_release_tools
check_tag
check_keys
check_github
GORELEASER_CURRENT_TAG="$tag" goreleaser release --clean --skip=publish,announce
add_install_scripts
sign_checksums
upload_draft
echo "Uploaded the draft release $tag. Check it on GitHub and publish it there by hand."
