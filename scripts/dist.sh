#!/bin/sh
# Called by make dist or make dist-check from the repository root.
set -eu

mode=$1
make_cmd=$2
case "$mode" in
    dist)
        case "${VERSION:-}" in
            ''|*[!0-9.]*) printf 'Set VERSION to a version such as 0.1.0\n' >&2; exit 2 ;;
        esac
        if ! printf '%s\n' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
            printf 'Set VERSION to a version such as 0.1.0\n' >&2
            exit 2
        fi
        case "${BUILD_NUMBER:-}" in
            ''|0*|*[!0-9]*) printf 'Set BUILD_NUMBER to a positive integer\n' >&2; exit 2 ;;
        esac
        output=build/Nono-Approver.zip
        ;;
    dist-check)
        output=build/Nono-Approver-local.zip
        ;;
    *) exit 2 ;;
esac

mkdir -p build
stage=$(mktemp -d build/dist.XXXXXXXX)
trap 'rm -rf "$stage"' EXIT
bundle="$stage/Nono Approver.app"
helper=Contents/MacOS/nono-commit-signer
archive="$stage/archive.zip"

"$make_cmd" app-bundle APP_BUNDLE="$bundle" GOOS=darwin GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=1
"$make_cmd" app-bundle APP_BUNDLE="$stage/intel.app" GOOS=darwin GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=1
for name in nono-approver nono-commit-signer; do
    xcrun lipo -create "$bundle/Contents/MacOS/$name" "$stage/intel.app/Contents/MacOS/$name" -output "$stage/$name"
    mv "$stage/$name" "$bundle/Contents/MacOS/$name"
done
if [ "$mode" = dist ]; then
    plutil -replace CFBundleShortVersionString -string "$VERSION" "$bundle/Contents/Info.plist"
    plutil -replace CFBundleVersion -string "$BUILD_NUMBER" "$bundle/Contents/Info.plist"
fi
codesign --force --options runtime --timestamp=none --sign - "$bundle/$helper"
codesign --force --options runtime --timestamp=none --sign - "$bundle"

ditto -c -k --keepParent "$bundle" "$archive"
ditto -x -k "$archive" "$stage/extracted"
extracted="$stage/extracted/Nono Approver.app"
plutil -lint "$extracted/Contents/Info.plist"
if [ "$mode" = dist ]; then
    test "$(plutil -extract CFBundleShortVersionString raw -o - "$extracted/Contents/Info.plist")" = "$VERSION"
    test "$(plutil -extract CFBundleVersion raw -o - "$extracted/Contents/Info.plist")" = "$BUILD_NUMBER"
fi
transport="$extracted/Contents/Resources/push-transport"
test "$(/usr/bin/git --git-dir="$transport" -c core.bare=true symbolic-ref HEAD)" = refs/heads/unused
codesign --verify --deep --strict "$extracted"
codesign --verify --strict "$extracted/$helper"
for executable in "$extracted/Contents/MacOS/nono-approver" "$extracted/$helper"; do
    test -x "$executable"
    architectures=$(xcrun lipo -archs "$executable")
    case "$architectures" in
        'arm64 x86_64'|'x86_64 arm64') ;;
        *) printf '%s: expected arm64 and x86_64, found %s\n' "$executable" "$architectures" >&2; exit 1 ;;
    esac
    for arch in arm64 x86_64; do
        signature=$(codesign -dvv --architecture "$arch" "$executable" 2>&1)
        printf '%s\n' "$signature" | grep -Eq 'flags=.*[(,]runtime[,)]'
        printf '%s\n' "$signature" | grep -qx 'Signature=adhoc'
    done
done
mv -f "$archive" "$output"
printf 'Verified %s\n' "$output"
