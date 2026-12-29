#!/bin/sh
exec bash -s -- "$0" "$@" <<'HIGGS_INSTALL'
set +x
script=$1
shift
set -euo pipefail
umask 077
version=v0.4.0
repo=higgsfield-ai/higgs-weights-cli
fail() { printf 'higgs installer: %s\n' "$1" >&2; exit 1; }
case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "Supported systems are Linux and macOS." ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) fail "Supported architectures are amd64 and arm64." ;;
esac
asset="higgs-$os-$arch"
case "$asset" in
  higgs-darwin-arm64) expected=5276a04c5001b548938d5afd076de28ee4c4caaba4dcab083c4fa0eafc27efd5 ;;
  higgs-darwin-amd64) expected=56396532302df5e915380a5eb2be065cf345e4c14b4bb8c5da02a944300c4539 ;;
  higgs-linux-arm64) expected=7eb3bdd4ea04e99550c3b08ecb2e7d0326e75634762e9ba294351ba44edfed20 ;;
  higgs-linux-amd64) expected=5c642dd12768d5b1728b83f7d51f956b2d89860cc1fc4fb9b281830553c76801 ;;
esac
if command -v sha256sum >/dev/null; then
  checksum=(sha256sum)
elif command -v shasum >/dev/null; then
  checksum=(shasum -a 256)
else
  fail "Install sha256sum or shasum."
fi
digest() {
  local line
  line=$("${checksum[@]}" < "$1") || return 1
  printf '%s' "${line%% *}"
}
dir="$HOME/.local/bin"
target="$dir/higgs"
marker="$dir/.higgs-weights.sha256"
[[ "$HOME" = /* ]] || fail "HOME must be an absolute path."
mkdir -p "$dir"
[[ ! -L "$target" && ! -L "$marker" ]] || fail "Refusing to overwrite a symlink."
[[ ! -e "$marker" || -f "$marker" ]] || fail "Invalid installation record."
complete() {
  printf 'Installed higgs %s at %s\n' "$version" "$target"
  case ":$PATH:" in
    *":$dir:"*) ;;
    *) printf '%s\n' 'export PATH="$HOME/.local/bin:$PATH"' ;;
  esac
}
old=''
if [[ -e "$target" ]]; then
  [[ -f "$target" ]] || fail "Another higgs exists at $target."
  old=$(digest "$target")
  if [[ "$old" = "$expected" && -x "$target" ]]; then
    complete
    exit 0
  fi
  [[ -f "$marker" && "$old" = "$(cat "$marker")" ]] || fail "Unknown or modified higgs at $target. Move it first."
fi
temporary=$(mktemp -d "$dir/.higgs-install.XXXXXXXX")
trap 'rm -rf "$temporary"' EXIT
trap 'exit 130' INT TERM HUP
binary="$temporary/higgs"
if [[ ${1:-} = --offline && $# = 1 ]]; then
  cp "$(dirname "$script")/$asset" "$binary"
elif [[ $# != 0 ]]; then
  fail "Usage: bash install.sh [--offline]"
else
  curl -qfsSL --proto '=https' --proto-redir '=https' --max-redirs 5 --retry 3 \
    -o "$binary" "https://github.com/$repo/releases/download/$version/$asset"
fi
[[ "$(digest "$binary")" = "$expected" ]] || fail "SHA-256 mismatch. Installation cancelled."
chmod 755 "$binary"
[[ "$("$binary" --version)" = "higgs $version" ]] || fail "Version mismatch."
printf '%s\n' "$expected" > "$temporary/checksum"
if [[ -n "$old" ]]; then
  [[ -f "$target" && ! -L "$target" && "$(digest "$target")" = "$old" ]] || fail "Installation changed. Retry."
  mv -f "$binary" "$target"
else
  ln "$binary" "$target" || fail "Could not install safely."
fi
mv -f "$temporary/checksum" "$marker"
complete
HIGGS_INSTALL
