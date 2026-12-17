import Darwin
import Foundation
import Security
import Virtualization

let GiB: UInt64 = 1024 * 1024 * 1024
let systemDiskBytes = 64 * GiB

struct GuestError: LocalizedError {
    let errorDescription: String?
    init(_ text: String) { errorDescription = text }
}

struct GuestInfo: Codable {
    var available = false
    var reason = ""
    var installed = false
    var running = false
    var installing = false
    var version = ""
    var progress = 0.0
    var model = ""
    var error = ""
}

struct GuestRecord: Codable {
    let folder: String
    let version: String
    let build: String
    let identifier: Data
    let hardware: Data
    let cpu: Int
    let memory: UInt64
    let disk: UInt64
    let mac: String?
}

struct Activity: Codable {
    var phase: String
    var version: String
    var progress: Double
    var error: String
}

struct GuestStore {
    let home: URL
    var root: URL { home.appendingPathComponent("macos", isDirectory: true) }
    var lock: URL { root.appendingPathComponent("use.lock") }
    var manifest: URL { root.appendingPathComponent("installed.json") }
    var activity: URL { root.appendingPathComponent("activity.json") }

    init(home: URL? = nil) {
        let env = ProcessInfo.processInfo.environment["MEADOWVM_HOME"] ?? ""
        self.home =
            home
            ?? (env.isEmpty
                ? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".meadowvm")
                : URL(fileURLWithPath: env, isDirectory: true).standardizedFileURL)
    }

    static func supported() -> Bool {
        guard geteuid() != 0, VZVirtualMachine.isSupported,
            let task = SecTaskCreateFromSelf(nil),
            SecTaskCopyValueForEntitlement(task, "com.apple.security.virtualization" as CFString, nil)
                as? Bool == true
        else { return false }
        return true
    }

    static func model() -> String {
        var value = [CChar](repeating: 0, count: 128)
        var size = value.count
        guard sysctlbyname("hw.model", &value, &size, nil, 0) == 0 else { return "Apple Silicon" }
        return String(cString: value)
    }

    func freeSpace() -> UInt64 {
        for url in [root, home, home.deletingLastPathComponent()] {
            if let values = try? url.resourceValues(forKeys: [.volumeAvailableCapacityKey]),
                let free = values.volumeAvailableCapacity
            {
                return UInt64(max(0, free))
            }
        }
        return 0
    }

    private func directory(_ url: URL, create: Bool) throws -> Bool {
        var s = stat()
        if lstat(url.path, &s) != 0 {
            guard errno == ENOENT else { throw GuestError("无法访问实验环境目录。") }
            guard create else { return false }
            guard mkdir(url.path, 0o700) == 0 || errno == EEXIST, lstat(url.path, &s) == 0 else {
                throw GuestError("无法创建私有目录。请检查路径、权限和磁盘空间。")
            }
        }
        guard s.st_mode & S_IFMT == S_IFDIR, s.st_uid == geteuid(), s.st_mode & 0o077 == 0 else {
            throw GuestError("数据目录必须由当前用户独占，权限为 700，且不能是符号链接。")
        }
        return true
    }

    private func regular(_ s: stat) -> Bool {
        s.st_mode & S_IFMT == S_IFREG && s.st_nlink == 1 && s.st_uid == geteuid() && s.st_mode & 0o022 == 0
    }

    private func read<T: Decodable>(_ url: URL, _ kind: T.Type) throws -> T? {
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC | O_NONBLOCK)
        if fd < 0 {
            if errno == ENOENT { return nil }
            throw GuestError("无法安全读取实验环境配置。原有文件已保留。")
        }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        defer { try? handle.close() }
        var info = stat()
        guard fstat(fd, &info) == 0, regular(info), (1...131072).contains(info.st_size),
            let data = try handle.read(upToCount: 131072),
            let value = try? JSONDecoder().decode(kind, from: data)
        else { throw GuestError("实验环境配置不完整或不安全。原有文件已保留。") }
        return value
    }

    func record() throws -> GuestRecord? {
        guard try directory(home, create: false), try directory(root, create: false) else { return nil }
        guard let item = try read(manifest, GuestRecord.self) else { return nil }
        guard let uuid = UUID(uuidString: item.folder), uuid.uuidString == item.folder,
            item.disk == systemDiskBytes, (1...256).contains(item.cpu),
            item.memory >= GiB, item.memory <= 1024 * GiB,
            VZMacMachineIdentifier(dataRepresentation: item.identifier) != nil,
            VZMacHardwareModel(dataRepresentation: item.hardware) != nil
        else { throw GuestError("硬件标识或磁盘记录无效，拒绝覆盖。") }
        let folder = root.appendingPathComponent(item.folder, isDirectory: true)
        guard try directory(folder, create: false) else { throw GuestError("找不到实验虚拟机目录。") }
        for file in ["Disk.raw", "AuxiliaryStorage"] {
            var s = stat()
            guard lstat(folder.appendingPathComponent(file).path, &s) == 0, regular(s),
                file == "Disk.raw" ? s.st_size == Int64(item.disk) : s.st_size > 0
            else { throw GuestError("虚拟磁盘或辅助存储缺失或未通过安全检查。原文件不会被替换。") }
        }
        return item
    }

    // Readers never create a path. A held exclusive lock indicates a live owner,
    // so a stale status file left after a crash cannot report a running guest.
    func busy() throws -> Bool {
        guard try directory(home, create: false), try directory(root, create: false) else { return false }
        let fd = open(lock.path, O_RDONLY | O_SHLOCK | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC)
        if fd >= 0 {
            close(fd)
            return false
        }
        if errno == ENOENT { return false }
        if errno == EWOULDBLOCK { return true }
        throw GuestError("无法安全读取实验环境使用状态。")
    }

    func status() -> GuestInfo {
        var info = GuestInfo()
        info.model = Self.model()
        guard Self.supported() else {
            info.reason = "需要支持硬件虚拟化的 Apple 芯片 Mac、普通账户和正确签名的原生组件。"
            return info
        }
        do {
            let record = try record()
            let active = try busy()
            info.installed = record != nil
            info.version = record?.version ?? ""
            if let record, VZMacHardwareModel(dataRepresentation: record.hardware)?.isSupported != true {
                info.reason = "这台 Mac 不兼容已安装的虚拟硬件。不会改写原配置。"
                return info
            }
            if try directory(home, create: false), try directory(root, create: false),
                let a = try read(activity, Activity.self)
            {
                info.error = a.error
                if active {
                    info.running = ["running", "stopping"].contains(a.phase)
                    info.installing = ["download", "install"].contains(a.phase)
                    if info.installing { info.version = a.version }
                    info.progress = min(1, max(0, a.progress))
                } else if ["download", "install"].contains(a.phase) && record == nil {
                    info.error = "上次安装中断，已保留未完成的文件。"
                }
            }
            info.available = true
        } catch {
            info.reason = error.localizedDescription
            info.error = info.reason
        }
        return info
    }

    /// Called only after an explicit user action. Keep the returned handle alive
    /// for the entire download, installer or running VM lifecycle.
    func acquire() throws -> FileHandle {
        _ = try directory(home, create: true)
        _ = try directory(root, create: true)
        let fd = open(lock.path, O_RDWR | O_CREAT | O_EXLOCK | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard fd >= 0 else { throw GuestError("另一个原生窗口正在使用此环境，或目录不可写。") }
        var s = stat()
        guard fstat(fd, &s) == 0, regular(s) else {
            close(fd)
            throw GuestError("锁文件不安全。")
        }
        return FileHandle(fileDescriptor: fd, closeOnDealloc: true)
    }

    func publish(_ a: Activity) throws {
        try JSONEncoder().encode(a).write(to: activity, options: .atomic)
    }

    func allocate(_ item: GuestRecord) throws {
        let folder = root.appendingPathComponent(item.folder)
        guard UUID(uuidString: item.folder)?.uuidString == item.folder,
            mkdir(folder.path, 0o700) == 0
        else { throw GuestError("无法创建全新的实验环境目录。") }
        let disk = folder.appendingPathComponent("Disk.raw")
        let fd = open(disk.path, O_RDWR | O_EXCL | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard fd >= 0 else { throw GuestError("创建虚拟磁盘失败。") }
        defer { close(fd) }
        guard ftruncate(fd, off_t(item.disk)) == 0 else { throw GuestError("无法分配虚拟磁盘。") }
        try JSONEncoder().encode(item).write(
            to: folder.appendingPathComponent("record.json"), options: .withoutOverwriting)
    }

    func commit(_ item: GuestRecord) throws {
        let pending = root.appendingPathComponent(UUID().uuidString + ".pending")
        try JSONEncoder().encode(item).write(to: pending, options: .withoutOverwriting)
        guard renamex_np(pending.path, manifest.path, UInt32(RENAME_EXCL)) == 0 else {
            throw GuestError("无法发布安装记录，虚拟磁盘和原有配置均已保留。")
        }
    }
}
