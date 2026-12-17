package vm

import (
	"context"
	"os"
	"path/filepath"

	"testing"
)

func TestRejectBadFirmware(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bundle")
	if err := installBundle(context.Background(), p, make([]byte, packageSize)); err == nil {
		t.Fatal("accepted wrong package")
	}
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatal("unverified data on disk")
	}
	if _, err := arMember([]byte("!<arch>\nuntrusted"), "data.tar.xz"); err == nil {
		t.Fatal("accepted malformed ar")
	}
}
func TestSecureBundle(t *testing.T) {
	if os.Getenv("MEADOWVM_SECURE_TEST_PACKAGE") == "" {
		t.Skip("requires the signed Debian 13 qemu-efi-aarch64 package")
	}
	data, err := os.ReadFile(os.Getenv("MEADOWVM_SECURE_TEST_PACKAGE"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := secureDir()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("MEADOWVM_SECURE_FIRMWARE_DIR") == "" {
		t.Fatal("set a private test firmware directory")
	}
	if _, err = os.Lstat(dir); os.IsNotExist(err) {
		if err = installBundle(context.Background(), dir, data); err != nil {
			t.Fatal(err)
		}
	}
	if err = CheckSecureBoot(); err != nil {
		t.Fatal(err)
	}
	s := testSpec(t)
	s.SecureBoot = true
	s.Desktop = true
	old := filepath.Join(s.Dir, "uefi-vars.fd")
	if err = os.WriteFile(old, []byte("keep this"), 0600); err != nil {
		t.Fatal(err)
	}
	var h host
	if err = h.configureSecure(s); err == nil {
		t.Fatal("replaced existing firmware")
	}
	b, _ := os.ReadFile(old)
	if string(b) != "keep this" {
		t.Fatal("modified legacy state")
	}
	if _, err = os.Lstat(filepath.Join(s.Dir, secureVars)); !os.IsNotExist(err) {
		t.Fatal("created parallel vars on old instance")
	}
}
func TestSecureDownload(t *testing.T) {
	if os.Getenv("MEADOWVM_SECURE_TEST_DOWNLOAD") != "1" || os.Getenv("MEADOWVM_SECURE_FIRMWARE_DIR") == "" {
		t.Skip("requires temporary firmware directory and explicit download opt-in")
	}
	if err := PrepareSecureBoot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := CheckSecureBoot(); err != nil {
		t.Fatal(err)
	}
}
