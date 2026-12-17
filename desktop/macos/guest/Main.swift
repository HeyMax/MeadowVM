import AppKit
import Darwin
import Foundation
import Virtualization

@main
enum NativeGuest {
    @MainActor static func main() {
        umask(0o077)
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
