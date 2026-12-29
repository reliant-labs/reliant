#!/usr/bin/env bash
# Builds the forge-dbdrill image: scripts/build-component-image.sh with that
# component, whose check, load and push modes it takes
# (task image:dbdrill:check).
exec "$(dirname "$0")/build-component-image.sh" forge-dbdrill "$@"
