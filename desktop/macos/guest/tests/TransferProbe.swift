import Darwin
import Foundation

/// Offline URLProtocol. No HTTP, DNS or guest setup is performed by this probe.
private final class Fixture: URLProtocol {
    static let block = Int(RestoreParts.block)
    static let size = 2 * block + 175
    static let tag = "\"test-strong-tag\""
    static let lock = NSLock()
    private static var ranges: [String: [String]] = [:]
    static func requests(_ path: String) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        return ranges[path] ?? []
    }
    static func chunk(_ i: Int) -> Data {
        Data(repeating: UInt8(i + 10), count: min(block, size - i * block))
    }
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        guard let url = request.url, let client, url.host == "updates.cdn-apple.com",
            let requested = request.value(forHTTPHeaderField: "Range")
        else { fatalError("unexpected request") }
        let path = String(url.path.dropFirst())
        let range = requested.dropFirst("bytes=".count).split(separator: "-").compactMap { Int($0) }
        precondition(range.count == 2 && range[0] >= 0 && range[1] < Self.size && range[0] <= range[1])
        let probe = requested == "bytes=0-0"
        let match = request.value(forHTTPHeaderField: "If-Match")
        precondition(probe ? match == nil : match == Self.tag)
        precondition(request.value(forHTTPHeaderField: "Accept-Encoding") == "identity")
        Self.lock.lock()
        let attempts = Self.ranges[path]?.filter { $0 == requested }.count ?? 0
        Self.ranges[path, default: []].append(requested)
        Self.lock.unlock()
        if path == "cancel" && !probe { return }
        var h = [
            "Content-Range": "bytes \(range[0])-\(range[1])/\(Self.size)",
            "Content-Length": String(range[1] - range[0] + 1),
            "ETag": Self.tag,
        ]
        var status = 206
        var sendBody = true
        var target = url
        switch path {
        case "unsupported":
            status = 200
            h = [:]
            sendBody = false
        case "weak":
            h["ETag"] = "W/\"unstable\""
            sendBody = false
        case "changed" where !probe:
            h["ETag"] = "\"different\""
            sendBody = false
        case "origin":
            target = URL(string: "https://host.invalid/no")!
            sendBody = false
        case "malformed":
            h["Content-Range"] = "bytes 0-0/0"
            sendBody = false
        case "retry" where attempts == 0 && !probe:
            status = 503
            sendBody = false
        default: break
        }
        let http = HTTPURLResponse(
            url: target, statusCode: status, httpVersion: "HTTP/1.1", headerFields: h)!
        client.urlProtocol(self, didReceive: http, cacheStoragePolicy: .notAllowed)
        if sendBody {
            if probe {
                client.urlProtocol(self, didLoad: Data([10]))
            } else {
                client.urlProtocol(self, didLoad: Self.chunk(range[0] / Self.block))
            }
        }
        client.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}

@main
enum TransferProbe {
    static func main() async throws {
        umask(0o077)
        let home = URL(fileURLWithPath: CommandLine.arguments[1]).appendingPathComponent("download-fixture")
        guard !FileManager.default.fileExists(atPath: home.path) else {
            fatalError("expected empty fixture")
        }
        let store = GuestStore(home: home)
        let lock = try store.acquire()
        defer { try? lock.close() }
        let cfg = URLSessionConfiguration.ephemeral
        cfg.protocolClasses = [Fixture.self]
        let session = URLSession(configuration: cfg, delegate: DownloadGuard(), delegateQueue: nil)
        defer { session.invalidateAndCancel() }
        func endpoint(_ path: String, query: String = "1") -> AppleTransport {
            AppleTransport(
                url: URL(string: "https://updates.cdn-apple.com/" + path + "?secret=" + query)!,
                build: "fixture-build", session: session)
        }
        func output(_ path: String) -> URL { store.root.appendingPathComponent(path + ".ipsw") }
        func run(_ path: String) async throws -> URL? {
            try await SegmentedDownload.run(endpoint(path, query: "2"), store: store, output: output(path)) {
                u in
                precondition((0...1).contains(u.fraction) && !u.label.isEmpty)
            }
        }
        func reject(_ path: String) async {
            do {
                _ = try await run(path)
                fatalError("accepted invalid response " + path)
            } catch {}
            precondition(!FileManager.default.fileExists(atPath: output(path).path))
        }
        for name in ["unsupported", "weak"] {
            let result = try await run(name)
            precondition(result == nil && Fixture.requests(name) == ["bytes=0-0"])
        }
        for name in ["origin", "malformed", "changed"] { await reject(name) }
        print("PASS: no-range/weak fallback, non-Apple origin, invalid Content-Range, revision changes")
        let rev = try await endpoint("resume").fetch(0..<1, nil).0
        let checkpoint = try RestoreParts(rev, root: store.root)
        precondition(!store.hasPartialDownload())
        // A previous session received the last and first part, out of order.
        try checkpoint.write(Fixture.chunk(2), index: 2)
        try checkpoint.write(Fixture.chunk(0), index: 0)
        precondition(store.hasPartialDownload())
        // Deliberately corrupt a previously completed fragment to verify re-fetch.
        let f = try FileHandle(forWritingTo: checkpoint.cache)
        try f.write(contentsOf: Data([3]))
        try f.close()
        let system = try await run("resume")
        let bytes = try Data(contentsOf: system!)
        precondition(bytes == Fixture.chunk(0) + Fixture.chunk(1) + Fixture.chunk(2))
        let requests = Fixture.requests("resume").filter { $0 != "bytes=0-0" }.sorted()
        precondition(requests == ["bytes=0-8388607", "bytes=8388608-16777215"])
        precondition(!store.hasPartialDownload())
        print(
            "PASS: rehash, repair, out-of-order resume, exact tail, anonymous cache key, full byte equality")
        _ = try await run("retry")
        precondition(Fixture.requests("retry").count == 7)
        let wait = Task { try await run("cancel") }
        for _ in 0..<200 {
            if Fixture.requests("cancel").count >= 2 { break }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        precondition(Fixture.requests("cancel").count >= 2)
        wait.cancel()
        do {
            _ = try await wait.value
            fatalError("cancel ignored")
        } catch {}
        precondition(!FileManager.default.fileExists(atPath: output("cancel").path))
        print("PASS: bounded retries and cancellation")
        let target = output("guard")
        let original = Data("existing file".utf8)
        try original.write(to: target)
        do {
            _ = try await run("guard")
            fatalError("overwrote existing output")
        } catch {}
        let unchanged = try Data(contentsOf: target)
        precondition(unchanged == original)
        let symlinkRev = try await endpoint("symlink").fetch(0..<1, nil).0
        let cache = store.root.appendingPathComponent(".restore-" + symlinkRev.key + ".partial")
        try FileManager.default.createSymbolicLink(at: cache, withDestinationURL: target)
        await reject("symlink")
        let old = try Data(contentsOf: target)
        precondition(old == original)
        print("PASS: no overwrite, no symlink follow")
    }
}
