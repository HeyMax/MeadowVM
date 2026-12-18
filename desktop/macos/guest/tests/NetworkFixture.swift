import Darwin
import Foundation

/// Offline, synthetic metadata and a sparse file. Only the platform model
/// validation is stubbed. No VZ machine or network attachment is constructed.
struct NetworkFixture {
    let store: GuestStore
    let old: GuestRecord
    let disk: URL
    let auxiliary: URL
    let created: URL

    init(work: URL) throws {
        guard work.deletingLastPathComponent().lastPathComponent == ".local",
            work.lastPathComponent.hasPrefix("ui.") || work.lastPathComponent.hasPrefix("smoke.")
        else { throw GuestError("只允许临时测试目录") }
        let home = work.appendingPathComponent("network-" + UUID().uuidString)
        let marker = Data("fixture-hardware".utf8)
        let id = Data(UUID().uuidString.utf8)
        store = GuestStore(
            home: home,
            inspect: { item in
                item.hardware == marker && item.identifier == id ? .compatible : .invalid
            })
        guard !FileManager.default.fileExists(atPath: home.path) else { throw GuestError("测试目录已存在") }
        old = GuestRecord(
            folder: UUID().uuidString, version: "macOS 测试", build: "fixture", identifier: id,
            hardware: marker,
            cpu: 4, memory: 8 * GiB, disk: systemDiskBytes, mac: nil)
        let lease = try store.acquire()
        defer { try? lease.close() }
        try store.allocate(old)
        let dir = store.root.appendingPathComponent(old.folder)
        disk = dir.appendingPathComponent("Disk.raw")
        auxiliary = dir.appendingPathComponent("AuxiliaryStorage")
        created = dir.appendingPathComponent("record.json")
        try marker.write(to: auxiliary, options: .withoutOverwriting)
        try store.commit(old)
        var payload =
            try JSONSerialization.jsonObject(with: Data(contentsOf: store.manifest)) as! [String: Any]
        precondition(payload["mac"] == nil && payload["disconnectedMAC"] == nil)
        payload["unrelatedFutureField"] = "keep"
        try JSONSerialization.data(withJSONObject: payload).write(to: store.manifest, options: .atomic)
    }

    func tests() throws {
        func current() throws -> GuestRecord {
            guard let item = try store.record() else { throw GuestError("missing fixture") }
            return item
        }
        func rejected(_ run: () throws -> Void) throws {
            let before = try Data(contentsOf: store.manifest)
            do {
                try run()
                fatalError("unexpected network write")
            } catch is GuestError {}
            let after = try Data(contentsOf: store.manifest)
            precondition(before == after)
        }
        func identity(_ url: URL) throws -> [Int64] {
            var s = stat()
            guard lstat(url.path, &s) == 0 else { throw GuestError("fixture file missing") }
            return [Int64(s.st_ino), s.st_size, Int64(s.st_mtimespec.tv_sec), Int64(s.st_mtimespec.tv_nsec)]
        }
        let originalFiles = try [disk, auxiliary, created].map(identity)
        let saved = try Data(contentsOf: store.manifest)
        let initial = try current()
        precondition(initial == old && initial.mac == nil)
        try store.setNetwork(false, expected: initial)
        let noChange = try Data(contentsOf: store.manifest)
        precondition(noChange == saved)
        let owner = try store.acquire()
        try rejected { try store.setNetwork(true, expected: old) }
        try owner.close()
        let unsupported = GuestStore(home: store.home, inspect: { _ in .unsupported })
        try rejected { try unsupported.setNetwork(true, expected: old) }
        let prior = try identity(store.manifest)
        try store.setNetwork(true, expected: old)
        let connected = try current()
        let changed = try identity(store.manifest)
        precondition(prior[0] != changed[0] && connected.mac != nil && connected.disconnectedMAC == nil)
        var expected = old
        expected.mac = connected.mac
        precondition(expected == connected)
        try rejected { try store.setNetwork(true, expected: old) }
        try store.setNetwork(false, expected: connected)
        let isolated = try current()
        precondition(isolated.mac == nil && isolated.disconnectedMAC == connected.mac)
        let raw = try JSONSerialization.jsonObject(with: Data(contentsOf: store.manifest)) as! [String: Any]
        precondition(raw["mac"] == nil && raw["unrelatedFutureField"] as? String == "keep")
        try store.setNetwork(true, expected: isolated)
        let restored = try current()
        precondition(restored == connected)
        let remaining = try [disk, auxiliary, created].map(identity)
        precondition(originalFiles == remaining)
        let backup = store.root.appendingPathComponent("saved.json")
        try FileManager.default.moveItem(at: store.manifest, to: backup)
        try FileManager.default.createSymbolicLink(at: store.manifest, withDestinationURL: backup)
        try rejected { try store.setNetwork(false, expected: connected) }
        print(
            "PASS: existing isolation unchanged, lease/stale/unsupported/symlink guards, atomic NAT edit, MAC reuse, disk, firmware and unknown fields preserved"
        )
    }
}
