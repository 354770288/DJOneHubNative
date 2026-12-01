import Foundation

// Simulate GitHub's public releases endpoint. No network, credentials or app preferences are used.
private final class ReleasesProtocol: URLProtocol {
    static let repo = "example/DJOneHubNative"
    static let releases: [[String: Any]] = [
        entry(repo, "v0.1.1"), entry(repo, "v0.1.2"),
        entry(repo, "v0.1.3-beta.1", prerelease: true), entry("upstream/DJOneHubNative", "v1.1.2")
    ]

    static func entry(_ ownerRepo: String, _ tag: String, prerelease: Bool = false) -> [String: Any] {
        ["tag_name": tag, "prerelease": prerelease, "html_url": "https://github.com/\(ownerRepo)/releases/tag/\(tag)"]
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        let url = request.url!
        precondition(url.absoluteString == "https://api.github.com/repos/\(Self.repo)/releases?per_page=100")
        let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: nil)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: try! JSONSerialization.data(withJSONObject: Self.releases))
        client?.urlProtocolDidFinishLoading(self)
    }

    override func stopLoading() {}
}

@main
struct UpdateProbe {
    @MainActor static func main() async {
        let slug = ReleasesProtocol.repo
        let repo = ReleaseRepository(slug)!
        for invalid in [nil, "", "owner/..", "a/b/c", "https://example.com/a/b", "$(MISSING)", "a/b\n"] {
            precondition(ReleaseRepository(invalid) == nil)
        }

        let suite = "DJOneHub.UpdateProbe.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        // Old builds stored upstream skips without a repository qualifier.
        defaults.set(["0.1.2"], forKey: "updateSkippedVersions")
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [ReleasesProtocol.self]
        let session = URLSession(configuration: configuration)
        defer { session.invalidateAndCancel() }
        @MainActor func checker(_ version: String) -> UpdateChecker {
            UpdateChecker(repository: repo, currentVersion: version, defaults: defaults, session: session)
        }
        let old = checker("0.1.1")
        await old.autoCheckIfNeeded()
        precondition(old.pendingUpdate?.tagName == "v0.1.2" && old.lastError == nil)
        old.skipUpdate(old.pendingUpdate!)
        let relaunched = checker("0.1.1")
        await relaunched.autoCheckIfNeeded()
        precondition(relaunched.pendingUpdate == nil && !relaunched.updateAvailable)
        let current = checker("0.1.2")
        await current.autoCheckIfNeeded()
        precondition(current.latestVersionString == "0.1.2" && !current.hasNewerVersion && current.pendingUpdate == nil)
        current.channel = .beta
        await current.check(prompt: true)
        precondition(current.pendingUpdate?.tagName == "v0.1.3-beta.1")
        current.channel = .stable
        await current.check()
        precondition(current.pendingUpdate == nil)
        let unconfigured = UpdateChecker(repository: nil, currentVersion: "0.1.1", defaults: defaults, session: session)
        await unconfigured.check(prompt: true)
        precondition(unconfigured.lastError != nil && unconfigured.pendingUpdate == nil)

        let web = "https://github.com/\(slug)/releases"
        let tag = "v0.1.2"
        func asset(_ suffix: String, base: String = "") -> GitHubAsset {
            let name = "DJOneHub-\(tag)\(suffix).dmg"
            let source = base.isEmpty ? web : base
            return GitHubAsset(name: name, browserDownloadUrl: URL(string: "\(source)/download/\(tag)/\(name)"))
        }
        func entry(_ assets: [GitHubAsset], source: String = "") -> GitHubRelease {
            let source = source.isEmpty ? web : source
            return GitHubRelease(tagName: tag, prerelease: false, publishedAt: nil,
                                 htmlUrl: URL(string: "\(source)/tag/\(tag)"), assets: assets)
        }
        let arm = asset("-arm64"), intel = asset("-x86_64"), universal = asset("")
        let all = entry([intel, universal, arm])
        precondition(repo.downloadURL(for: all, appleSilicon: true) == arm.browserDownloadUrl)
        precondition(repo.downloadURL(for: all, appleSilicon: false) == intel.browserDownloadUrl)
        let other = "https://github.com/upstream/DJOneHubNative/releases"
        precondition(repo.downloadURL(for: entry([intel, asset("-arm64", base: other), universal]), appleSilicon: true) == universal.browserDownloadUrl)
        precondition(repo.downloadURL(for: entry([intel]), appleSilicon: true) == all.htmlUrl)
        precondition(repo.downloadURL(for: entry([arm], source: other), appleSilicon: true) == nil)
        print("Update source, channels, prompts, migration and architecture selection passed.")
    }
}
