package images

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	validLabel = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
	validUser  = regexp.MustCompile("^[a-z][a-z0-9_-]{0,30}$")
)

// Seed creates a small NoCloud ISO. Only the public half of the instance's
// Ed25519 key is included; no generated passwords or executable user input.
func Seed(path, id, hostname, user, authorizedKey string) error {
	if !validLabel.MatchString(id) || !validLabel.MatchString(hostname) || !validUser.MatchString(user) || user == "root" {
		return errors.New("invalid NoCloud metadata")
	}
	parts := strings.Fields(authorizedKey)
	if len(parts) < 2 || parts[0] != "ssh-ed25519" || strings.ContainsAny(authorizedKey, "\r\n") {
		return errors.New("expected one Ed25519 public key")
	}
	raw, e := base64.StdEncoding.DecodeString(parts[1])
	if e != nil || len(raw) != 51 || string(raw[:19]) != "\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20" {
		return errors.New("invalid Ed25519 public key")
	}
	meta := fmt.Sprintf("instance-id: %q\nlocal-hostname: %q\n", id, hostname)
	// Alpine sshd rejects all authentication on a locked account.
	// An impossible hash permits only key-based access on this image.
	account := "    groups: [wheel]\n" +
		"    shell: /bin/sh\n" +
		"    lock_passwd: false\n" +
		"    hashed_passwd: '*'\n"
	extraFiles := fmt.Sprintf("  - path: /etc/doas.d/90-meadowvm.conf\n"+
		"    permissions: '0400'\n"+
		"    content: |\n"+
		"      permit nopass %s as root\n", user)
	if user != "alpine" {
		group := "wheel"
		if user == "debian" || user == "ubuntu" {
			group = "sudo"
		}
		account = "    groups: [" + group + "]\n" +
			"    shell: /bin/bash\n" +
			"    lock_passwd: true\n"
		extraFiles = ""
	}
	// Fedora 45's early cloud-init runs before the system bus is available.
	// Omit the early hostnamectl trigger. Set the kernel hostname once via
	// argv (no shell), and persist it in /etc/hostname for future boots.
	hostConfig := ""
	if user == "fedora" {
		meta = fmt.Sprintf("instance-id: %q\n", id)
		hostConfig = fmt.Sprintf("preserve_hostname: true\nbootcmd:\n  - [cloud-init-per, instance, meadowvm-hostname, /usr/bin/hostname, %q]\n", hostname)
		extraFiles = fmt.Sprintf("  - path: /etc/hostname\n    permissions: '0644'\n    content: |\n      %s\n", hostname)
	}
	data := fmt.Sprintf("#cloud-config\n"+hostConfig+
		"users:\n"+
		"  - name: %q\n"+
		"%s"+
		"    sudo: 'ALL=(ALL) NOPASSWD:ALL'\n"+
		"    ssh_authorized_keys:\n"+
		"      - ssh-ed25519 %s\n"+
		"disable_root: true\nssh_pwauth: false\n"+
		"package_update: false\npackage_upgrade: false\n"+
		// Alpine omits cloud-init's optional console fingerprints helper.
		"ssh:\n  emit_keys_to_console: false\n"+
		"write_files:\n"+
		"  - path: /etc/ssh/sshd_config.d/00-meadowvm.conf\n"+
		"    permissions: '0644'\n"+
		"    content: |\n"+
		"      AuthenticationMethods publickey\n"+
		"      PermitRootLogin no\n"+
		"      KbdInteractiveAuthentication no\n"+
		"      PasswordAuthentication no\n"+
		"%s", user, account, parts[1], extraFiles)
	iso := iso9660([]byte(meta), []byte(data))
	tmp, err := os.CreateTemp(filepath.Dir(path), ".seed-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = tmp.Write(iso); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Minimal ISO 9660 filesystem with one root directory and two files. Linux
// isofs maps the uppercase names to meta-data and user-data during mount.
func iso9660(meta, data []byte) []byte {
	return isoHeader(meta, data, "CIDATA", "META-DATA;1", "USER-DATA;1", len(data))
}

// BuildHeader reserves sectors for a caller-streamed ZIP, never loading it into RAM.
func BuildHeader(size int64) ([]byte, int64, error) {
	if size < 1 || size > 2<<30 {
		return nil, 0, errors.New("ZIP 大小应在 1 B–2 GiB")
	}
	meta := []byte("Copy BUILD.ZIP to the guest and extract it before running your game.\r\n")
	b := isoHeader(meta, nil, "MEADOW", "ABOUT.TXT;1", "BUILD.ZIP;1", int(size))
	padding := (2048-size%2048)%2048 + 16*2048
	return b, padding, nil
}
func isoHeader(meta, data []byte, label, metaName, dataName string, dataSize int) []byte {
	const block = 2048
	const root = 20
	blocks := func(n int) int { return (n + block - 1) / block }
	dataBlock := 22 + blocks(len(meta))
	total := dataBlock + blocks(dataSize) + 16
	allocated := total
	if data == nil && dataSize > 0 {
		allocated = dataBlock
	}
	disk := make([]byte, allocated*block)
	sector := func(i int) []byte { return disk[i*block : (i+1)*block] }
	le, be := binary.LittleEndian, binary.BigEndian
	both16 := func(p []byte, n int) { le.PutUint16(p, uint16(n)); be.PutUint16(p[2:], uint16(n)) }
	both32 := func(p []byte, n int) { le.PutUint32(p, uint32(n)); be.PutUint32(p[4:], uint32(n)) }
	record := func(p []byte, filename string, start, length int, dir bool) int {
		n := (33 + len(filename) + 1) &^ 1
		p[0] = byte(n)
		both32(p[2:], start)
		both32(p[10:], length)
		copy(p[18:], []byte{124, 1, 1, 0, 0, 0, 0})
		if dir {
			p[25] = 2
		}
		both16(p[28:], 1)
		p[32] = byte(len(filename))
		copy(p[33:], filename)
		return n
	}
	pvd := sector(16)
	copy(pvd, "\x01CD001\x01")
	copy(pvd[8:72], strings.Repeat(" ", 64))
	copy(pvd[8:], "LINUX")
	copy(pvd[40:], label)
	both32(pvd[80:], total)
	both16(pvd[120:], 1)
	both16(pvd[124:], 1)
	both16(pvd[128:], block)
	both32(pvd[132:], 10)
	le.PutUint32(pvd[140:], 18)
	be.PutUint32(pvd[148:], 19)
	record(pvd[156:], "\x00", root, block, true)
	copy(pvd[190:813], strings.Repeat(" ", 623))
	copy(pvd[574:], "MEADOWVM")
	for _, offset := range []int{813, 830, 847, 864} {
		copy(pvd[offset:], "0000000000000000")
	}
	pvd[881] = 1
	copy(sector(17), "\xffCD001\x01")
	for k, order := range []binary.ByteOrder{le, be} {
		path := sector(18 + k)
		path[0] = 1
		order.PutUint32(path[2:], root)
		order.PutUint16(path[6:], 1)
	}
	d := sector(root)
	n := record(d, "\x00", root, block, true)
	n += record(d[n:], "\x01", root, block, true)
	n += record(d[n:], metaName, 22, len(meta), false)
	record(d[n:], dataName, dataBlock, dataSize, false)
	copy(disk[22*block:], meta)
	copy(disk[dataBlock*block:], data)
	return disk
}
