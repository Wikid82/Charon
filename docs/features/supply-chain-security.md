---
title: Verified Builds
description: Signed Charon container images and a parts list (SBOM) you can check yourself
---

# Verified Builds

Know that the Charon you run is the one our build system made. Every Charon container image is digitally signed when it is built, so you can check that nobody changed it on the way to you. Each build also records a parts list (called an SBOM) that shows every software piece inside the image.

## What You Get

| What | Plain English | Where to find it |
| ---- | ------------- | ---------------- |
| **Signature** | A tamper seal. If the image changes, the seal no longer checks out. | Current Charon images on GitHub (`ghcr.io`) and Docker Hub |
| **Parts list (SBOM)** | An ingredient list for the image. Security scanners use it to find known problems in those parts. | Attached to images built after this change ships, and to GitHub Releases made after this change ships |
| **Build record (SLSA provenance)** | A record of where and how the image was built: on GitHub's automated build system, from this project's build workflow. | Images built after this change ships, on GitHub (`ghcr.io`) only. Not the Docker Hub copy, the nightly image, or older releases |

Older releases from `0.48.0` through `0.51.1` on GitHub have lost their signatures and cannot be checked. Use a newer release.

To check a build record on a release image built after this change ships, use the `gh` tool. Replace `X.Y.Z` with the version number:

```bash
gh attestation verify oci://ghcr.io/styxworks/charon:X.Y.Z --repo StyxWorks/charon \
  --signer-workflow StyxWorks/charon/.github/workflows/docker-build.yml \
  --predicate-type https://slsa.dev/provenance/v1
```

## How to Check

Follow the step-by-step guide to check an image or parts list yourself:

- [Supply Chain Security - User Guide](../guides/supply-chain-security-user-guide.md)

## Related

- [Back to Features](../features.md)
