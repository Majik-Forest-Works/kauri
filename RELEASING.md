# Releasing Kauri

Notes for maintainers.

## One-time setup

Done for 0.1.0:

- The tap, [Majik-Forest-Works/homebrew-tap](https://github.com/Majik-Forest-Works/homebrew-tap),
  with the formula at `Formula/kauri.rb`, a copy of
  [packaging/homebrew/kauri.rb](packaging/homebrew/kauri.rb). Users install with
  `brew install majik-forest-works/tap/kauri`. The tap is a SHA-1 repository: GitHub
  creates repositories as SHA-1 unless SHA-256 is chosen in its web interface.
- Private vulnerability reporting, under the repository's Settings → Security, which
  [SECURITY.md](SECURITY.md) relies on.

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
5. Update the formula, in this repository's `packaging/homebrew/kauri.rb` and in the
   tap's `Formula/kauri.rb`: set `url` to the new tag's source tarball and `sha256` to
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
