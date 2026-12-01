import Foundation

// Only linked into the standalone test client.
enum LocalBackendAuthentication {
    static let appToken = ProcessInfo.processInfo.environment["DJONEHUB_APP_TOKEN"] ?? ""
    static let headerName = "X-DJOneHub-App-Token"
}
