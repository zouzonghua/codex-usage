import Foundation
import Testing
@testable import CodexUsageCore

struct AntigravityUsageTests {
    @Test func decodesAntigravityUsageJSON() throws {
        let payload = Data(#"""
        {
            "status": "SUCCESS",
            "command": {
                "name": "usage",
                "data": {
                    "groups": [
                        {
                            "name": "Models",
                            "buckets": [
                                {"id": "weekly", "window": "weekly", "remaining_fraction": 0.1137, "reset_time": "2099-01-02T00:00:00Z"},
                                {"id": "5h", "window": "5h", "remaining_fraction": 0.711, "reset_time": "2099-01-01T05:00:00Z"}
                            ]
                        }
                    ]
                }
            }
        }
        """#.utf8)

        let usage = try AntigravityUsageClient.decodeUsageResponse(data: payload)

        #expect(usage.windows.count == 2)
        #expect(usage.windows[0].label == "5-hour")
        #expect(usage.windows[0].remainingPercent == 71)
        #expect(usage.windows[1].label == "Weekly")
        #expect(usage.windows[1].remainingPercent == 11)
    }

    @Test func ordersMultiGroupWindowsByGroupThenCadenceAndIgnoresEpochReset() throws {
        let payload = Data(#"""
        {
            "status": "SUCCESS",
            "command": {
                "name": "usage",
                "data": {
                    "groups": [
                        {
                            "name": "Claude and GPT models",
                            "buckets": [
                                {"id": "3p-weekly", "window": "weekly", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"},
                                {"id": "3p-5h", "window": "5h", "remaining_fraction": 1}
                            ]
                        },
                        {
                            "name": "Gemini Models",
                            "buckets": [
                                {"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.999, "reset_time": "2099-01-08T00:00:00Z"},
                                {"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.996, "reset_time": "2099-01-01T05:00:00Z"}
                            ]
                        }
                    ]
                }
            }
        }
        """#.utf8)

        let usage = try AntigravityUsageClient.decodeUsageResponse(data: payload)

        #expect(usage.windows.map(\.label) == [
            "Gemini Models (5-hour)",
            "Gemini Models (Weekly)",
            "Claude and GPT models (5-hour)",
            "Claude and GPT models (Weekly)",
        ])
        #expect(usage.windows[0].resetAt != nil)
        #expect(usage.windows[1].resetAt != nil)
        #expect(usage.windows[2].resetAt == nil)
        #expect(usage.windows[3].resetAt == nil)
    }

    @Test func importsAndSwitchesBetweenMultipleAntigravityAccounts() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("agy-store-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: root) }

        let systemHome = root.appendingPathComponent("system-agy", isDirectory: true)
        let appSupport = root.appendingPathComponent("app-support", isDirectory: true)
        try FileManager.default.createDirectory(at: systemHome, withIntermediateDirectories: true)

        let tokenURL = systemHome.appendingPathComponent(AntigravityAuthStore.tokenFileName)
        try Data(#"{"id_token_email":"agy1@example.com","token":"t1"}"#.utf8).write(to: tokenURL)

        let store = AntigravityAuthStore(
            applicationSupportURL: appSupport,
            environment: ["ANTIGRAVITY_HOME": systemHome.path])
        let account1 = try store.importLogin()
        #expect(account1.email == "agy1@example.com")

        try Data(#"{"id_token_email":"agy2@example.com","token":"t2"}"#.utf8).write(to: tokenURL)
        #expect(store.loadAccounts().count == 2)

        let switched = try store.switchToAccount(account1)
        #expect(switched.email == "agy1@example.com")
        #expect(store.loadAccounts().count == 2)
        #expect(throws: CodexUsageError.currentAccountRemoval) {
            try store.removeAccount(account1)
        }
    }

    @Test func supportsLegacyAntigravityTokenFileName() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("agy-legacy-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: root) }

        let systemHome = root.appendingPathComponent("system-agy", isDirectory: true)
        let appSupport = root.appendingPathComponent("app-support", isDirectory: true)
        try FileManager.default.createDirectory(at: systemHome, withIntermediateDirectories: true)

        let legacyURL = systemHome.appendingPathComponent(AntigravityAuthStore.legacyTokenFileName)
        try Data(#"{"id_token_email":"legacy@example.com","token":"t1"}"#.utf8).write(to: legacyURL)

        let store = AntigravityAuthStore(
            applicationSupportURL: appSupport,
            environment: ["ANTIGRAVITY_HOME": systemHome.path])
        let accounts = store.loadAccounts()
        #expect(accounts.count == 1)
        #expect(accounts[0].email == "legacy@example.com")

        let imported = try store.importLogin()
        #expect(imported.email == "legacy@example.com")
    }
}
