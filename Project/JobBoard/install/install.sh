#!/bin/sh
set -eu

public_key='-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEedA6lvoX/JBHnoPTgFwJHY7D1BsM
PYPpNzGqQQuYDWgc4FNzUGgmLRUeE6a2rctGDOzqg+UCkLH/mr1E7zGieQ==
-----END PUBLIC KEY-----'
address="${JOBBOARD_DOWNLOAD_URL:-https://github.com/DevlynZion/Giraffe.JobBoard/releases/latest/download}"
address="${address%/}"
work=""
next=""

stop() {
  echo "install.sh: nothing was installed: $1" >&2
  exit 1
}

clean_up() {
  if [ -n "$work" ]; then rm -rf "$work"; fi
  if [ -n "$next" ]; then rm -f "$next"; fi
}

has() {
  command -v "$1" >/dev/null 2>&1
}

find_target() {
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) stop "this script is for macOS and Linux; use install.ps1 on Windows" ;;
  esac
  machine="$(uname -m)"
  if [ "$os" = darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then machine=arm64; fi
  case "$machine" in
    x86_64 | amd64) target="${os}_amd64" ;;
    aarch64 | arm64) target="${os}_arm64" ;;
    *) stop "there is no jobboard for the processor $machine" ;;
  esac
}

find_folder() {
  case "${JOBBOARD_HOME:-}" in
    "")
      if [ -z "${HOME:-}" ]; then stop "HOME is not set"; fi
      folder="$HOME/.local/bin"
      ;;
    /*) folder="$JOBBOARD_HOME/bin" ;;
    *) folder="$PWD/$JOBBOARD_HOME/bin" ;;
  esac
  program="$folder/jobboard"
  if [ -d "$program" ]; then stop "$program is a folder"; fi
}

check_tools() {
  if ! has openssl; then
    stop "openssl is needed to check the release. Install it with your package manager, for example: sudo apt install openssl, sudo dnf install openssl or brew install openssl; then run this script again"
  fi
  if ! has curl && ! has wget; then
    stop "curl or wget is needed to download the release"
  fi
}

download() {
  if has curl; then
    curl -fsSL -o "$work/$1" "$address/$1" || stop "$1 cannot be downloaded"
  else
    wget -q -O "$work/$1" "$address/$1" || stop "$1 cannot be downloaded"
  fi
}

check_signature() {
  printf '%s\n' "$public_key" >"$work/key.pem"
  tr -d '\r\n' <"$work/SHA256SUMS.sig" | openssl base64 -d -A >"$work/signature" 2>/dev/null || true
  openssl dgst -sha256 -verify "$work/key.pem" -signature "$work/signature" "$work/SHA256SUMS" >/dev/null 2>&1 ||
    stop "the signature of SHA256SUMS is not valid, so the release cannot be trusted"
}

find_archive() {
  named="$(tr -d '\r' <"$work/SHA256SUMS" | grep -E "^[0-9a-f]{64}  jobboard_[0-9A-Za-z.-]+_$target\.tar\.gz\$" || true)"
  sum="${named%%  *}"
  archive="${named#*  }"
  case "$archive" in
    "" | *" "*) stop "SHA256SUMS does not name one archive for $target" ;;
  esac
}

check_archive() {
  found="$(openssl dgst -sha256 <"$work/$archive" | sed 's/^.*[ =]//')"
  if [ "$found" != "$sum" ]; then
    stop "the checksum of $archive does not match, so the download is damaged or was changed"
  fi
}

unpack() {
  mkdir "$work/unpacked"
  tar -xzf "$work/$archive" -C "$work/unpacked" jobboard || stop "jobboard cannot be unpacked from $archive"
  unpacked="$work/unpacked/jobboard"
  if [ -L "$unpacked" ] || [ ! -f "$unpacked" ] || [ ! -s "$unpacked" ]; then stop "jobboard cannot be unpacked from $archive"; fi
}

put_in_place() {
  mkdir -p "$folder" || stop "$folder cannot be made"
  next="$program.new-$$"
  if ! cp "$unpacked" "$next" || ! chmod 755 "$next" || ! mv -f "$next" "$program"; then
    stop "$program cannot be written"
  fi
}

print_next_steps() {
  version="${archive#jobboard_}"
  echo "Installed jobboard ${version%%_*} as $program"
  case ":${PATH:-}:" in
    *":$folder:"*) ;;
    *)
      echo "$folder is not in your PATH. Add this line to the profile of your shell, such as ~/.profile, ~/.bashrc or ~/.zshrc, and open a new terminal:"
      echo "  export PATH=\"$folder:\$PATH\""
      ;;
  esac
  echo "Run \`jobboard init\` inside a repository"
}

main() {
  trap clean_up EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
  find_target
  find_folder
  check_tools
  work="$(mktemp -d)" || stop "a temporary folder cannot be made"
  download SHA256SUMS
  download SHA256SUMS.sig
  check_signature
  find_archive
  download "$archive"
  check_archive
  unpack
  put_in_place
  print_next_steps
}

main
