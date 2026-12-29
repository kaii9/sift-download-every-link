cask "sift" do
  arch arm: "arm64", intel: "x86_64"

  version "2.9.1"
  sha256 arm:   "cc4e7df897554e879bda5ded96481580d4893771b4f1ecd9276d1cb4b8e2eea3",
         intel: "7321273787e5694acc96aa0f58b7480fa942f9f5a05eb61883b193a5a1440125"

  url "https://github.com/kaii9/sift-download-every-link/releases/download/v#{version}/Sift-#{version}-macos-#{arch}.dmg"
  name "Sift"
  name "析流"
  desc "Cross-platform video, gallery, cloud-drive, BT & Telegram link downloader"
  homepage "https://github.com/kaii9/sift-download-every-link"

  livecheck do
    url :url
    strategy :github_latest
  end

  depends_on macos: ">= :monterey"

  app "Sift.app"

  caveats <<~EOS
    Sift is ad-hoc signed (not notarized with Apple). If macOS Gatekeeper blocks first launch, run:
      xattr -cr /Applications/Sift.app
  EOS

  zap trash: [
    "~/Library/Application Support/VideoDownloader",
    "~/Library/Caches/app.sift.desktop",
    "~/Library/Preferences/app.sift.desktop.plist",
    "~/Library/Saved Application State/app.sift.desktop.savedState",
    "~/Library/WebKit/app.sift.desktop",
  ]
end
