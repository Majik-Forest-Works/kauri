# Releasing Kauri

Notes for maintainers.

## One-time setup

- A tap repository, `Majik-Forest-Works/homebrew-tap`, with the formula at
  `Formula/kauri.rb`, copied from [packaging/homebrew/kauri.rb](packaging/homebrew/kauri.rb).
  Users then install with `brew install majik-forest-works/tap/kauri`.
- Private vulnerability reporting turned on, under the repository's Settings → Security,
  as [SECURITY.md](SECURITY.md) relies on it.

## Each release

1. Make sure `main` is green in CI, and `bin/ci` passes locally.
2. In [CHANGELOG.md](CHANGELOG.md), rename "Unreleased" to the new version and date,
   e.g. `## [0.2.0] - 2027-01-20`, and start a new empty "Unreleased" section above it.
   Commit and push.
3. Tag and push the tag:

   ```sh
   git tag -a v0.2.0 -m "Kauri 0.2.0"
   git push origin v0.2.0
   ```

   The Release workflow runs CI and GoReleaser, which builds a universal macOS binary
   and creates a **draft** GitHub release with the archive, the third-party licences
   and `checksums.txt`.
4. Check the draft, paste the version's CHANGELOG section into the notes, and publish.
5. Update the tap's formula: set `url` to the new tag's source tarball and `sha256` to
   its checksum:

   ```sh
   curl -sL https://github.com/Majik-Forest-Works/kauri/archive/refs/tags/v0.2.0.tar.gz | shasum -a 256
   ```

   Then check it from the tap's working copy:

   ```sh
   brew audit --strict --online kauri
   brew install --build-from-source kauri
   brew test kauri
   ```

## Versions

Kauri follows Semantic Versioning. Before 1.0, a minor release may change behaviour;
say so in the changelog. The binary prints the version without a leading "v".
`kauri status --json` has its own `version` field, which changes only when a field is
removed or changes meaning.

## Prebuilt binaries and notarisation

The Homebrew formula builds from source, so nothing needs signing. The archives on the
GitHub release are not signed or notarised: macOS quarantines a binary downloaded with
a browser and refuses to run it until it is allowed in System Settings → Privacy &
Security. Signing and notarising them needs an Apple Developer ID; until then, point
people at Homebrew or `go install`.
