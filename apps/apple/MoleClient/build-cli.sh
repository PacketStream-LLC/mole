#!/bin/sh
# Xcode's build phase: the mole CLI into the app's Helpers, one slice for each architecture being built.
# The app runs this CLI for everything mole does. Go must be installed.
# MOLE_CLI_ROOT is a Go module whose ./cmd/mole to build instead of this repository's, as a
# distribution of mole builds its own CLI into the app.
set -eu
PATH="$PATH:/usr/local/go/bin:/opt/homebrew/bin:/usr/local/bin"
cd "${MOLE_CLI_ROOT:-$SRCROOT/../..}"
slices=
for a in $ARCHS; do
  GOOS=darwin GOARCH=$(echo "$a" | sed s/x86_64/amd64/) CGO_ENABLED=0 go build -trimpath \
    -ldflags "-X github.com/PacketStream-LLC/mole/pkg/cli.Version=$MARKETING_VERSION" \
    -o "$DERIVED_FILE_DIR/mole-$a" ./cmd/mole
  slices="$slices $DERIVED_FILE_DIR/mole-$a"
done
mkdir -p "$BUILT_PRODUCTS_DIR/$CONTENTS_FOLDER_PATH/Helpers"
lipo -create $slices -output "$BUILT_PRODUCTS_DIR/$CONTENTS_FOLDER_PATH/Helpers/mole"
# Signed here, as Xcode signs only the app around it and refuses one with unsigned code inside.
if [ -n "${EXPANDED_CODE_SIGN_IDENTITY:-}" ]; then set -- --options runtime --sign "$EXPANDED_CODE_SIGN_IDENTITY"; else set -- --sign -; fi
codesign --force "$@" --identifier "$PRODUCT_BUNDLE_IDENTIFIER.cli" "$BUILT_PRODUCTS_DIR/$CONTENTS_FOLDER_PATH/Helpers/mole"
