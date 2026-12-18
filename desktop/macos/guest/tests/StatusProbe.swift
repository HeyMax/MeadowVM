import Darwin
import Foundation
import Virtualization

@main
enum StatusProbe {
    // Only touches a scratch directory and fake metadata. No VM or IPSW API is invoked.
    static func main() throws {
        umask(0o077)
        let base = URL(fileURLWithPath: CommandLine.arguments[1])
        let helper = base.appendingPathComponent("meadowvm-macos")
        let store = GuestStore(home: base.appendingPathComponent("private"))
        let files = FileManager.default
        func status(_ folder: URL) throws -> GuestInfo {
            let p = Process()
            let pipe = Pipe()
            p.executableURL = helper
            p.arguments = ["--status"]
            var env = ProcessInfo.processInfo.environment
            env["MEADOWVM_HOME"] = folder.path
            p.environment = env
            p.standardOutput = pipe
            p.standardError = FileHandle.nullDevice
            try p.run()
            let data = pipe.fileHandleForReading.readDataToEndOfFile()
            p.waitUntilExit()
            precondition(p.terminationStatus == 0 && data.last == 10 && !data.dropLast().contains(10))
            return try JSONDecoder().decode(GuestInfo.self, from: data)
        }
        let license = "--accept-apple-license"
        for source in [["--install-latest"], ["--install-file", "/fixture.ipsw"]] {
            precondition(InstallationOptions(source + [license])?.network == .nat)
            precondition(
                InstallationOptions(source + ["--network", "isolated", license])?.network == .isolated)
            precondition(InstallationOptions(source + [license, "--network", "nat"])?.network == .nat)
            for invalid in [
                ["--network", "isolated"], [license, "--network", "natt"], [license, "--network"],
                [license, "--network", "isolated", "--network", "nat"], [license, license],
            ] {
                precondition(InstallationOptions(source + invalid) == nil)
            }
        }
        print("PASS: CLI defaults to NAT, explicit isolated accepted, bad/missing/duplicate flags rejected")
        try NetworkFixture(work: base).tests()
        let first = try status(store.home)
        precondition(!first.installed && !first.running && !first.installing && first.progress == 0)
        precondition(!files.fileExists(atPath: store.home.path))
        let handle = try store.acquire()
        let held = try store.busy()
        precondition(held)
        do {
            let duplicate = try store.acquire()
            try duplicate.close()
            fatalError("second owner unexpectedly admitted")
        } catch is GuestError {}
        try store.publish(Activity(phase: "download", version: "fixture", progress: 0.25, error: ""))
        let during = try status(store.home)
        if first.available {
            precondition(
                during.installing && during.phase == "download" && during.version == "fixture"
                    && during.progress == 0.25)
        }
        try handle.close()
        let after = try status(store.home)
        precondition(after.phase == "idle" && !after.installing && !after.running)
        if first.available { precondition(!after.error.isEmpty) }
        let original = Data("fixture".utf8)
        try original.write(to: store.manifest)
        let invalid = try status(store.home)
        precondition(!invalid.available && !invalid.installed)
        let mock = GuestRecord(
            folder: UUID().uuidString, version: "fixture", build: "test", identifier: Data(),
            hardware: Data(), cpu: 2, memory: 4 * GiB, disk: systemDiskBytes, mac: nil)
        do {
            try store.commit(mock)
            fatalError("existing metadata replaced")
        } catch is GuestError {}
        let old = try Data(contentsOf: store.manifest)
        precondition(old == original)
        let redirected = base.appendingPathComponent("link")
        try files.createSymbolicLink(at: redirected, withDestinationURL: store.home)
        do {
            _ = try GuestStore(home: redirected).record()
            fatalError("unexpected symlink")
        } catch is GuestError {}
        let urls = [
            "https://updates.cdn-apple.com/foo.ipsw": true,
            "https://example.invalid/apple.com/x": false,
            "https://updates.cdn-apple.com.example.invalid/x": false,
            "https://user@updates.cdn-apple.com/x": false,
            "http://updates.cdn-apple.com/x": false,
            "https://updates.cdn-apple.com:9000/x": false,
        ]
        for (url, accepted) in urls {
            precondition(DownloadGuard.allowed(URL(string: url)!) == accepted)
        }
        print(
            "PASS: no-write status, signed availability=\(first.available), exclusive owner, stale activity, invalid records, no overwrite, symlink and URL guards"
        )
    }
}
