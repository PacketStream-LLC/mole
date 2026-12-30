#!/bin/sh
# Builds build/Mole.app for both kinds of Mac, with the mole CLI inside, and signs it.
#   apps/apple/MoleClient/make-app.sh && open build/Mole.app
# VERSION is what the app and its CLI say they are (default 0.0.0). MOLE_CLI_ROOT builds the CLI
# from another module's ./cmd/mole (see build-cli.sh).
# SIGN_IDENTITY is the certificate to sign with, by name. Without it the app is signed ad hoc: it
# never takes a certificate from the keychain on its own.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../.." && pwd)
# Unsigned from Xcode; signed below, the CLI first.
xcodebuild -project "$here/../Mole.xcodeproj" -scheme MoleClient -configuration Release \
  -destination 'generic/platform=macOS' -derivedDataPath "$root/build/xcode" -quiet \
  ONLY_ACTIVE_ARCH=NO ARCHS="arm64 x86_64" CODE_SIGNING_ALLOWED=NO MARKETING_VERSION="${VERSION:-0.0.0}" build
app="$root/build/Mole.app"
rm -rf "$app"
ditto "$root/build/xcode/Build/Products/Release/Mole.app" "$app"
id=$(plutil -extract CFBundleIdentifier raw "$app/Contents/Info.plist")
identity=${SIGN_IDENTITY:--}
echo "signing as: $identity"
# Notarization wants the hardened runtime and a secure timestamp.
case $identity in
"Developer ID Application:"*) set -- --options runtime --timestamp ;;
*) set -- ;;
esac
codesign --force "$@" --sign "$identity" --identifier "$id.cli" "$app/Contents/Helpers/mole"
codesign --force "$@" --sign "$identity" --identifier "$id" "$app"
echo "$app"
