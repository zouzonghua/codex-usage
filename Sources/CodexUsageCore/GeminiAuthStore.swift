import Foundation

public final class GeminiAuthStore {
    private struct SavedAccount: Codable, Equatable {
        let id: String
        let homePath: String
        let email: String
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
        for key in ["GEMINI_HOME", "GEMINI_CLI_HOME"] {
            if let rawHome = self.environment[key],
               !rawHome.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            {
                return URL(fileURLWithPath: rawHome, isDirectory: true)
            }
        }
        return self.fileManager.homeDirectoryForCurrentUser.appendingPathComponent(".gemini", isDirectory: true)
    }

    private var savedAccountsURL: URL {
        self.applicationSupportURL.appendingPathComponent("gemini-accounts.json", isDirectory: false)
    }

    private var savedHomesURL: URL {
        self.applicationSupportURL.appendingPathComponent("gemini-accounts", isDirectory: true)
    }

    public func loadAccounts() -> [GeminiAccount] {
        var accounts: [GeminiAccount] = []
        if let system = self.account(id: "system", homeURL: self.systemHomeURL, source: .system) {
            accounts.append(system)
        }
        for account in self.managedAccounts() {
            if !accounts.contains(where: { Self.sameEmail($0.email, account.email) }) {
                accounts.append(account)
            }
        }
        return accounts
    }

    public func managedAccounts() -> [GeminiAccount] {
        var accounts: [GeminiAccount] = []
        var knownPaths: Set<String> = []
        for saved in self.loadSavedAccounts() {
            let homeURL = URL(fileURLWithPath: saved.homePath, isDirectory: true)
            guard (try? self.validateManagedHome(homeURL)) != nil,
                  knownPaths.insert(homeURL.standardizedFileURL.path).inserted else { continue }
            accounts.append(self.account(id: saved.id, homeURL: homeURL, source: .saved)
                ?? GeminiAccount(id: saved.id, email: saved.email, homePath: homeURL.path, source: .saved))
        }
        let directories = (try? self.fileManager.contentsOfDirectory(
            at: self.savedHomesURL, includingPropertiesForKeys: [.isDirectoryKey], options: [.skipsHiddenFiles])) ?? []
        for directory in directories.sorted(by: { $0.path < $1.path }) where directory.hasDirectoryPath {
            guard (try? self.validateManagedHome(directory)) != nil,
                  knownPaths.insert(directory.standardizedFileURL.path).inserted else { continue }
            accounts.append(self.account(id: directory.lastPathComponent, homeURL: directory, source: .saved)
                ?? GeminiAccount(id: directory.lastPathComponent, email: "", homePath: directory.path, source: .saved))
        }
        return accounts
    }

    public func authData(for account: GeminiAccount) throws -> Data {
        let url = URL(fileURLWithPath: account.homePath).appendingPathComponent("oauth_creds.json", isDirectory: false)
        guard self.fileManager.fileExists(atPath: url.path) else { throw CodexUsageError.authFileMissing }
        return try Data(contentsOf: url)
    }

    public func credentials(for account: GeminiAccount) throws -> GeminiCredentials {
        let homeURL = URL(fileURLWithPath: account.homePath, isDirectory: true)
        let data = try self.authData(for: account)
        let googleAccountsData = try? Data(contentsOf: homeURL.appendingPathComponent("google_accounts.json", isDirectory: false))
        return try Self.parseCredentials(data: data, googleAccountsData: googleAccountsData)
    }

    public func isCurrentAccount(_ account: GeminiAccount) -> Bool {
        if account.source == .system { return true }
        guard let system = self.account(id: "system", homeURL: self.systemHomeURL, source: .system) else {
            return false
        }
        return Self.sameEmail(system.email, account.email)
    }

    public func synchronizeSystemCredentials() throws {
        let authURL = self.systemHomeURL.appendingPathComponent("oauth_creds.json", isDirectory: false)
        guard let data = try? Data(contentsOf: authURL) else { return }
        let googleAccountsURL = self.systemHomeURL.appendingPathComponent("google_accounts.json", isDirectory: false)
        let googleAccountsData = try? Data(contentsOf: googleAccountsURL)
        guard let credentials = try? Self.parseCredentials(data: data, googleAccountsData: googleAccountsData),
              let email = credentials.email else { return }
        guard let saved = self.managedAccounts().first(where: { Self.sameEmail($0.email, email) }) else {
            return
        }
        let targetURL = URL(fileURLWithPath: saved.homePath, isDirectory: true)
        let targetCredsURL = targetURL.appendingPathComponent("oauth_creds.json", isDirectory: false)
        if (try? Data(contentsOf: targetCredsURL)) != data {
            try self.writePrivate(data, to: targetCredsURL)
        }
        if let googleAccountsData {
            let targetAccountsURL = targetURL.appendingPathComponent("google_accounts.json", isDirectory: false)
            if (try? Data(contentsOf: targetAccountsURL)) != googleAccountsData {
                try self.writePrivate(googleAccountsData, to: targetAccountsURL)
            }
        }
    }

    public func importLogin(at homeURL: URL? = nil) throws -> GeminiAccount {
        let sourceHome = homeURL ?? self.systemHomeURL
        let credsURL = sourceHome.appendingPathComponent("oauth_creds.json", isDirectory: false)
        guard let data = try? Data(contentsOf: credsURL) else {
            throw CodexUsageError.authFileMissing
        }
        let googleAccountsURL = sourceHome.appendingPathComponent("google_accounts.json", isDirectory: false)
        let googleAccountsData = try? Data(contentsOf: googleAccountsURL)
        let credentials = try Self.parseCredentials(data: data, googleAccountsData: googleAccountsData)
        return try self.archiveCredentials(data: data, googleAccountsData: googleAccountsData, credentials: credentials)
    }

    public func archiveCredentials(
        data: Data,
        googleAccountsData: Data?,
        credentials: GeminiCredentials) throws -> GeminiAccount
    {
        let email = credentials.email ?? ""
        var saved = self.loadSavedAccounts()
        if let existing = self.managedAccounts().first(where: { Self.sameEmail($0.email, email) }) {
            let homeURL = URL(fileURLWithPath: existing.homePath, isDirectory: true)
            try self.writePrivate(data, to: homeURL.appendingPathComponent("oauth_creds.json", isDirectory: false))
            if let googleAccountsData {
                try self.writePrivate(googleAccountsData, to: homeURL.appendingPathComponent("google_accounts.json", isDirectory: false))
            } else if !email.isEmpty {
                try self.writeGoogleAccounts(email: email, to: homeURL)
            }
            let updated = GeminiAccount(id: existing.id, email: email, homePath: homeURL.standardizedFileURL.path, source: .saved)
            saved.removeAll { $0.id == updated.id }
            saved.append(SavedAccount(id: updated.id, homePath: updated.homePath, email: updated.email))
            try self.saveSavedAccounts(saved)
            return updated
        }

        let id = UUID().uuidString.lowercased()
        let homeURL = self.savedHomesURL.appendingPathComponent(id, isDirectory: true)
        try self.writePrivate(data, to: homeURL.appendingPathComponent("oauth_creds.json", isDirectory: false))
        if let googleAccountsData {
            try self.writePrivate(googleAccountsData, to: homeURL.appendingPathComponent("google_accounts.json", isDirectory: false))
        } else if !email.isEmpty {
            try self.writeGoogleAccounts(email: email, to: homeURL)
        }
        let account = GeminiAccount(id: id, email: email, homePath: homeURL.standardizedFileURL.path, source: .saved)
        saved.append(SavedAccount(id: account.id, homePath: account.homePath, email: account.email))
        try self.saveSavedAccounts(saved)
        return account
    }

    public func switchToAccount(_ account: GeminiAccount) throws -> GeminiAccount {
        if account.source == .system { return account }
        let sourceHome = URL(fileURLWithPath: account.homePath, isDirectory: true)
        try self.validateManagedHome(sourceHome)
        let targetCreds = try Data(contentsOf: sourceHome.appendingPathComponent("oauth_creds.json", isDirectory: false))
        let targetAccountsData = try? Data(contentsOf: sourceHome.appendingPathComponent("google_accounts.json", isDirectory: false))
        let targetCredentials = try Self.parseCredentials(data: targetCreds, googleAccountsData: targetAccountsData)

        // 先保存当前系统账号最新凭据，防止切走后丢失已刷新的 token
        if (try? self.importLogin(at: self.systemHomeURL)) == nil {
            // 当前系统无有效登录时忽略回写
        }

        try self.fileManager.createDirectory(at: self.systemHomeURL, withIntermediateDirectories: true)
        let systemCredsURL = self.systemHomeURL.appendingPathComponent("oauth_creds.json", isDirectory: false)
        try self.writePrivate(targetCreds, to: systemCredsURL)

        let systemAccountsURL = self.systemHomeURL.appendingPathComponent("google_accounts.json", isDirectory: false)
        if let targetAccountsData {
            try self.writePrivate(targetAccountsData, to: systemAccountsURL)
        } else if let email = targetCredentials.email, !email.isEmpty {
            try self.writeGoogleAccounts(email: email, to: self.systemHomeURL)
        }

        return GeminiAccount(
            id: "system",
            email: targetCredentials.email ?? account.email,
            homePath: self.systemHomeURL.standardizedFileURL.path,
            source: .system)
    }

    public func removeAccount(_ account: GeminiAccount) throws {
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
    public func replaceCredentials(for account: GeminiAccount, with data: Data, expectedData: Data) throws -> Bool {
        let homeURL = URL(fileURLWithPath: account.homePath, isDirectory: true)
        let credsURL = homeURL.appendingPathComponent("oauth_creds.json", isDirectory: false)
        let current = try? Data(contentsOf: credsURL)
        if let current, current != expectedData {
            return false
        }
        try self.writePrivate(data, to: credsURL)
        try? self.synchronizeSystemCredentials()
        return true
    }

    public static func parseCredentials(data: Data, googleAccountsData: Data? = nil) throws -> GeminiCredentials {
        guard let json = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let accessToken = Self.nonEmptyString(json["access_token"])
        else {
            throw CodexUsageError.invalidAuth
        }
        let refreshToken = Self.nonEmptyString(json["refresh_token"])
        let idToken = Self.nonEmptyString(json["id_token"])

        var email: String?
        if let googleAccountsData,
           let accountsJSON = try? JSONSerialization.jsonObject(with: googleAccountsData) as? [String: Any]
        {
            email = Self.nonEmptyString(accountsJSON["active"])
        }
        if email == nil, let idToken, let claims = Self.jwtClaims(idToken) {
            email = Self.nonEmptyString(claims["email"])
        }

        var expiresAt: Date?
        if let expiryRaw = (json["expiry_date"] as? NSNumber)?.doubleValue {
            let seconds = expiryRaw > 10_000_000_000 ? expiryRaw / 1000.0 : expiryRaw
            expiresAt = Date(timeIntervalSince1970: seconds)
        }

        return GeminiCredentials(
            accessToken: accessToken,
            refreshToken: refreshToken,
            idToken: idToken,
            email: email,
            expiresAt: expiresAt)
    }

    private func account(id: String, homeURL: URL, source: GeminiAccount.Source) -> GeminiAccount? {
        let credsURL = homeURL.appendingPathComponent("oauth_creds.json", isDirectory: false)
        guard let data = try? Data(contentsOf: credsURL) else { return nil }
        let googleAccountsURL = homeURL.appendingPathComponent("google_accounts.json", isDirectory: false)
        let googleAccountsData = try? Data(contentsOf: googleAccountsURL)
        guard let credentials = try? Self.parseCredentials(data: data, googleAccountsData: googleAccountsData) else {
            return nil
        }
        return GeminiAccount(
            id: id,
            email: credentials.email ?? (source == .system ? "" : id),
            homePath: homeURL.standardizedFileURL.path,
            source: source)
    }

    private func validateManagedHome(_ homeURL: URL) throws {
        let parent = self.savedHomesURL.standardizedFileURL.resolvingSymlinksInPath()
        guard homeURL.standardizedFileURL.deletingLastPathComponent().resolvingSymlinksInPath() == parent,
              homeURL.standardizedFileURL.resolvingSymlinksInPath().deletingLastPathComponent() == parent else {
            throw CodexUsageError.accountStorage("目录不属于此应用的已保存 Gemini 账号")
        }
    }

    private static func sameEmail(_ lhs: String?, _ rhs: String?) -> Bool {
        guard let lhs = lhs?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(), !lhs.isEmpty,
              let rhs = rhs?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(), !rhs.isEmpty
        else {
            return false
        }
        return lhs == rhs
    }

    private func writeGoogleAccounts(email: String, to directory: URL) throws {
        let payload = ["active": email, "old": []] as [String: Any]
        let data = try JSONSerialization.data(withJSONObject: payload, options: [.prettyPrinted, .sortedKeys])
        try self.writePrivate(data, to: directory.appendingPathComponent("google_accounts.json", isDirectory: false))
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

    private static func nonEmptyString(_ value: Any?) -> String? {
        guard let value = value as? String else { return nil }
        let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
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
