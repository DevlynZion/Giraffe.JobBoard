# Giraffe.JobBoard — Releasing

> **Scope:** How the maintainer makes a release: the signing key, the tag, the release script and the draft on GitHub.
> **Related:** [Tech-Stack.md](Tech-Stack.md) §3 · [Target-Platforms.md](Target-Platforms.md) §5 · [Design.md](Design.md) §14.1

A release is made on the maintainer's machine by `Project/JobBoard/release.sh`. GitHub Actions is not used, so there is no keyless signature and no provenance attestation: a key pair signs the checksums instead.

## 1. What a release contains

| File                                       | What it is                                                                      |
| ------------------------------------------ | ------------------------------------------------------------------------------- |
| `jobboard_<version>_<os>_<arch>`           | The program for `windows` (`.zip`), `darwin` and `linux` (`.tar.gz`), each on `amd64` and `arm64`, with `LICENSE` and `THIRD-PARTY-NOTICES.txt` |
| `jobboard_<version>_sbom.cdx.json`         | One CycloneDX SBOM of all six programs                                          |
| `install.ps1`, `install.sh`                | The install scripts from `Project/JobBoard/install/`                            |
| `SHA256SUMS`                               | The SHA-256 checksums of the files above                                        |
| `SHA256SUMS.sig`                           | The base64 ECDSA P-256 signature of `SHA256SUMS`                                |

The script writes them to `Build/JobBoard/release/`, with GoReleaser's own working files, which are not uploaded. The settings are in `.goreleaser.yaml`.

Each archive holds exactly three files: the program (`jobboard`, or `jobboard.exe` on Windows), `LICENSE` and `THIRD-PARTY-NOTICES.txt`. The install scripts and `jobboard upgrade` take only the program out of it.

The archives are reproducible: the same commit, version and Go version give the same bytes in any folder. The SBOM holds a random serial number and the time it was made, so it differs with each build, and `SHA256SUMS` with it.

## 2. Set up once

### Tools

`goreleaser`, `syft` and `cosign` in the exact versions pinned at the top of `release.sh`, and the GitHub CLI `gh`, signed in with `gh auth login`. When a tool is missing or has another version, the script prints the command that installs the right one. `cosign` may also be called `cosign-windows-amd64`, the name winget gives it.

### The key pair

1. Make it in a folder outside the repository and choose a long password:

   ```bash
   cosign generate-key-pair --output-key-prefix ~/jobboard-signing/jobboard
   ```

   This writes the private key `jobboard.key`, encrypted with the password, and the public key `jobboard.pub`.
2. Copy `jobboard.pub` to `Project/JobBoard/release/jobboard.pub`, write the same key in `install.ps1` and `install.sh` in `Project/JobBoard/install/` (a test compares them), and merge it with a pull request. Without it the script refuses a real release.
3. **Back up the private key now.** Keep a copy of `jobboard.key` on an offline medium, and the password in a password manager, not next to the key. Check the backup by signing a test file with the copy.

The private key is never committed, uploaded or sent to anyone. The script refuses a key inside the repository.

## 3. Make a release

1. On an up-to-date `main` with no changes, run the CI gate. A release needs a `ci/local` success on its own commit, and a squash merge makes a new commit. `--e2e-all` runs the web UI tests in Firefox and WebKit too:

   ```bash
   git switch main && git pull
   Project/JobBoard/ci.sh --e2e-all --post-status
   ```

2. Run `ci.sh --e2e-all` on each other platform you have, as [Target-Platforms.md](Target-Platforms.md) §5 says, and note those you could not test.
3. Make and push the tag, `v` plus the version. A version with a suffix, such as `1.2.0-rc.1`, becomes a pre-release.

   ```bash
   git tag v1.2.0
   git push origin v1.2.0
   ```

4. Run the script with the version, without the `v`. `cosign` asks for the password of the key. On Windows, use Git Bash inside Windows Terminal, because the password prompt needs a real console.

   ```bash
   COSIGN_KEY=~/jobboard-signing/jobboard.key Project/JobBoard/release.sh 1.2.0
   ```

   It stops before building unless the tools are right, the tree is clean, `HEAD` is the tag, the tag is on `origin`, `jobboard.pub` is committed, `COSIGN_KEY` names a file, `HEAD` has a `ci/local` success and the tag has no release or draft yet. Then it builds, signs `SHA256SUMS`, checks the signature with `jobboard.pub` and uploads a **draft**. `cosign` warns that its options are deprecated and that no transparency log is used. Both are expected: nothing is sent to a public log.
5. Open the draft on GitHub, check the files and the generated notes, and add the Tier 1 platforms that were not tested. Then publish it by hand.

If something fails after the upload started, look for a draft on GitHub, delete it and run the script again. Never move a tag whose release is published: make a new version.

### Update the third-party notices

`THIRD-PARTY-NOTICES.txt` holds the name, version and licence texts of the Go standard library, of every Go module built into the program on any of the six targets, and of the embedded htmx and SortableJS (`internal/web/VENDORED.md`). A test fails when it does not match the program. After a change of a dependency, or of the Go version in `go.mod`, regenerate it from `Project/JobBoard` and commit it:

```bash
JOBBOARD_UPDATE_NOTICES=1 go test ./release -run TestThirdPartyNotices -count=1
```

- Read the licence of each new or changed module. One that conflicts with distributing the program under MIT, such as the GPL, must not be merged.
- The texts are the licence, notice and patent files in the root of each module and in the folders of its packages that are built in, and the licences found in the comments of the source files that are built in. A notice of new or changed code therefore makes the test fail until the file is regenerated.
- After editing only the notices, run the test with `-count=1`: Go caches test results and does not see that file.
- The Go version listed is the one in `go.mod`, so build a release with that version.

### Try the build

```bash
Project/JobBoard/release.sh --snapshot
```

This builds the archives, the SBOM and `SHA256SUMS` from the current commit and adds the install scripts, without a tag, key, signature or upload. Its version is `0.0.0-snapshot-<commit>`. Agents run only this form.

To check that the committed code builds completely and reproducibly, run from `Project/JobBoard`:

```bash
JOBBOARD_RELEASE_BUILD_TEST=1 go test ./release -run TestSnapshots -count=1 -v
```

Without that variable the test is skipped, because it builds every target twice. The tests that need `goreleaser` or `cosign` are skipped when the pinned version is not installed. After a change to `.goreleaser.yaml`, use `-count=1` for them too: Go caches test results and does not see that file.

### Try the install scripts

The tests of the install scripts serve a small made-up release, signed with a throwaway key, from a local file server. To run them with the snapshot above instead, run from `Project/JobBoard`:

```bash
JOBBOARD_INSTALL_SNAPSHOT="$(cd ../../Build/JobBoard/release && (pwd -W 2>/dev/null || pwd))" go test ./release -run TestInstall -count=1 -v
```

They install in temporary folders. The Windows tests use a private registry file in place of the user's registry, so the real `PATH` never changes. On Windows `install.sh` runs in Git Bash with a stand-in for `uname`, so before a release run the tests on macOS and Linux too, or install there by hand.

### Check a downloaded release

```bash
cosign verify-blob --key jobboard.pub --signature SHA256SUMS.sig --insecure-ignore-tlog=true SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
```

## 4. When the key is lost or leaked

A key cannot be revoked: whoever has `jobboard.pub` trusts every signature made with its private key. In both cases, make a new key pair with a new password and replace `jobboard.pub` and the key in the install scripts with a pull request. Anything that already holds the old public key refuses releases signed with the new one, so say in the notes of the next release that it must be downloaded again from the project page, and why.

- **Lost** (the key and its backup, or the password): published releases stay valid and can still be checked with the `jobboard.pub` of their tag. No new release can be made until the new public key is merged.
- **Leaked** (someone else may have the key; treat it as leaked when in doubt):
  1. Stop releasing, and destroy every copy of the old key.
  2. Compare the files of every published release with your own copies or with a rebuild of its tag. Remove any release that differs.
  3. Publish a security advisory on GitHub that names the old public key and the date from which its signatures must not be trusted.
  4. If the leak came from this machine or the GitHub account, secure those first: change the password, sign out other sessions and revoke tokens.
  5. Release a new version signed with the new key.

## 5. First release

The first version is `0.1.0`. It has no suffix, because the install commands and `jobboard upgrade` use GitHub's *latest* release, which leaves out pre-releases. The repository is already public, so the install commands fail only because there is no release yet. Do all of these steps in this order. The owner does them; agents never make a tag or a release, use the private key or change the visibility of the repository.

1. Check that #360 is merged and that GitHub shows the MIT licence. Read the result of the secret scan in the pull request of #358. The history, issues and pull requests are already public, so a secret found there must be replaced at once. Scan the history, with that of the pull requests, again before the release:

   ```bash
   go install github.com/zricethezav/gitleaks/v8@v8.30.1
   git clone --mirror https://github.com/DevlynZion/Giraffe.JobBoard.git ~/jobboard-scan.git
   gitleaks git ~/jobboard-scan.git --log-opts="--all --full-history" --redact=100 --verbose
   ```

   The findings in `internal/api/logging_test.go` (a made-up token) and `internal/service/catalogue/builtin.json` (a model name) are false alarms.
2. Install `cosign` in the version pinned in `release.sh`, and have the private key of `Project/JobBoard/release/jobboard.pub` at hand, with a backup (§2).
3. On an up-to-date `main`, run `Project/JobBoard/ci.sh --e2e-all --post-status`.
4. Try `install.sh` on macOS and Linux. So far it was tested only in Git Bash on Windows. Without such a machine, name them as untested in the release notes.
5. Tag and push `v0.1.0`, then build, sign and upload the draft (§3, steps 3 and 4):

   ```bash
   git tag v0.1.0
   git push origin v0.1.0
   COSIGN_KEY=<key file> Project/JobBoard/release.sh 0.1.0
   ```

6. Check the draft. Add to its notes that the programs are not signed by Microsoft or Apple yet (#112), so the system may warn, and which Tier 1 platforms ([Target-Platforms.md](Target-Platforms.md) §5) were not tested.
7. Check that GitHub shows the repository as public, then publish the draft.
8. On a machine or user account without JobBoard, run the install command of the README. Then run `jobboard version`, `jobboard init` in a test repository (register a passkey, create a board) and `jobboard uninstall`.
