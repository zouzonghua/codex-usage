import Foundation

#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

public struct GeminiUsageClient: Sendable {
    private static let defaultBaseURL = URL(string: "https://cloudcode-pa.googleapis.com")!

    private struct LoadCodeAssistRequest: Encodable {
        struct Metadata: Encodable {
            let ideType = "GEMINI_CLI"
            let pluginType = "GEMINI"
        }

        let metadata = Metadata()
    }

    private struct LoadCodeAssistResponse: Decodable {
        struct TierInfo: Decodable {
            let id: String?
            let name: String?
        }

        let cloudaicompanionProject: String?
        let currentTier: TierInfo?
        let paidTier: TierInfo?
    }

    private struct RetrieveUserQuotaRequest: Encodable {
        let project: String
    }

    private struct RetrieveUserQuotaResponse: Decodable {
        struct Bucket: Decodable {
            let modelId: String?
            let remainingFraction: Double?
            let resetTime: String?
        }

        let buckets: [Bucket]?
    }

    private let session: URLSession
    private let baseURL: URL

    public init(session: URLSession = .shared, baseURL: URL? = nil) {
        self.session = session
        self.baseURL = baseURL ?? Self.defaultBaseURL
    }

    public func fetchUsage(credentials: GeminiCredentials) async throws -> GeminiUsage {
        let loadData = try await self.postJSON(
            path: "v1internal:loadCodeAssist",
            body: LoadCodeAssistRequest(),
            accessToken: credentials.accessToken)
        let codeAssist: LoadCodeAssistResponse
        do {
            codeAssist = try JSONDecoder().decode(LoadCodeAssistResponse.self, from: loadData)
        } catch {
            throw CodexUsageError.invalidResponse
        }

        let tierName = Self.resolveTierName(current: codeAssist.currentTier, paid: codeAssist.paidTier)
        guard let projectID = codeAssist.cloudaicompanionProject?.trimmingCharacters(in: .whitespacesAndNewlines),
              !projectID.isEmpty
        else {
            return GeminiUsage(tierName: tierName, projectID: nil, buckets: [], windows: [])
        }

        let quotaData = try await self.postJSON(
            path: "v1internal:retrieveUserQuota",
            body: RetrieveUserQuotaRequest(project: projectID),
            accessToken: credentials.accessToken)
        let quotaResponse: RetrieveUserQuotaResponse
        do {
            quotaResponse = try JSONDecoder().decode(RetrieveUserQuotaResponse.self, from: quotaData)
        } catch {
            throw CodexUsageError.invalidResponse
        }

        let buckets: [GeminiQuotaBucket] = (quotaResponse.buckets ?? []).compactMap { bucket in
            guard let modelID = bucket.modelId?.trimmingCharacters(in: .whitespacesAndNewlines),
                  !modelID.isEmpty,
                  let fraction = bucket.remainingFraction
            else {
                return nil
            }
            return GeminiQuotaBucket(
                modelID: modelID,
                remainingFraction: fraction,
                resetAt: bucket.resetTime.flatMap(Self.parseISO8601Date))
        }

        let windows = Self.summarizeBuckets(buckets)
        return GeminiUsage(tierName: tierName, projectID: projectID, buckets: buckets, windows: windows)
    }

    private func postJSON<T: Encodable>(path: String, body: T, accessToken: String) async throws -> Data {
        var request = URLRequest(url: self.baseURL.appendingPathComponent(path))
        request.httpMethod = "POST"
        request.timeoutInterval = 20
        request.setValue("Bearer \(accessToken)", forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.setValue("CodexUsage", forHTTPHeaderField: "User-Agent")
        request.httpBody = try JSONEncoder().encode(body)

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
        switch http.statusCode {
        case 200..<300:
            return data
        case 401:
            throw CodexUsageError.unauthorized
        case 403:
            throw CodexUsageError.forbidden
        default:
            throw CodexUsageError.server(http.statusCode)
        }
    }

    private static func resolveTierName(
        current: LoadCodeAssistResponse.TierInfo?,
        paid: LoadCodeAssistResponse.TierInfo?) -> String?
    {
        if let name = paid?.name?.trimmingCharacters(in: .whitespacesAndNewlines), !name.isEmpty {
            return name
        }
        if let id = paid?.id?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty {
            return id
        }
        if let name = current?.name?.trimmingCharacters(in: .whitespacesAndNewlines), !name.isEmpty {
            return name
        }
        if let id = current?.id?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty {
            return id
        }
        return nil
    }

    public static func summarizeBuckets(_ buckets: [GeminiQuotaBucket]) -> [ProviderQuotaWindow] {
        var grouped: [String: (minFraction: Double, resetAt: Date?)] = [:]
        var order: [String] = []

        for bucket in buckets {
            let group = Self.bucketGroupLabel(modelID: bucket.modelID)
            if let existing = grouped[group] {
                if bucket.remainingFraction < existing.minFraction {
                    grouped[group] = (bucket.remainingFraction, bucket.resetAt ?? existing.resetAt)
                } else if existing.resetAt == nil, let resetAt = bucket.resetAt {
                    grouped[group] = (existing.minFraction, resetAt)
                }
            } else {
                order.append(group)
                grouped[group] = (bucket.remainingFraction, bucket.resetAt)
            }
        }

        let priority = ["Pro": 0, "Flash": 1, "Flash Lite": 2]
        let sortedGroups = order.sorted { lhs, rhs in
            let p1 = priority[lhs] ?? Int.max
            let p2 = priority[rhs] ?? Int.max
            if p1 != p2 { return p1 < p2 }
            return lhs < rhs
        }

        return sortedGroups.compactMap { group in
            guard let item = grouped[group] else { return nil }
            return ProviderQuotaWindow(
                label: group,
                remainingPercent: Int((item.minFraction * 100.0).rounded()),
                resetAt: item.resetAt)
        }
    }

    private static func bucketGroupLabel(modelID: String) -> String {
        let lower = modelID.lowercased()
        if lower.contains("flash-lite") || lower.contains("flash_lite") {
            return "Flash Lite"
        }
        if lower.contains("flash") {
            return "Flash"
        }
        if lower.contains("pro") {
            return "Pro"
        }
        return modelID
    }

    private static func parseISO8601Date(_ raw: String) -> Date? {
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = fractional.date(from: raw) { return date }
        let standard = ISO8601DateFormatter()
        standard.formatOptions = [.withInternetDateTime]
        return standard.date(from: raw)
    }
}

@MainActor
public final class GeminiAuthCoordinator {
    private struct Refresh {
        let id: UUID
        let task: Task<GeminiCredentials, Error>
    }

    private let store: GeminiAuthStore
    private let refresher: GeminiOAuthRefresher
    private let now: () -> Date
    private var refreshes: [String: Refresh] = [:]

    public init(
        store: GeminiAuthStore,
        refresher: GeminiOAuthRefresher = GeminiOAuthRefresher(),
        now: @escaping () -> Date = Date.init)
    {
        self.store = store
        self.refresher = refresher
        self.now = now
    }

    public func validCredentials(for account: GeminiAccount, forceRefresh: Bool = false) async throws -> GeminiCredentials {
        try Task.checkCancellation()
        let key = account.cacheKey
        if let pending = self.refreshes[key] {
            let result = try await pending.task.value
            try Task.checkCancellation()
            return result
        }

        try self.store.synchronizeSystemCredentials()
        let original = try self.store.authData(for: account)
        let credentials = try self.store.credentials(for: account)
        if !forceRefresh, credentials.expiresAt.map({ $0 > self.now().addingTimeInterval(60) }) ?? true {
            return credentials
        }

        let id = UUID()
        let task = Task { @MainActor in
            let updatedData = try await self.refresher.refresh(oauthCredsData: original)
            try Task.checkCancellation()
            _ = try self.store.replaceCredentials(for: account, with: updatedData, expectedData: original)
            return try self.store.credentials(for: account)
        }
        self.refreshes[key] = Refresh(id: id, task: task)
        defer {
            if self.refreshes[key]?.id == id { self.refreshes[key] = nil }
        }
        let result = try await task.value
        try Task.checkCancellation()
        return result
    }

    public func fetchUsage(for account: GeminiAccount, client: GeminiUsageClient) async throws -> (GeminiUsage, GeminiCredentials) {
        try self.store.synchronizeSystemCredentials()
        let original = try self.store.credentials(for: account)
        let expired = original.expiresAt.map { $0 <= self.now().addingTimeInterval(60) } ?? false
        var credentials = try await self.validCredentials(for: account)
        do {
            return (try await client.fetchUsage(credentials: credentials), credentials)
        } catch CodexUsageError.unauthorized {
            guard !expired else { throw CodexUsageError.unauthorized }
            try Task.checkCancellation()
            let latest = try self.store.credentials(for: account)
            credentials = try await self.validCredentials(
                for: account,
                forceRefresh: latest.accessToken == credentials.accessToken)
            return (try await client.fetchUsage(credentials: credentials), credentials)
        }
    }
}
