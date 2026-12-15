# Homebrew formula for Kauri, for the Majik-Forest-Works/homebrew-tap repository.
# It builds from the release's source, so the binary needs no notarisation.
# See RELEASING.md for how to update url and sha256 for a new release.
class Kauri < Formula
  desc "Keep local mirrors of your git repositories up to date"
  homepage "https://github.com/Majik-Forest-Works/kauri"
  url "https://github.com/Majik-Forest-Works/kauri/archive/refs/tags/v0.1.0.tar.gz"
  sha256 "6fb9bb8f8be858b9b2f3a55257cc43ca56aaeda6e47fd1a1d7f397ab2b834901"
  license "MIT"
  head "https://github.com/Majik-Forest-Works/kauri.git", branch: "main"

  depends_on "go" => :build
  depends_on :macos

  def install
    system "go", "build", *std_go_args(ldflags: "-s -w -X main.version=#{version}"), "./cmd/kauri"
    generate_completions_from_executable(bin/"kauri", "completion")
  end

  # No service block: `kauri agent install` manages Kauri's own launchd job,
  # and `brew services` would add a second one.
  def caveats
    <<~EOS
      To sync your mirrors on a schedule, install Kauri's launchd job:
        kauri agent install

      Before uninstalling Kauri, remove the job, or launchd will keep trying
      to start the missing binary:
        kauri agent uninstall
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/kauri version")

    ENV["KAURI_CONFIG_DIR"] = testpath/"config"
    ENV["KAURI_LOG_DIR"] = testpath/"logs"
    system "git", "init", "--bare", "--quiet", testpath/"origin.git"
    system bin/"kauri", "config", "set", "root", testpath/"mirrors"
    system bin/"kauri", "add", "file://#{testpath}/origin.git"
    assert_match "origin.git", shell_output("#{bin}/kauri path origin")
  end
end
