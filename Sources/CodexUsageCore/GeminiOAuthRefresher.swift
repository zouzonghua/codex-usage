import Foundation

#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

public struct GeminiOAuthClientConfig: Equatable, Sendable {
    public let clientID: String
    public let clientSecret: String

    public init(clientID: String, clientSecret: String) {
        self.clientID = clientID
        self.clientSecret = clientSecret
    }
}

public struct GeminiOAuthRefresher: Sendable {
    private static let tokenEndpoint = URL(string: "https://oauth2.googleapis.com/token")!

    private let session: URLSession
    private let configOverride: GeminiOAuthClientConfig?
    private let tokenEndpointOverride: URL?

    public init(
        session: URLSession = .shared,
        configOverride: GeminiOAuthClientConfig? = nil,
        tokenEndpoint: URL? = nil)
    {
        self.session = session
        self.configOverride = configOverride
        self.tokenEndpointOverride = tokenEndpoint
    }

    public func refresh(oauthCredsData: Data) async throws -> Data {
        guard var json = try? JSONSerialization.jsonObject(with: oauthCredsData) as? [String: Any],
              let refreshToken = (json["refresh_token"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
              !refreshToken.isEmpty
        else {
            throw CodexUsageError.unauthorized
        }

        let config = self.configOverride ?? Self.discoverOAuthConfig()
        guard let config else {
            throw CodexUsageError.authenticationUnavailable
        }

        var request = URLRequest(url: self.tokenEndpointOverride ?? Self.tokenEndpoint)
        request.httpMethod = "POST"
        request.timeoutInterval = 20
        request.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
        request.setValue("application/json", forHTTPHeaderField: "Accept")

        let formItems = [
            URLQueryItem(name: "client_id", value: config.clientID),
            URLQueryItem(name: "client_secret", value: config.clientSecret),
            URLQueryItem(name: "refresh_token", value: refreshToken),
            URLQueryItem(name: "grant_type", value: "refresh_token"),
        ]
        var components = URLComponents()
        components.queryItems = formItems
        request.httpBody = components.percentEncodedQuery?.data(using: .utf8)

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await self.session.data(for: request)
        } catch {
            throw CodexUsageError.network(error.localizedDescription)
        }

        guard let http = response as? HTTPURLResponse else {
            throw CodexUsageError.invalidResponse
        }
        guard (200..<300).contains(http.statusCode) else {
            if http.statusCode == 400 || http.statusCode == 401 {
                throw CodexUsageError.unauthorized
            }
            throw CodexUsageError.server(http.statusCode)
        }

        guard let tokenJSON = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let accessToken = (tokenJSON["access_token"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
              !accessToken.isEmpty
        else {
            throw CodexUsageError.invalidResponse
        }

        json["access_token"] = accessToken
        if let idToken = tokenJSON["id_token"] as? String, !idToken.isEmpty {
            json["id_token"] = idToken
        }
        if let expiresIn = (tokenJSON["expires_in"] as? NSNumber)?.doubleValue {
            let expiryMillis = Int64((Date().timeIntervalSince1970 + expiresIn) * 1000.0)
            json["expiry_date"] = expiryMillis
        }

        return try JSONSerialization.data(withJSONObject: json, options: [.prettyPrinted, .sortedKeys])
    }

    public static func extractOAuthConfig(fromJavaScript source: String) -> GeminiOAuthClientConfig? {
        guard let clientID = Self.firstMatch(
            pattern: #"OAUTH_CLIENT_ID\s*=\s*['"]([^'"]+)['"]"#,
            in: source),
            let clientSecret = Self.firstMatch(
                pattern: #"OAUTH_CLIENT_SECRET\s*=\s*['"]([^'"]+)['"]"#,
                in: source)
        else {
            return nil
        }
        return GeminiOAuthClientConfig(clientID: clientID, clientSecret: clientSecret)
    }

    public static func discoverOAuthConfig(
        environment: [String: String] = ProcessInfo.processInfo.environment,
        fileManager: FileManager = .default) -> GeminiOAuthClientConfig?
    {
        guard let executable = Self.geminiExecutableURL(environment: environment, fileManager: fileManager) else {
            return nil
        }
        let resolved = executable.resolvingSymlinksInPath()
        let packageDir = resolved.deletingLastPathComponent().deletingLastPathComponent()

        let candidates = [
            packageDir.appendingPathComponent("node_modules/@google/gemini-cli-core/dist/src/code_assist/oauth2.js"),
            packageDir.appendingPathComponent("lib/node_modules/@google/gemini-cli/node_modules/@google/gemini-cli-core/dist/src/code_assist/oauth2.js"),
            packageDir.appendingPathComponent("libexec/lib/node_modules/@google/gemini-cli/node_modules/@google/gemini-cli-core/dist/src/code_assist/oauth2.js"),
        ]
        for candidate in candidates {
            if let source = try? String(contentsOf: candidate, encoding: .utf8),
               let config = Self.extractOAuthConfig(fromJavaScript: source)
            {
                return config
            }
        }

        if let enumerator = fileManager.enumerator(at: packageDir, includingPropertiesForKeys: nil) {
            for case let fileURL as URL in enumerator where fileURL.lastPathComponent == "oauth2.js" {
                if let source = try? String(contentsOf: fileURL, encoding: .utf8),
                   let config = Self.extractOAuthConfig(fromJavaScript: source)
                {
                    return config
                }
            }
        }
        return nil
    }

    public static func geminiExecutableURL(
        environment: [String: String] = ProcessInfo.processInfo.environment,
        fileManager: FileManager = .default) -> URL?
    {
        let home = fileManager.homeDirectoryForCurrentUser
        var paths = (environment["PATH"] ?? "").split(separator: ":").map { "\($0)/gemini" }
        paths += [
            "/opt/homebrew/bin/gemini",
            "/usr/local/bin/gemini",
            home.appendingPathComponent(".local/bin/gemini").path,
            home.appendingPathComponent(".npm-global/bin/gemini").path,
        ]
        let nodeVersions = (try? fileManager.contentsOfDirectory(
            at: home.appendingPathComponent(".nvm/versions/node"),
            includingPropertiesForKeys: nil)) ?? []
        paths += nodeVersions
            .sorted { $0.lastPathComponent.compare($1.lastPathComponent, options: .numeric) == .orderedDescending }
            .map { $0.appendingPathComponent("bin/gemini").path }

        return paths.first(where: { fileManager.isExecutableFile(atPath: $0) }).map { URL(fileURLWithPath: $0) }
    }

    private static func firstMatch(pattern: String, in text: String) -> String? {
        guard let regex = try? NSRegularExpression(pattern: pattern) else { return nil }
        let range = NSRange(text.startIndex..<text.endIndex, in: text)
        guard let match = regex.firstMatch(in: text, range: range),
              match.numberOfRanges > 1,
              let captureRange = Range(match.range(at: 1), in: text)
        else {
            return nil
        }
        let value = String(text[captureRange]).trimmingCharacters(in: .whitespacesAndNewlines)
        return value.isEmpty ? nil : value
    }
}
