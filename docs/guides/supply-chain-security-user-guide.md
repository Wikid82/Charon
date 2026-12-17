# Supply Chain Security - User Guide

This guide shows you how to check that a Charon container image is the one our build system made, and how to read its parts list (SBOM).

You do not need to be a developer to follow it. Copy each command into a terminal, press Enter, and compare what you see with the "Expected result" under it.

---

## Words You Will See

- **Terminal**: the black-and-white text window on your computer. On Linux it is often called "Terminal"; on Windows, use WSL (Windows Subsystem for Linux).
- **Signature**: a digital seal made during the build. It works like a wax seal on a letter: if someone changes the letter, the seal no longer matches.
- **Cosign**: the free tool that checks signatures. Think of it as the seal inspector.
- **Identity**: the name on the seal, showing which automated build made the image. Charon's identity is written with capital letters (`StyxWorks/charon`). Copy it exactly. A lowercase version will fail on purpose.
- **SBOM** (parts list): a list of every software part inside the image, like the ingredient list on a food package.
- **Build record** (provenance): a note from the build system saying where and how the image was made, like a factory label on a product.
- **Image tag**: the label on the image, such as `latest` or `0.51.11`. Version tags have no `v` in front (use `0.51.11`, not `v0.51.11`).

---

## Step 1: Install the Checking Tool (One Time)

These steps install Cosign version `3.1.6` on Linux (64-bit Intel or AMD). The checksum step confirms the download was not damaged or swapped.

```bash
COSIGN_VERSION=v3.1.6
curl -sSfLO "https://github.com/sigstore/cosign/releases/download/${COSIGN_VERSION}/cosign-linux-amd64"
curl -sSfLO "https://github.com/sigstore/cosign/releases/download/${COSIGN_VERSION}/cosign_checksums.txt"
grep ' cosign-linux-amd64$' cosign_checksums.txt | sha256sum -c -
sudo install -m 0755 cosign-linux-amd64 /usr/local/bin/cosign
cosign version
```

**Expected result:**

- The checksum line ends in `cosign-linux-amd64: OK`.
- The last command prints a block of text that includes `GitVersion: v3.1.6`.

If the checksum line says `FAILED`, stop and do not continue. Download the files again.

On macOS or Windows, download the Cosign `v3.1.6` file for your system from <https://github.com/sigstore/cosign/releases/tag/v3.1.6> and check it against `cosign_checksums.txt` the same way. The commands in Step 2 onward are the same on every system.

You also need the GitHub command-line tool (`gh`) for Step 4. Install it from <https://cli.github.com/>.

---

## Step 2: Check a Charon Image

Replace `latest` below with a version number if you want a specific release. Images from before the move use the old name; see [Images From Before the Move](#images-from-before-the-move).

```bash
cosign verify ghcr.io/styxworks/charon:latest \
  --certificate-identity='https://github.com/StyxWorks/charon/.github/workflows/docker-build.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'
```

**Expected result:** The text starts with `Verification for ghcr.io/styxworks/charon:latest --` and then lists three checks. Each check is marked as passed. A long block of text in square brackets follows; you can ignore it.

```text
Verification for ghcr.io/styxworks/charon:latest --
The following checks were performed on each of these signatures:
  - The cosign claims were validated
  - Existence of the claims in the transparency log was verified offline
  - The code-signing certificate was verified using trusted certificate authority certificates
```

The same check works for the Docker Hub copy. Replace `ghcr.io/styxworks/charon` with `docker.io/styxworks/charon`.

### Which Command for Which Image

| Image you use | Identity line to use |
| --- | --- |
| `latest` or a version released after the move | `--certificate-identity='https://github.com/StyxWorks/charon/.github/workflows/docker-build.yml@refs/heads/main'` |
| `nightly` (the daily test build) | Use the command below instead |

For `nightly`, use this command. It replaces the first line of the check in Step 2 and keeps the same `--certificate-oidc-issuer` line.

```bash
cosign verify ghcr.io/styxworks/charon:nightly \
  --certificate-identity-regexp='^https://github\.com/StyxWorks/charon/\.github/workflows/nightly-build\.yml@refs/heads/(main|nightly)$' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'
```

### If Something Goes Wrong

| What you see | What it means | What to do |
| --- | --- | --- |
| `cosign: command not found` | The tool is not installed or not on your path. | Repeat Step 1. |
| `no signatures found` | This version has no seal. Older releases `0.48.0` to `0.51.1` on GitHub lost their seals during a cleanup problem. | Use a newer version, such as `latest`, or an image from before the move (see below). |
| `no matching CertificateIdentity found` | The identity text does not match exactly. Capital letters count. | Copy the identity from the table above. |
| `--certificate-identity or --certificate-identity-regexp is required` | You left out the identity line. | Add the identity line from the table above. |
| `MANIFEST_UNKNOWN` or `not found` | The tag does not exist. | Check the tag has no `v` in front. |

**Do not use the image if the check fails.** Download the image again, or pick another version.

---

### Images From Before the Move

Images released before the move were signed under the old name and the old identity. Use this command only for those older images:

```bash
cosign verify ghcr.io/wikid82/charon:0.51.11 \
  --certificate-identity='https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'
```

Replace `0.51.11` with the older version you use. Newer images use the `StyxWorks/charon` identity from Step 2.

---

## Step 2b: Check the Build Record (Newer Images Only)

The build record shows where the image was made. Only images built after this change ships have one, on the GitHub copy (`ghcr.io`). Older versions, including `0.51.11`, do not, and that is expected.

Replace `X.Y.Z` with a version released after this change ships.

```bash
cosign verify-attestation --type slsaprovenance1 \
  --certificate-identity='https://github.com/StyxWorks/charon/.github/workflows/docker-build.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com' \
  ghcr.io/styxworks/charon:X.Y.Z
```

**Expected result:** The command ends without an error. It may print a long block of text; you can ignore it.

If the command reports that no matching attestation was found, the version is older than the build record. Pick a newer version.

### Another Way: Use GitHub's Check

This needs the `gh` tool from Step 1.

```bash
gh attestation verify oci://ghcr.io/styxworks/charon:X.Y.Z \
  --repo StyxWorks/charon \
  --signer-workflow StyxWorks/charon/.github/workflows/docker-build.yml \
  --predicate-type https://slsa.dev/provenance/v1
```

**Expected result:** The command ends without an error message. It does not save a file.

---

## Step 3: Read the Parts List (SBOM) from the Image

This saves the parts list to a file called `charon-sbom.cdx.json`. It works for the GitHub copy (`ghcr.io`) of version `latest`. Use the same version as in Step 2. Docker Hub copies only have a parts list once they are built after this change ships.

```bash
cosign verify-attestation --type cyclonedx \
  --certificate-identity='https://github.com/StyxWorks/charon/.github/workflows/docker-build.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com' \
  ghcr.io/styxworks/charon:latest \
  | head -n 1 | jq -r .payload | base64 -d | jq .predicate > charon-sbom.cdx.json
```

**Expected result:** Cosign prints a short verification note on the screen (stderr). It lists the checks that passed, and it is not part of the saved file. The saved file `charon-sbom.cdx.json` holds only the SBOM. If verification fails, Cosign prints an error instead and the file stays empty. Then run this to see a summary:

```bash
jq -r '"Format: \(.bomFormat) \(.specVersion)  Parts: \(.components | length)"' charon-sbom.cdx.json
```

It prints one line like `Format: CycloneDX 1.7  Parts: 1727`. The exact number changes between versions.

This command needs the `jq` tool. Install it with your package manager (for example `sudo apt install jq`).

### Another Way: Use GitHub's Check

If the first method does not work, GitHub keeps its own copy of the check. This needs the `gh` tool from Step 1.

```bash
gh attestation verify oci://ghcr.io/styxworks/charon:latest \
  --repo StyxWorks/charon \
  --signer-workflow StyxWorks/charon/.github/workflows/docker-build.yml \
  --predicate-type https://cyclonedx.org/bom
```

**Expected result:** The command ends without an error. It does not save a file.

---

## Step 4: Check a Release Parts List (Newer Releases Only)

Each new GitHub Release will include a signed parts list file. Releases made before this change do not have one.

Replace `X.Y.Z` with the version number (for example `0.52.0`).

```bash
gh release download vX.Y.Z -R StyxWorks/charon -p 'charon-*-sbom.cyclonedx.json*'

cosign verify-blob charon-X.Y.Z-sbom.cyclonedx.json \
  --bundle charon-X.Y.Z-sbom.cyclonedx.json.sigstore.json \
  --certificate-identity='https://github.com/StyxWorks/charon/.github/workflows/release-assets.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'

gh release verify-asset vX.Y.Z charon-X.Y.Z-sbom.cyclonedx.json -R StyxWorks/charon
```

**Expected result:** Each command ends without an error message. `cosign` prints a line saying the blob was verified.

---

## Step 5: Check the Release Itself

This checks that GitHub's record for a release matches what was published. It works for `v0.51.11`.

```bash
gh release verify v0.51.11 -R StyxWorks/charon
```

**Expected result:** The command ends without an error.

---

## What Is Not Available Yet

These items only appear after the release or build named below has happened. Do not expect them to work before then.

| Item | When it appears |
| --- | --- |
| Parts list (SBOM) on the Docker Hub copy of an image | Images built after this change ships. Older Docker Hub images only carry the old attached parts list, which the commands above do not read. |
| Parts list (SBOM) on the nightly image | The first nightly build after this change ships. |
| Parts list file on a GitHub Release (Step 4) | The first release made after this change ships. |
| Build record (SLSA provenance, Step 2b) | Images built after this change ships, on the GitHub copy (`ghcr.io`) only. Not the Docker Hub copy, the nightly image, or older releases. |

Older tools and commands you may find on the internet, such as `cosign download sbom` or `cosign attach sbom`, are no longer used by Charon. Use the steps above.

---

## Keep Yourself Safe

1. Check the image before your first install, and again after any manual re-download.
2. Use a version number instead of `latest` when you want a fixed copy.
3. Scan the parts list for known problems: `grype sbom:charon-sbom.cdx.json` (install Grype first).
4. Read [SECURITY.md](https://github.com/StyxWorks/charon/blob/main/SECURITY.md) for known open problems and how they are handled.

---

## Still Stuck?

- Bug reports: <https://github.com/StyxWorks/charon/issues>
- Questions: <https://github.com/StyxWorks/charon/discussions>
- Security issues: <https://github.com/StyxWorks/charon/security/advisories>

For more detail, see the [Developer Guide](supply-chain-security-developer-guide.md).
