# Releasing

The steps a maintainer takes to publish a manager release. Two keys sign it:
the minisign key, which the release workflow holds, and the post-quantum root,
which never enters CI and signs on a machine with no network
([RFC 0078](.telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/design.md),
decision 14).

1. Merge the release pull request, which cuts `CHANGELOG.md`'s `Unreleased`
   into the version's section and moves the version the docs name, as #653
   did for 0.24.0. A release ships a macOS archive only when that pull request
   commits `.github/macos-acceptance/v<version>.txt`, which
   `just acceptance-record <version>` writes on a Mac that holds no
   installation of `demo` and whose Docker Desktop shares `/opt`: the run
   installs `demo` on the Mac's own tree for the restart, since a tree under
   `--root` gets no launchd jobs. It ships a Windows
   archive only when the pull request commits
   `.github/windows-acceptance/v<version>.txt`, the record of the acceptance
   run on Windows 11. `just windows-acceptance-build <version>` builds
   `morzer.exe` and `acceptance.exe` into `dist/windows-acceptance`. Copy both,
   with the `sops.exe` step 3 of the Windows installation fetches, to one
   folder on a Windows 11 that holds no morzer and has BitLocker on, as its
   step 4 turns it on, and from a terminal opened with
   Run as administrator run `acceptance.exe`, restart, log in, and run
   `acceptance.exe --after-reboot`. Copy the record it writes back, and
   `just windows-acceptance-record <version> <record>` checks it ran this
   version at this commit and passed, and keeps it.

   Before the macOS run, compare the Mac's Docker Desktop (`docker version`)
   with `Verified` in `internal/adapters/dockerdesktop/cli.go` and with
   `pages/docs/explanation/platforms.md`. When it has moved to another
   major.minor, set both to it in the pull request first: `doctor` warns on a
   Docker Desktop that list does not name.

   Each record names the commit its run tested. The Release workflow fetches
   that commit, which a squash merge leaves off `main`, and fails unless the
   tag's tree is that commit's apart from the records, naming the files that
   differ. So make the records last, once the pull request holds everything
   it will merge, and run them again after any later change.
2. Tag the merge commit on `main` as `v<version>` and push the tag. The
   Release workflow runs CI on the tag, then waits for a reviewer to approve
   the `release` environment.
3. Approve the run. It builds the archives, signs `SHA256SUMS` with minisign,
   and leaves a draft release.
4. Read the draft's notes.
5. Sign `SHA256SUMS` with the post-quantum root:
   1. On a machine with the repository at the tag, download the draft's
      `SHA256SUMS` and build the signer:

      ```sh
      gh release download v<version> --pattern SHA256SUMS
      go build -o rootkey ./tools/rootkey
      ```

      The signer checks what it signs against the root compiled into it, so
      build it from the tag.
   2. Carry `SHA256SUMS` and `rootkey` to the offline machine that holds the
      root's seed file.
   3. Sign:

      ```sh
      ./rootkey sign -seed <seed file> -in SHA256SUMS -out SHA256SUMS.sigs
      ```

      It writes `SHA256SUMS.sigs` only when the signature verifies against
      the root, through the check `self-update` runs, and prints
      `SHA256SUMS.sigs verifies against <fingerprint>`. The fingerprint must
      be the one in [`SECURITY.md`](SECURITY.md#the-post-quantum-root). With
      the wrong seed or another `SHA256SUMS` it writes nothing: a
      `SHA256SUMS.sigs` that does not verify would make every manager from
      0.25.0 refuse the release.
   4. Carry `SHA256SUMS.sigs` back and attach it to the draft:

      ```sh
      gh release upload v<version> SHA256SUMS.sigs
      ```

6. Publish the draft with the Publish workflow:

   ```sh
   gh workflow run publish.yaml -f tag=v<version>
   ```

   It downloads the draft's `SHA256SUMS` and `SHA256SUMS.sigs`, builds
   `tools/rootkey` from the tag, and runs
   `rootkey verify -in SHA256SUMS -sigs SHA256SUMS.sigs`. It publishes only
   when the set carries the root's signature over that `SHA256SUMS`, and
   refuses a draft with no `SHA256SUMS.sigs`, one signed by another key, or
   one over other bytes. Then it starts the docs deploy for the version. It
   holds no key.

   Do not publish from the release page instead: that skips the check.

0.25.0 is the exception: it replaced the root 0.24.0 compiled in, and 0.24.0
refuses a set by the new one, so it went out without `SHA256SUMS.sigs`,
published with `gh release edit v0.25.0 --draft=false` and its docs deploy
started with `gh workflow run docs-release.yaml --ref v0.25.0`.

A release from 0.26.0 on carries `SHA256SUMS.sigs`. Nothing on a machine
requires one yet, so a release published without it still installs, but it is
checked by minisign alone; the Publish workflow is what keeps a release from
going out that way.
