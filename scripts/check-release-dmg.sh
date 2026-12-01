#!/bin/bash
# Verify the installed payload, including files produced by actool and the linker's SDK.
set -euo pipefail
image=$1
archs=$2
sdk=$3
version=$4
volume=$(mktemp -d)
cleanup() { hdiutil detach "$volume" -quiet && rmdir "$volume"; }
hdiutil attach -readonly -nobrowse -mountpoint "$volume" "$image" -quiet
trap cleanup EXIT

contents="$volume/DJOneHub.app/Contents"
plist="$contents/Info.plist"
read_key() { /usr/libexec/PlistBuddy -c "Print :$1" "$plist"; }
[[ "$(read_key CFBundleShortVersionString)" == "$version" ]]
[[ "$(read_key LSMinimumSystemVersion)" == 13.0 ]]
[[ "$(read_key DJOneHubReleaseRepository)" == "$GITHUB_REPOSITORY" ]]
[[ "$(read_key DTSDKName)" == "macosx$sdk" ]]
[[ "$(read_key CFBundleIconName)" == AppIcon ]]
icon_file=$(read_key CFBundleIconFile)
[[ "${icon_file%.icns}" == AppIcon ]]
icon="$contents/Resources/AppIcon.icns"
[[ -s "$icon" && -s "$contents/Resources/Assets.car" ]]
[[ ! -d "$contents/Resources/AppIcon.icon" ]]
[[ "$(sips -g format "$icon" | awk '/format:/ {print $2}')" == icns ]]
[[ "$(readlink "$volume/Applications")" == /Applications ]]
binary="$contents/MacOS/DJOneHub"
actual=$(lipo -archs "$binary" | tr ' ' '\n' | sort | xargs)
expected=$(printf '%s\n' $archs | sort | xargs)
[[ "$actual" == "$expected" ]]
for architecture in $archs; do
  load_command=$(xcrun vtool -arch "$architecture" -show-build "$binary")
  [[ "$(awk '$1 == "sdk" {print $2}' <<< "$load_command")" == "$sdk" ]]
  [[ "$(awk '$1 == "minos" {print $2}' <<< "$load_command")" == 13.0 ]]
done
codesign --verify --deep --strict --all-architectures "$volume/DJOneHub.app"
echo "Verified $image: $actual, SDK $sdk, minimum 13.0, compiled AppIcon, signature and update channel."
