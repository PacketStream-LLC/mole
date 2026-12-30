#!/bin/sh
# Builds the Mac app for a release: signed with the team's Developer ID certificate, notarized
# and stapled, in build/release/Mole.dmg.
#   VERSION=0.3.1 apps/apple/MoleClient/release-app.sh
# TEAM is the Apple team that signs and notarizes (default: the one mole ships under).
# MOLE_CLI_ROOT builds the CLI from another module's ./cmd/mole (see build-cli.sh).
# The keychain must have that certificate. Apple notarizes it through the account signed in to
# Xcode (Settings > Accounts), or, where there is none, as in release.yml, through an App Store
# Connect team key: NOTARY_KEY (the .p8 file), NOTARY_KEY_ID and NOTARY_ISSUER_ID. Either must
# belong to TEAM: submitting through another team puts that team's account at risk.
set -eu
team=${TEAM:-NUP54B832L}
version=${VERSION:?set VERSION, as in VERSION=0.3.1}
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../.." && pwd)
out="$root/build/release"
rm -rf "$out"
mkdir -p "$out"

xcodebuild -project "$here/../Mole.xcodeproj" -scheme MoleClient -configuration Release \
  -destination 'generic/platform=macOS' -derivedDataPath "$root/build/xcode" \
  -archivePath "$out/Mole.xcarchive" -quiet \
  ONLY_ACTIVE_ARCH=NO ARCHS="arm64 x86_64" MARKETING_VERSION="$version" \
  CODE_SIGN_STYLE=Manual DEVELOPMENT_TEAM=$team CODE_SIGN_IDENTITY="Developer ID Application" archive

# Nothing leaves this Mac unless both the app and the CLI inside it are the team's.
app="$out/Mole.xcarchive/Products/Applications/Mole.app"
for code in "$app" "$app/Contents/Helpers/mole"; do
  codesign -dv "$code" 2>&1 | grep -qx "TeamIdentifier=$team" || {
    echo "$code is not signed by team $team" >&2
    exit 1
  }
done
identity=$(codesign -dvv "$app" 2>&1 | sed -n 's/^Authority=\(Developer ID Application: .*\)$/\1/p')

if [ -n "${NOTARY_KEY:-}" ]; then
  mkdir "$out/app"
  ditto "$app" "$out/app/Mole.app"
  ditto -c -k --keepParent "$app" "$out/Mole.zip"
  set -- --key "$NOTARY_KEY" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID"
  xcrun notarytool submit "$out/Mole.zip" "$@" --wait --timeout 30m > "$out/notary.log" || { cat "$out/notary.log" >&2; exit 1; }
  cat "$out/notary.log"
  # A rejected app has no ticket to staple; Apple's log says why.
  xcrun stapler staple "$out/app/Mole.app" || {
    xcrun notarytool log "$(sed -n 's/^ *id: //p' "$out/notary.log" | head -1)" "$@" >&2
    exit 1
  }
else
cat > "$out/upload.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>method</key><string>developer-id</string>
<key>destination</key><string>upload</string>
<key>teamID</key><string>$team</string>
<key>signingStyle</key><string>manual</string>
<key>signingCertificate</key><string>Developer ID Application</string>
</dict></plist>
PLIST
xcodebuild -exportArchive -archivePath "$out/Mole.xcarchive" \
  -exportOptionsPlist "$out/upload.plist" -exportPath "$out/upload"

# The notary service usually answers within a few minutes; give it half an hour.
echo "waiting for the notary service..."
n=0
until xcodebuild -exportNotarizedApp -archivePath "$out/Mole.xcarchive" -exportPath "$out/app" > "$out/notary.log" 2>&1; do
  n=$((n + 1))
  [ "$n" -lt 60 ] || { cat "$out/notary.log" >&2; exit 1; }
  sleep 30
done
fi
xcrun stapler validate "$out/app/Mole.app"

# The disk image: the app beside an Applications shortcut, over an arrow. Finder lays the window
# out, so this asks once for permission to control Finder. The image is signed; the ticket that
# Gatekeeper wants is the one stapled to the app in it.
mkdir -p "$out/dmg/.background"
ditto "$out/app/Mole.app" "$out/dmg/Mole.app"
ln -s /Applications "$out/dmg/Applications"
cp "$here/dmg-background.png" "$out/dmg/.background/background.png"
hdiutil create -quiet -volname Mole -srcfolder "$out/dmg" -format UDRW "$out/rw.dmg"
mount=$(hdiutil attach -readwrite -noverify -noautoopen "$out/rw.dmg" | sed -n 's|.*\(/Volumes/.*\)$|\1|p')
osascript - "$(basename "$mount")" <<'SCRIPT'
on run argv
  tell application "Finder"
    tell disk (item 1 of argv)
      open
      set current view of container window to icon view
      set toolbar visible of container window to false
      set statusbar visible of container window to false
      set bounds of container window to {200, 120, 740, 528}
      set opts to icon view options of container window
      set arrangement of opts to not arranged
      set icon size of opts to 128
      set background picture of opts to file ".background:background.png"
      set position of item "Mole.app" of container window to {140, 180}
      set position of item "Applications" of container window to {400, 180}
      close
      open
      update without registering applications
      delay 1
      close
    end tell
  end tell
end run
SCRIPT
sync
hdiutil detach -quiet "$mount"
hdiutil convert -quiet "$out/rw.dmg" -format UDZO -o "$out/Mole.dmg"
rm "$out/rw.dmg"
codesign --timestamp --sign "$identity" "$out/Mole.dmg"
echo "$out/Mole.dmg"
