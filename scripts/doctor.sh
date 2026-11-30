#!/usr/bin/env bash
# Checks the tools `make test` and `make psp` need, and says how to fix what
# is missing. Exit status 1 if `make test` cannot run.
set -u
fail=0
ok()   { printf '  ok    %s\n' "$1"; }
warn() { printf '  warn  %s\n        %s\n' "$1" "$2"; }
bad()  { printf '  FAIL  %s\n        %s\n' "$1" "$2"; fail=1; }

echo "make test:"
if command -v go >/dev/null; then
  v=$(go env GOVERSION 2>/dev/null | sed 's/^go//')
  major=${v%%.*}; rest=${v#*.}; minor=${rest%%.*}
  if [ "${major:-0}" -gt 1 ] || { [ "${major:-0}" -eq 1 ] && [ "${minor:-0}" -ge 25 ]; }; then ok "go $v"
  else bad "go $v" "Go 1.25 or newer is required (go.mod)."; fi
else bad "go" "Install Go 1.25+: https://go.dev/dl/"; fi
if command -v cc >/dev/null; then ok "cc ($(cc --version 2>/dev/null | head -1))"
else bad "cc" "Install a C compiler (Xcode command line tools on macOS, build-essential on Debian/Ubuntu)."; fi
if command -v bash >/dev/null; then ok "bash"
else warn "bash" "The C TERM test's TAB-completion check is skipped without bash."; fi
if [ "$(go env GOSUMDB 2>/dev/null)" = "off" ]; then
  warn "GOSUMDB=off" "Fine for building; use GOSUMDB=sum.golang.org when changing dependencies."
fi

echo "make psp:"
if command -v docker >/dev/null; then
  if docker info >/dev/null 2>&1; then
    ok "docker daemon"
    if docker image inspect pspdev/pspdev >/dev/null 2>&1; then ok "pspdev/pspdev image"
    else warn "pspdev/pspdev image" "First 'make psp' pulls it (about 1 GB): docker pull --platform linux/amd64 pspdev/pspdev"; fi
  else
    warn "docker daemon not running" "Start Docker Desktop (macOS), or 'sudo dockerd &' in a Linux sandbox."
  fi
else warn "docker" "Needed only for 'make psp'. Or put the pspdev toolchain on PATH and run 'make' in psp/."; fi

echo "optional:"
if command -v python3 >/dev/null; then ok "python3 (tools/font/mkfont.py)"
else warn "python3" "Only needed to regenerate the font."; fi

exit $fail
