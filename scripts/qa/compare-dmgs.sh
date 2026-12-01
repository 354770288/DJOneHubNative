#!/bin/bash
# Run only on a clean disposable GitHub-hosted desktop. Preserve existing installations.
set -euo pipefail
app=/Applications/DJOneHub.app
volume=/Volumes/DJOneHub
[[ "$GITHUB_ACTIONS" == true && ! -e "$app" && ! -e "$volume" ]]
mkdir -p evidence
xcrun swiftc scripts/qa/appearance.swift -o "$RUNNER_TEMP/appearance"
probe="$RUNNER_TEMP/appearance"
sw_vers
uname -m
defaults delete -g AppleInterfaceStyle 2>/dev/null || true
defaults write -g AppleLanguages -array zh-Hans en
defaults write com.djonehub.native autoLaunchConfigured -bool true
defaults write com.djonehub.native updateAutoCheck -bool false
defaults write com.djonehub.native silentLaunch -bool false
capture() {
  local output=$1 owner=$2 title=$3 id
  if [[ -n "$title" ]]; then id=$("$probe" window "$owner" "$title") || return 0
  else id=$("$probe" window "$owner") || return 0; fi
  if ! screencapture -x -o -l "$id" "$output"; then echo "Window capture unavailable: $owner $title"; fi
}
for v in 0.1.2 0.1.4 0.1.5; do
  file="DJOneHub-v$v-arm64.dmg"
  if [[ "$v" == 0.1.5 ]]; then
    for attempt in {1..60}; do
      if gh release view "v$v" -R "$GITHUB_REPOSITORY" >/dev/null 2>&1; then break; fi
      sleep 30
    done
  fi
  download() {
    local name=$1 digest
    curl -fLsS --retry 4 --retry-all-errors -o "$RUNNER_TEMP/$name" "https://github.com/$GITHUB_REPOSITORY/releases/download/v$v/$name?qa=${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT}"
    digest=$(gh api "repos/$GITHUB_REPOSITORY/releases/tags/v$v" --jq ".assets[] | select(.name==\"$name\") | .digest")
    echo "${digest#sha256:}  $RUNNER_TEMP/$name" | shasum -a 256 -c -
  }
  dmg="$RUNNER_TEMP/$file"
  download "$file"
  out="evidence/v$v"
  mkdir -p "$out"
  hdiutil attach -readonly -nobrowse -mountpoint "$volume" "$dmg" -quiet
  "$probe" icon "$dmg" "$out/dmg-file.png"
  "$probe" icon "$volume" "$out/volume.png"
  "$probe" icon "$volume/DJOneHub.app" "$out/installer-app.png"
  ls -la "$volume"
  GetFileInfo -a "$dmg" || true
  GetFileInfo -a "$volume" || true
  open "$volume" || true
  sleep 2
  capture "$out/finder-installer.png" Finder DJOneHub
  ditto "$volume/DJOneHub.app" "$app"
  codesign --verify --deep --strict "$app"
  /usr/libexec/PlistBuddy -c 'Print :DTSDKName' "$app/Contents/Info.plist"
  xcrun vtool -show-build "$app/Contents/MacOS/DJOneHub"
  icon="$app/Contents/Resources/AppIcon.icns"
  if [[ -f "$icon" ]]; then shasum -a 256 "$icon"; fi
  assets="$app/Contents/Resources/Assets.car"
  xcrun assetutil --info "$assets" > "$out/assets.json"
  "$probe" icon "$app" "$out/installed-app.png"
  # On Intel, record Finder for the actual ARM DMG, then run its universal sibling.
  if [[ "$(uname -m)" == x86_64 ]]; then
    hdiutil detach "$volume" -quiet
    universal="DJOneHub-v$v.dmg"
    download "$universal"
    hdiutil attach -readonly -nobrowse -mountpoint "$volume" "$RUNNER_TEMP/$universal" -quiet
    rm -r "$app"
    ditto "$volume/DJOneHub.app" "$app"
    codesign --verify --deep --strict "$app"
    echo "Running universal release on Intel" | tee "$out/runtime-architecture.txt"
  fi
  open -R "$app" || true
  sleep 2
  capture "$out/finder-applications.png" Finder ""
  if open -n "$app"; then
    sleep 5
    if "$probe" running "$out/running-app.png" | tee "$out/running.txt"; then
      capture "$out/window.png" DJOneHub ""
    else
      echo "::warning::No running test application for $v"
    fi
  fi
  "$probe" quit
  for attempt in {1..15}; do pgrep -x DJOneHub >/dev/null || break; sleep 1; done
  if pgrep -x DJOneHub >/dev/null; then echo "Test app did not quit"; exit 1; fi
  # Only this job's pristine /Applications copy is ever removed.
  rm -r "$app"
  hdiutil detach "$volume" -quiet
done
