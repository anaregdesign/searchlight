#!/usr/bin/env bash
set -euo pipefail

tools="$RUNNER_TEMP/kind-tools"
mkdir -p "$tools"
curl --fail --silent --show-error --location --retry 3 \
    https://github.com/kubernetes-sigs/kind/releases/download/v0.33.0/kind-linux-amd64 --output "$tools/kind"
curl --fail --silent --show-error --location --retry 3 \
    https://dl.k8s.io/release/v1.37.0/bin/linux/amd64/kubectl --output "$tools/kubectl"
printf '%s  %s\n' aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d "$tools/kind" \
    6129359f4e1f3848a5572ccb0b26cf28b8ca08cef38c95a765b2f64a2c961a2f "$tools/kubectl" | sha256sum --check
chmod 0755 "$tools/kind" "$tools/kubectl"
echo "$tools" >> "$GITHUB_PATH"
