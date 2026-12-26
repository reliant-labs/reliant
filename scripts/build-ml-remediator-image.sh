#!/usr/bin/env bash
# Builds the forge-ml-remediator image: scripts/build-component-image.sh with that
# component, whose check, load and push modes it takes
# (task image:ml-remediator:check).
exec "$(dirname "$0")/build-component-image.sh" forge-ml-remediator "$@"
