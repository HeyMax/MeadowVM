# MeadowVM roadmap

[中文路线图](../ROADMAP.md) · [Share a test](https://github.com/HeyMax/MeadowVM/issues/new?template=field-test.md) · [Suggest a workflow](https://github.com/HeyMax/MeadowVM/issues/new?template=workflow.md) · [Contribute](../CONTRIBUTING.md)

We started with a game, one Mac, and a question. Would the physics and controls of a pachinko game feel right on a player’s computer? We want anyone with a laptop to be able to answer questions like that without becoming a virtualization specialist.

## What works in the 0.8 preview

- [Windows 11 ARM64 and macOS](0.4.md) reached the desktop on supported Apple silicon. A separate offline HTML fixture verified rendering and input in Windows. A [live USB transfer](0.8.md) delivered an x64 game to Windows. Input and scoring worked with ANGLE software rendering. The default renderer crashed during testing. GPU-heavy workloads and anti-cheat remain unverified.
- [Seven Linux families](images.md) have per-build evidence. Some x86-64 tests used software emulation. A separate Alpine KVM test verified public DNS and HTTPS.
- [Codex, DeepSeek Harness and Antigravity](agents.md) submitted reviewed plans that resulted in verified Linux logins. Claude Code has configuration instructions only.
- [Two independent controllers](0.7.md) on one Linux runner exercised SSH placement, image reuse, and a stopped Linux guest transfer. The original stays in place. Never run both copies at once.

## Priorities open to contributors

1. **C1, first run.** Explain what can run locally, in emulation, on an authorized peer, or not yet. Show resource and license requirements before downloading anything.
2. **C2, Windows hosts.** Validate the WSL 2 launcher through setup, desktop, networking and removal on real Windows hardware. Evaluate a native backend separately. Accessing a Mac still requires an authorized Mac.
3. **C3, desktop fidelity.** Test keyboard layouts, pointer capture, scaling, clipboard consent and audio. Publish input latency and frame timing for reproducible public fixtures.
4. **C4, independent machines.** Test two physical hosts, interrupted copies, low disk space and retries. Verify the guest identity, contents and source disk. Explore resumable transfers and preventing dual starts.

## The workflow we want

“Test this build on Windows and Linux, then show me the first failure.” This is a design target. An agent should find compatible machines and propose one reviewable plan with file, network, time and cleanup boundaries. After approval it should boot temporary guests, run a reproducible test, validate results inside each guest, and let you retain only the evidence or environments you choose.

Help build a searchable compatibility history, reviewed image updates, portable environment recipes, connector conformance tests, new Agent integrations and accessible UI translations. A failed install with a clear last step is useful even without a patch. We welcome Chinese and English contributions. Omit secrets, personal identifiers and licensed media. Use the [security policy](../SECURITY.md) for vulnerabilities.

Initiated by 阿卜里尔（四川）智能科技有限公司. MeadowVM code is [MIT licensed](../LICENSE). Existing contributor notices and third-party licenses remain in effect.
