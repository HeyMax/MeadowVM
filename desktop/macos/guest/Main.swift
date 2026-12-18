import AppKit
import Darwin
import Foundation
import Virtualization

@main
enum NativeGuest {
    @MainActor static func main() {
        umask(0o077)
        let args = Array(CommandLine.arguments.dropFirst())
        if args.first == "--install-latest" || args.first == "--install-file" {
            let latest = args.first == "--install-latest"
            guard args.count == (latest ? 2 : 3), args.last == "--accept-apple-license" else {
                FileHandle.standardError.write(
                    Data(
                        "请先阅读 https://www.apple.com/legal/sla/ 并明确接受适用条款；需 --install-latest 或 --install-file <IPSW>，以及 --accept-apple-license。\n"
                            .utf8))
                exit(2)
            }
            let app = NSApplication.shared
            app.setActivationPolicy(.prohibited)
            Task { @MainActor in
                do {
                    let model = GuestController(GuestStore())
                    try await model.installFromCommand(
                        latest ? nil : URL(fileURLWithPath: args[1]), acceptAppleLicense: true)
                    while model.occupied {
                        let info: [String: String] = [
                            "time": ISO8601DateFormatter().string(from: Date()),
                            "stage": String(describing: model.phase),
                            "version": model.selected?.descriptionForUser ?? "", "message": model.message,
                            "percent": String(format: "%.2f", model.fraction * 100),
                        ]
                        FileHandle.standardOutput.write(try JSONEncoder().encode(info) + Data([10]))
                        try await Task.sleep(nanoseconds: 5_000_000_000)
                    }
                    guard model.info.installed, model.problem.isEmpty else {
                        throw GuestError(model.problem.isEmpty ? "未确认完成安装" : model.problem)
                    }
                    FileHandle.standardOutput.write(try JSONEncoder().encode(model.info) + Data([10]))
                    exit(0)
                } catch {
                    FileHandle.standardError.write(Data((error.localizedDescription + "\n").utf8))
                    exit(1)
                }
            }
            app.run()
            return
        }
        guard CommandLine.arguments.count == 2 else { exit(2) }
        switch CommandLine.arguments[1] {
        case "--status":
            let state = GuestStore().status()
            guard let data = try? JSONEncoder().encode(state) else { exit(1) }
            FileHandle.standardOutput.write(data + Data([10]))
        case "--open":
            let app = NSApplication.shared
            let delegate = AppDelegate()
            app.setActivationPolicy(.regular)
            app.delegate = delegate
            withExtendedLifetime(delegate) { app.run() }
        case "--check-catalog":
            guard GuestStore.supported() else { exit(1) }
            VZMacOSRestoreImage.fetchLatestSupported { result in
                switch result {
                case .success(let image):
                    let report = [
                        "version": image.descriptionForUser,
                        "source": image.url.host ?? "",
                        "allowed": DownloadGuard.allowed(image.url) ? "yes" : "no",
                    ]
                    if let data = try? JSONEncoder().encode(report) {
                        FileHandle.standardOutput.write(data + Data([10]))
                    }
                    exit(DownloadGuard.allowed(image.url) ? 0 : 1)
                case .failure(let error):
                    FileHandle.standardError.write(Data((error.localizedDescription + "\n").utf8))
                    exit(1)
                }
            }
            dispatchMain()
        default: exit(2)
        }
    }
}
