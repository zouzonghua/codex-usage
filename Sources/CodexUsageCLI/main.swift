import CodexUsageCore
import Foundation
#if os(Linux)
import Glibc
#else
import Darwin
#endif

@main
struct CodexUsageCommand {
    private static let help = """
        Usage: \(commandName) <command> [--provider codex|gemini|antigravity]

          status [--json]         Show quota for the active login
          accounts                List accounts and their IDs; * marks the active login
          import [home-path]      Save a login from auth.json (or oauth_creds.json for gemini)
          switch <id>             Activate a saved account by its listed ID
          remove <id>             Remove a saved account by its listed ID
          help [command]          Show general or command-specific help

        Options:
          -p, --provider <name>   Provider to target: codex (default), gemini, or antigravity

        For automation, use status --json for quota data and accounts to find the ID for switch.
        Successful commands exit with 0. Errors go to stderr and exit with 1.
        """

    private static var commandName: String {
        URL(fileURLWithPath: CommandLine.arguments[0]).lastPathComponent
    }

    private static let commandHelp = [
        "status": "status [--provider codex|gemini] [--json] — Query the active account's remaining quota and reset times.",
        "accounts": "accounts [--provider codex|gemini] — List account IDs and names. A leading * marks the active login.",
        "import": "import [--provider codex|gemini] [home-path] — Save login credentials from the directory.",
        "switch": "switch [--provider codex|gemini] <id> — Activate a saved ID from accounts.",
        "remove": "remove [--provider codex|gemini] <id> — Remove a saved account from accounts.",
    ]

    private static func showHelp(_ arguments: [String]) throws -> Bool {
        if arguments.isEmpty || arguments == ["--help"] || arguments == ["-h"] || arguments == ["help"] {
            print(self.help)
            return true
        }
        guard arguments.count == 2 else { return false }
        let command: String
        if arguments[0] == "help" {
            command = arguments[1]
        } else if arguments[1] == "--help" || arguments[1] == "-h" {
            command = arguments[0]
        } else {
            return false
        }
        guard let usage = self.commandHelp[command] else {
            throw CommandError("Unknown command: \(command). Run \(self.commandName) --help.")
        }
        print("Usage: \(self.commandName) \(usage)")
        return true
    }

    @MainActor
    static func main() async {
        umask(0o077)
        let arguments = Array(CommandLine.arguments.dropFirst())
        do {
            if try self.showHelp(arguments) { return }
            let (provider, commandArgs) = try self.parseProvider(arguments)
            let store = CodexAccountStore()
            let lock = try self.acquireStoreLock(store)
            defer { close(lock) }
            switch provider {
            case .codex:
                try await self.runCodex(commandArgs, store: store)
            case .gemini:
                try await self.runGemini(commandArgs, store: GeminiAuthStore())
            case .antigravity:
                try await self.runAntigravity(commandArgs)
            }
        } catch {
            FileHandle.standardError.write(Data("\(self.commandName): \(error.localizedDescription)\n".utf8))
            exit(1)
        }
    }

    private static func parseProvider(_ arguments: [String]) throws -> (UsageProvider, [String]) {
        var provider: UsageProvider = .codex
        var filtered: [String] = []
        var index = 0
        while index < arguments.count {
            let arg = arguments[index]
            if arg == "--provider" || arg == "-p" {
                guard index + 1 < arguments.count,
                      let parsed = UsageProvider(rawValue: arguments[index + 1].lowercased())
                else {
                    throw CommandError("Invalid provider. Expected 'codex' or 'gemini'.")
                }
                provider = parsed
                index += 2
                continue
            }
            if arg.hasPrefix("--provider=") {
                let raw = String(arg.dropFirst("--provider=".count)).lowercased()
                guard let parsed = UsageProvider(rawValue: raw) else {
                    throw CommandError("Invalid provider. Expected 'codex' or 'gemini'.")
                }
                provider = parsed
                index += 1
                continue
            }
            filtered.append(arg)
            index += 1
        }
        return (provider, filtered)
    }

    private static func acquireStoreLock(_ store: CodexAccountStore) throws -> Int32 {
        let directory = store.applicationSupportURL
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        let path = directory.appendingPathComponent("credentials.lock").path
        let descriptor = open(path, O_WRONLY | O_CREAT | O_CLOEXEC | O_NOFOLLOW, 0o600)
        guard descriptor >= 0 else {
            throw CommandError("Cannot open the credential store lock.")
        }
        while lockf(descriptor, F_LOCK, 0) != 0 {
            if errno == EINTR { continue }
            close(descriptor)
            throw CommandError("Cannot lock the credential store.")
        }
        return descriptor
    }

    @MainActor
    private static func runCodex(_ arguments: [String], store: CodexAccountStore) async throws {
        switch arguments.first {
        case "status" where arguments.count == 1 || arguments == ["status", "--json"]:
            guard let account = store.loadAccounts().first(where: { $0.source == .system }) else {
                throw CommandError("No active file-based login. Run codex login with file credential storage.")
            }
            let (usage, _) = try await CodexAuthCoordinator(store: store).fetchUsage(for: account, client: CodexUsageClient())
            if arguments.count == 2 {
                let encoder = JSONEncoder()
                encoder.dateEncodingStrategy = .iso8601
                encoder.outputFormatting = [.sortedKeys]
                print(String(decoding: try encoder.encode(Status(account: account.displayName, usage: usage)), as: UTF8.self))
            } else {
                print("Account: \(account.displayName)")
                self.printWindow("5-hour", usage.primary)
                self.printWindow("Weekly", usage.secondary)
            }
        case "accounts" where arguments.count == 1:
            for account in store.loadAccounts() {
                let marker = account.source == .system ? "*" : " "
                print("\(marker) \(account.id)\t\(account.displayName)")
            }
        case "import" where arguments.count <= 2:
            let home = arguments.dropFirst().first.map { URL(fileURLWithPath: $0, isDirectory: true) }
            let account = try store.importLogin(at: home ?? store.systemHomeURL)
            print("Saved \(account.displayName)")
        case "switch" where arguments.count == 2:
            guard let account = store.loadAccounts().first(where: { $0.id == arguments[1] }) else {
                throw CommandError("Unknown account ID. Run \(self.commandName) accounts to list IDs.")
            }
            try store.activate(account)
            print("Active file-based login: \(account.displayName). Start a new Codex session with file credential storage.")
        case "remove" where arguments.count == 2:
            guard let account = store.loadAccounts().first(where: { $0.id == arguments[1] }) else {
                throw CommandError("Unknown account ID. Run \(self.commandName) accounts to list IDs.")
            }
            try store.removeAccount(account)
            print("Removed \(account.displayName)")
        default:
            throw CommandError(self.help)
        }
    }

    @MainActor
    private static func runGemini(_ arguments: [String], store: GeminiAuthStore) async throws {
        switch arguments.first {
        case "status" where arguments.count == 1 || arguments == ["status", "--json"]:
            guard let account = store.loadAccounts().first(where: { $0.source == .system }) else {
                throw CommandError("No active Gemini login found. Run gemini first to authenticate.")
            }
            let (usage, _) = try await GeminiAuthCoordinator(store: store).fetchUsage(
                for: account,
                client: GeminiUsageClient())
            if arguments.count == 2 {
                let encoder = JSONEncoder()
                encoder.dateEncodingStrategy = .iso8601
                encoder.outputFormatting = [.sortedKeys]
                let payload = GeminiStatus(account: account.displayName, usage: usage)
                print(String(decoding: try encoder.encode(payload), as: UTF8.self))
            } else {
                print("Account: \(account.displayName)")
                if let tier = usage.tierName, !tier.isEmpty {
                    print("Plan: \(tier)")
                }
                if usage.windows.isEmpty {
                    print("Quota: unavailable")
                } else {
                    for window in usage.windows {
                        print("\(window.label): \(window.remainingPercent)% remaining (resets: \(self.date(window.resetAt)))")
                    }
                }
            }
        case "accounts" where arguments.count == 1:
            for account in store.loadAccounts() {
                let marker = account.source == .system ? "*" : " "
                print("\(marker) \(account.id)\t\(account.displayName)")
            }
        case "import" where arguments.count <= 2:
            let home = arguments.dropFirst().first.map { URL(fileURLWithPath: $0, isDirectory: true) }
            let account = try store.importLogin(at: home ?? store.systemHomeURL)
            print("Saved \(account.displayName)")
        case "switch" where arguments.count == 2:
            guard let account = store.loadAccounts().first(where: { $0.id == arguments[1] }) else {
                throw CommandError("Unknown Gemini account ID. Run \(self.commandName) accounts --provider gemini to list IDs.")
            }
            let switched = try store.switchToAccount(account)
            print("Active Gemini login: \(switched.displayName).")
        case "remove" where arguments.count == 2:
            guard let account = store.loadAccounts().first(where: { $0.id == arguments[1] }) else {
                throw CommandError("Unknown Gemini account ID. Run \(self.commandName) accounts --provider gemini to list IDs.")
            }
            try store.removeAccount(account)
            print("Removed \(account.displayName)")
        default:
            throw CommandError(self.help)
        }
    }

    @MainActor
    private static func runAntigravity(_ arguments: [String]) async throws {
        switch arguments.first {
        case "status" where arguments.count == 1 || arguments == ["status", "--json"]:
            let usage = try await AntigravityUsageClient().fetchUsage()
            if arguments.count == 2 {
                let encoder = JSONEncoder()
                encoder.dateEncodingStrategy = .iso8601
                encoder.outputFormatting = [.sortedKeys]
                let payload = AntigravityStatus(windows: usage.windows)
                print(String(decoding: try encoder.encode(payload), as: UTF8.self))
            } else {
                print("Account: Antigravity (agy)")
                if usage.windows.isEmpty {
                    print("Quota: unavailable")
                } else {
                    for window in usage.windows {
                        print("\(window.label): \(window.remainingPercent)% remaining (resets: \(self.date(window.resetAt)))")
                    }
                }
            }
        case "accounts" where arguments.count == 1:
            print("* system\tAntigravity (agy)")
        default:
            throw CommandError(self.help)
        }
    }

    private static func printWindow(_ name: String, _ window: CodexRateWindow?) {
        guard let window else {
            print("\(name): unavailable")
            return
        }
        print("\(name): \(window.remainingPercent)% remaining (resets: \(self.date(window.resetAt)))")
    }

    private static func date(_ value: Date?) -> String {
        value.map { ISO8601DateFormatter().string(from: $0) } ?? "unknown"
    }

    private struct CommandError: LocalizedError {
        let errorDescription: String?

        init(_ message: String) {
            self.errorDescription = message
        }
    }

    private struct Status: Encodable {
        struct Window: Encodable {
            let remainingPercent: Int
            let resetAt: Date?

            init(_ window: CodexRateWindow) {
                self.remainingPercent = window.remainingPercent
                self.resetAt = window.resetAt
            }
        }

        let account: String
        let primary: Window?
        let secondary: Window?

        init(account: String, usage: CodexUsage) {
            self.account = account
            self.primary = usage.primary.map(Window.init)
            self.secondary = usage.secondary.map(Window.init)
        }
    }

    private struct GeminiStatus: Encodable {
        let provider = "gemini"
        let account: String
        let plan: String?
        let windows: [ProviderQuotaWindow]

        init(account: String, usage: GeminiUsage) {
            self.account = account
            self.plan = usage.tierName
            self.windows = usage.windows
        }
    }

    private struct AntigravityStatus: Encodable {
        let provider = "antigravity"
        let account = "Antigravity (agy)"
        let windows: [ProviderQuotaWindow]
    }
}
