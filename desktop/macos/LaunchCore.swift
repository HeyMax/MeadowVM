import Foundation
import Darwin

/// Everything in this file can run without AppKit or a logged-in desktop.
struct LaunchCore {
    enum Outcome {
        case open(URL)
        case missingQEMU
        case missingSSH
        case portBusy(UInt16)
        case invalidBundle
        case invalidResponse
        case failed
    }

    static let searchPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
    static let defaultPort: UInt16 = 17942
    let binary: URL
    private var environment: [String: String]

    init(binary: URL, environment: [String: String] = ProcessInfo.processInfo.environment) {
        self.binary = binary
        self.environment = environment
        self.environment["PATH"] = Self.searchPath
        // Capture the ticket only in the anonymous pipe. Never put a login URL
        // in a shell command, launcher log or temporary file.
        self.environment["MEADOWVM_NO_BROWSER"] = "1"
    }

    static func consoleURL(_ data: Data) -> URL? {
        guard data.count <= 256, let raw = String(data: data, encoding: .utf8) else {return nil}
        let value = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard value.range(of: #"^http://127\.0\.0\.1:[1-9][0-9]{0,4}/#token=[a-f0-9]{64}$"#, options: .regularExpression) != nil,
              let url = URL(string: value), let port = url.port, port <= 65535 else {return nil}
        return url
    }

    /// "up" sends the daemon's bind errors to its own server.log. A local bind
    /// check distinguishes a port conflict without reading private logs.
    static func inUse(_ port: UInt16) -> Bool {
        guard port > 0 else {return false}
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else {return false}
        defer {Darwin.close(fd)}
        var address = sockaddr_in()
        address.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        address.sin_family = sa_family_t(AF_INET)
        address.sin_port = port.bigEndian
        address.sin_addr.s_addr = inet_addr("127.0.0.1")
        return withUnsafePointer(to: &address) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { p in
                Darwin.bind(fd, p, socklen_t(MemoryLayout<sockaddr_in>.size)) == -1 && errno == EADDRINUSE
            }
        }
    }

    private func run(_ argument: String, port: UInt16) throws -> (Int32, Data) {
        let child = Process()
        child.executableURL = binary
        child.arguments = [argument]
        var env = environment
        env["MEADOWVM_PORT"] = String(port)
        child.environment = env
        child.currentDirectoryURL = FileManager.default.homeDirectoryForCurrentUser
        child.standardInput = FileHandle.nullDevice
        child.standardError = FileHandle.nullDevice
        let pipe = Pipe()
        child.standardOutput = pipe
        try child.run()
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        child.waitUntilExit()
        return (child.terminationStatus, data)
    }

    func launch(automaticPort: Bool = false) -> Outcome {
        let port: UInt16 = automaticPort ? 0 : UInt16(environment["MEADOWVM_PORT"] ?? "") ?? Self.defaultPort
        guard FileManager.default.isExecutableFile(atPath: binary.path) else {return .invalidBundle}
        do {
            let (check, report) = try run("doctor", port: port)
            if check != 0 {
                let object = try? JSONSerialization.jsonObject(with: report) as? [String: Any]
                let issue = (object?["problem"] as? String ?? "").lowercased()
                if issue.contains("qemu") || issue.contains("uefi") {return .missingQEMU}
                if issue.contains("ssh") {return .missingSSH}
                return .failed
            }
            let (exit, data) = try run("up", port: port)
            guard exit == 0 else {return Self.inUse(port) ? .portBusy(port) : .failed}
            guard let url = Self.consoleURL(data) else {return .invalidResponse}
            return .open(url)
        } catch {
            // System errors can include arguments and local paths. Use static copy in the UI.
            return .invalidBundle
        }
    }

    static var brew: URL? {
        for path in ["/opt/homebrew/bin/brew", "/usr/local/bin/brew"] {
            if FileManager.default.isExecutableFile(atPath: path) {return URL(fileURLWithPath: path)}
        }
        return nil
    }

    func installQEMU(with brew: URL) -> Bool {
        let p = Process()
        p.executableURL = brew
        p.arguments = ["install","qemu","swtpm"]
        var env = environment
        env["HOMEBREW_NO_AUTO_UPDATE"] = "1"
        env["HOMEBREW_NO_INSTALL_CLEANUP"] = "1"
        env["HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK"] = "1"
        env["NONINTERACTIVE"] = "1"
        p.environment = env
        p.currentDirectoryURL = FileManager.default.homeDirectoryForCurrentUser
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        p.standardInput = FileHandle.nullDevice
        do {try p.run()} catch {return false}
        p.waitUntilExit()
        return p.terminationStatus == 0
    }
}
