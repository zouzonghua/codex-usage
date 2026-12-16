import Foundation
import Testing
@testable import CodexUsageCore

struct GeminiUsageTests {
    @Test func parsesOAuthCredentialsAndGoogleAccountsEmail() throws {
        let credsData = try JSONSerialization.data(withJSONObject: [
            "access_token": "ya29.access",
            "refresh_token": "1//refresh",
            "expiry_date": 2_000_000_000_000.0,
        ])
        let accountsData = try JSONSerialization.data(withJSONObject: [
            "active": "gemini.user@example.com",
            "old": [],
        ])

        let credentials = try GeminiAuthStore.parseCredentials(data: credsData, googleAccountsData: accountsData)

        #expect(credentials.accessToken == "ya29.access")
        #expect(credentials.refreshToken == "1//refresh")
        #expect(credentials.email == "gemini.user@example.com")
        #expect(credentials.expiresAt == Date(timeIntervalSince1970: 2_000_000_000))
    }

    @Test func extractsOAuthConfigFromJavaScript() {
        let source = """
        const OAUTH_CLIENT_ID = '12345-client.apps.googleusercontent.com';
        const OAUTH_CLIENT_SECRET = "GOCSPX-secret-value";
        """
        let config = GeminiOAuthRefresher.extractOAuthConfig(fromJavaScript: source)

        #expect(config?.clientID == "12345-client.apps.googleusercontent.com")
        #expect(config?.clientSecret == "GOCSPX-secret-value")
    }

    @Test func summarizesQuotaBucketsByModelGroup() {
        let reset = Date(timeIntervalSince1970: 2_000_000_000)
        let buckets = [
            GeminiQuotaBucket(modelID: "gemini-2.5-pro", remainingFraction: 0.80, resetAt: reset),
            GeminiQuotaBucket(modelID: "gemini-2.5-pro-preview", remainingFraction: 0.65, resetAt: reset),
            GeminiQuotaBucket(modelID: "gemini-2.5-flash", remainingFraction: 0.92, resetAt: reset),
            GeminiQuotaBucket(modelID: "gemini-2.5-flash-lite", remainingFraction: 0.99, resetAt: reset),
        ]

        let windows = GeminiUsageClient.summarizeBuckets(buckets)

        #expect(windows.count == 3)
        #expect(windows[0].label == "Pro")
        #expect(windows[0].remainingPercent == 65)
        #expect(windows[1].label == "Flash")
        #expect(windows[1].remainingPercent == 92)
        #expect(windows[2].label == "Flash Lite")
        #expect(windows[2].remainingPercent == 99)
    }

    @Test func importsAndSwitchesBetweenMultipleGeminiAccounts() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("gemini-store-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: root) }

        let systemHome = root.appendingPathComponent("system-gemini", isDirectory: true)
        let appSupport = root.appendingPathComponent("app-support", isDirectory: true)
        try FileManager.default.createDirectory(at: systemHome, withIntermediateDirectories: true)

        try Data(#"{"access_token":"token-a","refresh_token":"ref-a","expiry_date":2000000000000}"#.utf8)
            .write(to: systemHome.appendingPathComponent("oauth_creds.json"))
        try Data(#"{"active":"a@example.com"}"#.utf8)
            .write(to: systemHome.appendingPathComponent("google_accounts.json"))

        let store = GeminiAuthStore(
            applicationSupportURL: appSupport,
            environment: ["GEMINI_HOME": systemHome.path])
        let accountA = try store.importLogin()
        #expect(accountA.email == "a@example.com")

        // 模拟终端登录第二个账号 B
        try Data(#"{"access_token":"token-b","refresh_token":"ref-b","expiry_date":2000000000000}"#.utf8)
            .write(to: systemHome.appendingPathComponent("oauth_creds.json"))
        try Data(#"{"active":"b@example.com"}"#.utf8)
            .write(to: systemHome.appendingPathComponent("google_accounts.json"))

        let accountsBeforeSwitch = store.loadAccounts()
        #expect(accountsBeforeSwitch.count == 2)

        // 切换回账号 A，系统目录应变成 token-a，同时账号 B 应被自动归档保留
        let switched = try store.switchToAccount(accountA)
        #expect(switched.email == "a@example.com")

        let activeCreds = try store.credentials(for: switched)
        #expect(activeCreds.accessToken == "token-a")
        #expect(store.loadAccounts().count == 2)
    }

    @Test func decodesAntigravityUsageJSON() throws {
        let payload = Data(#"""
        {
            "status": "SUCCESS",
            "command": {
                "name": "usage",
                "data": {
                    "groups": [
                        {
                            "name": "Gemini Models",
                            "buckets": [
                                {"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.1137, "reset_time": "2099-01-02T00:00:00Z"},
                                {"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.711, "reset_time": "2099-01-01T05:00:00Z"}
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

        try Data(#"{"email":"agy2@example.com","token":"t2"}"#.utf8).write(to: tokenURL)
        #expect(store.loadAccounts().count == 2)

        let switched = try store.switchToAccount(account1)
        #expect(switched.email == "agy1@example.com")
        #expect(store.loadAccounts().count == 2)
        #expect(throws: CodexUsageError.currentAccountRemoval) {
            try store.removeAccount(account1)
        }
    }
}
