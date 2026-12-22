#!/usr/bin/env bash
# Voices docs/showcase/demo-narration.md onto the demo videos, into lab/demo/narrated/. Needs podman or docker and
# network access; the script text goes to Microsoft's online speech service. VOICE picks another voice.
#   lab/demo/narrate.sh [video.mp4 ...]     no argument does every video in the script
set -euo pipefail
cd "$(dirname "$0")/../.."
engine=$(command -v podman >/dev/null && echo podman || echo docker)
$engine build -q -t envmgr-demo-narrate:local lab/demo/narrate >/dev/null
$engine run --rm -e VOICE="${VOICE:-}" -v "$PWD:/repo" envmgr-demo-narrate:local "$@"
