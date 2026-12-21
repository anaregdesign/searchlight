#!/usr/bin/env bash
set -euo pipefail

archive=helm-v4.3.3-linux-amd64.tar.gz
curl --fail --silent --show-error --location --retry 3 \
    --output "$RUNNER_TEMP/$archive" "https://get.helm.sh/$archive"
printf '%s  %s\n' 6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656 \
    "$RUNNER_TEMP/$archive" | sha256sum --check
tar -xzf "$RUNNER_TEMP/$archive" -C "$RUNNER_TEMP" linux-amd64/helm
echo "$RUNNER_TEMP/linux-amd64" >> "$GITHUB_PATH"
