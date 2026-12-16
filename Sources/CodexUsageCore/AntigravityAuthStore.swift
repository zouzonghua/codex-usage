import Foundation

public struct AntigravityAccount: Codable, Equatable, Identifiable, Sendable {
    public enum Source: String, Codable, Sendable {
        case system
        case saved
    }

    public let id: String
    public let email: String
    public let digest: String
    public let homePath: String
    public let source: Source

    public init(id: String, email: String, digest: String, homePath: String, source: Source) {
        self.id = id
        self.email = email
        self.digest = digest
        self.homePath = homePath
        self.source = source
    }

    public var cacheKey: String {
        if !self.email.isEmpty {
            return "antigravity:\(self.email.lowercased())"
        }
        return "antigravity:\(self.digest)"
    }

    public var displayName: String {
        if !self.email.isEmpty { return self.email }
        if self.source == .system {
            return "Antigravity (\(String(self.digest.prefix(8))))"
        }
        return "Antigravity (\(String(self.id.prefix(8))))"
    }
}

public final class AntigravityAuthStore: @unchecked Sendable {
    public static let tokenFileName = "antigravity-oauth-token-unified"
    public static let legacyTokenFileName = "antigravity-oauth-token"
    public static let tokenFileNames = [tokenFileName, legacyTokenFileName]

    private struct SavedAccount: Codable, Equatable {
        let id: String
        let homePath: String
        let email: String
        let digest: String
    }

    public let applicationSupportURL: URL
    private let fileManager: FileManager
    private let environment: [String: String]

    public init(
        applicationSupportURL: URL? = nil,
        environment: [String: String] = ProcessInfo.processInfo.environment,
        fileManager: FileManager = .default)
    {
        self.fileManager = fileManager
        self.environment = environment
        self.applicationSupportURL = applicationSupportURL
            ?? Self.defaultApplicationSupport(environment: environment, fileManager: fileManager)
    }

    private static func defaultApplicationSupport(environment: [String: String], fileManager: FileManager) -> URL {
        #if os(Linux)
        let dataHome: URL
        if let path = environment["XDG_DATA_HOME"], path.hasPrefix("/") {
            dataHome = URL(fileURLWithPath: path, isDirectory: true)
        } else {
            dataHome = fileManager.homeDirectoryForCurrentUser.appendingPathComponent(".local/share", isDirectory: true)
        }
        #else
        let dataHome = fileManager.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        #endif
        return dataHome.appendingPathComponent("CodexUsage", isDirectory: true)
    }

    public var systemHomeURL: URL {
        if let raw = self.environment["ANTIGRAVITY_HOME"],
           !raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        {
            return URL(fileURLWithPath: raw, isDirectory: true)
        }
        return self.fileManager.homeDirectoryForCurrentUser
            .appendingPathComponent(".gemini/antigravity-cli", isDirectory: true)
    }

    private var savedAccountsURL: URL {
        self.applicationSupportURL.appendingPathComponent("antigravity-accounts.json", isDirectory: false)
    }

    private var savedHomesURL: URL {
        self.applicationSupportURL.appendingPathComponent("antigravity-accounts", isDirectory: true)
    }

    public func loadAccounts() -> [AntigravityAccount] {
        var accounts: [AntigravityAccount] = []
        if let system = self.account(id: "system", homeURL: self.systemHomeURL, source: .system) {
            accounts.append(system)
        }
        for account in self.managedAccounts() {
            if !accounts.contains(where: { Self.sameIdentity($0, account) }) {
                accounts.append(account)
            }
        }
        return accounts
    }

    public func managedAccounts() -> [AntigravityAccount] {
        var accounts: [AntigravityAccount] = []
        var knownPaths: Set<String> = []
        for saved in self.loadSavedAccounts() {
            let homeURL = URL(fileURLWithPath: saved.homePath, isDirectory: true)
            guard (try? self.validateManagedHome(homeURL)) != nil,
                  knownPaths.insert(homeURL.standardizedFileURL.path).inserted else { continue }
            accounts.append(self.account(id: saved.id, homeURL: homeURL, source: .saved)
                ?? AntigravityAccount(
                    id: saved.id,
                    email: saved.email,
                    digest: saved.digest,
                    homePath: homeURL.path,
                    source: .saved))
        }
        let directories = (try? self.fileManager.contentsOfDirectory(
            at: self.savedHomesURL, includingPropertiesForKeys: [.isDirectoryKey], options: [.skipsHiddenFiles])) ?? []
        for directory in directories.sorted(by: { $0.path < $1.path }) where directory.hasDirectoryPath {
            guard (try? self.validateManagedHome(directory)) != nil,
                  knownPaths.insert(directory.standardizedFileURL.path).inserted else { continue }
            if let acc = self.account(id: directory.lastPathComponent, homeURL: directory, source: .saved) {
                accounts.append(acc)
            }
        }
        return accounts
    }

    public func resolvedTokenFileName(in directory: URL) -> String {
        for name in Self.tokenFileNames {
            if self.fileManager.fileExists(atPath: directory.appendingPathComponent(name, isDirectory: false).path) {
                return name
            }
        }
        return Self.tokenFileName
    }

    public func tokenData(for account: AntigravityAccount) throws -> Data {
        let dir = URL(fileURLWithPath: account.homePath, isDirectory: true)
        let url = dir.appendingPathComponent(self.resolvedTokenFileName(in: dir), isDirectory: false)
        guard self.fileManager.fileExists(atPath: url.path) else { throw CodexUsageError.authFileMissing }
        return try Data(contentsOf: url)
    }

    public func isCurrentAccount(_ account: AntigravityAccount) -> Bool {
        if account.source == .system { return true }
        guard let system = self.account(id: "system", homeURL: self.systemHomeURL, source: .system) else {
            return false
        }
        return Self.sameIdentity(system, account)
    }

    public func importLogin(at homeURL: URL? = nil) throws -> AntigravityAccount {
        let baseURL = homeURL ?? self.systemHomeURL
        let candidates = [
            baseURL,
            baseURL.appendingPathComponent(".gemini/antigravity-cli", isDirectory: true),
        ].flatMap { dir in
            Self.tokenFileNames.map { dir.appendingPathComponent($0, isDirectory: false) }
        }
        guard let tokenURL = candidates.first(where: { self.fileManager.fileExists(atPath: $0.path) }),
              let data = try? Data(contentsOf: tokenURL), !data.isEmpty
        else {
            throw CodexUsageError.authFileMissing
        }
        let parsed = try Self.parseTokenMetadata(data: data)
        var saved = self.loadSavedAccounts()
        if let existing = self.managedAccounts().first(where: { Self.sameMetadata($0, email: parsed.email, digest: parsed.digest) }) {
            let targetHome = URL(fileURLWithPath: existing.homePath, isDirectory: true)
            try self.writePrivate(data, to: targetHome.appendingPathComponent(Self.tokenFileName, isDirectory: false))
            let updated = AntigravityAccount(
                id: existing.id,
                email: parsed.email,
                digest: parsed.digest,
                homePath: targetHome.standardizedFileURL.path,
                source: .saved)
            saved.removeAll { $0.id == updated.id }
            saved.append(SavedAccount(id: updated.id, homePath: updated.homePath, email: updated.email, digest: updated.digest))
            try self.saveSavedAccounts(saved)
            return updated
        }

        let id = UUID().uuidString.lowercased()
        let targetHome = self.savedHomesURL.appendingPathComponent(id, isDirectory: true)
        try self.writePrivate(data, to: targetHome.appendingPathComponent(Self.tokenFileName, isDirectory: false))
        let account = AntigravityAccount(
            id: id,
            email: parsed.email,
            digest: parsed.digest,
            homePath: targetHome.standardizedFileURL.path,
            source: .saved)
        saved.append(SavedAccount(id: account.id, homePath: account.homePath, email: account.email, digest: account.digest))
        try self.saveSavedAccounts(saved)
        return account
    }

    public func switchToAccount(_ account: AntigravityAccount) throws -> AntigravityAccount {
        if account.source == .system { return account }
        let sourceHome = URL(fileURLWithPath: account.homePath, isDirectory: true)
        try self.validateManagedHome(sourceHome)
        let targetData = try Data(contentsOf: sourceHome.appendingPathComponent(Self.tokenFileName, isDirectory: false))

        _ = try? self.importLogin(at: self.systemHomeURL)

        try self.fileManager.createDirectory(at: self.systemHomeURL, withIntermediateDirectories: true)
        let systemTokenURL = self.systemHomeURL.appendingPathComponent(
            self.resolvedTokenFileName(in: self.systemHomeURL),
            isDirectory: false)
        try self.writePrivate(targetData, to: systemTokenURL)

        let parsed = try Self.parseTokenMetadata(data: targetData)
        return AntigravityAccount(
            id: "system",
            email: parsed.email,
            digest: parsed.digest,
            homePath: self.systemHomeURL.standardizedFileURL.path,
            source: .system)
    }

    public func removeAccount(_ account: AntigravityAccount) throws {
        guard account.source == .saved, !self.isCurrentAccount(account) else {
            throw CodexUsageError.currentAccountRemoval
        }
        let homeURL = URL(fileURLWithPath: account.homePath, isDirectory: true)
        try self.validateManagedHome(homeURL)
        var saved = self.loadSavedAccounts()
        saved.removeAll { $0.id == account.id || $0.homePath == homeURL.standardizedFileURL.path }
        try self.saveSavedAccounts(saved)
        if self.fileManager.fileExists(atPath: homeURL.path) {
            try self.fileManager.removeItem(at: homeURL)
        }
    }

    @discardableResult
    public func replaceToken(for account: AntigravityAccount, with data: Data, expectedData: Data) throws -> Bool {
        let homeURL = URL(fileURLWithPath: account.homePath, isDirectory: true)
        let tokenURL = homeURL.appendingPathComponent(Self.tokenFileName, isDirectory: false)
        let current = try? Data(contentsOf: tokenURL)
        if let current, current != expectedData {
            return false
        }
        try self.writePrivate(data, to: tokenURL)
        return true
    }

    public static func parseTokenMetadata(data: Data) throws -> (email: String, digest: String) {
        guard !data.isEmpty else { throw CodexUsageError.invalidAuth }
        let digest = Self.fnv1aHex(data)
        var email = ""
        if let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
            if let direct = (obj["id_token_email"] as? String)
                ?? (obj["email"] as? String)
                ?? (obj["account_email"] as? String)
            {
                email = direct.trimmingCharacters(in: .whitespacesAndNewlines)
            } else if let idToken = (obj["id_token"] as? String) ?? (obj["idToken"] as? String),
                      let claims = Self.jwtClaims(idToken),
                      let claimEmail = claims["email"] as? String
            {
                email = claimEmail.trimmingCharacters(in: .whitespacesAndNewlines)
            }
        }
        return (email, digest)
    }

    private func account(id: String, homeURL: URL, source: AntigravityAccount.Source) -> AntigravityAccount? {
        let tokenURL = homeURL.appendingPathComponent(self.resolvedTokenFileName(in: homeURL), isDirectory: false)
        guard let data = try? Data(contentsOf: tokenURL),
              let meta = try? Self.parseTokenMetadata(data: data)
        else {
            return nil
        }
        return AntigravityAccount(
            id: id,
            email: meta.email,
            digest: meta.digest,
            homePath: homeURL.standardizedFileURL.path,
            source: source)
    }

    private static func sameIdentity(_ lhs: AntigravityAccount, _ rhs: AntigravityAccount) -> Bool {
        Self.sameMetadata(lhs, email: rhs.email, digest: rhs.digest)
    }

    private static func sameMetadata(_ account: AntigravityAccount, email: String, digest: String) -> Bool {
        if !account.email.isEmpty && !email.isEmpty {
            return account.email.caseInsensitiveCompare(email) == .orderedSame
        }
        return !account.digest.isEmpty && account.digest == digest
    }

    private func validateManagedHome(_ homeURL: URL) throws {
        let parent = self.savedHomesURL.standardizedFileURL.resolvingSymlinksInPath()
        guard homeURL.standardizedFileURL.deletingLastPathComponent().resolvingSymlinksInPath() == parent,
              homeURL.standardizedFileURL.resolvingSymlinksInPath().deletingLastPathComponent() == parent else {
            throw CodexUsageError.accountStorage("目录不属于此应用的已保存 Antigravity 账号")
        }
    }

    private func writePrivate(_ data: Data, to url: URL) throws {
        try self.fileManager.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try data.write(to: url, options: .atomic)
        try self.fileManager.setAttributes(
            [.posixPermissions: NSNumber(value: Int16(0o600))],
            ofItemAtPath: url.path)
    }

    private func loadSavedAccounts() -> [SavedAccount] {
        guard let data = try? Data(contentsOf: self.savedAccountsURL) else { return [] }
        return (try? JSONDecoder().decode([SavedAccount].self, from: data)) ?? []
    }

    private func saveSavedAccounts(_ accounts: [SavedAccount]) throws {
        try self.fileManager.createDirectory(at: self.applicationSupportURL, withIntermediateDirectories: true)
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        let data = try encoder.encode(accounts)
        try data.write(to: self.savedAccountsURL, options: .atomic)
        try? self.fileManager.setAttributes(
            [.posixPermissions: NSNumber(value: Int16(0o600))],
            ofItemAtPath: self.savedAccountsURL.path)
    }

    private static func fnv1aHex(_ data: Data) -> String {
        var hash: UInt64 = 14_695_981_039_346_656_037
        for byte in data {
            hash ^= UInt64(byte)
            hash &*= 1_099_511_628_211
        }
        return String(format: "%016llx", hash)
    }

    private static func jwtClaims(_ token: String) -> [String: Any]? {
        let parts = token.split(separator: ".")
        guard parts.count >= 2 else { return nil }
        var encoded = String(parts[1]).replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        encoded += String(repeating: "=", count: (4 - encoded.count % 4) % 4)
        guard let data = Data(base64Encoded: encoded) else { return nil }
        return try? JSONSerialization.jsonObject(with: data) as? [String: Any]
    }
}
