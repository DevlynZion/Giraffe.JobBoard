package cli

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
)

func TestServerGitHubSetApp(t *testing.T) {
	c := newTestCLI(t)
	dir := filepath.Join(c.home, "instances", "default")
	newMaintenanceDataDir(t, dir, true)
	if err := instance.WriteFile(dir, instance.File{Listen: instance.Listen{Host: "localhost", Port: 7744}}); err != nil {
		t.Fatal(err)
	}
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)}))
	keyFile := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	set := func(app, installation, file string, more ...string) []string {
		return append([]string{"server", "github", "set-app", "--app-id", app, "--installation-id", installation, "--key-file", file}, more...)
	}
	c.want(set("11", "22", keyFile), 0,
		"GitHub App 11 with installation 22 is set. Its private key is in "+instance.GitHubKeyPath(dir)+".\n", "")
	c.want(set("11", "23", keyFile, "--json"), 0,
		`{"contract":"1","ok":true,"data":{"app_id":11,"installation_id":23}}`+"\n", "")
	file, _, err := instance.ReadFile(dir)
	if err != nil || file.GitHub == nil || file.GitHub.InstallationID != 23 || file.Listen.Port != 7744 {
		t.Errorf("instance.json = %+v, %v", file, err)
	}

	notAKey := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notAKey, []byte("hunter2"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{set("0", "22", keyFile), 13, "app-id"},
		{set("11", "-1", keyFile), 13, "installation-id"},
		{set("11", "22", notAKey), 13, "key-file"},
		{set("11", "22", filepath.Join(dir, "missing.pem")), 1, "read the key file"},
		{[]string{"server", "github", "set-app", "--app-id", "11"}, 1, "required flag(s)"},
		{set("11", "22", keyFile, "--data-dir", t.TempDir()), 2, "start it once"},
	} {
		code, stdout, stderr := c.run(tc.args...)
		if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.want) || strings.Contains(stderr, "hunter2") {
			t.Errorf("%v: %d, %q, %q", tc.args, code, stdout, stderr)
		}
	}
	if file, _, err = instance.ReadFile(dir); err != nil || file.GitHub.InstallationID != 23 {
		t.Errorf("a refused call changed instance.json: %+v, %v", file.GitHub, err)
	}
}
