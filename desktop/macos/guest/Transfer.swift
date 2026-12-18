import CryptoKit
import Darwin
import Foundation

// The authenticated HTTPS response is the source of the validator. The sidecar
// digests only detect incomplete or changed bytes on disk. Apple still validates
// the complete IPSW and its hardware requirements before installation.
struct RestoreRevision: Equatable, Sendable {
    let size: Int64
    let etag: String
    let key: String

    init?(response: HTTPURLResponse, range: Range<Int64>, build: String) {
        guard response.statusCode == 206, let url = response.url, DownloadGuard.allowed(url),
            let raw = response.value(forHTTPHeaderField: "Content-Range"),
            let tag = response.value(forHTTPHeaderField: "ETag"),
            tag.count > 2, tag.count <= 512, tag.hasPrefix("\""), tag.hasSuffix("\""),
            !tag.dropFirst().dropLast().contains("\""),
            tag.utf8.allSatisfy({ $0 >= 0x21 && $0 <= 0x7e }),
            let length = Int64(raw.split(separator: "/").last ?? ""), length > 0,
            length <= Int64(512 * GiB), range.lowerBound >= 0, !range.isEmpty, range.upperBound <= length,
            raw == "bytes \(range.lowerBound)-\(range.upperBound-1)/\(length)",
            response.expectedContentLength < 0 || response.expectedContentLength == range.count
        else { return nil }
        size = length
        etag = tag
        // Signed request parameters can change. Never store the CDN URL or query.
        let identity = [
            "ipsw-v1", build, url.host?.lowercased() ?? "", url.path(percentEncoded: true), tag,
            String(length),
        ].joined(separator: "\n")
        key = SHA256.hash(data: Data(identity.utf8)).map { String(format: "%02x", $0) }.joined()
    }
}

private enum TransferError: LocalizedError {
    case unavailable, retry, changed, invalid
    var errorDescription: String? {
        switch self {
        case .unavailable: return "该服务器不支持按范围续传。"
        case .retry: return "下载暂时中断。已保留完整片段，请重新查询并确认同一版本。"
        case .changed: return "Apple 映像或服务器响应发生变化，已停止合并，请重新查询版本。"
        case .invalid: return "本机分段文件有损坏或不安全，未用于安装。"
        }
    }
}

// One sink per task, with callbacks delivered in order on the session's serial
// delegate queue. Reject an unbounded HTTP 200 before reading its response body.
private final class RangeSink: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    let range: Range<Int64>
    let build: String
    let expected: RestoreRevision?
    let continuation: CheckedContinuation<(RestoreRevision, Data), Error>
    private var revision: RestoreRevision?
    private var rejection: TransferError?
    private var bytes = Data()

    init(
        _ range: Range<Int64>, _ build: String, _ expected: RestoreRevision?,
        _ continuation: CheckedContinuation<(RestoreRevision, Data), Error>
    ) {
        self.range = range
        self.build = build
        self.expected = expected
        self.continuation = continuation
    }

    func urlSession(
        _ session: URLSession, task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        guard let url = request.url, DownloadGuard.allowed(url) else {
            rejection = .changed
            completionHandler(nil)
            return
        }
        var redirected = request
        redirected.setValue(
            task.originalRequest?.value(forHTTPHeaderField: "Range"), forHTTPHeaderField: "Range")
        redirected.setValue("identity", forHTTPHeaderField: "Accept-Encoding")
        if let expected { redirected.setValue(expected.etag, forHTTPHeaderField: "If-Match") }
        completionHandler(redirected)
    }

    func urlSession(
        _ session: URLSession, dataTask: URLSessionDataTask,
        didReceive response: URLResponse,
        completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
    ) {
        guard let http = response as? HTTPURLResponse, let url = http.url, DownloadGuard.allowed(url)
        else {
            rejection = .changed
            completionHandler(.cancel)
            return
        }
        if http.statusCode == 429 || http.statusCode >= 500 {
            rejection = .retry
            completionHandler(.cancel)
            return
        }
        if expected == nil
            && (http.statusCode == 200
                || (http.statusCode == 206
                    && http.value(forHTTPHeaderField: "ETag")?.hasPrefix("\"") != true))
        {
            rejection = .unavailable
            completionHandler(.cancel)
            return
        }
        guard let remote = RestoreRevision(response: http, range: range, build: build),
            expected == nil || expected == remote
        else {
            rejection = .changed
            completionHandler(.cancel)
            return
        }
        revision = remote
        bytes.reserveCapacity(range.count)
        completionHandler(.allow)
    }
    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        guard data.count <= range.count - bytes.count else {
            rejection = .changed
            dataTask.cancel()
            return
        }
        bytes.append(data)
    }
    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        if let rejection {
            continuation.resume(throwing: rejection)
        } else if let error {
            continuation.resume(throwing: error)
        } else if let revision, bytes.count == range.count {
            continuation.resume(returning: (revision, bytes))
        } else {
            continuation.resume(throwing: TransferError.retry)
        }
    }
}

private final class CancelToken: @unchecked Sendable {
    private let lock = NSLock()
    private var cancelled = false
    private var current: URLSessionDataTask?
    func start(_ task: URLSessionDataTask) {
        lock.lock()
        defer { lock.unlock() }
        current = task
        if cancelled { task.cancel() } else { task.resume() }
    }
    func cancel() {
        lock.lock()
        defer { lock.unlock() }
        cancelled = true
        current?.cancel()
    }
}

struct AppleTransport: Sendable {
    let url: URL
    let build: String
    let session: URLSession
    func fetch(_ range: Range<Int64>, _ expected: RestoreRevision?) async throws -> (RestoreRevision, Data) {
        guard DownloadGuard.allowed(url), !range.isEmpty, range.lowerBound >= 0,
            range.count <= Int(RestoreParts.block)
        else {
            throw TransferError.changed
        }
        var request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 60)
        request.setValue("bytes=\(range.lowerBound)-\(range.upperBound-1)", forHTTPHeaderField: "Range")
        request.setValue("identity", forHTTPHeaderField: "Accept-Encoding")
        if let expected { request.setValue(expected.etag, forHTTPHeaderField: "If-Match") }
        for attempt in 0..<4 {
            try Task.checkCancellation()
            let token = CancelToken()
            do {
                return try await withTaskCancellationHandler {
                    try await withCheckedThrowingContinuation { continuation in
                        let task = session.dataTask(with: request)
                        task.delegate = RangeSink(range, build, expected, continuation)
                        token.start(task)
                    }
                } onCancel: {
                    token.cancel()
                }
            } catch TransferError.retry {
                // Transient HTTP errors and short transfers are safe to retry.
            } catch let error as URLError
                where [
                    .timedOut, .networkConnectionLost, .cannotConnectToHost,
                    .notConnectedToInternet, .cannotFindHost, .dnsLookupFailed,
                ].contains(error.code)
            {
            }
            if attempt < 3 { try await Task.sleep(nanoseconds: UInt64(1 << attempt) * 1_000_000_000) }
        }
        throw TransferError.retry
    }
}

final class RestoreParts {
    static let block: Int64 = 8 * 1024 * 1024
    let revision: RestoreRevision
    let cache: URL
    let map: URL
    let chunks: Int
    private let file: FileHandle
    private let hashes: FileHandle
    private(set) var verified: Int64 = 0
    private(set) var todo = [Int]()

    private static func openPrivate(_ url: URL, limit: Int64) throws -> FileHandle {
        let fd = open(url.path, O_CREAT | O_RDWR | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK, 0o600)
        guard fd >= 0 else { throw TransferError.invalid }
        var s = stat()
        guard fstat(fd, &s) == 0, s.st_mode & S_IFMT == S_IFREG, s.st_uid == geteuid(),
            s.st_mode & 0o077 == 0,
            s.st_nlink == 1, s.st_size <= limit
        else {
            close(fd)
            throw TransferError.invalid
        }
        return FileHandle(fileDescriptor: fd, closeOnDealloc: true)
    }

    init(_ revision: RestoreRevision, root: URL) throws {
        self.revision = revision
        let stem = ".restore-" + revision.key
        cache = root.appendingPathComponent(stem + ".partial")
        map = root.appendingPathComponent(stem + ".hashes")
        chunks = Int((revision.size - 1) / Self.block + 1)
        file = try Self.openPrivate(cache, limit: revision.size)
        hashes = try Self.openPrivate(map, limit: Int64(chunks * 32))
    }

    func span(_ i: Int) -> Range<Int64> {
        let start = Int64(i) * Self.block
        return start..<min(start + Self.block, revision.size)
    }
    private func valid(_ i: Int) throws -> Bool {
        try hashes.seek(toOffset: UInt64(i * 32))
        guard let digest = try hashes.read(upToCount: 32), digest.count == 32,
            digest.contains(where: { $0 != 0 })
        else { return false }
        let range = span(i)
        try file.seek(toOffset: UInt64(range.lowerBound))
        guard let bytes = try file.read(upToCount: range.count), bytes.count == range.count else {
            return false
        }
        return SHA256.hash(data: bytes).elementsEqual(digest)
    }
    func inspect(progress: (Int64) -> Void) throws {
        verified = 0
        todo = []
        for i in 0..<chunks {
            try Task.checkCancellation()
            if try valid(i) {
                verified += Int64(span(i).count)
                progress(verified)
            } else {
                todo.append(i)
            }
        }
    }
    func write(_ data: Data, index i: Int) throws {
        let range = span(i)
        guard data.count == range.count else { throw TransferError.invalid }
        try file.seek(toOffset: UInt64(range.lowerBound))
        try file.write(contentsOf: data)
        try hashes.seek(toOffset: UInt64(i * 32))
        try hashes.write(contentsOf: Data(SHA256.hash(data: data)))
        verified += Int64(data.count)
    }
    func finish(at output: URL, checking: (Int) -> Void) throws {
        try file.synchronize()
        try hashes.synchronize()
        for i in 0..<chunks {
            try Task.checkCancellation()
            guard try valid(i) else { throw TransferError.invalid }
            checking(i + 1)
        }
        var original = stat()
        var disk = stat()
        guard fstat(file.fileDescriptor, &original) == 0, original.st_size == revision.size,
            original.st_nlink == 1,
            lstat(cache.path, &disk) == 0, original.st_dev == disk.st_dev, original.st_ino == disk.st_ino
        else { throw TransferError.invalid }
        try Task.checkCancellation()
        guard renamex_np(cache.path, output.path, UInt32(RENAME_EXCL)) == 0 else {
            throw GuestError("无法准备最终 IPSW，已校验片段仍保留。")
        }
    }
}

struct TransferUpdate: Sendable {
    let done: Int64
    let total: Int64
    let phase: String
    let completedDownload: Bool
    let rate: Double?
    var fraction: Double { completedDownload ? 1 : min(1, Double(done) / Double(total)) }
    var label: String {
        let a = ByteCountFormatter.string(fromByteCount: done, countStyle: .file)
        let b = ByteCountFormatter.string(fromByteCount: total, countStyle: .file)
        var detail = "\(phase) · \(a) / \(b)"
        if let rate, rate.isFinite, rate > 0 {
            let minutes = Double(total - done) / rate / 60
            detail += " · " + ByteCountFormatter.string(fromByteCount: Int64(rate), countStyle: .file) + "/秒"
            if minutes >= 1 { detail += " · 约剩 \(Int(ceil(minutes))) 分钟" }
        }
        return detail
    }
}

enum SegmentedDownload {
    // nil means that this server cannot provide a stable ranged representation.
    static func run(
        _ transport: AppleTransport, store: GuestStore, output: URL,
        report: @Sendable (TransferUpdate) -> Void
    ) async throws -> URL? {
        let revision: RestoreRevision
        do { revision = try await transport.fetch(0..<1, nil).0 } catch TransferError.unavailable {
            return nil
        }
        try Task.checkCancellation()
        let parts = try RestoreParts(revision, root: store.root)
        var timestamp = 0.0
        var started: TimeInterval?
        var reused: Int64 = 0
        func update(_ done: Int64, _ title: String, force: Bool = false, completedDownload: Bool = false) {
            let now = ProcessInfo.processInfo.systemUptime
            guard force || now - timestamp >= 0.4 else { return }
            timestamp = now
            var rate: Double?
            if let started, !completedDownload, now - started > 15, done - reused >= 3 * RestoreParts.block {
                rate = Double(done - reused) / (now - started)
            }
            report(
                TransferUpdate(
                    done: done, total: revision.size, phase: title, completedDownload: completedDownload,
                    rate: rate))
        }
        try parts.inspect { update($0, "正在复核已下载片段") }
        guard store.freeSpace() > UInt64(revision.size - parts.verified) else {
            throw GuestError("磁盘空间不足，已保留完整片段。请释放空间后重试。")
        }
        started = ProcessInfo.processInfo.systemUptime
        reused = parts.verified
        update(parts.verified, "从 Apple 下载", force: true)
        try await withThrowingTaskGroup(of: (Int, Data).self) { group in
            var queued = 0
            func next() {
                guard queued < parts.todo.count else { return }
                let i = parts.todo[queued]
                let range = parts.span(i)
                queued += 1
                group.addTask { (i, try await transport.fetch(range, revision).1) }
            }
            for _ in 0..<6 { next() }
            while let (i, data) = try await group.next() {
                try Task.checkCancellation()
                try parts.write(data, index: i)
                update(parts.verified, "从 Apple 下载")
                next()
            }
        }
        update(0, "正在复核完整映像", force: true, completedDownload: true)
        try parts.finish(at: output) { n in
            update(min(revision.size, Int64(n) * RestoreParts.block), "正在复核完整映像", completedDownload: true)
        }
        update(revision.size, "映像已下载，正在检查兼容性", force: true, completedDownload: true)
        return output
    }
}
