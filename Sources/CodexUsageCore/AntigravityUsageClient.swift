import Foundation

public struct AntigravityUsage: Equatable, Sendable {
    public let windows: [ProviderQuotaWindow]
    public let fetchedAt: Date

    public init(windows: [ProviderQuotaWindow], fetchedAt: Date = Date()) {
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

public struct AntigravityUsageClient: Sendable {
    private struct CLIOutput: Decodable {
        struct Command: Decodable {
            struct DataPayload: Decodable {
                struct Group: Decodable {
                    struct Bucket: Decodable {
                        let id: String?
                        let name: String?
                        let window: String?
                        let remainingFraction: Double?
                        let resetTime: String?

                        enum CodingKeys: String, CodingKey {
                            case id
                            case name
                            case window
                            case remainingFraction = "remaining_fraction"
                            case resetTime = "reset_time"
                        }
                    }

                    let name: String?
                    let buckets: [Bucket]?
                }

                let groups: [Group]?
            }

            let name: String?
            let data: DataPayload?
        }

        let status: String?
        let command: Command?
    }

    private let executableOverride: URL?

    public init(executable: URL? = nil) {
        self.executableOverride = executable
    }

    public func fetchUsage() async throws -> AntigravityUsage {
        guard let executable = self.executableOverride ?? Self.executableURL(),
              FileManager.default.isExecutableFile(atPath: executable.path)
        else {
            throw CodexUsageError.network("未找到 agy 命令，请先安装 Antigravity CLI。")
        }

        let outputData = try await Self.runUsageCommand(executable: executable, homeDirectory: nil)
        return try Self.decodeUsageResponse(data: outputData)
    }

    public func fetchUsage(for account: AntigravityAccount, store: AntigravityAuthStore) async throws -> AntigravityUsage {
        if account.source == .system {
            return try await self.fetchUsage()
        }
        guard let executable = self.executableOverride ?? Self.executableURL(),
              FileManager.default.isExecutableFile(atPath: executable.path)
        else {
            throw CodexUsageError.network("未找到 agy 命令，请先安装 Antigravity CLI。")
        }

        let originalToken = try store.tokenData(for: account)
        let tempHome = FileManager.default.temporaryDirectory
            .appendingPathComponent("agy-query-\(UUID().uuidString)", isDirectory: true)
        let agyDir = tempHome.appendingPathComponent(".gemini/antigravity-cli", isDirectory: true)
        let stagedTokenURL = agyDir.appendingPathComponent(
            store.resolvedTokenFileName(in: store.systemHomeURL),
            isDirectory: false)
        try FileManager.default.createDirectory(at: agyDir, withIntermediateDirectories: true)
        try originalToken.write(to: stagedTokenURL, options: .atomic)
        try? FileManager.default.setAttributes(
            [.posixPermissions: NSNumber(value: Int16(0o600))],
            ofItemAtPath: stagedTokenURL.path)
        for extra in ["antigravity-oauth-token-unified-session", "settings.json"] {
            let sourceExtra = store.systemHomeURL.appendingPathComponent(extra, isDirectory: false)
            if let data = try? Data(contentsOf: sourceExtra) {
                let targetExtra = agyDir.appendingPathComponent(extra, isDirectory: false)
                try? data.write(to: targetExtra, options: .atomic)
                try? FileManager.default.setAttributes(
                    [.posixPermissions: NSNumber(value: Int16(0o600))],
                    ofItemAtPath: targetExtra.path)
            }
        }
        defer { try? FileManager.default.removeItem(at: tempHome) }

        let outputData = try await Self.runUsageCommand(executable: executable, homeDirectory: tempHome)
        if let updatedToken = try? Data(contentsOf: stagedTokenURL), !updatedToken.isEmpty, updatedToken != originalToken {
            _ = try? store.replaceToken(for: account, with: updatedToken, expectedData: originalToken)
        }
        return try Self.decodeUsageResponse(data: outputData)
    }

    public static func decodeUsageResponse(data: Data, now: Date = Date()) throws -> AntigravityUsage {
        let decoded: CLIOutput
        do {
            decoded = try JSONDecoder().decode(CLIOutput.self, from: data)
        } catch {
            throw CodexUsageError.invalidResponse
        }

        if let status = decoded.status, status.uppercased() != "SUCCESS" {
            throw CodexUsageError.unauthorized
        }

        let groups = decoded.command?.data?.groups ?? []
        var rawBuckets: [(window: String, groupName: String, groupIndex: Int, fraction: Double, resetAt: Date?)] = []
        for (groupIndex, group) in groups.enumerated() {
            let groupName = group.name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            for bucket in group.buckets ?? [] {
                guard let fraction = bucket.remainingFraction else { continue }
                let window = bucket.window?.trimmingCharacters(in: .whitespacesAndNewlines)
                    ?? bucket.name?.trimmingCharacters(in: .whitespacesAndNewlines)
                    ?? bucket.id?.trimmingCharacters(in: .whitespacesAndNewlines)
                    ?? "Quota"
                let resetAt = bucket.resetTime.flatMap(Self.parseISO8601Date)
                rawBuckets.append((window: window, groupName: groupName, groupIndex: groupIndex, fraction: fraction, resetAt: resetAt))
            }
        }

        rawBuckets.sort { lhs, rhs in
            let lhsGroup = Self.groupPriority(lhs.groupName)
            let rhsGroup = Self.groupPriority(rhs.groupName)
            if lhsGroup != rhsGroup {
                return lhsGroup < rhsGroup
            }
            if lhs.groupIndex != rhs.groupIndex {
                return lhs.groupIndex < rhs.groupIndex
            }
            return Self.windowPriority(lhs.window) < Self.windowPriority(rhs.window)
        }

        let multiGroup = Set(rawBuckets.map(\.groupName).filter { !$0.isEmpty }).count > 1
        let windows = rawBuckets.map { bucket -> ProviderQuotaWindow in
            let baseLabel = Self.displayLabel(for: bucket.window)
            let label = multiGroup && !bucket.groupName.isEmpty ? "\(bucket.groupName) (\(baseLabel))" : baseLabel
            let clamped = min(1.0, max(0.0, bucket.fraction))
            return ProviderQuotaWindow(
                label: label,
                remainingPercent: Int((clamped * 100.0).rounded()),
                resetAt: bucket.resetAt)
        }

        return AntigravityUsage(windows: windows, fetchedAt: now)
    }

    public static func executableURL(
        environment: [String: String] = ProcessInfo.processInfo.environment,
        fileManager: FileManager = .default) -> URL?
    {
        if let override = environment["ANTIGRAVITY_CLI_PATH"],
           !override.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
           fileManager.isExecutableFile(atPath: override)
        {
            return URL(fileURLWithPath: override)
        }
        let home = fileManager.homeDirectoryForCurrentUser
        var paths = (environment["PATH"] ?? "").split(separator: ":").map { "\($0)/agy" }
        paths += [
            home.appendingPathComponent(".gemini/antigravity-cli/bin/agy").path,
            home.appendingPathComponent(".local/bin/agy").path,
            "/opt/homebrew/bin/agy",
            "/usr/local/bin/agy",
            "/Applications/Gemini.app/Contents/Helpers/agy",
        ]
        return paths.first(where: { fileManager.isExecutableFile(atPath: $0) }).map { URL(fileURLWithPath: $0) }
    }

    private static func runUsageCommand(executable: URL, homeDirectory: URL?) async throws -> Data {
        try await withCheckedThrowingContinuation { continuation in
            let process = Process()
            let output = Pipe()
            let errorPipe = Pipe()
            process.executableURL = executable
            process.arguments = ["usage", "--json"]
            if let homeDirectory {
                var env = ProcessInfo.processInfo.environment
                env["HOME"] = homeDirectory.path
                env["ANTIGRAVITY_HOME"] = nil
                process.environment = env
            }
            process.standardOutput = output
            process.standardError = errorPipe
            process.terminationHandler = { proc in
                let data = output.fileHandleForReading.readDataToEndOfFile()
                if proc.terminationStatus == 0, !data.isEmpty {
                    continuation.resume(returning: data)
                } else {
                    let stderr = String(data: errorPipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
                    if stderr.localizedCaseInsensitiveContains("login") || stderr.localizedCaseInsensitiveContains("auth") {
                        continuation.resume(throwing: CodexUsageError.unauthorized)
                    } else {
                        continuation.resume(throwing: CodexUsageError.network(
                            stderr.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                                ? "agy usage exited with status \(proc.terminationStatus)"
                                : stderr.trimmingCharacters(in: .whitespacesAndNewlines)))
                    }
                }
            }
            do {
                try process.run()
            } catch {
                continuation.resume(throwing: CodexUsageError.network(error.localizedDescription))
            }
        }
    }

    private static func groupPriority(_ groupName: String) -> Int {
        let lower = groupName.lowercased()
        if lower.contains("gemini") { return 0 }
        if lower.contains("claude") || lower.contains("gpt") { return 1 }
        return 2
    }

    private static func windowPriority(_ window: String) -> Int {
        switch window.lowercased() {
        case "5h", "5-hour": 0
        case "weekly": 1
        default: 2
        }
    }

    private static func displayLabel(for window: String) -> String {
        switch window.lowercased() {
        case "5h": "5-hour"
        case "weekly": "Weekly"
        default: window
        }
    }

    private static func parseISO8601Date(_ raw: String) -> Date? {
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = fractional.date(from: raw) {
            return date.timeIntervalSince1970 > 0 ? date : nil
        }
        let standard = ISO8601DateFormatter()
        standard.formatOptions = [.withInternetDateTime]
        guard let date = standard.date(from: raw), date.timeIntervalSince1970 > 0 else { return nil }
        return date
    }
}
