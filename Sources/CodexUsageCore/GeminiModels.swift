import Foundation

public struct GeminiAccount: Codable, Equatable, Identifiable, Sendable {
    public enum Source: String, Codable, Sendable {
        case system
        case saved
    }

    public let id: String
    public let email: String
    public let homePath: String
    public let source: Source

    public init(id: String, email: String, homePath: String, source: Source) {
        self.id = id
        self.email = email
        self.homePath = homePath
        self.source = source
    }

    public var cacheKey: String {
        let normalized = self.email.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if !normalized.isEmpty {
            return "gemini:\(normalized)"
        }
        return "gemini-profile:\(self.homePath)"
    }

    public var displayName: String {
        if !self.email.isEmpty { return self.email }
        return self.source == .system ? "当前 Gemini 账号" : URL(fileURLWithPath: self.homePath).lastPathComponent
    }
}

public struct GeminiCredentials: Equatable, Sendable {
    public let accessToken: String
    public let refreshToken: String?
    public let idToken: String?
    public let email: String?
    public let expiresAt: Date?

    public init(
        accessToken: String,
        refreshToken: String?,
        idToken: String?,
        email: String?,
        expiresAt: Date?)
    {
        self.accessToken = accessToken
        self.refreshToken = refreshToken
        self.idToken = idToken
        self.email = email
        self.expiresAt = expiresAt
    }
}

public struct GeminiQuotaBucket: Equatable, Codable, Sendable {
    public let modelID: String
    public let remainingFraction: Double
    public let resetAt: Date?

    public init(modelID: String, remainingFraction: Double, resetAt: Date?) {
        self.modelID = modelID
        self.remainingFraction = min(1.0, max(0.0, remainingFraction))
        self.resetAt = resetAt
    }

    public var remainingPercent: Int {
        Int((self.remainingFraction * 100.0).rounded())
    }
}

public struct GeminiUsage: Equatable, Sendable {
    public let tierName: String?
    public let projectID: String?
    public let buckets: [GeminiQuotaBucket]
    public let windows: [ProviderQuotaWindow]
    public let fetchedAt: Date

    public init(
        tierName: String?,
        projectID: String?,
        buckets: [GeminiQuotaBucket],
        windows: [ProviderQuotaWindow],
        fetchedAt: Date = Date())
    {
        self.tierName = tierName
        self.projectID = projectID
        self.buckets = buckets
        self.windows = windows
        self.fetchedAt = fetchedAt
    }

    public var primaryRemainingPercent: Int? {
        self.windows.first?.remainingPercent
    }

    public var secondaryRemainingPercent: Int? {
        self.windows.dropFirst().first?.remainingPercent
    }
}
