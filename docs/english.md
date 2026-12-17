# MeadowVM quick start

MeadowVM runs QEMU guests on a single Mac or Linux host. The console and API are local to the host. Use a trusted, non-root account. Download the [preview](https://github.com/HeyMax/MeadowVM/releases) for your computer. The Mac app is ad-hoc signed, not notarized. Windows builds are unsigned.

- **Mac** — Unzip the universal release, open MeadowVM and follow the dependency prompt. Homebrew is required for automatic dependency installation. Reopen the app for a fresh login if a browser session expires.
- **Linux** — Extract the archive and run `./install.sh`. On Debian or Ubuntu the installer uses apt for missing packages. To build from source, use Go 1.23+.
- **Windows** — The WSL 2 package requires an initialized Ubuntu or Debian WSL 2 guest. Run Start-MeadowVM.cmd. The separate MeadowVM Connect executable controls a Mac you are authorized to use through SSH and macOS screen sharing. It does not run macOS on Windows. These Windows entry points still need end-to-end validation on Windows.

The web console currently uses Chinese labels. Choose **创建 Linux 桌面** for a lightweight graphical Alpine environment, **命令行服务器** for an SSH server or **Windows / ISO** to import your own installation media. The host needs Python 3, curl and tar to bootstrap a workstation. The guest remains isolated during setup. Click inside the display to use the keyboard. The desktop account has no admin privileges.

```sh
meadowvm up
meadowvm create game-lab 2 1536 8 --workstation
meadowvm wait game-lab 1200
meadowvm desktop game-lab
meadowvm screenshot game-lab ./frame.png
meadowvm stop game-lab
```

Use `meadowvm status` to check that the guest has shut down. The management server can be stopped separately with `meadowvm down`. Guests continue running when the browser or management service is closed.

For Windows on Apple Silicon, supply a licensed ARM64 ISO and install swtpm. An official Windows 11 ARM64 ISO reached the installer language screen on Apple Silicon. Installation beyond that point, hardware drivers, DirectX and individual games are unverified. This is not a GPU passthrough product. A powered-off graphical guest can receive a ZIP file up to 2 GiB via `meadowvm payload NAME build.zip`. Copy BUILD.ZIP from the MEADOW volume and extract it inside the guest.

Use `meadowvm mcp` for inventory only, `--manage` for create/start/stop and `--desktop INSTANCE_ID` for screen and keyboard/mouse access to one running VM. Only give desktop control to trusted clients and never expose the management port on a public network. Snapshots cover system disks. Local system backups contain private SSH keys, but exclude additional data volumes. Keep your own encrypted, off-host backups.

Project code is MIT licensed. See [third-party notices](../web/vendor-licenses/README.md) for the RFB client and its source. Report security concerns privately and exclude tokens, screenshots containing private data, disks and keys.
