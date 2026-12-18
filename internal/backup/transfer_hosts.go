package backup

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1" // OpenSSH's |1| hashed host format is HMAC-SHA1.
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func hostMatches(name, old string) bool {
	if name == old {
		return true
	}
	if !strings.HasPrefix(name, "|1|") {
		return false
	}
	saltText, macText, ok := strings.Cut(name[3:], "|")
	if !ok {
		return false
	}
	salt, e := base64.StdEncoding.DecodeString(saltText)
	if e != nil || len(salt) != sha1.Size {
		return false
	}
	digest, e := base64.StdEncoding.DecodeString(macText)
	if e != nil {
		return false
	}
	h := hmac.New(sha1.New, salt)
	h.Write([]byte(old))
	return hmac.Equal(digest, h.Sum(nil))
}

// This is the VM's private trust file, never the user's global known_hosts.
// A restored backup can have stale entries for previous local ports. Never
// let one of those entries authorize a key on the newly assigned port.
func moveKnownHosts(dir string, oldPort, newPort int) error {
	if oldPort < 1024 || oldPort > 65535 || newPort < 1024 || newPort > 65535 || oldPort == newPort {
		return errors.New("无效的 SSH 端口分配")
	}
	file := filepath.Join(dir, "known_hosts")
	data, err := smallFile(file, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	old := fmt.Sprintf("[127.0.0.1]:%d", oldPort)
	var out bytes.Buffer
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) < 3 || strings.HasPrefix(fields[0], "@") {
			return errors.New("不支持的 SSH 主机密钥记录")
		}
		if hostMatches(fields[0], old) {
			fmt.Fprintf(&out, "[127.0.0.1]:%d %s %s\n", newPort, fields[1], fields[2])
		}
	}
	// All files are still inside an unpublished private staging directory.
	if err = os.Remove(file); err != nil {
		return err
	}
	if out.Len() == 0 {
		return nil
	}
	return save(file, out.Bytes())
}
