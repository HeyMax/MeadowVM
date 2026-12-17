# Contributing

Small changes are welcome. Keep the host lightweight, preserve existing guests, and keep desktop management local by default. Report the exact host OS, CPU architecture, acceleration, guest image, and the boot stage you reached. Please omit personal hostnames, private file paths, serial numbers, credentials, one-use URLs, disk images and active console screenshots.

1. Build with Go 1.23+ and run `go test -race ./...` and `go vet ./...` on macOS or Linux.
2. Keep UI code self-contained. Use the [browser suite](web/tests/README.md) for interactive changes. Verify the affected workflow against a real disposable guest before claiming it works.
3. Keep the default network isolated. A new backend needs a negative test for unexpected host access, stale state, and duplicate resource ownership. Preserve boot, SSH identity and recovery of existing instances.
4. Do not include operating system ISOs, license keys, cloud accounts or proprietary material. See [third-party licenses](web/vendor-licenses/README.md) before changing the viewer.

The [compatibility matrix](docs/preview.md) separates real-device testing, emulation, cross-compilation and mock tests. A successful build does not establish guest compatibility. Send sensitive security reports privately following [SECURITY.md](SECURITY.md).
