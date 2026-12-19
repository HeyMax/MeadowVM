# MeadowVM quick start

Initiated by 阿卜里尔（四川）智能科技有限公司. [Read the roadmap and join the project](roadmap-en.md).

MeadowVM runs QEMU guests on Mac and Linux hosts. The console and API are local to the host. Use a trusted, non-root account. Download the [preview](https://github.com/HeyMax/MeadowVM/releases) for your computer. The Mac app is ad-hoc signed, not notarized. Windows builds are unsigned.

- **Mac** — Unzip the universal release, open MeadowVM and follow the dependency prompt. Homebrew is required for automatic dependency installation. Reopen the app for a fresh login if a browser session expires.
- **Linux** — Extract the archive and run `./install.sh`. On Debian or Ubuntu the installer uses apt for missing packages. To build from source, use Go 1.23+.
- **Windows** — The WSL 2 package requires an initialized Ubuntu or Debian WSL 2 guest. Run Start-MeadowVM.cmd. The separate MeadowVM Connect executable controls a Mac you are authorized to use through SSH and macOS screen sharing. It does not run macOS on Windows. These Windows entry points still need end-to-end validation on Windows.

The web console currently uses Chinese labels. Choose **创建 Linux 桌面** for a lightweight graphical Alpine environment, **命令行服务器** for an SSH server or **Windows / ISO** to import your own installation media. The host needs Python 3, curl and tar to bootstrap a workstation. New guests use NAT by default. This can expose the host and LAN to the guest. Use `--network isolated` for offline work. Existing guests retain their settings. NAT does not copy host proxy settings. Click inside the display to use the keyboard. The desktop account has no admin privileges.

```sh
meadowvm up
meadowvm create game-lab 2 1536 8 --workstation
meadowvm wait game-lab 1200
meadowvm desktop game-lab
meadowvm screenshot game-lab ./frame.png
meadowvm stop game-lab
```

Drop up to 32 files (2 GiB in total) onto a running QEMU desktop. Open the read-only **MEADOWDROP** USB volume in the guest, copy anything you want to keep, close open files and choose **弹出** to eject. Sending to a remote host requires confirmation. This one-way transfer does not expose a host folder or auto-run files. [Details](0.8.md)

The **批量操作** button lets you select up to 32 guests, review exceptions, and start, gracefully stop or restart them. Use a loopback TCP mapping to reach a guest web service without enabling NAT. See the [batch guide](0.5.md).

To manage another computer, install the same release on both machines and run `~/.local/bin/meadowvm up` on the other host. Verify its SSH host key and key-based login as a non-root user. Under **宿主机 → 添加宿主机**, enter its label, actual host name or IP, user and port. Use **刷新** to check inventory and **打开控制台** for a separate remote tab. The remote SSH server must permit forwarding to its local management port. Removing a host closes the connection and keeps its guests. See the [network and host guide](0.6.md).

Use `meadowvm status` to check that the guest has shut down. The management server can be stopped separately with `meadowvm down`. Guests continue running when the browser or management service is closed.

With 0.7 on both hosts, open **宿主机** and choose **创建云主机** to compare eligible Linux targets. Review the recommendation before confirming. **同步镜像** sends a verified catalog image to a matching architecture over SSH. **冷迁移** copies a stopped Linux system disk and its SSH credentials to a trusted host of the same architecture. The original stays in place. The new copy is stopped and isolated, with a new SSH port. Never run both copies together. There is no automatic failover or continuous replication. See the [walkthrough](0.7.md).

Use **问 Meadow** for conversational provisioning. Ask for “create Ubuntu 24.04 2 cores 4 GB RAM”, inspect the exact plan and confirm. The built-in offline parser needs no model. Optional local inference uses llama.cpp and a separately verified Qwen model. The cloud provider requires explicit configuration and consent. The [image catalog](images.md) covers seven Linux families, with per-architecture validation status. A separate native macOS guest preview is available on supported Apple Silicon Macs. macOS 26.6.2 was installed from an official restore image and booted on Apple Silicon. It runs in a separate native window.

For Windows on Apple Silicon, supply a licensed ARM64 ISO and install swtpm. Prepare Secure Boot firmware in the image library and create a fresh guest. Preserve old disks and TPM state. Secure Boot was read back as enabled in Windows PE on ARM64 HVF. Windows 11 Pro reached the desktop from its installed NVMe disk. A small offline HTML game was played with keyboard and mouse. On ARM64, prepare the signed NetKVM disc and choose the VirtIO adapter. Windows recognized it after loading the driver. Activation, DirectX and GPU-intensive games remain unverified. This is not a GPU passthrough product. A powered-off graphical guest can receive a ZIP file up to 2 GiB via `meadowvm payload NAME build.zip`. Copy BUILD.ZIP from the MEADOW volume and extract it inside the guest.

Open **Agent 接入** to register Codex, DeepSeek Harness, Antigravity or Claude Code. Each connected agent can read inventory and propose specific operations for the local administrator to approve. The first three clients passed integration tests. Claude Code configuration is provided without an account test. See [agent setup](agents.md).

Use `meadowvm mcp` for inventory only, `--manage` for create/start/stop and `--desktop INSTANCE_ID` for screen and keyboard/mouse access to one running VM. Only give desktop control to trusted clients and never expose the management port on a public network. Snapshots cover system disks. Local system backups contain private SSH keys, but exclude additional data volumes. Keep your own encrypted, off-host backups.

Project code is MIT licensed. See [third-party notices](../web/vendor-licenses/README.md) for the RFB client and its source. Report security concerns privately and exclude tokens, screenshots containing private data, disks and keys.
