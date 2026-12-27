cask "sift" do
  arch arm: "arm64", intel: "x86_64"

  version "2.9.0"
  sha256 arm:   "39cd464539bbda689649066e9b3ba1db95259ef6b4303e5366bb2441775b18cb",
         intel: "c785e0e4516b55087a02c08d890fa0e769a8e02635a81bdfb3870014f43f0bd2"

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
