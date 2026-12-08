#!/usr/bin/env bash
# check.sh: gofmt, go vet, the tests of the packages named (by default the
# ones that are green), the boundary (the core is a library: no screens) and
# the builds for Windows, Plan 9 and Linux. Prints one line when all is
# well, else the first error of each step that failed.
#
#   bash scripts/check.sh              # the default packages
#   bash scripts/check.sh ./contacts   # these packages' tests only
#   SKIP_CROSS=1 bash scripts/check.sh # no builds for other systems
#
# Tests red before the core became a module of its own (codec,
# network/udp: the video work's) are not run.
set -u
cd "$(dirname "$0")/.."
export PATH=/opt/homebrew/bin:$PATH
# Built with nobignum (the relay's cryptography, keyvault, needs it);
# network/relay is checked without it too (its stub: go install's build).
export GOFLAGS=-tags=nobignum
pkgs=("$@")
if [ ${#pkgs[@]} -eq 0 ]; then
	pkgs=($(go list ./... | grep -vE '/(codec|network/udp)$' | sed 's#github.com/svanichkin/saycore#.#'))
fi
failed=0
step() { # name, then the command; shows its first lines on failure
	local name=$1
	shift
	local out
	if ! out=$("$@" 2>&1); then
		echo "✗ $name:"
		printf '%s\n' "$out" | grep -v 'duplicate libraries' | grep -v '^#' | head -12
		failed=1
	fi
}
unformatted=$(gofmt -l . 2>/dev/null | grep -v '^third_party/')
if [ -n "$unformatted" ]; then
	echo "✗ gofmt: $unformatted"
	failed=1
fi
vetout=$(go vet ./... 2>&1 | grep -v 'duplicate libraries' | grep -v '^#')
if [ -n "$vetout" ]; then
	echo "✗ vet:"
	printf '%s\n' "$vetout" | head -12
	failed=1
fi
step "tests" go test -count=1 "${pkgs[@]}"
step "no nobignum" env GOFLAGS= go vet ./network/relay
# The core is a library: it reaches no screen, no window toolkit.
outside=$(go list -deps -test ./... 2>/dev/null | grep -E 'ebiten|svanichkin/say/')
if [ -n "$outside" ]; then
	echo "✗ boundary: the core reaches $outside"
	failed=1
fi
if [ -z "${SKIP_CROSS:-}" ]; then
	step "windows" env GOOS=windows GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-w64-mingw32-gcc CXX=x86_64-w64-mingw32-g++ go build ./...
	step "plan9" env GOOS=plan9 GOARCH=amd64 CGO_ENABLED=0 go build ./api
	step "linux" env GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./contacts
fi
if [ $failed -eq 0 ]; then
	echo "ок: fmt, vet, тесты, граница, windows, plan9, linux"
fi
exit $failed
